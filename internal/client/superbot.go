package client

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"strconv"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type SuperBotCommandInput struct {
	CommandID string
	Type      string
	SpaceID   string
	Payload   any
	IssuedAt  int64
	ExpiresAt int64
}

type SuperBotResult struct {
	GoalID      string
	DraftDigest string
	State       string
	TicketID    string
	AttemptID   string
	SessionID   string
	ReasonCode  string
	ActionState string
	Replayed    bool
}

func (c *Control) SubmitSuperBotCommand(ctx context.Context, identity *Identity, in SuperBotCommandInput) (*SuperBotResult, error) {
	finish, err := c.admitGlobal(in.CommandID, localspace.OpSuperBotSchedule)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(in.Payload)
	if err != nil {
		_ = finish(err)
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: in.SpaceID, CommandID: in.CommandID, Type: in.Type,
		Actor:    domain.CommandActor{Kind: domain.SignerKindDevice, ID: identity.ID, DeviceID: identity.ID},
		IssuedAt: in.IssuedAt, ExpiresAt: in.ExpiresAt, Payload: payload,
		PayloadHash: domain.SHA256(payload), SignerID: identity.ID,
	}
	if err := domain.SignCommandEnvelope(ed25519.PrivateKey(identity.EdPriv), &env); err != nil {
		_ = finish(err)
		return nil, err
	}
	wire := &lemonadev1.CommandEnvelopeWire{
		SchemaVersion: env.SchemaVersion, SpaceId: env.SpaceID, CommandId: env.CommandID, Type: env.Type,
		TargetNodeId: env.Target.NodeID, TargetSessionId: env.Target.SessionID, TargetIncarnationId: env.Target.IncarnationID,
		ActorKind: env.Actor.Kind, ActorId: env.Actor.ID, ActorDeviceId: env.Actor.DeviceID,
		IssuedAt: env.IssuedAt, ExpiresAt: env.ExpiresAt,
		PreconditionEpoch: env.Preconditions.Epoch, PreconditionState: env.Preconditions.State, PreconditionExpectedSeq: env.Preconditions.ExpectedSeq,
		Payload: env.Payload, PayloadHash: env.PayloadHash, SignerId: env.SignerID, Signature: env.Signature,
	}
	res, err := c.raw.SubmitSuperBotCommand(ctx, connect.NewRequest(&lemonadev1.SubmitSuperBotCommandRequest{Envelope: wire}))
	if err = finish(err); err != nil {
		return nil, DomainErrorFromConnect(err)
	}
	m := res.Msg
	return &SuperBotResult{
		GoalID: m.GetGoalId(), DraftDigest: m.GetDraftDigest(), State: m.GetState(), TicketID: m.GetTicketId(),
		AttemptID: m.GetAttemptId(), SessionID: m.GetSessionId(), ReasonCode: m.GetReasonCode(),
		ActionState: m.GetActionState(), Replayed: m.GetReplayed(),
	}, nil
}

func (c *Control) ReadSuperBot(ctx context.Context, identity *Identity, spaceID, kind, targetID string, issuedAt, expiresAt int64) ([]byte, error) {
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: spaceID, RequestID: domain.NewID("read"),
		SignerKind: domain.SignerKindDevice, SignerID: identity.ID, TargetService: domain.TargetServiceControl,
		RequestKind: kind, TargetID: targetID, IssuedAt: issuedAt, ExpiresAt: expiresAt,
	}
	if err := domain.SignReadRequest(ed25519.PrivateKey(identity.EdPriv), &rr); err != nil {
		return nil, err
	}
	wire := &lemonadev1.ReadRequestWire{
		SchemaVersion: rr.SchemaVersion, SpaceId: rr.SpaceID, RequestId: rr.RequestID,
		SignerKind: rr.SignerKind, SignerId: rr.SignerID, TargetService: rr.TargetService,
		RequestKind: rr.RequestKind, TargetId: rr.TargetID, Query: rr.Query,
		IssuedAt: rr.IssuedAt, ExpiresAt: rr.ExpiresAt, Signature: rr.Signature,
	}
	res, err := c.raw.ReadSuperBot(ctx, connect.NewRequest(&lemonadev1.ReadSuperBotRequest{ReadRequest: wire}))
	if err != nil {
		return nil, DomainErrorFromConnect(err)
	}
	return []byte(res.Msg.GetPayloadJson()), nil
}

// SuperBotExecutor is the production desktop executor bound to the device
// identity and the connected node clients (local socket and remote
// connectors). It performs no provider calls and never reads model keys.
type SuperBotExecutor struct {
	identity *Identity
	spaceID  string
	nodes    map[string]*Node
	clock    domain.Clock
	readTTL  time.Duration
}

var _ superbot.Executor = (*SuperBotExecutor)(nil)

func NewSuperBotExecutor(identity *Identity, spaceID string, nodes map[string]*Node) *SuperBotExecutor {
	cp := make(map[string]*Node, len(nodes))
	for k, v := range nodes {
		cp[k] = v
	}
	return &SuperBotExecutor{identity: identity, spaceID: spaceID, nodes: cp, clock: domain.RealClock{}, readTTL: time.Minute}
}

func (e *SuperBotExecutor) ExecutorDeviceID() string {
	if e == nil || e.identity == nil {
		return ""
	}
	return e.identity.ID
}

var superbotCommandWhitelist = map[string]bool{
	domain.CommandTypeWorkspaceResolve:      true,
	domain.CommandTypeWorkspaceLeaseAcquire: true,
	domain.CommandTypeWorkspaceLeaseRelease: true,
	domain.CommandTypeWorkspaceCheckpoint:   true,
	domain.CommandTypeWorkspaceCleanup:      true,
	domain.CommandTypeSessionStart:          true,
	domain.CommandTypeSessionSend:           true,
	domain.CommandTypeSessionStop:           true,
}

func (e *SuperBotExecutor) PrepareCommand(input superbot.PrepareCommandInput) (domain.CommandEnvelope, error) {
	if e == nil || e.identity == nil {
		return domain.CommandEnvelope{}, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	if !superbotCommandWhitelist[input.CommandType] {
		return domain.CommandEnvelope{}, domain.Err(domain.CodeUnsupportedCapability)
	}
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: input.SpaceID, CommandID: input.CommandID, Type: input.CommandType,
		Target:   input.Target,
		Actor:    domain.CommandActor{Kind: input.Actor.Kind, ID: input.Actor.ID, DeviceID: input.Actor.DeviceID},
		IssuedAt: input.IssuedAt, ExpiresAt: input.ExpiresAt,
		Payload: append([]byte(nil), input.Payload...), PayloadHash: domain.SHA256(input.Payload),
		SignerID: e.identity.ID,
	}
	if env.Actor.Kind != "superbot" || env.Actor.ID == "" || env.Actor.DeviceID != e.identity.ID {
		return domain.CommandEnvelope{}, domain.Err(domain.CodeInvalidPayload)
	}
	if err := domain.SignCommandEnvelope(ed25519.PrivateKey(e.identity.EdPriv), &env); err != nil {
		return domain.CommandEnvelope{}, err
	}
	return env, nil
}

func (e *SuperBotExecutor) node(nodeID string) (*Node, error) {
	if e == nil || nodeID == "" {
		return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	n := e.nodes[nodeID]
	if n == nil {
		return nil, domain.Err(domain.CodePathUnavailable)
	}
	return n, nil
}

func (e *SuperBotExecutor) readRequest(targetID, kind string) (domain.ReadRequest, error) {
	if e == nil || e.identity == nil {
		return domain.ReadRequest{}, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	now := domain.NowMillis(e.clock)
	ttl := int64(e.readTTL / time.Millisecond)
	if ttl <= 0 {
		ttl = 60000
	}
	return e.identity.SignedReadRequest(domain.SignerKindDevice, e.spaceID, domain.TargetServiceNode, kind, targetID, nil, now, now+ttl)
}

func ackFromProto(m *lemonadev1.SubmitCommandResponse) *superbot.CommandAck {
	if m == nil {
		return nil
	}
	return &superbot.CommandAck{
		CommandID: m.GetCommandId(), Status: m.GetStatus(), Outcome: m.GetOutcome(),
		ReasonCode: m.GetReasonCode(), ResultJSON: append([]byte(nil), m.GetResultJson()...),
		SessionID: m.GetSessionId(), IncarnationID: m.GetIncarnationId(), ApprovalID: m.GetApprovalId(),
	}
}

func (e *SuperBotExecutor) SubmitCommand(ctx context.Context, spaceID string, env domain.CommandEnvelope) (*superbot.CommandAck, error) {
	n, err := e.node(env.Target.NodeID)
	if err != nil {
		return nil, err
	}
	res, err := n.SubmitCommand(ctx, env)
	if err != nil {
		return nil, DomainErrorFromConnect(err)
	}
	return ackFromProto(res), nil
}

func (e *SuperBotExecutor) GetCommandResult(ctx context.Context, spaceID, nodeID, commandID string) (*superbot.CommandAck, error) {
	n, err := e.node(nodeID)
	if err != nil {
		return nil, err
	}
	rr, err := e.readRequest(commandID, domain.RequestKindCommandResult)
	if err != nil {
		return nil, err
	}
	res, err := n.GetCommandResult(ctx, rr, commandID)
	if err != nil {
		return nil, DomainErrorFromConnect(err)
	}
	return ackFromProto(res), nil
}

func (e *SuperBotExecutor) GetSession(ctx context.Context, spaceID, nodeID, sessionID string) (*superbot.SessionSnapshot, error) {
	n, err := e.node(nodeID)
	if err != nil {
		return nil, err
	}
	rr, err := e.readRequest(sessionID, domain.RequestKindSession)
	if err != nil {
		return nil, err
	}
	res, err := n.GetSession(ctx, rr, sessionID)
	if err != nil {
		return nil, DomainErrorFromConnect(err)
	}
	if res == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	return &superbot.SessionSnapshot{
		SessionID: res.GetSessionId(), State: res.GetState(), IncarnationID: res.GetIncarnationId(), ModelLabel: res.GetModelLabel(),
	}, nil
}

func (e *SuperBotExecutor) GetSessionCursor(ctx context.Context, spaceID, nodeID, sessionID string) (string, error) {
	n, err := e.node(nodeID)
	if err != nil {
		return "", err
	}
	rr, err := e.readRequest(sessionID, domain.RequestKindSnapshot)
	if err != nil {
		return "", err
	}
	snap, err := n.GetSnapshot(ctx, rr, sessionID, sessionID)
	if err != nil {
		return "", DomainErrorFromConnect(err)
	}
	if snap == nil || snap.GetStreamId() != sessionID || snap.GetSnapshotSeq() == 0 {
		return "", domain.Err(domain.CodeAgentProtocolError)
	}
	return "session:" + sessionID + ":" + strconv.FormatUint(snap.GetSnapshotSeq(), 10), nil
}

func (e *SuperBotExecutor) GetLease(ctx context.Context, spaceID, nodeID, leaseID string) (*superbot.LeaseView, error) {
	n, err := e.node(nodeID)
	if err != nil {
		return nil, err
	}
	rr, err := e.readRequest(leaseID, domain.RequestKindLease)
	if err != nil {
		return nil, err
	}
	res, err := n.GetLease(ctx, rr, leaseID)
	if err != nil {
		return nil, DomainErrorFromConnect(err)
	}
	if res == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	return &superbot.LeaseView{
		LeaseID: res.LeaseID, WorktreeID: res.WorktreeID, RepositoryID: res.RepositoryID,
		AttemptID: res.AttemptID, SessionID: res.SessionID, Epoch: res.Epoch, State: res.State,
		ExpiresAt: res.ExpiresAt, CheckpointSeq: res.CheckpointSeq,
	}, nil
}

func (e *SuperBotExecutor) ListAgents(ctx context.Context, spaceID string, nodeIDs []string) ([]superbot.NodeAgentProbe, error) {
	out := make([]superbot.NodeAgentProbe, 0, len(nodeIDs))
	for _, nodeID := range nodeIDs {
		probe := superbot.NodeAgentProbe{NodeID: nodeID}
		n, err := e.node(nodeID)
		if err != nil {
			probe.Error = domain.CodePathUnavailable
			out = append(out, probe)
			continue
		}
		rr, err := e.readRequest(nodeID, domain.RequestKindListAgents)
		if err != nil {
			probe.Error = domain.CodeSuperBotExecutorUnavail
			out = append(out, probe)
			continue
		}
		views, err := n.ListAgents(ctx, rr)
		if err != nil {
			probe.Error = codeFromError(err)
			out = append(out, probe)
			continue
		}
		for _, v := range views {
			ap := superbot.AgentProbe{
				Agent: v.GetAgent(), DriverID: v.GetDriverId(), Version: v.GetVersion(), Installed: v.GetInstalled(), Available: v.GetAvailable(),
				Status: v.GetStatus(), ReasonCode: v.GetReasonCode(), Capabilities: append([]string(nil), v.GetCapabilities()...),
				ModelSelection: v.GetModelSelection(), Restrictions: append([]string(nil), v.GetRestrictions()...),
			}
			for _, m := range v.GetModels() {
				ap.Models = append(ap.Models, superbot.ModelLabel{ID: m.GetId(), DisplayName: m.GetDisplayName(), IsDefault: m.GetIsDefault()})
			}
			probe.Agents = append(probe.Agents, ap)
		}
		out = append(out, probe)
	}
	return out, nil
}

func codeFromError(err error) string {
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	if e2 := DomainErrorFromConnect(err); e2 != nil {
		if de, ok := domain.AsError(e2); ok {
			return de.Code
		}
	}
	return domain.CodeSuperBotExecutorUnavail
}
