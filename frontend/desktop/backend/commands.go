package desktop

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// CommandRequest is the only write surface exposed to the UI.
type CommandRequest struct {
	Kind           string `json:"kind"`
	SpaceID        string `json:"space_id"`
	NodeID         string `json:"node_id"`
	SessionID      string `json:"session_id"`
	ApprovalID     string `json:"approval_id"`
	Text           string `json:"text"`
	Adapter        string `json:"adapter,omitempty"`
	Model          string `json:"model,omitempty"`
	Sandbox        string `json:"sandbox,omitempty"`
	ApprovalPolicy string `json:"approval_policy,omitempty"`
	Retry          int    `json:"retry,omitempty"`
}

// CommandResult reports user-visible state. It never reports "done" on submit.
type CommandResult struct {
	CommandID  string       `json:"command_id"`
	State      CommandState `json:"state"`
	Status     Status       `json:"status"`
	Message    string       `json:"message"`
	SessionID  string       `json:"session_id,omitempty"`
	ReasonCode string       `json:"reason_code,omitempty"`
}

// CommandSink signs and submits a command through internal/client. The adapter
// in app.go holds the client.Identity and client.Node used by the real app.
type CommandSink interface {
	SubmitSigned(ctx context.Context, env domain.CommandEnvelope) error
}

// CommandSessionSink is the optional richer sink surface that reports the
// node-assigned session id of a start or import command.
type CommandSessionSink interface {
	SubmitSignedResult(ctx context.Context, env domain.CommandEnvelope) (*CommandSubmitResult, error)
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
	reader  CommandResultReader
	tracker *CommandTracker
	mu      sync.RWMutex
	nodeOf  map[string]string
	meta    map[string]commandMeta
}

type commandMeta struct {
	sessionID  string
	reasonCode string
}

// CommandResultReader reads a terminal command result through a signed node
// read. It is the only way the UI can learn that a command finished.
type CommandResultReader interface {
	Read(ctx context.Context, spaceID, commandID string) (*CommandResultData, error)
}

func NewCommandService(clock domain.Clock, ttl time.Duration, signer *Signer, sink CommandSink) *CommandService {
	return newCommandService(clock, ttl, signer, sink, nil)
}

func newCommandService(clock domain.Clock, ttl time.Duration, signer *Signer, sink CommandSink, reader CommandResultReader) *CommandService {
	if clock == nil {
		clock = domain.RealClock{}
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &CommandService{clock: clock, ttl: ttl, signer: signer, sink: sink, reader: reader, tracker: NewCommandTracker(), nodeOf: map[string]string{}, meta: map[string]commandMeta{}}
}

func (s *CommandService) SetResultReader(r CommandResultReader) { s.reader = r }

// NodeForCommand reports the node a submitted command targeted. It is used to
// route the authoritative result read to the same node.
func (s *CommandService) NodeForCommand(commandID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nodeOf[commandID]
}

func (s *CommandService) setMeta(commandID string, update func(*commandMeta)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta == nil {
		s.meta = map[string]commandMeta{}
	}
	m := s.meta[commandID]
	update(&m)
	s.meta[commandID] = m
}

func (s *CommandService) metaOf(commandID string) commandMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.meta[commandID]
}

// Submit signs and sends one command. The idempotency key is the command ID,
// which is derived from the request so a repeated submission is a no-op.
// A failed command is never silently re-enqueued under the same id; the UI
// retries by incrementing Retry, which yields a new command id.
func (s *CommandService) Submit(ctx context.Context, req CommandRequest) (*CommandResult, error) {
	env, err := s.buildEnvelope(req)
	if err != nil {
		return nil, err
	}
	if state, created := s.tracker.TrySubmit(env.CommandID); !created {
		res := &CommandResult{CommandID: env.CommandID, State: state, SessionID: s.metaOf(env.CommandID).sessionID}
		switch state {
		case CommandSuccess:
			res.Status, res.Message = StatusSuccess, "设备已确认完成"
		case CommandFailure:
			meta := s.metaOf(env.CommandID)
			res.Status, res.Message = StatusFailure, failureMessage(meta.reasonCode)
			res.ReasonCode = meta.reasonCode
		default:
			res.Status, res.Message = StatusInProgress, "已提交，请等待设备确认"
		}
		return res, nil
	}
	s.mu.Lock()
	if s.nodeOf == nil {
		s.nodeOf = map[string]string{}
	}
	s.nodeOf[env.CommandID] = req.NodeID
	s.mu.Unlock()
	s.setMeta(env.CommandID, func(m *commandMeta) { m.sessionID = req.SessionID })
	if req.Kind == "start_session" || req.Kind == "import_session" {
		// Start and import assign a new managed session id on the node.
		s.setMeta(env.CommandID, func(m *commandMeta) { m.sessionID = "" })
	}

	var submitRes *CommandSubmitResult
	if rich, ok := s.sink.(CommandSessionSink); ok {
		submitRes, err = rich.SubmitSignedResult(ctx, env)
	} else if s.sink != nil {
		err = s.sink.SubmitSigned(ctx, env)
	} else {
		err = domain.Err(domain.CodePathUnavailable)
	}
	if err != nil {
		s.tracker.Apply(env.CommandID, domain.CommandFailed)
		code := errorCode(err)
		s.setMeta(env.CommandID, func(m *commandMeta) { m.reasonCode = code })
		msg := "提交失败，请重试"
		if code != "" && code != domain.CodeInternal {
			msg = failureMessage(code)
		}
		return &CommandResult{CommandID: env.CommandID, State: CommandFailure, Status: StatusFailure, Message: msg, ReasonCode: code}, nil
	}
	if submitRes != nil {
		if submitRes.SessionID != "" {
			s.setMeta(env.CommandID, func(m *commandMeta) { m.sessionID = submitRes.SessionID })
		}
		if submitRes.Status == domain.CommandRejected || submitRes.Status == domain.CommandFailed {
			s.tracker.Apply(env.CommandID, submitRes.Status)
			code := submitRes.ReasonCode
			s.setMeta(env.CommandID, func(m *commandMeta) { m.reasonCode = code })
			res := s.resultFor(env.CommandID)
			return res, nil
		}
	}
	return &CommandResult{CommandID: env.CommandID, State: CommandInProgress, Status: StatusInProgress, Message: "已提交，正在等待设备确认", SessionID: s.metaOf(env.CommandID).sessionID}, nil
}

// ReadResult advances a submitted command only from an authoritative node
// result. An unrecognized command or a transport failure never fabricates
// success: the view stays in_progress until a terminal result is read.
func (s *CommandService) ReadResult(ctx context.Context, spaceID, commandID string) (*CommandResult, error) {
	if s.tracker.State(commandID) == CommandIdle {
		return nil, domain.Err(domain.CodeNotFound)
	}
	if s.reader == nil {
		return s.ApplyResult(commandID, ""), nil
	}
	data, err := s.reader.Read(ctx, spaceID, commandID)
	if err != nil || data == nil {
		return s.ApplyResult(commandID, ""), err
	}
	if data.SessionID != "" {
		s.setMeta(commandID, func(m *commandMeta) { m.sessionID = data.SessionID })
	}
	if data.ReasonCode != "" {
		s.setMeta(commandID, func(m *commandMeta) { m.reasonCode = data.ReasonCode })
	}
	// Only a recognized, terminal node status can advance the tracker.
	s.tracker.Apply(commandID, data.Status)
	return s.ApplyResult(commandID, ""), nil
}

// ApplyResult advances only in_progress commands, and only once.
func (s *CommandService) ApplyResult(commandID, status string) *CommandResult {
	s.tracker.Apply(commandID, status)
	return s.resultFor(commandID)
}

func (s *CommandService) resultFor(commandID string) *CommandResult {
	state := s.tracker.State(commandID)
	meta := s.metaOf(commandID)
	res := &CommandResult{CommandID: commandID, State: state, SessionID: meta.sessionID}
	switch state {
	case CommandSuccess:
		res.Status, res.Message = StatusSuccess, "设备已确认完成"
	case CommandFailure:
		res.Status, res.Message = StatusFailure, failureMessage(meta.reasonCode)
		res.ReasonCode = meta.reasonCode
	default:
		res.Status, res.Message = StatusInProgress, "正在等待设备确认"
	}
	return res
}

func failureMessage(code string) string {
	switch code {
	case "":
		return "操作未完成"
	case "agent_not_logged_in":
		return "本机 Agent CLI 尚未登录，请先在本机登录后重试"
	case "agent_not_installed":
		return "本机尚未安装该 Agent CLI"
	}
	return reasonNote(code)
}

func (s *CommandService) buildEnvelope(req CommandRequest) (domain.CommandEnvelope, error) {
	commandType, payload, err := commandPayload(req)
	if err != nil {
		return domain.CommandEnvelope{}, err
	}
	now := domain.NowMillis(s.clock)
	commandID := stableCommandID(req)
	targetSession := req.SessionID
	if req.Kind == "start_session" || req.Kind == "import_session" {
		targetSession = ""
	}
	return s.signer.SignCommand(
		req.SpaceID, commandID, commandType,
		domain.CommandTarget{NodeID: req.NodeID, SessionID: targetSession},
		domain.CommandPreconditions{}, payload, now, now+int64(s.ttl/time.Millisecond),
	)
}

func validSandbox(v string) bool {
	switch v {
	case "read-only", "workspace-write", "danger-full-access":
		return true
	}
	return false
}

func validApprovalPolicy(v string) bool {
	switch v {
	case "on-request", "never":
		return true
	}
	return false
}

func sessionWorkspaceScenario(mode, sandbox, approvalPolicy, model string) ([]byte, error) {
	workspace := map[string]string{"mode": mode, "sandbox": sandbox, "approval_policy": approvalPolicy}
	scenario := map[string]any{"lemonade_workspace": workspace}
	if model != "" {
		scenario["model"] = model
	}
	return json.Marshal(scenario)
}

func commandPayload(req CommandRequest) (string, []byte, error) {
	switch req.Kind {
	case "send_prompt":
		if req.Text == "" || req.SessionID == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		return domain.CommandTypeSessionSend, domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: req.Text}), nil
	case "pause":
		if req.SessionID == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		return domain.CommandTypeSessionPause, domain.EncodeSessionPausePayload(), nil
	case "resume":
		if req.SessionID == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		return domain.CommandTypeSessionResume, domain.EncodeSessionResumePayload(), nil
	case "stop":
		if req.SessionID == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		return domain.CommandTypeSessionStop, domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: "user"}), nil
	case "interrupt":
		if req.SessionID == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		return domain.CommandTypeSessionInterrupt, domain.EncodeSessionInterruptPayload(), nil
	case "approve", "reject":
		if req.ApprovalID == "" || req.SessionID == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		decision := "approve"
		if req.Kind == "reject" {
			decision = "deny"
		}
		return domain.CommandTypeApprovalResolve, domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{
			ApprovalID: req.ApprovalID, Decision: decision,
		}), nil
	case "start_session":
		adapterName := req.Adapter
		if adapterName == "" {
			adapterName = "codex"
		}
		if adapterName != "codex" {
			return "", nil, domain.Err(domain.CodeUnsupportedCapability)
		}
		sandbox := req.Sandbox
		if sandbox == "" {
			sandbox = "workspace-write"
		}
		policy := req.ApprovalPolicy
		if policy == "" {
			policy = "on-request"
		}
		if !validSandbox(sandbox) || !validApprovalPolicy(policy) {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		scenario, err := sessionWorkspaceScenario("session", sandbox, policy, req.Model)
		if err != nil {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		return domain.CommandTypeSessionStart, domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: adapterName, Scenario: scenario}), nil
	case "import_session":
		if req.Adapter == "" || req.SessionID == "" {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		scenario, err := sessionWorkspaceScenario("observed", "workspace-write", "on-request", "")
		if err != nil {
			return "", nil, domain.Err(domain.CodeInvalidPayload)
		}
		return domain.CommandTypeSessionRestore, domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{
			Adapter: req.Adapter, NativeSessionID: req.SessionID, Scenario: scenario,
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
