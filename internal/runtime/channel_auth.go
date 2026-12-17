package runtime

import (
	"bytes"
	"context"
	"time"

	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
)

const channelRecheckSyncIntervalMs = int64(250)

// NodeX25519Public returns the node's Noise static public key.
func (n *Node) NodeX25519Public() []byte {
	return append([]byte(nil), n.nodeXPub...)
}

// NodeX25519Private returns a copy of the node's Noise static private key for
// in-process transport servers. It must never be logged or persisted elsewhere.
func (n *Node) NodeX25519Private() []byte {
	return append([]byte(nil), n.nodeXPriv...)
}

func (n *Node) syncChannelDirectory(ctx context.Context, auth domain.TransportAuth, now int64, force bool) {
	if n.cfg.DirectoryClient == nil {
		return
	}
	if !force {
		last := n.lastChannelSync.Load()
		if last != 0 && now-last < channelRecheckSyncIntervalMs {
			return
		}
		n.lastChannelSync.Store(now)
	}
	budget := n.cfg.ChannelSyncBudget
	if budget <= 0 {
		budget = 250 * time.Millisecond
	}
	if rem := auth.ExpiresAt - now; rem > 0 {
		if d := time.Duration(rem) * time.Millisecond; d < budget {
			budget = d
		}
	}
	if deadline, ok := ctx.Deadline(); ok {
		if d := time.Until(deadline); d < budget {
			budget = d
		}
	}
	if budget <= 0 {
		return
	}
	syncCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	_ = n.SyncDirectory(syncCtx)
	n.lastChannelSync.Store(now)
}

func channelAuthError(auth domain.TransportAuth, remoteStatic []byte, now int64, snap *domain.DirectorySnapshot, nodeID string, revokedKnown bool) error {
	if revokedKnown {
		return domain.Err(domain.CodeNodeRevoked)
	}
	if now > auth.ExpiresAt {
		return domain.Err(domain.CodeCredentialExpired)
	}
	if auth.IssuedAt > now+int64(5*time.Minute/time.Millisecond) {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if snap == nil {
		return domain.ErrRetry(domain.CodeAuthorizationUnavailable)
	}
	nodeEntry := command.FindNode(snap, nodeID)
	if nodeEntry == nil || nodeEntry.Status != domain.StatusActive {
		return domain.Err(domain.CodeNodeRevoked)
	}
	device := command.FindDevice(snap, auth.DeviceID)
	if device == nil {
		return domain.Err(domain.CodeMembershipNotActive)
	}
	if err := domain.VerifyTransportAuth(device.Ed25519Public, auth); err != nil {
		return err
	}
	if len(remoteStatic) != 32 || !bytes.Equal(auth.DeviceX25519Public, remoteStatic) ||
		!bytes.Equal(device.X25519Public, auth.DeviceX25519Public) {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if device.Status == domain.StatusRevoked {
		return domain.Err(domain.CodeMembershipRevoked)
	}
	if device.Status != domain.StatusActive {
		return domain.Err(domain.CodeMembershipNotActive)
	}
	if !domain.ValidRole(device.Role) {
		return domain.Err(domain.CodeRoleDenied)
	}
	if !domain.ScopeAllows(device.NodeScope, nodeID) {
		return domain.Err(domain.CodeNodeOutOfScope)
	}
	return nil
}

func (n *Node) validateChannelLocked(auth domain.TransportAuth, remoteStatic []byte, now int64) error {
	if n.closed {
		return domain.Err(domain.CodeInternal)
	}
	if auth.SpaceID != n.cfg.SpaceID || auth.NodeID != n.cfg.NodeID {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if len(auth.NodeX25519Public) != 32 || !bytes.Equal(auth.NodeX25519Public, n.nodeXPub) {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if !n.snapshotValidLocked(now) {
		if n.revokedKnown {
			return domain.Err(domain.CodeNodeRevoked)
		}
		return domain.ErrRetry(domain.CodeAuthorizationUnavailable)
	}
	return channelAuthError(auth, remoteStatic, now, n.meta.Snapshot, n.cfg.NodeID, n.revokedKnown)
}

// AuthorizeChannel validates a signed channel authorization frame and returns
// the credential expiry (unix ms). Directory sync is best-effort and bounded.
func (n *Node) AuthorizeChannel(ctx context.Context, auth domain.TransportAuth, remoteStatic []byte) (int64, error) {
	if _, err := domain.TransportAuthSignedBytes(auth); err != nil {
		return 0, domain.Err(domain.CodeInvalidPayload)
	}
	if auth.SpaceID != n.cfg.SpaceID || auth.NodeID != n.cfg.NodeID {
		return 0, domain.Err(domain.CodeInvalidSignature)
	}
	if len(auth.NodeX25519Public) != 32 || !bytes.Equal(auth.NodeX25519Public, n.nodeXPub) {
		return 0, domain.Err(domain.CodeInvalidSignature)
	}
	if len(remoteStatic) != 32 || !bytes.Equal(auth.DeviceX25519Public, remoteStatic) {
		return 0, domain.Err(domain.CodeInvalidSignature)
	}
	now := domain.NowMillis(n.clock)
	if now > auth.ExpiresAt {
		return 0, domain.Err(domain.CodeCredentialExpired)
	}
	if auth.IssuedAt > now+int64(5*time.Minute/time.Millisecond) {
		return 0, domain.Err(domain.CodeInvalidPayload)
	}
	n.syncChannelDirectory(ctx, auth, now, true)
	n.mu.Lock()
	defer n.mu.Unlock()
	now = domain.NowMillis(n.clock)
	if err := n.validateChannelLocked(auth, remoteStatic, now); err != nil {
		return 0, err
	}
	return auth.ExpiresAt, nil
}

// RecheckChannel revalidates an already authorized channel against the latest
// verified snapshot and credential expiry.
func (n *Node) RecheckChannel(ctx context.Context, auth domain.TransportAuth, remoteStatic []byte, nowMillis int64) error {
	if nowMillis <= 0 {
		nowMillis = domain.NowMillis(n.clock)
	}
	if nowMillis > auth.ExpiresAt {
		return domain.Err(domain.CodeCredentialExpired)
	}
	n.syncChannelDirectory(ctx, auth, nowMillis, false)
	n.mu.Lock()
	defer n.mu.Unlock()
	now := nowMillis
	if clockNow := domain.NowMillis(n.clock); clockNow > now {
		now = clockNow
	}
	return n.validateChannelLocked(auth, remoteStatic, now)
}
