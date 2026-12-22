package runtime

import (
	"context"
	"log/slog"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/workspace"
)

type DirectoryClient interface {
	GetDirectorySnapshot(ctx context.Context, rr domain.ReadRequest) (*domain.SignedSnapshot, error)
}

type Config struct {
	DataDir                  string
	NodeID                   string
	SpaceID                  string
	AuthorityPublicKey       []byte
	Keys                     keystore.KeyStore
	Clock                    domain.Clock
	DirectoryClient          DirectoryClient
	ApprovalTTL              time.Duration
	ReadRequestTTL           time.Duration
	OfflineGrace             time.Duration
	RetentionCount           int
	RetentionDuration        time.Duration
	SubscriptionBuffer       int
	SubscriptionWriteTimeout time.Duration
	ChannelSyncBudget        time.Duration
	Logger                   *slog.Logger
	Adapters                 map[string]adapter.Adapter
	WorkspaceRoot            string
	GitPath                  string
	RepoSources              map[string]workspace.RepoSource
	UserCheckoutPaths        []string
}

type CommandResult struct {
	CommandID     string
	Status        string
	Outcome       string
	ReasonCode    string
	ResultJSON    []byte
	SessionID     string
	IncarnationID string
	ApprovalID    string
}

// WorkspaceRefTreeSummary is the safe projection of one worktree reference.
type WorkspaceRefTreeSummary struct {
	RepositoryID string
	BaseSHA      string
}

// WorkspaceRefSummary is the safe projection of a requested or execution
// workspace reference. CwdHandle is an opaque digest, never a raw path.
type WorkspaceRefSummary struct {
	WorkspaceID         string
	CwdHandle           string
	IsolationPreference string
	VerifiedAt          string
	Worktrees           []WorkspaceRefTreeSummary
}

// WorkspaceBindingSummary is the node's authoritative, user-safe projection of
// a session's workspace binding. DriftReasons are user-readable text; no raw
// path, bare cwd, internal node id, or raw error code is carried.
type WorkspaceBindingSummary struct {
	Status                  string
	Generation              uint64
	LeaseEpoch              uint64
	LastConfirmedAt         string
	DriftReasons            []string
	SelectedWorkspace       string
	ActualExecutionLocation string
	WritePaused             bool
	Reason                  string
	RequestedRef            *WorkspaceRefSummary
	ExecutionRef            *WorkspaceRefSummary
}

type SessionView struct {
	SessionID         string
	Adapter           string
	NativeSessionRef  string
	IncarnationID     string
	State             string
	Epoch             uint64
	Capabilities      []string
	ObservedSource    string
	ModelLabel        string
	CreatedAt         int64
	UpdatedAt         int64
	DriverID          string
	ControlMode       string
	Degraded          bool
	Restrictions      []string
	CapabilitySources []adapter.CapabilitySource
	BindingSummary    *WorkspaceBindingSummary
}

type ApprovalView struct {
	ApprovalID       string
	SessionID        string
	IncarnationID    string
	Epoch            uint64
	ToolCallID       string
	ActionKind       string
	ActionSummary    string
	Status           string
	ExpiresAt        int64
	AllowedDecisions []string
	CreatedAt        int64
	ResolvedAt       int64
}

type Snapshot struct {
	StreamID            string
	SnapshotSeq         uint64
	PrunedThroughSeq    uint64
	Session             *SessionView
	PendingApprovals    []ApprovalView
	AdapterCapabilities []string
}

type EventView struct {
	SchemaVersion   uint32
	EventID         string
	StreamID        string
	Seq             uint64
	Type            string
	OccurredAt      int64
	ActorKind       string
	ActorID         string
	CausationID     string
	AdapterName     string
	AdapterVersion  string
	NativeSessionID string
	NativeCursor    string
	Visibility      string
	Payload         []byte
	PayloadSHA256   []byte
	ContentRef      string
}

type ObservedSourceError struct {
	Agent      string
	ReasonCode string
}

type ObservedSessionList struct {
	Sessions []adapter.ObservedSession
	Errors   []ObservedSourceError
}

type ObservedSessionDetail struct {
	Session adapter.ObservedSession
	Events  []adapter.ObservedEvent
}

type SubscriptionFrame struct {
	Reset     bool
	Snapshot  *Snapshot
	Event     *EventView
	ErrorCode string
}
