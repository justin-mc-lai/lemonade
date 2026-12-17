package domain

import (
	"encoding/hex"
	"strings"
)

// Worktree lifecycle states. A worktree is registered as creating before any
// git subprocess runs and is promoted to ready only after git verification.
const (
	WorktreeStatusCreating = "creating"
	WorktreeStatusReady    = "ready"

	LeaseStateActive   = "active"
	LeaseStateReleased = "released"
	LeaseStateExpired  = "expired"
	LeaseStateRevoked  = "revoked"

	LeaseReasonMerged    = "merged"
	LeaseReasonAbandoned = "abandoned"
	LeaseReasonFailed    = "failed"
)

// WorkspaceRoot is one declared directory root of a WorkspaceSpec. PathPrefix
// is a logical, relative prefix used for grouping; it is never a filesystem
// write target on its own.
type WorkspaceRoot struct {
	RepoID     string
	PathPrefix string
	BaseRef    string
	Role       string
	Purpose    string
}

// WorkspaceSpec is the control-plane declaration consumed by a node.
type WorkspaceSpec struct {
	SpecID   string
	TicketID string
	Roots    []WorkspaceRoot
}

// Worktree is the node-local record for one (attempt_id, repo_id) pair.
type Worktree struct {
	WorktreeID   string
	RepositoryID string
	AttemptID    string
	BaseSHA      string
	HeadSHA      string
	TreeSHA      string
	Branch       string
	Path         string
	Status       string
	Clean        bool
}

// ResolvedWorkspace is the immutable resolution result for one attempt.
type ResolvedWorkspace struct {
	SpecID     string
	AttemptID  string
	SpaceShort string
	Worktrees  []Worktree
	Prefixes   map[string][]string
}

// WorktreeLease is the single-writer lease bound to one worktree.
type WorktreeLease struct {
	LeaseID       string
	WorktreeID    string
	RepositoryID  string
	AttemptID     string
	SessionID     string
	Epoch         uint64
	State         string
	ExpiresAt     int64
	CheckpointSeq uint64
}

// WorkspaceCheckpoint records observable node-local state for one lease.
type WorkspaceCheckpoint struct {
	CheckpointID   string
	WorktreeID     string
	LeaseID        string
	HeadSHA        string
	TreeSHA        string
	UntrackedFiles []string
	EventCursor    string
	Seq            uint64
	CreatedAt      int64
}

func ValidWorktreeStatus(s string) bool {
	return s == WorktreeStatusCreating || s == WorktreeStatusReady
}

func ValidLeaseState(s string) bool {
	return s == LeaseStateActive || s == LeaseStateReleased || s == LeaseStateExpired || s == LeaseStateRevoked
}

func ValidLeaseReason(s string) bool {
	return s == LeaseReasonMerged || s == LeaseReasonAbandoned || s == LeaseReasonFailed
}

func validCommitSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && strings.ToLower(s) == s
}

var workspaceRootSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 256},
	2: {Kind: KindText, Required: true, MaxLen: 1024},
	3: {Kind: KindText, Required: true, MaxLen: 256},
	4: {Kind: KindText, MaxLen: 64},
	5: {Kind: KindText, MaxLen: 256},
}

var workspaceSpecSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 256},
	2: {Kind: KindText, MaxLen: 256},
	3: {Kind: KindList, Required: true, MaxCount: 256, ElemKind: KindStruct},
}

var worktreeSpec = StructSpec{
	1:  {Kind: KindText, Required: true, MaxLen: 256},
	2:  {Kind: KindText, Required: true, MaxLen: 256},
	3:  {Kind: KindText, Required: true, MaxLen: 256},
	4:  {Kind: KindText, Required: true, MaxLen: 40},
	5:  {Kind: KindText, MaxLen: 40},
	6:  {Kind: KindText, MaxLen: 40},
	7:  {Kind: KindText, Required: true, MaxLen: 512},
	8:  {Kind: KindText, Required: true, MaxLen: 4096},
	9:  {Kind: KindText, Required: true, MaxLen: 32},
	10: {Kind: KindBool, Required: true},
}

var leaseSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 256},
	2: {Kind: KindText, Required: true, MaxLen: 256},
	3: {Kind: KindText, Required: true, MaxLen: 256},
	4: {Kind: KindText, Required: true, MaxLen: 256},
	5: {Kind: KindText, Required: true, MaxLen: 256},
	6: {Kind: KindU64, Required: true},
	7: {Kind: KindText, Required: true, MaxLen: 32},
	8: {Kind: KindU64, Required: true},
	9: {Kind: KindU64, Required: true},
}

var checkpointSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 256},
	2: {Kind: KindText, Required: true, MaxLen: 256},
	3: {Kind: KindText, Required: true, MaxLen: 256},
	4: {Kind: KindText, Required: true, MaxLen: 40},
	5: {Kind: KindText, Required: true, MaxLen: 40},
	6: {Kind: KindList, Required: true, MaxCount: 1000, ElemKind: KindText},
	7: {Kind: KindText, MaxLen: 256},
	8: {Kind: KindU64, Required: true},
	9: {Kind: KindU64, Required: true},
}

var prefixGroupSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 256},
	2: {Kind: KindList, Required: true, MaxCount: 256, ElemKind: KindText},
}

var resolvedWorkspaceSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 256},
	2: {Kind: KindText, Required: true, MaxLen: 256},
	3: {Kind: KindText, Required: true, MaxLen: 128},
	4: {Kind: KindList, Required: true, MaxCount: 256, ElemKind: KindStruct},
	5: {Kind: KindList, Required: true, MaxCount: 256, ElemKind: KindStruct},
}

func workspaceRootValue(r WorkspaceRoot) Value {
	return StructValue(
		F(1, TextValue(r.RepoID)),
		F(2, TextValue(r.PathPrefix)),
		F(3, TextValue(r.BaseRef)),
		F(4, TextValue(r.Role)),
		F(5, TextValue(r.Purpose)),
	)
}

func decodeWorkspaceRootValue(v Value) (WorkspaceRoot, error) {
	if err := ValidateStruct(v, workspaceRootSpec); err != nil {
		return WorkspaceRoot{}, Err(CodeInvalidPayload)
	}
	r := WorkspaceRoot{}
	var err error
	if r.RepoID, err = FieldText(v, 1); err != nil {
		return r, Err(CodeInvalidPayload)
	}
	if r.PathPrefix, err = FieldText(v, 2); err != nil {
		return r, Err(CodeInvalidPayload)
	}
	if r.BaseRef, err = FieldText(v, 3); err != nil {
		return r, Err(CodeInvalidPayload)
	}
	if f, ok := StructField(v, 4); ok {
		r.Role = f.Text
	}
	if f, ok := StructField(v, 5); ok {
		r.Purpose = f.Text
	}
	if r.RepoID == "" || r.PathPrefix == "" || r.BaseRef == "" {
		return WorkspaceRoot{}, Err(CodeInvalidPayload)
	}
	return r, nil
}

func workspaceSpecValue(s WorkspaceSpec) Value {
	roots := make([]Value, 0, len(s.Roots))
	for _, r := range s.Roots {
		roots = append(roots, workspaceRootValue(r))
	}
	return StructValue(
		F(1, TextValue(s.SpecID)),
		F(2, TextValue(s.TicketID)),
		F(3, ListValue(roots...)),
	)
}

func decodeWorkspaceSpecValue(v Value) (WorkspaceSpec, error) {
	if err := ValidateStruct(v, workspaceSpecSpec); err != nil {
		return WorkspaceSpec{}, Err(CodeInvalidPayload)
	}
	s := WorkspaceSpec{}
	var err error
	if s.SpecID, err = FieldText(v, 1); err != nil || s.SpecID == "" {
		return WorkspaceSpec{}, Err(CodeInvalidPayload)
	}
	if s.TicketID, err = FieldText(v, 2); err != nil {
		return WorkspaceSpec{}, Err(CodeInvalidPayload)
	}
	list, ok := StructField(v, 3)
	if !ok || list.Kind != KindList || len(list.List) == 0 {
		return WorkspaceSpec{}, Err(CodeInvalidPayload)
	}
	for _, item := range list.List {
		r, err := decodeWorkspaceRootValue(item)
		if err != nil {
			return WorkspaceSpec{}, err
		}
		s.Roots = append(s.Roots, r)
	}
	return s, nil
}

func EncodeWorkspaceSpec(s WorkspaceSpec) ([]byte, error) {
	if s.SpecID == "" || len(s.Roots) == 0 {
		return nil, Err(CodeInvalidPayload)
	}
	return Encode(workspaceSpecValue(s))
}

func DecodeWorkspaceSpec(data []byte) (WorkspaceSpec, error) {
	v, err := Decode(data)
	if err != nil {
		return WorkspaceSpec{}, Err(CodeInvalidPayload)
	}
	return decodeWorkspaceSpecValue(v)
}

func worktreeValue(w Worktree) Value {
	return StructValue(
		F(1, TextValue(w.WorktreeID)),
		F(2, TextValue(w.RepositoryID)),
		F(3, TextValue(w.AttemptID)),
		F(4, TextValue(w.BaseSHA)),
		F(5, TextValue(w.HeadSHA)),
		F(6, TextValue(w.TreeSHA)),
		F(7, TextValue(w.Branch)),
		F(8, TextValue(w.Path)),
		F(9, TextValue(w.Status)),
		F(10, BoolValue(w.Clean)),
	)
}

func decodeWorktreeValue(v Value) (Worktree, error) {
	if err := ValidateStruct(v, worktreeSpec); err != nil {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	w := Worktree{}
	var err error
	if w.WorktreeID, err = FieldText(v, 1); err != nil || w.WorktreeID == "" {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	if w.RepositoryID, err = FieldText(v, 2); err != nil || w.RepositoryID == "" {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	if w.AttemptID, err = FieldText(v, 3); err != nil || w.AttemptID == "" {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	if w.BaseSHA, err = FieldText(v, 4); err != nil || !validCommitSHA(w.BaseSHA) {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	if f, ok := StructField(v, 5); ok {
		if !validCommitSHA(f.Text) {
			return Worktree{}, Err(CodeInvalidPayload)
		}
		w.HeadSHA = f.Text
	}
	if f, ok := StructField(v, 6); ok {
		if !validCommitSHA(f.Text) {
			return Worktree{}, Err(CodeInvalidPayload)
		}
		w.TreeSHA = f.Text
	}
	if w.Branch, err = FieldText(v, 7); err != nil || w.Branch == "" {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	if w.Path, err = FieldText(v, 8); err != nil || w.Path == "" {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	if w.Status, err = FieldText(v, 9); err != nil || !ValidWorktreeStatus(w.Status) {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	if w.Clean, err = fieldBool(v, 10); err != nil {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	return w, nil
}

func EncodeWorktree(w Worktree) ([]byte, error) {
	if !ValidWorktreeStatus(w.Status) || !validCommitSHA(w.BaseSHA) {
		return nil, Err(CodeInvalidPayload)
	}
	if w.HeadSHA != "" && !validCommitSHA(w.HeadSHA) {
		return nil, Err(CodeInvalidPayload)
	}
	if w.TreeSHA != "" && !validCommitSHA(w.TreeSHA) {
		return nil, Err(CodeInvalidPayload)
	}
	return Encode(worktreeValue(w))
}

func DecodeWorktree(data []byte) (Worktree, error) {
	v, err := Decode(data)
	if err != nil {
		return Worktree{}, Err(CodeInvalidPayload)
	}
	return decodeWorktreeValue(v)
}

func resolvedWorkspaceValue(r ResolvedWorkspace) Value {
	worktrees := make([]Value, 0, len(r.Worktrees))
	for _, w := range r.Worktrees {
		worktrees = append(worktrees, worktreeValue(w))
	}
	prefixes := make([]Value, 0, len(r.Prefixes))
	for repoID, list := range r.Prefixes {
		items := make([]Value, 0, len(list))
		for _, p := range list {
			items = append(items, TextValue(p))
		}
		prefixes = append(prefixes, StructValue(F(1, TextValue(repoID)), F(2, ListValue(items...))))
	}
	return StructValue(
		F(1, TextValue(r.SpecID)),
		F(2, TextValue(r.AttemptID)),
		F(3, TextValue(r.SpaceShort)),
		F(4, ListValue(worktrees...)),
		F(5, ListValue(prefixes...)),
	)
}

func EncodeResolvedWorkspace(r ResolvedWorkspace) ([]byte, error) {
	if r.SpecID == "" || r.AttemptID == "" || r.SpaceShort == "" {
		return nil, Err(CodeInvalidPayload)
	}
	return Encode(resolvedWorkspaceValue(r))
}

func DecodeResolvedWorkspace(data []byte) (ResolvedWorkspace, error) {
	v, err := Decode(data)
	if err != nil {
		return ResolvedWorkspace{}, Err(CodeInvalidPayload)
	}
	if err := ValidateStruct(v, resolvedWorkspaceSpec); err != nil {
		return ResolvedWorkspace{}, Err(CodeInvalidPayload)
	}
	r := ResolvedWorkspace{}
	if r.SpecID, err = FieldText(v, 1); err != nil || r.SpecID == "" {
		return ResolvedWorkspace{}, Err(CodeInvalidPayload)
	}
	if r.AttemptID, err = FieldText(v, 2); err != nil || r.AttemptID == "" {
		return ResolvedWorkspace{}, Err(CodeInvalidPayload)
	}
	if r.SpaceShort, err = FieldText(v, 3); err != nil || r.SpaceShort == "" {
		return ResolvedWorkspace{}, Err(CodeInvalidPayload)
	}
	wl, _ := StructField(v, 4)
	for _, item := range wl.List {
		w, err := decodeWorktreeValue(item)
		if err != nil {
			return ResolvedWorkspace{}, err
		}
		r.Worktrees = append(r.Worktrees, w)
	}
	pl, _ := StructField(v, 5)
	r.Prefixes = make(map[string][]string)
	for _, item := range pl.List {
		if err := ValidateStruct(item, prefixGroupSpec); err != nil {
			return ResolvedWorkspace{}, Err(CodeInvalidPayload)
		}
		repoID, err := FieldText(item, 1)
		if err != nil || repoID == "" {
			return ResolvedWorkspace{}, Err(CodeInvalidPayload)
		}
		list, _ := StructField(item, 2)
		for _, p := range list.List {
			if p.Kind != KindText || p.Text == "" {
				return ResolvedWorkspace{}, Err(CodeInvalidPayload)
			}
			r.Prefixes[repoID] = append(r.Prefixes[repoID], p.Text)
		}
	}
	return r, nil
}

func leaseValue(l WorktreeLease) Value {
	return StructValue(
		F(1, TextValue(l.LeaseID)),
		F(2, TextValue(l.WorktreeID)),
		F(3, TextValue(l.RepositoryID)),
		F(4, TextValue(l.AttemptID)),
		F(5, TextValue(l.SessionID)),
		F(6, U64Value(l.Epoch)),
		F(7, TextValue(l.State)),
		F(8, U64Value(uint64(l.ExpiresAt))),
		F(9, U64Value(l.CheckpointSeq)),
	)
}

func EncodeWorktreeLease(l WorktreeLease) ([]byte, error) {
	return Encode(leaseValue(l))
}

func DecodeWorktreeLease(data []byte) (WorktreeLease, error) {
	v, err := Decode(data)
	if err != nil {
		return WorktreeLease{}, Err(CodeInvalidPayload)
	}
	if err := ValidateStruct(v, leaseSpec); err != nil {
		return WorktreeLease{}, Err(CodeInvalidPayload)
	}
	l := WorktreeLease{}
	if l.LeaseID, err = FieldText(v, 1); err != nil || l.LeaseID == "" {
		return l, Err(CodeInvalidPayload)
	}
	if l.WorktreeID, err = FieldText(v, 2); err != nil || l.WorktreeID == "" {
		return l, Err(CodeInvalidPayload)
	}
	if l.RepositoryID, err = FieldText(v, 3); err != nil || l.RepositoryID == "" {
		return l, Err(CodeInvalidPayload)
	}
	if l.AttemptID, err = FieldText(v, 4); err != nil || l.AttemptID == "" {
		return l, Err(CodeInvalidPayload)
	}
	if l.SessionID, err = FieldText(v, 5); err != nil || l.SessionID == "" {
		return l, Err(CodeInvalidPayload)
	}
	if l.Epoch, err = fieldU64(v, 6); err != nil || l.Epoch == 0 {
		return l, Err(CodeInvalidPayload)
	}
	if l.State, err = FieldText(v, 7); err != nil || !ValidLeaseState(l.State) {
		return l, Err(CodeInvalidPayload)
	}
	exp, err := fieldU64(v, 8)
	if err != nil {
		return l, Err(CodeInvalidPayload)
	}
	l.ExpiresAt = int64(exp)
	if l.CheckpointSeq, err = fieldU64(v, 9); err != nil {
		return l, Err(CodeInvalidPayload)
	}
	return l, nil
}

func checkpointValue(c WorkspaceCheckpoint) Value {
	files := make([]Value, 0, len(c.UntrackedFiles))
	for _, f := range c.UntrackedFiles {
		files = append(files, TextValue(f))
	}
	return StructValue(
		F(1, TextValue(c.CheckpointID)),
		F(2, TextValue(c.WorktreeID)),
		F(3, TextValue(c.LeaseID)),
		F(4, TextValue(c.HeadSHA)),
		F(5, TextValue(c.TreeSHA)),
		F(6, ListValue(files...)),
		F(7, TextValue(c.EventCursor)),
		F(8, U64Value(c.Seq)),
		F(9, U64Value(uint64(c.CreatedAt))),
	)
}

func EncodeWorkspaceCheckpoint(c WorkspaceCheckpoint) ([]byte, error) {
	if len(c.UntrackedFiles) > 1000 {
		return nil, Err(CodeCheckpointLimit)
	}
	return Encode(checkpointValue(c))
}

func DecodeWorkspaceCheckpoint(data []byte) (WorkspaceCheckpoint, error) {
	v, err := Decode(data)
	if err != nil {
		return WorkspaceCheckpoint{}, Err(CodeInvalidPayload)
	}
	if err := ValidateStruct(v, checkpointSpec); err != nil {
		return WorkspaceCheckpoint{}, Err(CodeInvalidPayload)
	}
	c := WorkspaceCheckpoint{}
	if c.CheckpointID, err = FieldText(v, 1); err != nil || c.CheckpointID == "" {
		return c, Err(CodeInvalidPayload)
	}
	if c.WorktreeID, err = FieldText(v, 2); err != nil || c.WorktreeID == "" {
		return c, Err(CodeInvalidPayload)
	}
	if c.LeaseID, err = FieldText(v, 3); err != nil || c.LeaseID == "" {
		return c, Err(CodeInvalidPayload)
	}
	if c.HeadSHA, err = FieldText(v, 4); err != nil || !validCommitSHA(c.HeadSHA) {
		return c, Err(CodeInvalidPayload)
	}
	if c.TreeSHA, err = FieldText(v, 5); err != nil || !validCommitSHA(c.TreeSHA) {
		return c, Err(CodeInvalidPayload)
	}
	list, _ := StructField(v, 6)
	for _, item := range list.List {
		if item.Kind != KindText || item.Text == "" {
			return c, Err(CodeInvalidPayload)
		}
		c.UntrackedFiles = append(c.UntrackedFiles, item.Text)
	}
	if f, ok := StructField(v, 7); ok {
		c.EventCursor = f.Text
	}
	if c.Seq, err = fieldU64(v, 8); err != nil {
		return c, Err(CodeInvalidPayload)
	}
	created, err := fieldU64(v, 9)
	if err != nil {
		return c, Err(CodeInvalidPayload)
	}
	c.CreatedAt = int64(created)
	return c, nil
}

// Command payloads. Tags are fixed by the worktree-isolation design.
type WorkspaceResolvePayload struct {
	Spec      []byte
	AttemptID string
}

func EncodeWorkspaceResolvePayload(p WorkspaceResolvePayload) []byte {
	b, _ := Encode(StructValue(F(1, BytesValue(p.Spec)), F(2, TextValue(p.AttemptID))))
	return b
}

func DecodeWorkspaceResolvePayload(data []byte) (WorkspaceResolvePayload, error) {
	v, err := Decode(data)
	if err != nil {
		return WorkspaceResolvePayload{}, Err(CodeInvalidPayload)
	}
	spec, err := fieldBytes(v, 1)
	if err != nil || len(spec) == 0 {
		return WorkspaceResolvePayload{}, Err(CodeInvalidPayload)
	}
	attempt, err := fieldText(v, 2)
	if err != nil || attempt == "" {
		return WorkspaceResolvePayload{}, Err(CodeInvalidPayload)
	}
	return WorkspaceResolvePayload{Spec: spec, AttemptID: attempt}, nil
}

type WorkspaceLeaseAcquirePayload struct {
	SpecID    string
	AttemptID string
	RepoID    string
	SessionID string
}

func EncodeWorkspaceLeaseAcquirePayload(p WorkspaceLeaseAcquirePayload) []byte {
	b, _ := Encode(StructValue(
		F(1, TextValue(p.SpecID)),
		F(2, TextValue(p.AttemptID)),
		F(3, TextValue(p.RepoID)),
		F(4, TextValue(p.SessionID)),
	))
	return b
}

func DecodeWorkspaceLeaseAcquirePayload(data []byte) (WorkspaceLeaseAcquirePayload, error) {
	v, err := Decode(data)
	if err != nil {
		return WorkspaceLeaseAcquirePayload{}, Err(CodeInvalidPayload)
	}
	p := WorkspaceLeaseAcquirePayload{}
	if p.SpecID, err = fieldText(v, 1); err != nil || p.SpecID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.AttemptID, err = fieldText(v, 2); err != nil || p.AttemptID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.RepoID, err = fieldText(v, 3); err != nil || p.RepoID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.SessionID, err = fieldText(v, 4); err != nil || p.SessionID == "" {
		return p, Err(CodeInvalidPayload)
	}
	return p, nil
}

type WorkspaceLeaseRenewPayload struct {
	LeaseID       string
	ExpectedEpoch uint64
	ExtendMS      int64
}

func EncodeWorkspaceLeaseRenewPayload(p WorkspaceLeaseRenewPayload) []byte {
	b, _ := Encode(StructValue(
		F(1, TextValue(p.LeaseID)),
		F(2, U64Value(p.ExpectedEpoch)),
		F(3, U64Value(uint64(p.ExtendMS))),
	))
	return b
}

func DecodeWorkspaceLeaseRenewPayload(data []byte) (WorkspaceLeaseRenewPayload, error) {
	v, err := Decode(data)
	if err != nil {
		return WorkspaceLeaseRenewPayload{}, Err(CodeInvalidPayload)
	}
	p := WorkspaceLeaseRenewPayload{}
	if p.LeaseID, err = fieldText(v, 1); err != nil || p.LeaseID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.ExpectedEpoch, err = fieldU64(v, 2); err != nil || p.ExpectedEpoch == 0 {
		return p, Err(CodeInvalidPayload)
	}
	n, err := fieldU64(v, 3)
	if err != nil || n > uint64(1<<63-1) {
		return p, Err(CodeInvalidPayload)
	}
	p.ExtendMS = int64(n)
	return p, nil
}

type WorkspaceLeaseReleasePayload struct {
	LeaseID       string
	ExpectedEpoch uint64
	Reason        string
}

func EncodeWorkspaceLeaseReleasePayload(p WorkspaceLeaseReleasePayload) []byte {
	b, _ := Encode(StructValue(
		F(1, TextValue(p.LeaseID)),
		F(2, U64Value(p.ExpectedEpoch)),
		F(3, TextValue(p.Reason)),
	))
	return b
}

func DecodeWorkspaceLeaseReleasePayload(data []byte) (WorkspaceLeaseReleasePayload, error) {
	v, err := Decode(data)
	if err != nil {
		return WorkspaceLeaseReleasePayload{}, Err(CodeInvalidPayload)
	}
	p := WorkspaceLeaseReleasePayload{}
	if p.LeaseID, err = fieldText(v, 1); err != nil || p.LeaseID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.ExpectedEpoch, err = fieldU64(v, 2); err != nil || p.ExpectedEpoch == 0 {
		return p, Err(CodeInvalidPayload)
	}
	if p.Reason, err = fieldText(v, 3); err != nil || !ValidLeaseReason(p.Reason) {
		return p, Err(CodeInvalidPayload)
	}
	return p, nil
}

type WorkspaceCheckpointPayload struct {
	LeaseID       string
	ExpectedEpoch uint64
	EventCursor   string
}

func EncodeWorkspaceCheckpointPayload(p WorkspaceCheckpointPayload) []byte {
	b, _ := Encode(StructValue(
		F(1, TextValue(p.LeaseID)),
		F(2, U64Value(p.ExpectedEpoch)),
		F(3, TextValue(p.EventCursor)),
	))
	return b
}

func DecodeWorkspaceCheckpointPayload(data []byte) (WorkspaceCheckpointPayload, error) {
	v, err := Decode(data)
	if err != nil {
		return WorkspaceCheckpointPayload{}, Err(CodeInvalidPayload)
	}
	p := WorkspaceCheckpointPayload{}
	if p.LeaseID, err = fieldText(v, 1); err != nil || p.LeaseID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.ExpectedEpoch, err = fieldU64(v, 2); err != nil || p.ExpectedEpoch == 0 {
		return p, Err(CodeInvalidPayload)
	}
	if p.EventCursor, err = fieldText(v, 3); err != nil {
		return p, Err(CodeInvalidPayload)
	}
	return p, nil
}

type WorkspaceCleanupPayload struct {
	RepoID        string
	WorktreeID    string
	LeaseID       string
	ExpectedEpoch uint64
}

func EncodeWorkspaceCleanupPayload(p WorkspaceCleanupPayload) []byte {
	b, _ := Encode(StructValue(
		F(1, TextValue(p.RepoID)),
		F(2, TextValue(p.WorktreeID)),
		F(3, TextValue(p.LeaseID)),
		F(4, U64Value(p.ExpectedEpoch)),
	))
	return b
}

func DecodeWorkspaceCleanupPayload(data []byte) (WorkspaceCleanupPayload, error) {
	v, err := Decode(data)
	if err != nil {
		return WorkspaceCleanupPayload{}, Err(CodeInvalidPayload)
	}
	p := WorkspaceCleanupPayload{}
	if p.RepoID, err = fieldText(v, 1); err != nil || p.RepoID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.WorktreeID, err = fieldText(v, 2); err != nil || p.WorktreeID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.LeaseID, err = fieldText(v, 3); err != nil || p.LeaseID == "" {
		return p, Err(CodeInvalidPayload)
	}
	if p.ExpectedEpoch, err = fieldU64(v, 4); err != nil || p.ExpectedEpoch == 0 {
		return p, Err(CodeInvalidPayload)
	}
	return p, nil
}
