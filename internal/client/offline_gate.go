package client

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

// ControlGate wires the localspace.OfflineGate into real control-plane global
// writes and the reconnect flow. Reads and authenticated direct node traffic
// never pass through this gate.
type ControlGate struct {
	control            *Control
	identity           *Identity
	spaceID            string
	authorityPublicKey []byte
	clock              domain.Clock
	signerKind         string

	gate *localspace.OfflineGate

	mu   sync.Mutex
	seen map[string]bool
}

// NewControlGate creates an ONLINE gate. The identity signs the directory read
// used by Reconnect; authorityPublicKey pins snapshot verification.
func NewControlGate(control *Control, identity *Identity, spaceID string, authorityPublicKey []byte, grace time.Duration, versions localspace.VersionState) (*ControlGate, error) {
	if control == nil || identity == nil || spaceID == "" || len(authorityPublicKey) != 32 {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	g := &ControlGate{
		control:            control,
		identity:           identity,
		spaceID:            spaceID,
		authorityPublicKey: append([]byte(nil), authorityPublicKey...),
		clock:              domain.RealClock{},
		signerKind:         domain.SignerKindDevice,
		seen:               map[string]bool{},
	}
	g.gate = localspace.NewOfflineGate(g.clock, grace, versions)
	return g, nil
}

// Gate returns the underlying state machine for direct inspection.
func (g *ControlGate) Gate() *localspace.OfflineGate { return g.gate }

// RestoreLastSync restores the persisted last successful sync timestamp so
// mobile restarts do not extend the offline grace window.
func (g *ControlGate) RestoreLastSync(lastSync time.Time) {
	if g == nil || g.gate == nil {
		return
	}
	g.gate.RestoreLastSync(lastSync)
}

// State returns a copy of the observable gate state.
func (g *ControlGate) State() localspace.GateSnapshot { return g.gate.State() }

// AllowGlobalWrite reports whether a global write may reach the control plane.
func (g *ControlGate) AllowGlobalWrite() bool { return g.gate.AllowGlobalWrite() }

// NeedsReconnect reports whether the gate is currently paused or reconnecting.
func (g *ControlGate) NeedsReconnect() bool {
	return g.gate.State().State != localspace.ControlOnline
}

// Offline moves the gate to degraded offline and records paused global writes.
func (g *ControlGate) Offline(ops ...localspace.PendingOp) error {
	return g.gate.Offline(ops...)
}

// Submit records one global write through the gate. It is the single admission
// point shared by every Control write method.
func (g *ControlGate) Submit(op localspace.PendingOp) (accepted, replayed bool, err error) {
	return g.gate.SubmitGlobal(op)
}

// Forget releases a provisional admission after a failed control RPC.
func (g *ControlGate) Forget(opKey string) { g.gate.ForgetGlobal(opKey) }

// Replay reports whether opKey was already delivered to the control plane and
// marks a new key as seen. Reconnect uses it to report repeated drained keys
// without creating a second object.
func (g *ControlGate) Replay(opKey string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return localspace.ApplyReplay(g.seen, opKey)
}

// SetSignerKind selects the signer kind used by the reconnect directory read.
// Devices default to device; node daemons must pass domain.SignerKindNode.
func (g *ControlGate) SetSignerKind(kind string) {
	if kind == domain.SignerKindDevice || kind == domain.SignerKindNode {
		g.signerKind = kind
	}
}

// ObserveSnapshot verifies a freshly read signed directory snapshot against the
// pinned authority and records its monotone versions. It never moves an offline
// gate back online; that transition remains Reconnect's responsibility.
func (g *ControlGate) ObserveSnapshot(signed *domain.SignedSnapshot) error {
	if signed == nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	snap, err := domain.VerifyDirectorySnapshot(g.authorityPublicKey, signed.Blob, signed.Signature)
	if err != nil {
		return err
	}
	if snap.SpaceID != g.spaceID {
		return domain.Err(domain.CodeSpaceMismatch)
	}
	now := domain.NowMillis(g.clock)
	if now > snap.ValidUntil || now < snap.IssuedAt {
		return domain.Err(domain.CodeCredentialExpired)
	}
	return g.gate.ObserveVersions(localspace.VersionState{DirectorySeq: snap.DirectorySeq, AuthVersion: snap.AuthVersion})
}

// Reconnect fetches a signed directory snapshot from the control plane,
// validates monotonic versions through the gate, and drains paused writes.
func (g *ControlGate) Reconnect(ctx context.Context) (localspace.ReconnectResult, error) {
	now := domain.NowMillis(g.clock)
	rr, err := g.identity.SignedReadRequest(g.signerKind, g.spaceID,
		domain.TargetServiceControl, domain.RequestKindDirectorySnapshot, g.spaceID, nil,
		now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return localspace.ReconnectResult{}, err
	}
	signed, err := g.control.GetDirectorySnapshot(ctx, rr)
	if err != nil {
		return localspace.ReconnectResult{}, err
	}
	res, err := g.gate.Reconnect(signed, g.authorityPublicKey)
	if err != nil {
		return res, err
	}
	for _, op := range res.Applied {
		if g.Replay(op.OpKey) {
			res.Replayed = append(res.Replayed, op.OpKey)
		}
	}
	return res, nil
}

// admitGlobal wires a Control global write through the gate. The returned
// callback records delivery outcome and pauses the gate when control is
// unreachable. A nil gate keeps existing callers unchanged.
func (c *Control) admitGlobal(opKey string, op localspace.GlobalOperation) (func(error) error, error) {
	noop := func(err error) error { return err }
	if c == nil || c.gate == nil {
		return noop, nil
	}
	opKey = strings.TrimSpace(opKey)
	if opKey == "" {
		opKey = domain.NewID("op")
	}
	pending := localspace.PendingOp{OpKey: opKey, Operation: op}
	accepted, replayed, err := c.gate.Submit(pending)
	if err != nil {
		return noop, err
	}
	if accepted || (replayed && c.gate.AllowGlobalWrite()) {
		return func(err error) error {
			if err == nil {
				return nil
			}
			if isControlUnreachable(err) {
				if accepted {
					c.gate.Forget(opKey)
				}
				_ = c.gate.Offline(pending)
				return domain.Err(domain.CodeControlPlaneOffline)
			}
			if accepted {
				c.gate.Forget(opKey)
			}
			return err
		}, nil
	}
	return noop, domain.Err(domain.CodeControlPlaneOffline)
}

// isControlUnreachable reports whether a failed RPC means the control plane
// cannot be reached rather than rejecting the operation.
func isControlUnreachable(err error) bool {
	if err == nil {
		return false
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		switch ce.Code() {
		case connect.CodeUnavailable, connect.CodeUnknown:
			return true
		}
		return false
	}
	return errors.Is(err, context.DeadlineExceeded)
}

// SetGate attaches the offline gate to this control client. Passing nil
// disables gating.
func (c *Control) SetGate(g *ControlGate) {
	if c == nil {
		return
	}
	c.gate = g
	if g != nil {
		g.control = c
	}
}

// Gate returns the attached control gate, or nil when ungated.
func (c *Control) Gate() *ControlGate {
	if c == nil {
		return nil
	}
	return c.gate
}

func claimOpKey(token, deviceID string) string {
	if digest, err := domain.InviteTokenDigest(token); err == nil {
		return "claim:" + hex.EncodeToString(digest[:8]) + ":" + deviceID
	}
	return "claim:" + deviceID
}
