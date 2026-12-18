package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/store"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

const (
	authorityKeyID = "authority"
	maxClockSkewMs = int64(5 * time.Minute / time.Millisecond)
	spaceOpScope   = "space_op"
	initOpScope    = "initialize_space"
)

type Config struct {
	DataDir                   string
	Clock                     domain.Clock
	Keys                      keystore.KeyStore
	InviteTTL                 time.Duration
	EnrollmentTicketTTL       time.Duration
	OfflineGrace              time.Duration
	RenewalLead               time.Duration
	ReadRequestTTL            time.Duration
	Logger                    *slog.Logger
	OfflineGate               func() bool
	SuperBotExecutor          superbot.Executor
	SuperBotCommandTimeout    time.Duration
	SuperBotPromptTimeout     time.Duration
	SuperBotPollInterval      time.Duration
	SuperBotReconcileInterval time.Duration
}

type Service struct {
	cfg         Config
	db          *store.DB
	keys        keystore.KeyStore
	clock       domain.Clock
	logger      *slog.Logger
	watchMu     sync.Mutex
	watchCh     chan struct{}
	offlineGate func() bool

	sbMu                sync.Mutex
	sbExec              superbot.Executor
	sbActive            map[string]bool
	sbPending           map[string]bool
	sbReconcile         map[string]*time.Timer
	sbCmdTimeout        time.Duration
	sbPromptTimeout     time.Duration
	sbPollInterval      time.Duration
	sbReconcileInterval time.Duration
	sbClosed            bool
	sbRecovered         bool
}

func Open(cfg Config) (*Service, error) {
	if cfg.DataDir == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if cfg.Clock == nil {
		cfg.Clock = domain.RealClock{}
	}
	if cfg.InviteTTL <= 0 {
		cfg.InviteTTL = 10 * time.Minute
	}
	if cfg.EnrollmentTicketTTL <= 0 {
		cfg.EnrollmentTicketTTL = 10 * time.Minute
	}
	if cfg.OfflineGrace <= 0 {
		cfg.OfflineGrace = 72 * time.Hour
	}
	if cfg.RenewalLead <= 0 {
		cfg.RenewalLead = 12 * time.Hour
	}
	if cfg.ReadRequestTTL <= 0 {
		cfg.ReadRequestTTL = 5 * time.Minute
	}
	if cfg.SuperBotCommandTimeout <= 0 {
		cfg.SuperBotCommandTimeout = 60 * time.Second
	}
	if cfg.SuperBotPromptTimeout <= 0 {
		cfg.SuperBotPromptTimeout = 10 * time.Minute
	}
	if cfg.SuperBotPromptTimeout > 14*time.Minute {
		cfg.SuperBotPromptTimeout = 14 * time.Minute
	}
	if cfg.SuperBotPollInterval <= 0 {
		cfg.SuperBotPollInterval = 100 * time.Millisecond
	}
	if cfg.SuperBotReconcileInterval <= 0 {
		cfg.SuperBotReconcileInterval = 500 * time.Millisecond
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Keys == nil {
		ks, err := keystore.NewFileKeyStore(filepath.Join(cfg.DataDir, "keys"))
		if err != nil {
			return nil, sanitizeError(err)
		}
		cfg.Keys = ks
	}
	db, err := store.Open(store.Config{Dir: cfg.DataDir, DBName: "control"})
	if err != nil {
		return nil, sanitizeError(err)
	}
	if err := store.Migrate(context.Background(), db, controlMigrations()); err != nil {
		_ = db.Close()
		return nil, sanitizeError(err)
	}
	svc := &Service{
		cfg:     cfg,
		db:      db,
		keys:    cfg.Keys,
		clock:   cfg.Clock,
		logger:  cfg.Logger,
		watchCh: make(chan struct{}),

		sbExec:              cfg.SuperBotExecutor,
		sbActive:            map[string]bool{},
		sbPending:           map[string]bool{},
		sbReconcile:         map[string]*time.Timer{},
		sbCmdTimeout:        cfg.SuperBotCommandTimeout,
		sbPromptTimeout:     cfg.SuperBotPromptTimeout,
		sbPollInterval:      cfg.SuperBotPollInterval,
		sbReconcileInterval: cfg.SuperBotReconcileInterval,
	}
	if cfg.OfflineGate != nil {
		svc.offlineGate = cfg.OfflineGate
	}
	if err := svc.recoverSuperbotOnOpen(); err != nil {
		_ = db.Close()
		return nil, sanitizeError(err)
	}
	svc.kickRecoveredSuperbot()
	return svc, nil
}

func (s *Service) Close() error {
	s.sbMu.Lock()
	s.sbClosed = true
	for goalID, timer := range s.sbReconcile {
		if timer != nil {
			timer.Stop()
		}
		delete(s.sbReconcile, goalID)
	}
	s.sbMu.Unlock()
	return s.db.Close()
}

func (s *Service) DB() *store.DB { return s.db }

func (s *Service) Clock() domain.Clock { return s.clock }

func (s *Service) AuthorityPublicKey() []byte {
	var pub []byte
	if err := s.db.ReadDB().QueryRow(`SELECT authority_public FROM spaces WHERE id = 1`).Scan(&pub); err != nil {
		return nil
	}
	return append([]byte(nil), pub...)
}

func (s *Service) AuthorityFingerprint() string {
	var fp string
	if err := s.db.ReadDB().QueryRow(`SELECT authority_fingerprint FROM spaces WHERE id = 1`).Scan(&fp); err != nil {
		return ""
	}
	return fp
}

func sanitizeError(err error) error {
	if err == nil {
		return nil
	}
	if e, ok := domain.AsError(err); ok {
		return domain.Err(e.Code)
	}
	return domain.Err(domain.CodeInternal)
}

func (s *Service) broadcast() {
	s.watchMu.Lock()
	close(s.watchCh)
	s.watchCh = make(chan struct{})
	s.watchMu.Unlock()
}

func (s *Service) watchSignal() <-chan struct{} {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	return s.watchCh
}

// runOp serializes one state-changing operation through the single SQLite
// writer. Domain failures are committed (so their audit row survives) and then
// returned; internal storage failures roll back and are reported as internal.
func (s *Service) runOp(ctx context.Context, action string, fn func(tx *sql.Tx) (bool, *domain.Error, error)) error {
	var broadcast bool
	var derr *domain.Error
	err := s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		b, de, te := fn(tx)
		if te != nil {
			return te
		}
		broadcast = b
		derr = de
		return nil
	})
	if err != nil {
		s.logOutcome(action, "failed", domain.CodeInternal)
		return domain.Err(domain.CodeInternal)
	}
	if broadcast {
		s.broadcast()
	}
	if derr != nil {
		s.logOutcome(action, auditResult(derr.Code), derr.Code)
		return derr
	}
	s.logOutcome(action, "ok", "")
	return nil
}

func validWindow(now, issuedAt, expiresAt int64) *domain.Error {
	if expiresAt <= issuedAt || now > expiresAt || now+maxClockSkewMs < issuedAt {
		return domain.Err(domain.CodeRequestExpired)
	}
	return nil
}

func encodeMeta(v any) (string, []byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", nil, err
	}
	return string(b), domain.SHA256(b), nil
}

func decodeMeta(s string, v any) error {
	return json.Unmarshal([]byte(s), v)
}

func authorityKey(ctx context.Context, ks keystore.KeyStore) (ed25519.PrivateKey, error) {
	priv, err := ks.GetOrCreate(ctx, authorityKeyID, keystore.KindEd25519)
	if err != nil {
		return nil, err
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	return ed25519.PrivateKey(priv), nil
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}
