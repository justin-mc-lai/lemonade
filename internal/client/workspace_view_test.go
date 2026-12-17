package client

import (
	"testing"

	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func TestWorkspaceViewsFromProto(t *testing.T) {
	p := &lemonadev1.WorkspaceView{
		SpecId: "spec_1", AttemptId: "attempt_1",
		Worktrees: []*lemonadev1.WorktreeView{{WorktreeId: "wt_1", RepositoryId: "repo_1", BaseSha: "abc"}},
		Prefixes:  []*lemonadev1.WorkspacePrefixView{{RepositoryId: "repo_1", PathPrefixes: []string{"packages/a"}}},
	}
	v := workspaceViewFromProto(p)
	if v.SpecID != "spec_1" || v.AttemptID != "attempt_1" || len(v.Worktrees) != 1 || len(v.Prefixes["repo_1"]) != 1 {
		t.Fatalf("view = %+v", v)
	}
	if v.Worktrees[0].WorktreeID != "wt_1" || v.Worktrees[0].RepositoryID != "repo_1" {
		t.Fatalf("worktree view = %+v", v.Worktrees[0])
	}
	if workspaceViewFromProto(nil) != nil || worktreeViewFromProto(nil) != nil {
		t.Fatal("nil proto must map to nil view")
	}
}

func TestLeaseAndCheckpointViewsFromProto(t *testing.T) {
	l := leaseViewFromProto(&lemonadev1.WorktreeLeaseView{
		LeaseId: "les_1", WorktreeId: "wt_1", Epoch: 3, State: "active", ExpiresAt: 1234,
	})
	if l == nil || l.LeaseID != "les_1" || l.Epoch != 3 || l.State != "active" {
		t.Fatalf("lease view = %+v", l)
	}
	c := checkpointViewFromProto(&lemonadev1.WorkspaceCheckpointView{
		CheckpointId: "ckp_1", WorktreeId: "wt_1", HeadSha: "head", Seq: 7,
		UntrackedFiles: []string{"f1"},
	})
	if c.CheckpointID != "ckp_1" || c.Seq != 7 || len(c.UntrackedFiles) != 1 || c.UntrackedFiles[0] != "f1" {
		t.Fatalf("checkpoint view = %+v", c)
	}
}
