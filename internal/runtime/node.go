package runtime

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/approval"
	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/store"
	"github.com/lemonade-app/lemonade/internal/workspace"
)

type nodeMeta struct {
	SpaceID            string
	NodeID             string
	AuthorityPublicKey []byte
	DirectorySeq       uint64
	AuthVersion        uint64
	HasSnapshot        bool
	Snapshot           *domain.DirectorySnapshot
	SnapshotBytes      []byte
	SnapshotSignature  []byte
	SnapshotDigest     []byte
	SnapshotIssuedAt   int64
	ValidUntil         int64
}

type Node struct {
	cfg          Config
	clock        domain.Clock
	db           *store.DB
	keys         keystore.KeyStore
	fake         *adapter.Fake
	adapters     map[string]adapter.Adapter
	hub          *eventstore.Hub
	log          *slog.Logger
	workspaceMgr *workspace.Manager

	// evidenceIngest forwards verified bundles to control. It is installed by
	// production bootstrap and left nil in tests that do not exercise delivery.
	evidenceIngest func(context.Context, domain.EvidenceBundleShape) error

	nodePriv  ed25519.PrivateKey
	nodePub   ed25519.PublicKey
	nodeXPriv []byte
	nodeXPub  []byte

	mu              sync.Mutex
	takeoverMu      sync.Mutex
	takeoverBusy    map[string]string
	meta            nodeMeta
	revokedKnown    bool
	closed          bool
	subs            map[*subscription]struct{}
	pendingAsync    int
	lastChannelSync atomic.Int64

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

func defaultConfig(cfg Config) Config {
	if cfg.Clock == nil {
		cfg.Clock = domain.RealClock{}
	}
	if cfg.ApprovalTTL <= 0 {
		cfg.ApprovalTTL = 10 * time.Minute
	}
	if cfg.ReadRequestTTL <= 0 {
		cfg.ReadRequestTTL = 5 * time.Minute
	}
	if cfg.OfflineGrace <= 0 {
		cfg.OfflineGrace = 72 * time.Hour
	}
	if cfg.RetentionCount <= 0 {
		cfg.RetentionCount = eventstore.DefaultRetentionCount
	}
	if cfg.RetentionDuration <= 0 {
		cfg.RetentionDuration = eventstore.DefaultRetentionDuration
	}
	if cfg.SubscriptionBuffer <= 0 {
		cfg.SubscriptionBuffer = 128
	}
	if cfg.SubscriptionWriteTimeout <= 0 {
		cfg.SubscriptionWriteTimeout = 5 * time.Second
	}
	if cfg.ChannelSyncBudget <= 0 {
		cfg.ChannelSyncBudget = 250 * time.Millisecond
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return cfg
}

func Open(ctx context.Context, cfg Config) (*Node, error) {
	if cfg.DataDir == "" || cfg.NodeID == "" || cfg.SpaceID == "" || len(cfg.AuthorityPublicKey) != ed25519.PublicKeySize {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	cfg = defaultConfig(cfg)
	if cfg.WorkspaceRoot == "" {
		cfg.WorkspaceRoot = filepath.Join(cfg.DataDir, "workspaces", cfg.NodeID)
	}
	if err := os.MkdirAll(cfg.WorkspaceRoot, 0o700); err != nil {
		return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	db, err := store.Open(store.Config{Dir: cfg.DataDir, DBName: "node"})
	if err != nil {
		return nil, err
	}
	if err := store.Migrate(ctx, db, Migrations()); err != nil {
		_ = db.Close()
		return nil, err
	}
	keys := cfg.Keys
	if keys == nil {
		keys, err = keystore.NewFileKeyStore(filepath.Join(cfg.DataDir, "keys"))
		if err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	privBytes, err := keys.GetOrCreate(ctx, cfg.NodeID, keystore.KindEd25519)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if len(privBytes) != ed25519.PrivateKeySize {
		_ = db.Close()
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	xPrivBytes, err := keys.GetOrCreate(ctx, cfg.NodeID, keystore.KindX25519)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	xPub, err := domain.X25519Public(xPrivBytes)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	priv := ed25519.PrivateKey(append([]byte(nil), privBytes...))
	pub := append([]byte(nil), priv[32:]...)
	n := &Node{
		cfg:          cfg,
		clock:        cfg.Clock,
		db:           db,
		keys:         keys,
		fake:         adapter.NewFake(),
		adapters:     map[string]adapter.Adapter{},
		hub:          eventstore.NewHub(cfg.SubscriptionBuffer),
		log:          cfg.Logger,
		nodePriv:     priv,
		nodePub:      pub,
		nodeXPriv:    append([]byte(nil), xPrivBytes...),
		nodeXPub:     append([]byte(nil), xPub...),
		subs:         map[*subscription]struct{}{},
		takeoverBusy: map[string]string{},
	}
	for name, ad := range cfg.Adapters {
		if name == "" || name == adapter.NameFake || ad == nil {
			continue
		}
		n.adapters[name] = ad
	}
	n.ctx, n.cancel = context.WithCancel(context.Background())
	if err := n.loadOrInitMeta(ctx); err != nil {
		_ = db.Close()
		n.cancel()
		return nil, err
	}
	if err := n.initWorkspace(ctx); err != nil {
		_ = db.Close()
		n.cancel()
		return nil, err
	}
	// Best-effort directory sync at startup.
	_ = n.SyncDirectory(ctx)
	// Crash recovery runs after the workspace manager is restored so creating
	// worktrees and expired leases converge before the node serves commands.
	n.mu.Lock()
	err = n.recoverLocked(ctx)
	n.mu.Unlock()
	if err != nil {
		_ = db.Close()
		n.cancel()
		return nil, err
	}
	if err := n.persistWorkspaceState(ctx); err != nil {
		_ = db.Close()
		n.cancel()
		return nil, err
	}
	n.wg.Add(1)
	go n.maintenanceLoop()
	return n, nil
}

// SetEvidenceIngest installs the production bridge that forwards verified
// bundles to control. A nil hook disables forwarding.
func (n *Node) SetEvidenceIngest(hook func(context.Context, domain.EvidenceBundleShape) error) {
	n.mu.Lock()
	n.evidenceIngest = hook
	n.mu.Unlock()
}

func (n *Node) loadOrInitMeta(ctx context.Context) error {
	now := domain.NowMillis(n.clock)
	return n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		var m nodeMeta
		var snapBytes, snapSig, snapDigest []byte
		err := tx.QueryRowContext(ctx, `SELECT space_id, node_id, authority_public_key, directory_seq, auth_version,
			snapshot_digest, snapshot_bytes, snapshot_signature, snapshot_issued_at, valid_until FROM node_meta WHERE id = 1`).
			Scan(&m.SpaceID, &m.NodeID, &m.AuthorityPublicKey, &m.DirectorySeq, &m.AuthVersion,
				&snapDigest, &snapBytes, &snapSig, &m.SnapshotIssuedAt, &m.ValidUntil)
		if err == sql.ErrNoRows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO node_meta(id, space_id, node_id, authority_public_key, directory_seq, auth_version, snapshot_issued_at, valid_until, updated_at)
				VALUES(1, ?, ?, ?, 0, 0, 0, 0, ?)`, n.cfg.SpaceID, n.cfg.NodeID, n.cfg.AuthorityPublicKey, now); err != nil {
				return domain.Err(domain.CodeInternal)
			}
			n.meta = nodeMeta{
				SpaceID:            n.cfg.SpaceID,
				NodeID:             n.cfg.NodeID,
				AuthorityPublicKey: append([]byte(nil), n.cfg.AuthorityPublicKey...),
			}
			return nil
		}
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		if m.SpaceID != n.cfg.SpaceID || m.NodeID != n.cfg.NodeID || !bytes.Equal(m.AuthorityPublicKey, n.cfg.AuthorityPublicKey) {
			return domain.Err(domain.CodeConflict)
		}
		if len(snapBytes) > 0 {
			snap, verr := domain.VerifyDirectorySnapshot(n.cfg.AuthorityPublicKey, snapBytes, snapSig)
			if verr != nil {
				return domain.Err(domain.CodeInternal)
			}
			digest := domain.SHA256(snapBytes)
			if len(snapDigest) > 0 && !bytes.Equal(snapDigest, digest) {
				return domain.Err(domain.CodeInternal)
			}
			if snap.SpaceID != n.cfg.SpaceID || snap.DirectorySeq != m.DirectorySeq || snap.AuthVersion != m.AuthVersion ||
				snap.IssuedAt != m.SnapshotIssuedAt || snap.ValidUntil != m.ValidUntil {
				return domain.Err(domain.CodeInternal)
			}
			m.HasSnapshot = true
			m.Snapshot = snap
			m.SnapshotBytes = append([]byte(nil), snapBytes...)
			m.SnapshotSignature = append([]byte(nil), snapSig...)
			m.SnapshotDigest = digest
		}
		n.meta = m
		if m.HasSnapshot {
			nodeEntry := command.FindNode(m.Snapshot, n.cfg.NodeID)
			if nodeEntry == nil || nodeEntry.Status != domain.StatusActive {
				n.revokedKnown = true
			}
		}
		return nil
	})
}

func (n *Node) Close() error {
	n.closeOnce.Do(func() {
		n.cancel()
		n.mu.Lock()
		n.closed = true
		n.notifySubsLocked()
		n.mu.Unlock()
		n.wg.Wait()
		for _, ad := range n.adapters {
			if c, ok := ad.(io.Closer); ok {
				_ = c.Close()
			}
		}
		n.closeErr = n.db.Close()
	})
	return n.closeErr
}

func (n *Node) maintenanceLoop() {
	defer n.wg.Done()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-ticker.C:
			_ = n.RunMaintenance(n.ctx)
		}
	}
}

// RunMaintenance expires overdue approvals and prunes events that crossed both
// retention thresholds. It is exported so tests can drive it deterministically
// with a FakeClock.
func (n *Node) RunMaintenance(ctx context.Context) error {
	now := domain.NowMillis(n.clock)
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	var events []eventstore.Event
	err := n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		if _, err := approval.ExpireTx(ctx, tx, ap, now); err != nil {
			return err
		}
		events = ap.Events()
		return nil
	})
	if err == nil {
		n.publishLocked(events)
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	_, err = eventstore.PruneAll(ctx, n.db, now, n.cfg.RetentionCount, n.cfg.RetentionDuration)
	return err
}

func (n *Node) WaitIdle(ctx context.Context) error {
	for {
		n.mu.Lock()
		pending := n.pendingAsync
		closed := n.closed
		n.mu.Unlock()
		if pending == 0 || closed {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
}

func (n *Node) finishAsync() {
	n.mu.Lock()
	if n.pendingAsync > 0 {
		n.pendingAsync--
	}
	n.mu.Unlock()
}

func (n *Node) publishLocked(events []eventstore.Event) {
	for _, ev := range events {
		n.hub.Publish(ev)
	}
}

func (n *Node) notifySubsLocked() {
	for s := range n.subs {
		select {
		case s.notify <- struct{}{}:
		default:
		}
	}
}

func isCode(err error, code string) bool {
	if err == nil {
		return false
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code == code
	}
	return false
}

func (n *Node) signDirectoryReadRequest() (domain.ReadRequest, error) {
	now := domain.NowMillis(n.clock)
	ttl := n.cfg.ReadRequestTTL.Milliseconds()
	if ttl <= 0 {
		ttl = (5 * time.Minute).Milliseconds()
	}
	rr := domain.ReadRequest{
		SchemaVersion: 1,
		SpaceID:       n.cfg.SpaceID,
		RequestID:     domain.NewID("req"),
		SignerKind:    domain.SignerKindNode,
		SignerID:      n.cfg.NodeID,
		TargetService: domain.TargetServiceControl,
		RequestKind:   domain.RequestKindDirectorySnapshot,
		TargetID:      n.cfg.NodeID,
		IssuedAt:      now,
		ExpiresAt:     now + ttl,
	}
	if err := domain.SignReadRequest(n.nodePriv, &rr); err != nil {
		return domain.ReadRequest{}, err
	}
	return rr, nil
}

// SyncDirectory fetches and verifies the signed directory snapshot, enforcing
// pinned authority key, space, validity and monotonic versions.
func (n *Node) SyncDirectory(ctx context.Context) error {
	if n.cfg.DirectoryClient == nil {
		return domain.ErrRetry(domain.CodeAuthorizationUnavailable)
	}
	rr, err := n.signDirectoryReadRequest()
	if err != nil {
		return err
	}
	ss, err := n.cfg.DirectoryClient.GetDirectorySnapshot(ctx, rr)
	if err != nil {
		if isCode(err, domain.CodeNodeRevoked) {
			n.mu.Lock()
			if !n.closed {
				n.revokedKnown = true
				n.notifySubsLocked()
			}
			n.mu.Unlock()
		}
		return err
	}
	if ss == nil {
		return domain.Err(domain.CodeInvalidSignature)
	}
	snap, err := domain.VerifyDirectorySnapshot(n.cfg.AuthorityPublicKey, ss.Blob, ss.Signature)
	if err != nil {
		return err
	}
	digest := domain.SHA256(ss.Blob)
	if len(ss.Digest) > 0 && !bytes.Equal(ss.Digest, digest) {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if snap.SpaceID != n.cfg.SpaceID {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if ss.SpaceID != "" && ss.SpaceID != snap.SpaceID {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if (ss.DirectorySeq != 0 && ss.DirectorySeq != snap.DirectorySeq) ||
		(ss.AuthVersion != 0 && ss.AuthVersion != snap.AuthVersion) ||
		(ss.IssuedAt != 0 && ss.IssuedAt != snap.IssuedAt) ||
		(ss.ValidUntil != 0 && ss.ValidUntil != snap.ValidUntil) {
		return domain.Err(domain.CodeInvalidSignature)
	}
	now := domain.NowMillis(n.clock)
	if now < snap.IssuedAt || now > snap.ValidUntil {
		return domain.ErrRetry(domain.CodeAuthorizationUnavailable)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return domain.Err(domain.CodeInternal)
	}
	cur := n.meta
	if snap.DirectorySeq < cur.DirectorySeq || snap.AuthVersion < cur.AuthVersion {
		return domain.Err(domain.CodeConflict)
	}
	if snap.DirectorySeq == cur.DirectorySeq {
		if cur.HasSnapshot && bytes.Equal(digest, cur.SnapshotDigest) {
			return nil
		}
		return domain.Err(domain.CodeConflict)
	}
	if err := n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE node_meta SET directory_seq = ?, auth_version = ?, snapshot_digest = ?, snapshot_bytes = ?, snapshot_signature = ?, snapshot_issued_at = ?, valid_until = ?, updated_at = ? WHERE id = 1`,
			snap.DirectorySeq, snap.AuthVersion, digest, ss.Blob, ss.Signature, snap.IssuedAt, snap.ValidUntil, now)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		if rows, _ := res.RowsAffected(); rows != 1 {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	}); err != nil {
		return err
	}
	n.meta.DirectorySeq = snap.DirectorySeq
	n.meta.AuthVersion = snap.AuthVersion
	n.meta.HasSnapshot = true
	n.meta.Snapshot = snap
	n.meta.SnapshotBytes = append([]byte(nil), ss.Blob...)
	n.meta.SnapshotSignature = append([]byte(nil), ss.Signature...)
	n.meta.SnapshotDigest = digest
	n.meta.SnapshotIssuedAt = snap.IssuedAt
	n.meta.ValidUntil = snap.ValidUntil
	nodeEntry := command.FindNode(snap, n.cfg.NodeID)
	n.revokedKnown = nodeEntry == nil || nodeEntry.Status != domain.StatusActive
	n.notifySubsLocked()
	return nil
}

func (n *Node) snapshotValidLocked(nowMillis int64) bool {
	if !n.meta.HasSnapshot || n.revokedKnown {
		return false
	}
	if nowMillis > n.meta.ValidUntil {
		return false
	}
	if n.cfg.OfflineGrace > 0 && nowMillis > n.meta.SnapshotIssuedAt+n.cfg.OfflineGrace.Milliseconds() {
		return false
	}
	nodeEntry := command.FindNode(n.meta.Snapshot, n.cfg.NodeID)
	return nodeEntry != nil && nodeEntry.Status == domain.StatusActive
}

func encodeResult(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}
