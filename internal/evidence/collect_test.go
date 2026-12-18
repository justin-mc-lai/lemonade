package evidence_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/evidence"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func newGitRepo(t *testing.T) (dir, base, head string) {
	t.Helper()
	dir = t.TempDir()
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "first")
	base = trimSHA(runGit(t, dir, "rev-parse", "HEAD"))
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("second\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "second")
	head = trimSHA(runGit(t, dir, "rev-parse", "HEAD"))
	return dir, base, head
}

func trimSHA(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' || s[i] == '\r' {
			return s[:i]
		}
	}
	return s
}

func TestEvidenceFromRealGitAndTestArtifacts(t *testing.T) {
	dir, base, head := newGitRepo(t)
	collected, err := evidence.Collect(evidence.CollectorConfig{
		RepoID: "repo", Dir: dir, BaseSHA: base, HeadSHA: head,
		TestCommands: []string{"true"}, Generator: "node:local",
	}, "bundle-1", "ticket-1", "attempt-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b := collected.Bundle
	if len(b.CommitEvidence) != 1 || b.CommitEvidence[0].ExitCode != 0 {
		t.Fatalf("commit evidence: %+v", b.CommitEvidence)
	}
	if b.CommitEvidence[0].Command != "git log "+base+".."+head {
		t.Fatalf("commit command: %s", b.CommitEvidence[0].Command)
	}
	if len(b.DiffEvidence) != 1 || b.DiffEvidence[0].ExitCode != 0 {
		t.Fatalf("diff evidence: %+v", b.DiffEvidence)
	}
	if len(b.TestEvidence) != 1 || b.TestEvidence[0].Status != "passed" {
		t.Fatalf("test evidence: %+v", b.TestEvidence)
	}
	if b.Integrity.BundleDigest == "" {
		t.Fatal("bundle digest missing")
	}
	for _, e := range b.CommitEvidence {
		digest, ok := b.Integrity.ArtifactDigests[e.OutputRef]
		if !ok || digest == "" {
			t.Fatalf("missing digest for %s", e.OutputRef)
		}
	}
}

func TestFailedTestAndDirtyWorkspaceAreFacts(t *testing.T) {
	dir, base, head := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	collected, err := evidence.Collect(evidence.CollectorConfig{
		RepoID: "repo", Dir: dir, BaseSHA: base, HeadSHA: head,
		TestCommands: []string{"false"}, Generator: "node:local",
	}, "bundle-2", "ticket-1", "attempt-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b := collected.Bundle
	if len(b.TestEvidence) != 1 || b.TestEvidence[0].Status != "failed" || b.TestEvidence[0].ExitCode == 0 {
		t.Fatalf("failed test must be recorded: %+v", b.TestEvidence)
	}
	foundDirty, foundTest := false, false
	for _, r := range b.RiskEvidence {
		if r.RiskID == "dirty_workspace" || (len(r.RiskID) > 15 && r.RiskID[:15] == "dirty_workspace") {
			foundDirty = true
		}
		if len(r.RiskID) >= 13 && r.RiskID[:13] == "test_failed_0" {
			foundTest = true
		}
	}
	if !foundDirty || !foundTest {
		t.Fatalf("risk evidence missing dirty=%v test=%v: %+v", foundDirty, foundTest, b.RiskEvidence)
	}
	if b.State != domain.BundleReady {
		t.Fatalf("bundle state: %s", b.State)
	}
}

func TestEvidenceDoesNotLeakModelKeys(t *testing.T) {
	dir, base, head := newGitRepo(t)
	t.Setenv("ANTHROPIC_API_KEY", "secret-should-not-appear")
	collected, err := evidence.Collect(evidence.CollectorConfig{
		RepoID: "repo", Dir: dir, BaseSHA: base, HeadSHA: head,
		TestCommands: []string{"true"}, Generator: "node:local",
	}, "bundle-3", "ticket-1", "attempt-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := jsonMarshal(&collected.Bundle)
	if contains(b, "secret-should-not-appear") || contains(b, "ANTHROPIC_API_KEY") {
		t.Fatal("bundle leaked model key")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}
