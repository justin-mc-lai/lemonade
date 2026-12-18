package client

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type ControlClient interface {
	GetDirectorySnapshot(ctx context.Context, rr domain.ReadRequest) (*domain.SignedSnapshot, error)
}

type DirectoryCacheConfig struct {
	SpaceID            string
	AuthorityPublicKey []byte
	Device             *Identity
	Control            ControlClient
	Clock              domain.Clock
	CachePath          string
	ReadRequestTTL     time.Duration
}

type DirectoryCache struct {
	cfg DirectoryCacheConfig

	mu     sync.Mutex
	snap   *domain.DirectorySnapshot
	blob   []byte
	sig    []byte
	digest []byte
	source string
}

type directoryCacheFile struct {
	SchemaVersion uint32 `json:"schema_version"`
	SnapshotBytes []byte `json:"snapshot_bytes"`
	Signature     []byte `json:"signature"`
}

func NewDirectoryCache(cfg DirectoryCacheConfig) (*DirectoryCache, error) {
	if cfg.SpaceID == "" || len(cfg.AuthorityPublicKey) != ed25519.PublicKeySize || cfg.Device == nil ||
		len(cfg.Device.EdPriv) != ed25519.PrivateKeySize || cfg.Control == nil {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if cfg.Clock == nil {
		cfg.Clock = domain.RealClock{}
	}
	if cfg.ReadRequestTTL <= 0 {
		cfg.ReadRequestTTL = 5 * time.Minute
	}
	cfg.AuthorityPublicKey = append([]byte(nil), cfg.AuthorityPublicKey...)
	c := &DirectoryCache{cfg: cfg}
	if cfg.CachePath != "" {
		if err := c.loadFile(); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (c *DirectoryCache) loadFile() error {
	data, err := os.ReadFile(c.cfg.CachePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return domain.Err(domain.CodeInternal)
	}
	var f directoryCacheFile
	if err := json.Unmarshal(data, &f); err != nil || f.SchemaVersion != 1 {
		return domain.Err(domain.CodeInvalidSignature)
	}
	snap, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(c.cfg.AuthorityPublicKey), f.SnapshotBytes, f.Signature)
	if err != nil {
		return err
	}
	if snap.SpaceID != c.cfg.SpaceID {
		return domain.Err(domain.CodeInvalidSignature)
	}
	c.mu.Lock()
	c.snap = snap
	c.blob = append([]byte(nil), f.SnapshotBytes...)
	c.sig = append([]byte(nil), f.Signature...)
	c.digest = domain.SHA256(f.SnapshotBytes)
	c.source = "cache"
	c.mu.Unlock()
	return nil
}

func (c *DirectoryCache) writeFile(blob, sig []byte) error {
	if c.cfg.CachePath == "" {
		return nil
	}
	dir := filepath.Dir(c.cfg.CachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	data, err := json.Marshal(directoryCacheFile{SchemaVersion: 1, SnapshotBytes: blob, Signature: sig})
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	tmp, err := os.CreateTemp(dir, ".lemonade-directory-*.tmp")
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return domain.Err(domain.CodeInternal)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return domain.Err(domain.CodeInternal)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return domain.Err(domain.CodeInternal)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return domain.Err(domain.CodeInternal)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = os.Remove(tmpName)
		return domain.Err(domain.CodeInternal)
	}
	if err := os.Rename(tmpName, c.cfg.CachePath); err != nil {
		_ = os.Remove(tmpName)
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func (c *DirectoryCache) signedReadRequest() (domain.ReadRequest, error) {
	now := domain.NowMillis(c.cfg.Clock)
	ttl := c.cfg.ReadRequestTTL.Milliseconds()
	return c.cfg.Device.SignedReadRequest(
		domain.SignerKindDevice, c.cfg.SpaceID, domain.TargetServiceControl,
		domain.RequestKindDirectorySnapshot, c.cfg.SpaceID, nil, now, now+ttl,
	)
}

// Refresh fetches a signed directory snapshot from the control plane, verifies
// it against the pinned authority key and updates the memory and disk cache.
func (c *DirectoryCache) Refresh(ctx context.Context) error {
	rr, err := c.signedReadRequest()
	if err != nil {
		return err
	}
	ss, err := c.cfg.Control.GetDirectorySnapshot(ctx, rr)
	if err != nil {
		c.mu.Lock()
		if c.snap != nil {
			c.source = "cache"
		}
		c.mu.Unlock()
		return err
	}
	if ss == nil {
		return domain.Err(domain.CodeInvalidSignature)
	}
	snap, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(c.cfg.AuthorityPublicKey), ss.Blob, ss.Signature)
	if err != nil {
		return err
	}
	digest := domain.SHA256(ss.Blob)
	if len(ss.Digest) > 0 && !bytes.Equal(ss.Digest, digest) {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if snap.SpaceID != c.cfg.SpaceID {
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
	now := domain.NowMillis(c.cfg.Clock)
	if now < snap.IssuedAt || now > snap.ValidUntil {
		return domain.Err(domain.CodeAuthorizationUnavailable)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap != nil {
		cur := c.snap
		if snap.DirectorySeq < cur.DirectorySeq || snap.AuthVersion < cur.AuthVersion {
			return domain.Err(domain.CodeConflict)
		}
		if snap.DirectorySeq == cur.DirectorySeq {
			if !bytes.Equal(digest, c.digest) {
				return domain.Err(domain.CodeConflict)
			}
			c.source = "directory"
			return nil
		}
	}
	if err := c.writeFile(ss.Blob, ss.Signature); err != nil {
		return err
	}
	c.snap = snap
	c.blob = append([]byte(nil), ss.Blob...)
	c.sig = append([]byte(nil), ss.Signature...)
	c.digest = digest
	c.source = "directory"
	return nil
}

func (c *DirectoryCache) validLocked() (*domain.DirectorySnapshot, error) {
	if c.snap == nil {
		return nil, domain.Err(domain.CodeAuthorizationUnavailable)
	}
	now := domain.NowMillis(c.cfg.Clock)
	if now < c.snap.IssuedAt || now > c.snap.ValidUntil {
		return nil, domain.Err(domain.CodeAuthorizationUnavailable)
	}
	return c.snap, nil
}

// Snapshot returns the currently verified, unexpired directory snapshot.
func (c *DirectoryCache) Snapshot() (*domain.DirectorySnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.validLocked()
}

// SignedSnapshot returns the verified signed snapshot backing the cache.
func (c *DirectoryCache) SignedSnapshot() (*domain.SignedSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.validLocked(); err != nil {
		return nil, err
	}
	return &domain.SignedSnapshot{
		Blob: append([]byte(nil), c.blob...), Signature: append([]byte(nil), c.sig...),
		Digest: append([]byte(nil), c.digest...), SpaceID: c.snap.SpaceID,
		DirectorySeq: c.snap.DirectorySeq, AuthVersion: c.snap.AuthVersion,
		IssuedAt: c.snap.IssuedAt, ValidUntil: c.snap.ValidUntil,
	}, nil
}

// Source reports where the current snapshot came from: "directory" for a
// control-plane refresh or "cache" for a loaded/offline snapshot.
func (c *DirectoryCache) Source() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap == nil {
		return ""
	}
	return c.source
}

// Endpoints returns the signed endpoint hints for nodeID and the snapshot source.
func (c *DirectoryCache) Endpoints(nodeID string) ([]domain.EndpointHint, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap, err := c.validLocked()
	if err != nil {
		return nil, "", err
	}
	for _, n := range snap.Nodes {
		if n.NodeID == nodeID {
			return append([]domain.EndpointHint(nil), n.Endpoints...), c.source, nil
		}
	}
	return nil, c.source, domain.Err(domain.CodeNotFound)
}

func (c *DirectoryCache) NodeX25519Public(nodeID string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap, err := c.validLocked()
	if err != nil {
		return nil, err
	}
	for _, n := range snap.Nodes {
		if n.NodeID == nodeID {
			return append([]byte(nil), n.X25519Public...), nil
		}
	}
	return nil, domain.Err(domain.CodeNotFound)
}

func (c *DirectoryCache) SpaceShortFingerprint() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.validLocked(); err != nil {
		return ""
	}
	return hex.EncodeToString(domain.SHA256(c.cfg.AuthorityPublicKey))[:12]
}

func (c *DirectoryCache) Expired() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap == nil {
		return true
	}
	now := domain.NowMillis(c.cfg.Clock)
	return now < c.snap.IssuedAt || now > c.snap.ValidUntil
}
