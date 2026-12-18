package localspace

import (
	"sort"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// GlobalOperation names the operations that require a reachable control plane.
// Local node operations are deliberately absent: sessions, events, worktree
// leases, direct reads and existing relay streams continue while offline.
type GlobalOperation string

const (
	OpPairDevice       GlobalOperation = "pair_device"
	OpIssueInvite      GlobalOperation = "issue_invite"
	OpRevokeSync       GlobalOperation = "revoke_sync"
	OpNewTicket        GlobalOperation = "new_ticket"
	OpSuperBotSchedule GlobalOperation = "superbot_schedule"
	OpRelayAuthorize   GlobalOperation = "relay_authorize"
	OpRelayRenew       GlobalOperation = "relay_renew"
	OpDirectoryWrite   GlobalOperation = "directory_write"
)

var globalOperations = []GlobalOperation{
	OpPairDevice, OpIssueInvite, OpRevokeSync, OpNewTicket,
	OpSuperBotSchedule, OpRelayAuthorize, OpRelayRenew, OpDirectoryWrite,
}

// PendingOp is a paused global write. OpKey is the idempotency key; replaying
// a key returns replayed=true instead of creating another object.
type PendingOp struct {
	OpKey     string
	Operation GlobalOperation
	Payload   []byte
}

// GateSnapshot is the observable state of the offline gate.
type GateSnapshot struct {
	State          ControlPlaneStatus
	Freshness      Freshness
	LastSyncAt     time.Time
	Pending        []PendingOp
	ResumePolicy   string
	UserMessage    string
	DirectReadable bool
}

// OfflineGate is a three-state machine. Offline keeps local reads and leases;
// reconnect validates monotonic versions and drains pending ops by key once.
type OfflineGate struct {
	mu          sync.Mutex
	state       ControlPlaneStatus
	lastSyncAt  time.Time
	pending     map[string]PendingOp
	applied     map[string]bool
	clock       domain.Clock
	graceUntil  time.Time
	versions    VersionState
	grace       time.Duration
	initialized bool
}

// VersionState tracks the monotone signed-directory versions.
type VersionState struct {
	DirectorySeq uint64
	AuthVersion  uint64
}

// NewOfflineGate creates an ONLINE gate. graceUntil bounds offline credential
// reuse; once reached, new connections and commands fail closed.
func NewOfflineGate(clock domain.Clock, grace time.Duration, versions VersionState) *OfflineGate {
	if clock == nil {
		clock = domain.RealClock{}
	}
	now := clock.Now()
	return &OfflineGate{
		state: ControlOnline, lastSyncAt: now, clock: clock,
		graceUntil: now.Add(grace), grace: grace, pending: map[string]PendingOp{},
		applied: map[string]bool{}, versions: versions, initialized: true,
	}
}

// RestoreLastSync restores the persisted last successful sync timestamp so a
// process restart cannot extend the offline credential-reuse grace window.
func (g *OfflineGate) RestoreLastSync(lastSync time.Time) {
	if lastSync.IsZero() {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock.Now()
	if lastSync.After(now) {
		lastSync = now
	}
	grace := g.grace
	if grace <= 0 {
		grace = time.Hour
	}
	g.lastSyncAt = lastSync
	g.graceUntil = lastSync.Add(grace)
}

// State returns a copy of the current gate state for view construction.
func (g *OfflineGate) State() GateSnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapshotLocked()
}

func (g *OfflineGate) snapshotLocked() GateSnapshot {
	fresh := Fresh
	if g.state != ControlOnline {
		fresh = Stale
	}
	if g.clock.Now().After(g.graceUntil) && g.state != ControlOnline {
		fresh = Offline
	}
	keys := make([]string, 0, len(g.pending))
	for k := range g.pending {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pending := make([]PendingOp, 0, len(keys))
	for _, k := range keys {
		pending = append(pending, g.pending[k])
	}
	msg := ""
	if g.state == ControlDegradedOffline {
		msg = "控制面离线 / 节点直连可用"
	}
	return GateSnapshot{
		State: g.state, Freshness: fresh, LastSyncAt: g.lastSyncAt,
		Pending: pending, ResumePolicy: "idempotent-key-monotonic-version",
		UserMessage: msg, DirectReadable: g.state != ControlOnline || g.clock.Now().Before(g.graceUntil),
	}
}

// Offline moves ONLINE -> DEGRADED_OFFLINE. Local reads and existing relay
// leases remain usable; global writes are paused with their idempotency keys.
func (g *OfflineGate) Offline(ops ...PendingOp) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state == ControlReconnecting {
		return domain.Err(domain.CodeInvalidState)
	}
	g.state = ControlDegradedOffline
	for _, op := range ops {
		if op.OpKey == "" || !isGlobalOperation(op.Operation) {
			continue
		}
		if _, exists := g.pending[op.OpKey]; !exists {
			g.pending[op.OpKey] = op
		}
	}
	return nil
}

func isGlobalOperation(op GlobalOperation) bool {
	for _, candidate := range globalOperations {
		if op == candidate {
			return true
		}
	}
	return false
}

// GlobalOperations returns the paused operation set for tests and UI gating.
func GlobalOperations() []GlobalOperation { return append([]GlobalOperation(nil), globalOperations...) }

// AllowGlobalWrite reports whether a global write may proceed now.
func (g *OfflineGate) AllowGlobalWrite() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state == ControlOnline
}

// SubmitGlobal records a global write. It pauses while offline and returns
// replayed=true when the idempotency key has already been accepted.
func (g *OfflineGate) SubmitGlobal(op PendingOp) (accepted, replayed bool, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if op.OpKey == "" || !isGlobalOperation(op.Operation) {
		return false, false, domain.Err(domain.CodeInvalidPayload)
	}
	if _, ok := g.pending[op.OpKey]; ok {
		return false, true, nil
	}
	if g.applied[op.OpKey] {
		return false, true, nil
	}
	if g.state != ControlOnline {
		g.pending[op.OpKey] = op
		return false, false, nil
	}
	ApplyReplay(g.applied, op.OpKey)
	return true, false, nil
}

// ForgetGlobal releases a provisional admission when the control RPC failed
// before the operation was accepted. A key that is still pending is untouched.
func (g *OfflineGate) ForgetGlobal(opKey string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, pending := g.pending[opKey]; !pending {
		delete(g.applied, opKey)
	}
}

// Reconnect moves DEGRADED_OFFLINE -> RECONNECTING. It rejects stale versions,
// verifies the snapshot signature, and drains pending operations by key. Each
// drained key is delivered at most once; the result reports replayed keys.
func (g *OfflineGate) Reconnect(signed *domain.SignedSnapshot, authorityPublicKey []byte) (ReconnectResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state != ControlDegradedOffline {
		return ReconnectResult{}, domain.Err(domain.CodeInvalidState)
	}
	g.state = ControlReconnecting
	if signed == nil || len(authorityPublicKey) != 32 {
		g.state = ControlDegradedOffline
		return ReconnectResult{}, domain.Err(domain.CodeInvalidPayload)
	}
	snap, err := domain.VerifyDirectorySnapshot(authorityPublicKey, signed.Blob, signed.Signature)
	if err != nil {
		g.state = ControlDegradedOffline
		return ReconnectResult{}, err
	}
	if snap.DirectorySeq < g.versions.DirectorySeq || snap.AuthVersion < g.versions.AuthVersion {
		g.state = ControlDegradedOffline
		return ReconnectResult{}, domain.ErrVersion(domain.CodeStaleEpoch, snap.DirectorySeq)
	}
	now := g.clock.Now()
	if now.UnixMilli() > snap.ValidUntil || now.UnixMilli() < snap.IssuedAt {
		g.state = ControlDegradedOffline
		return ReconnectResult{}, domain.Err(domain.CodeCredentialExpired)
	}
	keys := make([]string, 0, len(g.pending))
	for k := range g.pending {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	result := ReconnectResult{
		DirectorySeq: snap.DirectorySeq, AuthVersion: snap.AuthVersion,
		Applied: make([]PendingOp, 0, len(keys)), Replayed: make([]string, 0),
	}
	for _, k := range keys {
		op := g.pending[k]
		if op.OpKey == "" {
			delete(g.pending, k)
			continue
		}
		if ApplyReplay(g.applied, op.OpKey) {
			// The key was already delivered; report the equivalent result
			// without applying the operation a second time.
			result.Replayed = append(result.Replayed, op.OpKey)
		} else {
			result.Applied = append(result.Applied, op)
		}
		delete(g.pending, k)
	}
	g.versions = VersionState{DirectorySeq: snap.DirectorySeq, AuthVersion: snap.AuthVersion}
	g.lastSyncAt = now
	grace := g.grace
	if grace <= 0 {
		grace = time.Hour
	}
	g.graceUntil = now.Add(grace)
	g.state = ControlOnline
	return result, nil
}

// ObserveVersions records a verified, monotone signed-directory version while
// the gate is online. A backwards version is rejected with stale_epoch so a
// reconnect cannot silently regress. Offline it only advances the floor used
// by the next Reconnect check.
func (g *OfflineGate) ObserveVersions(versions VersionState) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if versions.DirectorySeq < g.versions.DirectorySeq || versions.AuthVersion < g.versions.AuthVersion {
		return domain.ErrVersion(domain.CodeStaleEpoch, versions.DirectorySeq)
	}
	g.versions = versions
	if g.state == ControlOnline {
		now := g.clock.Now()
		g.lastSyncAt = now
		grace := g.grace
		if grace <= 0 {
			grace = time.Hour
		}
		g.graceUntil = now.Add(grace)
	}
	return nil
}

// ReconnectResult is the observable outcome of a resumed session. Applied keys
// are unique; replayed keys report equivalent results without new objects.
type ReconnectResult struct {
	DirectorySeq uint64
	AuthVersion  uint64
	Applied      []PendingOp
	Replayed     []string
}

// ApplyReplay handles a control-plane response to a resumed operation. The
// second call for one key is always replayed=true and creates no new object.
func ApplyReplay(seen map[string]bool, opKey string) (replayed bool) {
	if seen == nil {
		return false
	}
	if seen[opKey] {
		return true
	}
	seen[opKey] = true
	return false
}

// ExpiredGrace reports whether a stale projection must fail closed.
func (g *OfflineGate) ExpiredGrace() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state != ControlOnline && g.clock.Now().After(g.graceUntil)
}
