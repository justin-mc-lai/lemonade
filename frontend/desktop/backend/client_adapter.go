package desktop

import (
	"context"
	"crypto/ed25519"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

// ClientAdapter is the only bridge to internal/client. It holds client
// identities and uses signed reads and commands exclusively.
type ClientAdapter struct {
	Identity           *client.Identity
	Control            *client.Control
	Nodes              map[string]*client.Node
	AuthorityPublicKey []byte
	Clock              domain.Clock
}

func (a *ClientAdapter) Sources() Sources { return a }

func (a *ClientAdapter) Node(id string) *client.Node { return a.Nodes[id] }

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
		views, err := n.ListAgents(ctx, rr)
		if err != nil {
			return nil, err
		}
		for _, v := range views {
			out = append(out, agentFromProto(v, nodeID))
		}
	}
	return out, nil
}

func (a *ClientAdapter) Sessions(ctx context.Context, rr domain.ReadRequest) ([]SessionObservation, error) {
	var out []SessionObservation
	for nodeID, n := range a.Nodes {
		observed, err := n.ListObservedSessions(ctx, rr, "")
		if err != nil {
			return nil, err
		}
		for _, v := range observed.GetSessions() {
			out = append(out, observedFromProto(v, nodeID))
		}
	}
	return out, nil
}

func (a *ClientAdapter) SubmitSigned(ctx context.Context, env domain.CommandEnvelope) error {
	n := a.Nodes[env.Target.NodeID]
	if n == nil {
		return domain.Err(domain.CodeNotFound)
	}
	_, err := n.SubmitCommand(ctx, env)
	return err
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
