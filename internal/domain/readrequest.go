package domain

import "crypto/ed25519"

const (
	RequestKindSnapshot          = "snapshot"
	RequestKindSubscribeEvents   = "subscribe_events"
	RequestKindSession           = "session"
	RequestKindListApprovals     = "list_approvals"
	RequestKindCommandResult     = "command_result"
	RequestKindDirectorySnapshot = "directory_snapshot"
	RequestKindWatchDirectory    = "watch_directory"
	RequestKindListAgents        = "list_agents"
	RequestKindListObserved      = "list_observed_sessions"
	RequestKindListManaged       = "list_managed_sessions"
	RequestKindObservedSession   = "observed_session"
	RequestKindTranscriptPage    = "transcript_page"
	RequestKindWorkspace         = "workspace"
	RequestKindWorktree          = "worktree"
	RequestKindLease             = "lease"
	RequestKindCheckpoint        = "checkpoint"

	SignerKindDevice = "device"
	SignerKindNode   = "node"

	TargetServiceControl = "control"
	TargetServiceNode    = "node"
)

type ReadRequest struct {
	SchemaVersion uint32
	SpaceID       string
	RequestID     string
	SignerKind    string
	SignerID      string
	TargetService string
	RequestKind   string
	TargetID      string
	Query         []byte
	IssuedAt      int64
	ExpiresAt     int64
	Signature     []byte
}

func readRequestValue(rr ReadRequest) Value {
	return StructValue(
		F(1, U32Value(rr.SchemaVersion)),
		F(2, TextValue(rr.SpaceID)),
		F(3, TextValue(rr.RequestID)),
		F(4, TextValue(rr.SignerKind)),
		F(5, TextValue(rr.SignerID)),
		F(6, TextValue(rr.TargetService)),
		F(7, TextValue(rr.RequestKind)),
		F(8, TextValue(rr.TargetID)),
		F(9, BytesValue(rr.Query)),
		F(10, U64Value(uint64(rr.IssuedAt))),
		F(11, U64Value(uint64(rr.ExpiresAt))),
	)
}

func SignReadRequest(priv ed25519.PrivateKey, rr *ReadRequest) error {
	sig, err := SignEd25519(priv, DomainReadRequest, readRequestValue(*rr))
	if err != nil {
		return err
	}
	rr.Signature = sig
	return nil
}

func VerifyReadRequest(pub ed25519.PublicKey, rr ReadRequest) error {
	if rr.SchemaVersion != 1 || rr.RequestID == "" || rr.SignerKind == "" || rr.SignerID == "" ||
		rr.TargetService == "" || rr.RequestKind == "" || rr.SpaceID == "" || rr.ExpiresAt <= rr.IssuedAt {
		return Err(CodeInvalidReadRequest)
	}
	if err := VerifyEd25519(pub, DomainReadRequest, readRequestValue(rr), rr.Signature); err != nil {
		return Err(CodeInvalidSignature)
	}
	return nil
}

type ApprovalInput struct {
	SpaceID         string
	NodeID          string
	SessionID       string
	IncarnationID   string
	Epoch           uint64
	ToolCallID      string
	ActionKind      string
	ActionSummary   string
	CanonicalAction []byte
}

func approvalInputValue(in ApprovalInput) Value {
	return StructValue(
		F(1, TextValue(in.SpaceID)),
		F(2, TextValue(in.NodeID)),
		F(3, TextValue(in.SessionID)),
		F(4, TextValue(in.IncarnationID)),
		F(5, U64Value(in.Epoch)),
		F(6, TextValue(in.ToolCallID)),
		F(7, TextValue(in.ActionKind)),
		F(8, TextValue(in.ActionSummary)),
		F(9, BytesValue(in.CanonicalAction)),
	)
}

func ComputeApprovalInputHash(in ApprovalInput) ([]byte, error) {
	b, err := SignedBytes(DomainApprovalInput, approvalInputValue(in))
	if err != nil {
		return nil, err
	}
	return SHA256(b), nil
}

// Tool port shared by approval execution and adapters.
type ToolSpec struct {
	SpaceID       string
	NodeID        string
	SessionID     string
	IncarnationID string
	Epoch         uint64
	ToolCallID    string
	ActionKind    string
	ActionSummary string
}

type ToolExecution struct {
	EffectKey  string
	ToolCallID string
	InputHash  []byte
}

type ToolResult struct {
	Status     string
	ResultCode string
	Output     string
}

type ToolPort interface {
	CanonicalAction(spec ToolSpec) ([]byte, error)
	ExecuteTool(exec ToolExecution) (ToolResult, error)
}

const RequestKindEvidenceArtifact = "evidence_artifact"
