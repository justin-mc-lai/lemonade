package domain_test

import (
	"bytes"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func workspaceSpecFixture() domain.WorkspaceSpec {
	return domain.WorkspaceSpec{
		SpecID:   "wsp_1",
		TicketID: "tkt_1",
		Roots: []domain.WorkspaceRoot{
			{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main", Role: "primary", Purpose: "api"},
			{RepoID: "repo_b", PathPrefix: "lib", BaseRef: "release", Role: "secondary", Purpose: "sdk"},
		},
	}
}

func worktreeFixture(status string) domain.Worktree {
	return domain.Worktree{
		WorktreeID:   "wtr_1",
		RepositoryID: "repo_a",
		AttemptID:    "att_1",
		BaseSHA:      "0123456789abcdef0123456789abcdef01234567",
		HeadSHA:      "0123456789abcdef0123456789abcdef01234567",
		TreeSHA:      "89abcdef0123456789abcdef0123456789abcdef",
		Branch:       "lemonade/space/repo_a/att_1",
		Path:         "/data/workspaces/node/wtr_1",
		Status:       status,
		Clean:        true,
	}
}

func leaseFixture() domain.WorktreeLease {
	return domain.WorktreeLease{
		LeaseID:       "les_1",
		WorktreeID:    "wtr_1",
		RepositoryID:  "repo_a",
		AttemptID:     "att_1",
		SessionID:     "ses_1",
		Epoch:         1,
		State:         domain.LeaseStateActive,
		ExpiresAt:     1000,
		CheckpointSeq: 0,
	}
}

func checkpointFixture(files []string) domain.WorkspaceCheckpoint {
	return domain.WorkspaceCheckpoint{
		CheckpointID:   "ckp_1",
		WorktreeID:     "wtr_1",
		LeaseID:        "les_1",
		HeadSHA:        "0123456789abcdef0123456789abcdef01234567",
		TreeSHA:        "89abcdef0123456789abcdef0123456789abcdef",
		UntrackedFiles: files,
		EventCursor:    "evt_10",
		Seq:            5,
		CreatedAt:      1000,
	}
}

func mustCode(t *testing.T, err error, want string) {
	t.Helper()
	de, ok := domain.AsError(err)
	if !ok || de.Code != want {
		t.Fatalf("error = %v, want code %q", err, want)
	}
}

func TestWorkspaceStateConstantsAndErrorCodes(t *testing.T) {
	for _, s := range []string{domain.WorktreeStatusCreating, domain.WorktreeStatusReady} {
		if !domain.ValidWorktreeStatus(s) {
			t.Fatalf("worktree status %q not valid", s)
		}
	}
	if domain.ValidWorktreeStatus("half") {
		t.Fatal("invalid worktree status accepted")
	}
	for _, s := range []string{domain.LeaseStateActive, domain.LeaseStateReleased, domain.LeaseStateExpired, domain.LeaseStateRevoked} {
		if !domain.ValidLeaseState(s) {
			t.Fatalf("lease state %q not valid", s)
		}
	}
	if domain.ValidLeaseState("pending") {
		t.Fatal("invalid lease state accepted")
	}
	for _, s := range []string{domain.LeaseReasonMerged, domain.LeaseReasonAbandoned, domain.LeaseReasonFailed} {
		if !domain.ValidLeaseReason(s) {
			t.Fatalf("lease reason %q not valid", s)
		}
	}
	if domain.ValidLeaseReason("unknown") {
		t.Fatal("invalid lease reason accepted")
	}
	codes := []string{
		domain.CodeLeaseConflict, domain.CodeLeaseNotActive, domain.CodeStaleLease,
		domain.CodeUnsafeWorkspacePath, domain.CodeDirtyWorkspace, domain.CodeWorktreeConflict,
		domain.CodeInvalidBaseRef, domain.CodeCheckpointLimit,
	}
	want := []string{
		"lease_conflict", "lease_not_active", "stale_lease",
		"unsafe_workspace_path", "dirty_workspace", "worktree_conflict",
		"invalid_base_ref", "checkpoint_limit",
	}
	for i := range codes {
		if codes[i] != want[i] {
			t.Fatalf("code[%d] = %q, want %q", i, codes[i], want[i])
		}
	}
	if domain.CommandTypeWorkspaceResolve != "workspace.resolve" ||
		domain.CommandTypeWorkspaceLeaseAcquire != "workspace.lease.acquire" ||
		domain.CommandTypeWorkspaceLeaseRenew != "workspace.lease.renew" ||
		domain.CommandTypeWorkspaceLeaseRelease != "workspace.lease.release" ||
		domain.CommandTypeWorkspaceCheckpoint != "workspace.checkpoint" ||
		domain.CommandTypeWorkspaceCleanup != "workspace.cleanup" {
		t.Fatal("unexpected workspace command type string")
	}
	if domain.RequestKindWorkspace != "workspace" || domain.RequestKindWorktree != "worktree" ||
		domain.RequestKindLease != "lease" || domain.RequestKindCheckpoint != "checkpoint" {
		t.Fatal("unexpected workspace read kind string")
	}
}

func TestWorkspaceSpecCodec(t *testing.T) {
	in := workspaceSpecFixture()
	blob, err := domain.EncodeWorkspaceSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := domain.DecodeWorkspaceSpec(blob)
	if err != nil {
		t.Fatal(err)
	}
	if out.SpecID != in.SpecID || out.TicketID != in.TicketID || len(out.Roots) != 2 {
		t.Fatalf("roundtrip mismatch: %+v", out)
	}
	if out.Roots[0].RepoID != "repo_a" || out.Roots[1].PathPrefix != "lib" {
		t.Fatalf("roots mismatch: %+v", out.Roots)
	}
	if _, err := domain.EncodeWorkspaceSpec(domain.WorkspaceSpec{}); err == nil {
		t.Fatal("empty spec accepted")
	}
	if _, err := domain.DecodeWorkspaceSpec([]byte{0x08}); err == nil {
		t.Fatal("malformed spec accepted")
	}
	bad := in
	bad.Roots = nil
	if _, err := domain.EncodeWorkspaceSpec(bad); err == nil {
		t.Fatal("spec without roots accepted")
	}
}

func TestWorktreeRecordsCodec(t *testing.T) {
	w := worktreeFixture(domain.WorktreeStatusReady)
	blob, err := domain.EncodeWorktree(w)
	if err != nil {
		t.Fatal(err)
	}
	got, err := domain.DecodeWorktree(blob)
	if err != nil {
		t.Fatal(err)
	}
	if got != w {
		t.Fatalf("worktree roundtrip mismatch: %+v vs %+v", got, w)
	}
	bad := w
	bad.Status = "half"
	if _, err := domain.EncodeWorktree(bad); err == nil {
		t.Fatal("invalid worktree status encoded")
	}
	bad = w
	bad.BaseSHA = "XYZ"
	if _, err := domain.EncodeWorktree(bad); err == nil {
		t.Fatal("invalid base sha accepted")
	}
	bad = w
	bad.HeadSHA = "short"
	if _, err := domain.EncodeWorktree(bad); err == nil {
		t.Fatal("invalid head sha accepted")
	}
}

func TestResolvedWorkspaceCodec(t *testing.T) {
	in := domain.ResolvedWorkspace{
		SpecID:     "wsp_1",
		AttemptID:  "att_1",
		SpaceShort: "space",
		Worktrees:  []domain.Worktree{worktreeFixture(domain.WorktreeStatusReady)},
		Prefixes:   map[string][]string{"repo_a": {"packages/a", "packages/b"}},
	}
	blob, err := domain.EncodeResolvedWorkspace(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := domain.DecodeResolvedWorkspace(blob)
	if err != nil {
		t.Fatal(err)
	}
	if out.SpecID != in.SpecID || len(out.Worktrees) != 1 || len(out.Prefixes["repo_a"]) != 2 {
		t.Fatalf("resolved mismatch: %+v", out)
	}
	if _, err := domain.EncodeResolvedWorkspace(domain.ResolvedWorkspace{}); err == nil {
		t.Fatal("empty resolved workspace accepted")
	}
}

func TestLeaseAndCheckpointCodec(t *testing.T) {
	l := leaseFixture()
	blob, err := domain.EncodeWorktreeLease(l)
	if err != nil {
		t.Fatal(err)
	}
	gotLease, err := domain.DecodeWorktreeLease(blob)
	if err != nil {
		t.Fatal(err)
	}
	if gotLease != l {
		t.Fatalf("lease mismatch: %+v vs %+v", gotLease, l)
	}
	badLease := l
	badLease.State = "pending"
	blob, _ = domain.EncodeWorktreeLease(badLease)
	if _, err := domain.DecodeWorktreeLease(blob); err == nil {
		t.Fatal("invalid lease state accepted on decode")
	}

	c := checkpointFixture([]string{"file1", "dir/file2"})
	blob, err = domain.EncodeWorkspaceCheckpoint(c)
	if err != nil {
		t.Fatal(err)
	}
	gotCheckpoint, err := domain.DecodeWorkspaceCheckpoint(blob)
	if err != nil {
		t.Fatal(err)
	}
	if gotCheckpoint.CheckpointID != c.CheckpointID || len(gotCheckpoint.UntrackedFiles) != 2 || gotCheckpoint.EventCursor != c.EventCursor {
		t.Fatalf("checkpoint mismatch: %+v", gotCheckpoint)
	}
	tooMany := make([]string, 1001)
	for i := range tooMany {
		tooMany[i] = "f"
	}
	_, err = domain.EncodeWorkspaceCheckpoint(checkpointFixture(tooMany))
	mustCode(t, err, domain.CodeCheckpointLimit)
}

func TestWorkspaceCommandPayloadTags(t *testing.T) {
	specBlob, err := domain.EncodeWorkspaceSpec(workspaceSpecFixture())
	if err != nil {
		t.Fatal(err)
	}
	roundTrip := func(name string, encode func() []byte, verify func([]byte) bool) {
		t.Helper()
		blob := encode()
		if !verify(blob) {
			t.Fatalf("%s roundtrip failed", name)
		}
	}
	roundTrip("resolve", func() []byte {
		return domain.EncodeWorkspaceResolvePayload(domain.WorkspaceResolvePayload{Spec: specBlob, AttemptID: "att_1"})
	}, func(b []byte) bool {
		p, err := domain.DecodeWorkspaceResolvePayload(b)
		return err == nil && p.AttemptID == "att_1" && bytes.Equal(p.Spec, specBlob)
	})
	roundTrip("acquire", func() []byte {
		return domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{SpecID: "wsp_1", AttemptID: "att_1", RepoID: "repo_a", SessionID: "ses_1"})
	}, func(b []byte) bool {
		p, err := domain.DecodeWorkspaceLeaseAcquirePayload(b)
		return err == nil && p.RepoID == "repo_a" && p.SessionID == "ses_1"
	})
	roundTrip("renew", func() []byte {
		return domain.EncodeWorkspaceLeaseRenewPayload(domain.WorkspaceLeaseRenewPayload{LeaseID: "les_1", ExpectedEpoch: 3, ExtendMS: 60000})
	}, func(b []byte) bool {
		p, err := domain.DecodeWorkspaceLeaseRenewPayload(b)
		return err == nil && p.ExpectedEpoch == 3 && p.ExtendMS == 60000
	})
	roundTrip("release", func() []byte {
		return domain.EncodeWorkspaceLeaseReleasePayload(domain.WorkspaceLeaseReleasePayload{LeaseID: "les_1", ExpectedEpoch: 3, Reason: domain.LeaseReasonMerged})
	}, func(b []byte) bool {
		p, err := domain.DecodeWorkspaceLeaseReleasePayload(b)
		return err == nil && p.Reason == domain.LeaseReasonMerged
	})
	roundTrip("checkpoint", func() []byte {
		return domain.EncodeWorkspaceCheckpointPayload(domain.WorkspaceCheckpointPayload{LeaseID: "les_1", ExpectedEpoch: 3, EventCursor: "evt_9"})
	}, func(b []byte) bool {
		p, err := domain.DecodeWorkspaceCheckpointPayload(b)
		return err == nil && p.EventCursor == "evt_9"
	})
	roundTrip("cleanup", func() []byte {
		return domain.EncodeWorkspaceCleanupPayload(domain.WorkspaceCleanupPayload{RepoID: "repo_a", WorktreeID: "wtr_1", LeaseID: "les_1", ExpectedEpoch: 3})
	}, func(b []byte) bool {
		p, err := domain.DecodeWorkspaceCleanupPayload(b)
		return err == nil && p.WorktreeID == "wtr_1" && p.ExpectedEpoch == 3
	})

	if _, err := domain.DecodeWorkspaceLeaseReleasePayload(domain.EncodeWorkspaceLeaseReleasePayload(domain.WorkspaceLeaseReleasePayload{LeaseID: "les_1", ExpectedEpoch: 1, Reason: "bogus"})); err == nil {
		t.Fatal("invalid release reason accepted")
	}
	if _, err := domain.DecodeWorkspaceResolvePayload([]byte{0x08}); err == nil {
		t.Fatal("malformed resolve payload accepted")
	}
}
