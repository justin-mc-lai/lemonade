package desktop

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// CommandRequest is the only write surface exposed to the UI.
type CommandRequest struct {
	Kind       string `json:"kind"`
	SpaceID    string `json:"space_id"`
	NodeID     string `json:"node_id"`
	SessionID  string `json:"session_id"`
	ApprovalID string `json:"approval_id"`
	Text       string `json:"text"`
}

// CommandResult reports user-visible state. It never reports "done" on submit.
type CommandResult struct {
	CommandID string       `json:"command_id"`
	State     CommandState `json:"state"`
	Status    Status       `json:"status"`
	Message   string       `json:"message"`
}

// CommandSink signs and submits a command through internal/client. The adapter
// in app.go holds the client.Identity and client.Node used by the real app.
type CommandSink interface {
	SubmitSigned(ctx context.Context, env domain.CommandEnvelope) error
}

// NoCommandSink is used by the bounded fallback launcher with no node socket.
type NoCommandSink struct{}

func (NoCommandSink) SubmitSigned(context.Context, domain.CommandEnvelope) error {
	return domain.Err(domain.CodePathUnavailable)
}

type CommandService struct {
	clock   domain.Clock
	ttl     time.Duration
	signer  *Signer
	sink    CommandSink
	tracker *CommandTracker
}

func NewCommandService(clock domain.Clock, ttl time.Duration, signer *Signer, sink CommandSink) *CommandService {
	if clock == nil {
		clock = domain.RealClock{}
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &CommandService{clock: clock, ttl: ttl, signer: signer, sink: sink, tracker: NewCommandTracker()}
}

// Submit signs and sends one command. The idempotency key is the command ID,
// which is derived from the request so a repeated submission is a no-op.
func (s *CommandService) Submit(ctx context.Context, req CommandRequest) (*CommandResult, error) {
	env, err := s.buildEnvelope(req)
	if err != nil {
		return nil, err
	}
	if s.tracker.State(env.CommandID) != CommandIdle {
		return &CommandResult{CommandID: env.CommandID, State: s.tracker.State(env.CommandID), Status: StatusInProgress, Message: "已提交，请等待设备确认"}, nil
	}
	s.tracker.Submit(env.CommandID)
	if err := s.sink.SubmitSigned(ctx, env); err != nil {
		s.tracker.Apply(env.CommandID, domain.CommandFailed)
		return &CommandResult{CommandID: env.CommandID, State: CommandFailure, Status: StatusFailure, Message: "提交失败，请重试"}, nil
	}
	return &CommandResult{CommandID: env.CommandID, State: CommandInProgress, Status: StatusInProgress, Message: "已提交，正在等待设备确认"}, nil
}

// ApplyResult advances only in_progress commands, and only once.
func (s *CommandService) ApplyResult(commandID, status string) *CommandResult {
	s.tracker.Apply(commandID, status)
	state := s.tracker.State(commandID)
	res := &CommandResult{CommandID: commandID, State: state}
	switch state {
	case CommandSuccess:
		res.Status, res.Message = StatusSuccess, "设备已确认完成"
	case CommandFailure:
		res.Status, res.Message = StatusFailure, "操作未完成"
	default:
		res.Status, res.Message = StatusInProgress, "正在等待设备确认"
	}
	return res
}

func (s *CommandService) buildEnvelope(req CommandRequest) (domain.CommandEnvelope, error) {
	commandType, payload, err := commandPayload(req)
	if err != nil {
		return domain.CommandEnvelope{}, err
	}
	now := domain.NowMillis(s.clock)
	commandID := stableCommandID(req)
	return s.signer.SignCommand(
		req.SpaceID, commandID, commandType,
		domain.CommandTarget{NodeID: req.NodeID, SessionID: req.SessionID},
		domain.CommandPreconditions{}, payload, now, now+int64(s.ttl/time.Millisecond),
	)
}

func commandPayload(req CommandRequest) (string, []byte, error) {
	switch req.Kind {
	case "send_prompt":
		if req.Text == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		return domain.CommandTypeSessionSend, domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: req.Text}), nil
	case "pause":
		return domain.CommandTypeSessionPause, domain.EncodeSessionPausePayload(), nil
	case "resume":
		return domain.CommandTypeSessionResume, domain.EncodeSessionResumePayload(), nil
	case "approve", "reject":
		if req.ApprovalID == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		decision := "approve"
		if req.Kind == "reject" {
			decision = "reject"
		}
		return domain.CommandTypeApprovalResolve, domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{
			ApprovalID: req.ApprovalID, Decision: decision,
		}), nil
	default:
		return "", nil, domain.Err(domain.CodeUnsupportedCapability)
	}
}

func stableCommandID(req CommandRequest) string {
	b, _ := json.Marshal(req)
	sum := sha256.Sum256(b)
	return "cmd_" + fmt.Sprintf("%x", sum[:])[:24]
}

// SignCommand is exposed so a real internal/client.Identity can sign through
// the same method name without duplicating the signing contract.
func (s *Signer) SignCommand(spaceID, commandID, cmdType string, target domain.CommandTarget, preconditions domain.CommandPreconditions, payload []byte, issuedAt, expiresAt int64) (domain.CommandEnvelope, error) {
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: spaceID, CommandID: commandID, Type: cmdType,
		Target: target, Actor: domain.CommandActor{Kind: "device", ID: s.ID, DeviceID: s.ID},
		IssuedAt: issuedAt, ExpiresAt: expiresAt, Preconditions: preconditions,
		Payload: payload, PayloadHash: domain.SHA256(payload), SignerID: s.ID,
	}
	if err := domain.SignCommandEnvelope(ed25519.PrivateKey(s.EdPriv), &env); err != nil {
		return domain.CommandEnvelope{}, err
	}
	return env, nil
}
