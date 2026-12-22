package domain

import (
	"time"
)

// WorkspaceBindingStatus is the authoritative lifecycle of the binding
// between a session and its execution workspace.
//
// bound/stale/rebind are live states. unbound/archived/forked are terminal
// states: a terminal binding never accepts a new write command.
const (
	WorkspaceBindingBound    = "bound"
	WorkspaceBindingStale    = "stale"
	WorkspaceBindingRebind   = "rebind"
	WorkspaceBindingUnbound  = "unbound"
	WorkspaceBindingArchived = "archived"
	WorkspaceBindingForked   = "forked"

	RebindModeReuseCurrent = "reuse_current"
	RebindModeNodeIsolated = "node_isolated"
)

func ValidWorkspaceBindingStatus(s string) bool {
	switch s {
	case WorkspaceBindingBound, WorkspaceBindingStale, WorkspaceBindingRebind,
		WorkspaceBindingUnbound, WorkspaceBindingArchived, WorkspaceBindingForked:
		return true
	default:
		return false
	}
}

func WorkspaceBindingTerminal(s string) bool {
	switch s {
	case WorkspaceBindingUnbound, WorkspaceBindingArchived, WorkspaceBindingForked:
		return true
	default:
		return false
	}
}

func ValidRebindMode(s string) bool {
	return s == RebindModeReuseCurrent || s == RebindModeNodeIsolated
}

// FormatConfirmTime renders a stored millisecond timestamp as a stable,
// human-readable string for event payloads and read models.
func FormatConfirmTime(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

// WorktreeRef is the safe projection of one worktree. PathHandle is an opaque
// node-local digest; a raw filesystem path never crosses a node boundary.
type WorktreeRef struct {
	WorktreeID   string
	RepositoryID string
	BaseSHA      string
	HeadSHA      string
	PathHandle   string
}

// WorkspaceRef is the requested or execution reference for one session. The
// two references may differ after an explicit rebind; nothing rewrites one
// into the other silently.
type WorkspaceRef struct {
	SpecID              string
	TicketID            string
	AttemptID           string
	RootsDigest         string
	IsolationPreference string
	NodePreference      string
	NodeID              string
	WorkspaceID         string
	Worktrees           []WorktreeRef
	CwdHandle           string
	VerifiedAt          string
}

// WorkspaceBinding is the single authoritative binding for one session.
type WorkspaceBinding struct {
	BindingID       string
	Generation      uint64
	Status          string
	LeaseEpoch      uint64
	ControlEpoch    uint64
	LastConfirmedAt string
	DriftReasons    []string
	RebindCount     uint32
}

var worktreeRefSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 256},
	2: {Kind: KindText, MaxLen: 256},
	3: {Kind: KindText, MaxLen: 64},
	4: {Kind: KindText, MaxLen: 64},
	5: {Kind: KindText, MaxLen: 256},
}

var workspaceRefSpec = StructSpec{
	1:  {Kind: KindText, MaxLen: 256},
	2:  {Kind: KindText, MaxLen: 256},
	3:  {Kind: KindText, MaxLen: 256},
	4:  {Kind: KindText, MaxLen: 128},
	5:  {Kind: KindText, MaxLen: 64},
	6:  {Kind: KindText, MaxLen: 64},
	7:  {Kind: KindText, MaxLen: 256},
	8:  {Kind: KindText, MaxLen: 256},
	9:  {Kind: KindList, MaxCount: 256, ElemKind: KindStruct},
	10: {Kind: KindText, MaxLen: 256},
	11: {Kind: KindText, MaxLen: 64},
}

var workspaceBindingSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 256},
	2: {Kind: KindU64, Required: true},
	3: {Kind: KindText, Required: true, MaxLen: 32},
	4: {Kind: KindU64, Required: true},
	5: {Kind: KindU64, Required: true},
	6: {Kind: KindText, MaxLen: 64},
	7: {Kind: KindList, MaxCount: 64, ElemKind: KindText},
	8: {Kind: KindU64, Required: true},
}

func worktreeRefValue(w WorktreeRef) Value {
	return StructValue(
		F(1, TextValue(w.WorktreeID)),
		F(2, TextValue(w.RepositoryID)),
		F(3, TextValue(w.BaseSHA)),
		F(4, TextValue(w.HeadSHA)),
		F(5, TextValue(w.PathHandle)),
	)
}

func decodeWorktreeRefValue(v Value) (WorktreeRef, error) {
	if err := ValidateStruct(v, worktreeRefSpec); err != nil {
		return WorktreeRef{}, Err(CodeInvalidPayload)
	}
	var w WorktreeRef
	var err error
	if w.WorktreeID, err = FieldText(v, 1); err != nil || w.WorktreeID == "" {
		return WorktreeRef{}, Err(CodeInvalidPayload)
	}
	if f, ok := StructField(v, 2); ok {
		w.RepositoryID = f.Text
	}
	if f, ok := StructField(v, 3); ok {
		w.BaseSHA = f.Text
	}
	if f, ok := StructField(v, 4); ok {
		w.HeadSHA = f.Text
	}
	if f, ok := StructField(v, 5); ok {
		w.PathHandle = f.Text
	}
	return w, nil
}

func workspaceRefValue(r WorkspaceRef) Value {
	items := make([]Value, 0, len(r.Worktrees))
	for _, w := range r.Worktrees {
		items = append(items, worktreeRefValue(w))
	}
	return StructValue(
		F(1, TextValue(r.SpecID)),
		F(2, TextValue(r.TicketID)),
		F(3, TextValue(r.AttemptID)),
		F(4, TextValue(r.RootsDigest)),
		F(5, TextValue(r.IsolationPreference)),
		F(6, TextValue(r.NodePreference)),
		F(7, TextValue(r.NodeID)),
		F(8, TextValue(r.WorkspaceID)),
		F(9, ListValue(items...)),
		F(10, TextValue(r.CwdHandle)),
		F(11, TextValue(r.VerifiedAt)),
	)
}

func decodeWorkspaceRefValue(v Value) (WorkspaceRef, error) {
	if err := ValidateStruct(v, workspaceRefSpec); err != nil {
		return WorkspaceRef{}, Err(CodeInvalidPayload)
	}
	var r WorkspaceRef
	if f, ok := StructField(v, 1); ok {
		r.SpecID = f.Text
	}
	if f, ok := StructField(v, 2); ok {
		r.TicketID = f.Text
	}
	if f, ok := StructField(v, 3); ok {
		r.AttemptID = f.Text
	}
	if f, ok := StructField(v, 4); ok {
		r.RootsDigest = f.Text
	}
	if f, ok := StructField(v, 5); ok {
		r.IsolationPreference = f.Text
	}
	if f, ok := StructField(v, 6); ok {
		r.NodePreference = f.Text
	}
	if f, ok := StructField(v, 7); ok {
		r.NodeID = f.Text
	}
	if f, ok := StructField(v, 8); ok {
		r.WorkspaceID = f.Text
	}
	if list, ok := StructField(v, 9); ok {
		for _, item := range list.List {
			w, err := decodeWorktreeRefValue(item)
			if err != nil {
				return WorkspaceRef{}, err
			}
			r.Worktrees = append(r.Worktrees, w)
		}
	}
	if f, ok := StructField(v, 10); ok {
		r.CwdHandle = f.Text
	}
	if f, ok := StructField(v, 11); ok {
		r.VerifiedAt = f.Text
	}
	return r, nil
}

func EncodeWorkspaceRef(r WorkspaceRef) ([]byte, error) { return Encode(workspaceRefValue(r)) }

func DecodeWorkspaceRef(b []byte) (WorkspaceRef, error) {
	v, err := Decode(b)
	if err != nil {
		return WorkspaceRef{}, Err(CodeInvalidPayload)
	}
	return decodeWorkspaceRefValue(v)
}

func workspaceBindingValue(b WorkspaceBinding) Value {
	reasons := make([]Value, 0, len(b.DriftReasons))
	for _, r := range b.DriftReasons {
		reasons = append(reasons, TextValue(r))
	}
	return StructValue(
		F(1, TextValue(b.BindingID)),
		F(2, U64Value(b.Generation)),
		F(3, TextValue(b.Status)),
		F(4, U64Value(b.LeaseEpoch)),
		F(5, U64Value(b.ControlEpoch)),
		F(6, TextValue(b.LastConfirmedAt)),
		F(7, ListValue(reasons...)),
		F(8, U64Value(uint64(b.RebindCount))),
	)
}

func decodeWorkspaceBindingValue(v Value) (WorkspaceBinding, error) {
	if err := ValidateStruct(v, workspaceBindingSpec); err != nil {
		return WorkspaceBinding{}, Err(CodeInvalidPayload)
	}
	var b WorkspaceBinding
	var err error
	if b.BindingID, err = FieldText(v, 1); err != nil || b.BindingID == "" {
		return WorkspaceBinding{}, Err(CodeInvalidPayload)
	}
	if b.Generation, err = fieldU64(v, 2); err != nil || b.Generation == 0 {
		return WorkspaceBinding{}, Err(CodeInvalidPayload)
	}
	if b.Status, err = FieldText(v, 3); err != nil || !ValidWorkspaceBindingStatus(b.Status) {
		return WorkspaceBinding{}, Err(CodeInvalidPayload)
	}
	if b.LeaseEpoch, err = fieldU64(v, 4); err != nil {
		return WorkspaceBinding{}, Err(CodeInvalidPayload)
	}
	if b.ControlEpoch, err = fieldU64(v, 5); err != nil {
		return WorkspaceBinding{}, Err(CodeInvalidPayload)
	}
	if f, ok := StructField(v, 6); ok {
		b.LastConfirmedAt = f.Text
	}
	if list, ok := StructField(v, 7); ok {
		for _, item := range list.List {
			b.DriftReasons = append(b.DriftReasons, item.Text)
		}
	}
	count, err := fieldU64(v, 8)
	if err != nil || count > uint64(^uint32(0)) {
		return WorkspaceBinding{}, Err(CodeInvalidPayload)
	}
	b.RebindCount = uint32(count)
	return b, nil
}

func EncodeWorkspaceBinding(b WorkspaceBinding) ([]byte, error) {
	return Encode(workspaceBindingValue(b))
}

func DecodeWorkspaceBinding(b []byte) (WorkspaceBinding, error) {
	v, err := Decode(b)
	if err != nil {
		return WorkspaceBinding{}, Err(CodeInvalidPayload)
	}
	return decodeWorkspaceBindingValue(v)
}

// WorkspaceVerifyPayload is a read-only recheck request. It never changes the
// workspace or the binding; it only reports drift and emits an event.
type WorkspaceVerifyPayload struct {
	ExpectedGeneration uint64
	Reason             string
}

func EncodeWorkspaceVerifyPayload(p WorkspaceVerifyPayload) []byte {
	b, _ := Encode(StructValue(F(1, U64Value(p.ExpectedGeneration)), F(2, TextValue(p.Reason))))
	return b
}

func DecodeWorkspaceVerifyPayload(b []byte) (WorkspaceVerifyPayload, error) {
	v, err := Decode(b)
	if err != nil {
		return WorkspaceVerifyPayload{}, Err(CodeInvalidPayload)
	}
	gen, err := fieldU64(v, 1)
	if err != nil {
		return WorkspaceVerifyPayload{}, Err(CodeInvalidPayload)
	}
	reason, _ := fieldText(v, 2)
	return WorkspaceVerifyPayload{ExpectedGeneration: gen, Reason: reason}, nil
}

// SessionRebindWorkspacePayload carries an explicit rebind request. A
// non-empty ConfirmRisk token is required; the runtime never changes the
// execution cwd implicitly.
type SessionRebindWorkspacePayload struct {
	Mode               string
	ExpectedGeneration uint64
	ConfirmRisk        string
	Reason             string
}

func EncodeSessionRebindWorkspacePayload(p SessionRebindWorkspacePayload) []byte {
	b, _ := Encode(StructValue(
		F(1, TextValue(p.Mode)), F(2, U64Value(p.ExpectedGeneration)),
		F(3, TextValue(p.ConfirmRisk)), F(4, TextValue(p.Reason)),
	))
	return b
}

func DecodeSessionRebindWorkspacePayload(b []byte) (SessionRebindWorkspacePayload, error) {
	v, err := Decode(b)
	if err != nil {
		return SessionRebindWorkspacePayload{}, Err(CodeInvalidPayload)
	}
	mode, err := fieldText(v, 1)
	if err != nil || !ValidRebindMode(mode) {
		return SessionRebindWorkspacePayload{}, Err(CodeInvalidPayload)
	}
	gen, err := fieldU64(v, 2)
	if err != nil {
		return SessionRebindWorkspacePayload{}, Err(CodeInvalidPayload)
	}
	confirm, _ := fieldText(v, 3)
	reason, _ := fieldText(v, 4)
	return SessionRebindWorkspacePayload{Mode: mode, ExpectedGeneration: gen, ConfirmRisk: confirm, Reason: reason}, nil
}

// SessionForkPayload forks a session's transcript into a new session.
type SessionForkPayload struct {
	ExpectedGeneration uint64
	Reason             string
}

func EncodeSessionForkPayload(p SessionForkPayload) []byte {
	b, _ := Encode(StructValue(F(1, U64Value(p.ExpectedGeneration)), F(2, TextValue(p.Reason))))
	return b
}

func DecodeSessionForkPayload(b []byte) (SessionForkPayload, error) {
	v, err := Decode(b)
	if err != nil {
		return SessionForkPayload{}, Err(CodeInvalidPayload)
	}
	gen, err := fieldU64(v, 1)
	if err != nil {
		return SessionForkPayload{}, Err(CodeInvalidPayload)
	}
	reason, _ := fieldText(v, 2)
	return SessionForkPayload{ExpectedGeneration: gen, Reason: reason}, nil
}

// WorkspaceDriftReport is returned in the result payload of workspace.verify.
// It intentionally carries no raw path.
type WorkspaceDriftReport struct {
	BindingID       string
	Generation      uint64
	Status          string
	LastConfirmedAt string
	Reasons         []string
	Drifted         bool
}

func EncodeWorkspaceDriftReport(r WorkspaceDriftReport) ([]byte, error) {
	reasons := make([]Value, 0, len(r.Reasons))
	for _, reason := range r.Reasons {
		reasons = append(reasons, TextValue(reason))
	}
	return Encode(StructValue(
		F(1, TextValue(r.BindingID)),
		F(2, U64Value(r.Generation)),
		F(3, TextValue(r.Status)),
		F(4, TextValue(r.LastConfirmedAt)),
		F(5, ListValue(reasons...)),
		F(6, BoolValue(r.Drifted)),
	))
}

func DecodeWorkspaceDriftReport(b []byte) (WorkspaceDriftReport, error) {
	v, err := Decode(b)
	if err != nil {
		return WorkspaceDriftReport{}, Err(CodeInvalidPayload)
	}
	var r WorkspaceDriftReport
	if r.BindingID, err = FieldText(v, 1); err != nil {
		return r, Err(CodeInvalidPayload)
	}
	if r.Generation, err = fieldU64(v, 2); err != nil {
		return r, Err(CodeInvalidPayload)
	}
	if r.Status, err = FieldText(v, 3); err != nil {
		return r, Err(CodeInvalidPayload)
	}
	if f, ok := StructField(v, 4); ok {
		r.LastConfirmedAt = f.Text
	}
	if list, ok := StructField(v, 5); ok {
		for _, item := range list.List {
			r.Reasons = append(r.Reasons, item.Text)
		}
	}
	if r.Drifted, err = fieldBool(v, 6); err != nil {
		return r, Err(CodeInvalidPayload)
	}
	return r, nil
}

// ConfirmRiskToken is the exact token a caller must supply to authorize a
// rebind. It is public; it is a deliberate friction gate, not a secret.
const ConfirmRiskToken = "confirm-workspace-rebind"
