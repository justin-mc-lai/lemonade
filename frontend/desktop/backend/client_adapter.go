package desktop

import (
	"context"
	"crypto/ed25519"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

// DetailSource is the on-demand read surface used by session detail. It uses
// the same signed ReadRequest contract as the workbench reads.
type DetailSource interface {
	Snapshot(ctx context.Context, nodeID string, rr domain.ReadRequest, sessionID string) (*SnapshotData, error)
	CommandResult(ctx context.Context, nodeID string, rr domain.ReadRequest, commandID string) (*CommandResultData, error)
}

// SnapshotData is the redacted projection of a node snapshot. It contains no
// absolute paths, terminal body, or raw event payloads.
type SnapshotData struct {
	Session      SessionView
	Approvals    []ApprovalView
	Capabilities []string
}

// CommandResultData is the authoritative command result returned by a signed
// node read. Only terminal statuses are carried into the view.
type CommandResultData struct {
	CommandID  string
	Status     string
	Outcome    string
	ReasonCode string
}

// ClientAdapter is the only bridge to internal/client. It holds client
// identities and uses signed reads and commands exclusively.
type ClientAdapter struct {
	Identity           *client.Identity
	Control            *client.Control
	Nodes              map[string]*client.Node
	AuthorityPublicKey []byte
	Clock              domain.Clock
}

func (a *ClientAdapter) Sources() Sources     { return a }
func (a *ClientAdapter) Detail() DetailSource { return a }

func (a *ClientAdapter) Node(id string) *client.Node { return a.Nodes[id] }

// nodeRead re-signs a read request for a node-scoped target. The builder's
// incoming request carries the space, signer and validity window; only the
// target service, kind and target id change for the node RPC.
func (a *ClientAdapter) nodeRead(rr domain.ReadRequest, kind, nodeID string) (domain.ReadRequest, error) {
	if a.Identity == nil {
		return domain.ReadRequest{}, domain.Err(domain.CodeUnauthenticated)
	}
	return a.Identity.SignedReadRequest(domain.SignerKindDevice, rr.SpaceID, domain.TargetServiceNode,
		kind, nodeID, nil, rr.IssuedAt, rr.ExpiresAt)
}

func (a *ClientAdapter) Directory(ctx context.Context, rr domain.ReadRequest) (*domain.DirectorySnapshot, error) {
	signed, err := a.Control.GetDirectorySnapshot(ctx, rr)
	if err != nil {
		return nil, err
	}
	return domain.VerifyDirectorySnapshot(ed25519.PublicKey(a.AuthorityPublicKey), signed.Blob, signed.Signature)
}

func (a *ClientAdapter) Agents(ctx context.Context, rr domain.ReadRequest) ([]AgentObservation, error) {
	var out []AgentObservation
	for nodeID, n := range a.Nodes {
		scoped, err := a.nodeRead(rr, domain.RequestKindListAgents, nodeID)
		if err != nil {
			return nil, err
		}
		views, err := n.ListAgents(ctx, scoped)
		if err != nil {
			return nil, err
		}
		for _, v := range views {
			out = append(out, agentFromProto(v, nodeID))
		}
	}
	return out, nil
}

// Sessions merges the node's authoritative managed sessions with its read-only
// observed sessions. Managed sessions are real sessions and keep their
// capabilities, so the detail view and command controls stay reachable. When a
// native session is both observed and managed, the managed row wins.
func (a *ClientAdapter) Sessions(ctx context.Context, rr domain.ReadRequest) ([]SessionObservation, error) {
	var out []SessionObservation
	seen := map[string]bool{}
	for nodeID, n := range a.Nodes {
		managedRead, err := a.nodeRead(rr, domain.RequestKindListManaged, nodeID)
		if err != nil {
			return nil, err
		}
		managed, err := n.ListManagedSessions(ctx, managedRead)
		if err != nil {
			return nil, err
		}
		for _, v := range managed {
			key := nodeID + ":" + v.GetSessionId()
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, sessionFromProto(v, nodeID, false))
		}

		observedRead, err := a.nodeRead(rr, domain.RequestKindListObserved, nodeID)
		if err != nil {
			return nil, err
		}
		observed, err := n.ListObservedSessions(ctx, observedRead, "")
		if err != nil {
			return nil, err
		}
		for _, v := range observed.GetSessions() {
			// An observed row referencing a session we already listed as managed
			// must not downgrade it to read-only.
			key := nodeID + ":" + v.GetNativeSessionId()
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, observedFromProto(v, nodeID))
		}
	}
	return out, nil
}

// ResolveSessionNode resolves a submitted session to the node that owns it from
// authoritative managed-session reads. It does not depend on a cached workbench
// view, so a newly created managed session can receive commands immediately.
func (a *ClientAdapter) ResolveSessionNode(ctx context.Context, rr domain.ReadRequest, sessionID string) (string, error) {
	if sessionID == "" {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	var readErr error
	for nodeID, n := range a.Nodes {
		scoped, err := a.nodeRead(rr, domain.RequestKindListManaged, nodeID)
		if err != nil {
			return "", err
		}
		managed, err := n.ListManagedSessions(ctx, scoped)
		if err != nil {
			if readErr == nil {
				readErr = err
			}
			continue
		}
		for _, v := range managed {
			if v.GetSessionId() == sessionID {
				return nodeID, nil
			}
		}
	}
	if readErr != nil {
		return "", readErr
	}
	return "", domain.Err(domain.CodeNotFound)
}

func (a *ClientAdapter) SubmitSigned(ctx context.Context, env domain.CommandEnvelope) error {
	n := a.Nodes[env.Target.NodeID]
	if n == nil {
		return domain.Err(domain.CodeNotFound)
	}
	_, err := n.SubmitCommand(ctx, env)
	return err
}

// Snapshot reads a managed session's authoritative snapshot through a signed
// device read request. Absent or failed reads return an error; no content is
// synthesized.
func (a *ClientAdapter) Snapshot(ctx context.Context, nodeID string, rr domain.ReadRequest, sessionID string) (*SnapshotData, error) {
	n := a.Nodes[nodeID]
	if n == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	view, err := n.GetSnapshot(ctx, rr, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	if view == nil || view.GetSession() == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	sv := view.GetSession()
	out := &SnapshotData{
		Session: SessionView{
			SessionID: sv.GetSessionId(), Adapter: sv.GetAdapter(), ModelLabel: sv.GetModelLabel(),
			State: sv.GetState(), Capabilities: append([]string(nil), sv.GetCapabilities()...),
			IsObserved: false, NodeID: nodeID, UpdatedAt: unixMilli(time.UnixMilli(sv.GetUpdatedAt())),
		},
		Capabilities: append([]string(nil), view.GetAdapterCapabilities()...),
	}
	for _, ap := range view.GetPendingApprovals() {
		out.Approvals = append(out.Approvals, ApprovalView{
			ApprovalID: ap.GetApprovalId(), ActionSummary: ap.GetActionSummary(),
			Status: ap.GetStatus(), Allowed: append([]string(nil), ap.GetAllowedDecisions()...),
			ExpiresAt: unixMilli(time.UnixMilli(ap.GetExpiresAt())),
		})
	}
	return out, nil
}

// CommandResult reads the authoritative terminal result for a submitted
// command. The caller must supply a signed read request scoped to that command.
func (a *ClientAdapter) CommandResult(ctx context.Context, nodeID string, rr domain.ReadRequest, commandID string) (*CommandResultData, error) {
	n := a.Nodes[nodeID]
	if n == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	res, err := n.GetCommandResult(ctx, rr, commandID)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	return &CommandResultData{
		CommandID: res.GetCommandId(), Status: res.GetStatus(),
		Outcome: res.GetOutcome(), ReasonCode: res.GetReasonCode(),
	}, nil
}

// CommandResultReaderAdapter reads command results through signed device
// reads. It is the only way the UI can learn that a command finished.
type CommandResultReaderAdapter struct {
	Detail  DetailSource
	Builder *Builder
	Signer  *Signer
	NodeOf  func(commandID string) string
}

func (r *CommandResultReaderAdapter) Read(ctx context.Context, spaceID, commandID string) (*CommandResultData, error) {
	nodeID := r.NodeOf(commandID)
	if nodeID == "" {
		return nil, domain.Err(domain.CodeNotFound)
	}
	rr, err := r.Builder.nodeReadRequest(r.Signer, spaceID, domain.RequestKindCommandResult, commandID)
	if err != nil {
		return nil, err
	}
	return r.Detail.CommandResult(ctx, nodeID, rr, commandID)
}

func agentFromProto(v *lemonadev1.AgentView, nodeID string) AgentObservation {
	caps := append([]string{"node:" + nodeID}, v.GetCapabilities()...)
	var models []string
	for _, m := range v.GetModels() {
		models = append(models, m.GetDisplayName())
	}
	return AgentObservation{
		Agent: v.GetAgent(), Available: v.GetAvailable(), Status: v.GetStatus(),
		ReasonCode: v.GetReasonCode(), Models: models, Capabilities: caps,
	}
}

func sessionFromProto(v *lemonadev1.SessionView, nodeID string, observed bool) SessionObservation {
	return SessionObservation{
		SessionID: v.GetSessionId(), Adapter: v.GetAdapter(), ModelLabel: v.GetModelLabel(),
		State: v.GetState(), Capabilities: append([]string(nil), v.GetCapabilities()...),
		IsObserved: observed, Summary: "", NodeID: nodeID,
		UpdatedAt: time.UnixMilli(v.GetUpdatedAt()),
	}
}

func observedFromProto(v *lemonadev1.ObservedSessionView, nodeID string) SessionObservation {
	return SessionObservation{
		SessionID: v.GetNativeSessionId(), Adapter: v.GetAdapter(), ModelLabel: v.GetModel(),
		State: "observed", Capabilities: append([]string(nil), v.GetCapabilities()...),
		IsObserved: v.GetReadOnly(), Summary: "", NodeID: nodeID,
		UpdatedAt: time.UnixMilli(v.GetUpdatedAt()),
	}
}
