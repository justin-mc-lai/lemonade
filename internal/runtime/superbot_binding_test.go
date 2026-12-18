package runtime_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

func newBindingHarness(t *testing.T) (*harness, string) {
	t.Helper()
	wsRoot := filepath.Join(t.TempDir(), "workspaces")
	if err := os.MkdirAll(wsRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	h := newHarnessWith(t, func(hh *harness, cfg *runtime.Config) {
		cfg.WorkspaceRoot = wsRoot
	})
	return h, wsRoot
}

func TestSuperbotDraftSandboxBindingAndCleanup(t *testing.T) {
	h, wsRoot := newBindingHarness(t)
	scenario, _ := json.Marshal(map[string]any{
		"lemonade_workspace": map[string]any{"mode": "draft", "goal_id": "goal_bind_1", "draft_run_seq": 1},
		"sandbox":            "workspace-write",
	})
	sid, _ := h.startSession(scenario)
	dir := filepath.Join(wsRoot, "drafts", h.spaceID, "goal_bind_1", "1")
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("draft dir missing: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("draft dir perm=%o", info.Mode().Perm())
	}
	db, err := sql.Open("sqlite", h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var cfgRaw []byte
	if err := db.QueryRow(`SELECT adapter_config FROM sessions WHERE session_id=?`, sid).Scan(&cfgRaw); err != nil {
		t.Fatal(err)
	}
	var eff map[string]any
	if err := json.Unmarshal(cfgRaw, &eff); err != nil {
		t.Fatal(err)
	}
	if eff["cwd"] != dir || eff["sandbox"] != "read-only" || eff["approval_policy"] != "on-request" {
		t.Fatalf("effective scenario=%v", eff)
	}
	stopRes := h.stop(sid, "draft_turn_done")
	h.waitIdle()
	if stopRes.Status != domain.CommandCompleted && stopRes.Status != domain.CommandAccepted {
		t.Fatalf("stop status=%s", stopRes.Status)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("empty draft dir should be removed, err=%v", err)
	}

	// Non-empty sandbox is retained on stop.
	scenario2, _ := json.Marshal(map[string]any{
		"lemonade_workspace": map[string]any{"mode": "draft", "goal_id": "goal_bind_2", "draft_run_seq": 1},
	})
	sid2, _ := h.startSession(scenario2)
	dir2 := filepath.Join(wsRoot, "drafts", h.spaceID, "goal_bind_2", "1")
	if err := os.WriteFile(filepath.Join(dir2, "note.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.stop(sid2, "draft_turn_done")
	h.waitIdle()
	if _, err := os.Stat(dir2); err != nil {
		t.Fatalf("non-empty draft dir should be retained: %v", err)
	}

	// Caller cwd is rejected for bound scenarios.
	bad, _ := json.Marshal(map[string]any{
		"lemonade_workspace": map[string]any{"mode": "draft", "goal_id": "goal_bind_3", "draft_run_seq": 1},
		"cwd":                "/tmp",
	})
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: bad})
	env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	h.mustReject(env, domain.CodeInvalidPayload)

	// Unknown binding field is rejected.
	bad2 := []byte(`{"lemonade_workspace":{"mode":"draft","goal_id":"goal_bind_4","draft_run_seq":1,"extra":true}}`)
	payload2 := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: bad2})
	env2 := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload2)
	h.mustReject(env2, domain.CodeInvalidPayload)
}

func TestSuperbotAttemptBindingRequiresResolvedWorktree(t *testing.T) {
	h, wsRoot := newBindingHarness(t)
	missing := []byte(`{"lemonade_workspace":{"mode":"attempt","spec_id":"spec_missing","attempt_id":"att_missing","repo_id":"repo_a"}}`)
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: missing})
	env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	h.mustReject(env, domain.CodeInvalidState)

	// Seed a resolved workspace and ready worktree under the workspace root.
	wtDir := filepath.Join(wsRoot, "worktrees", "wt_a")
	if err := os.MkdirAll(wtDir, 0o700); err != nil {
		t.Fatal(err)
	}
	resolved := domain.ResolvedWorkspace{
		SpecID: "spec_ok", AttemptID: "att_ok", SpaceShort: workspaceSpaceShortForTest(h.spaceID),
		Prefixes: map[string][]string{"repo_a": {"src"}},
		Worktrees: []domain.Worktree{{
			WorktreeID: "wt_ok", RepositoryID: "repo_a", AttemptID: "att_ok",
			BaseSHA: "0123456789abcdef0123456789abcdef01234567", HeadSHA: "0123456789abcdef0123456789abcdef01234567",
			TreeSHA: "89abcdef0123456789abcdef0123456789abcdef", Branch: "lemonade/test/repo_a/att_ok",
			Path: wtDir, Status: domain.WorktreeStatusReady, Clean: true,
		}},
	}
	encoded, err := domain.EncodeResolvedWorkspace(resolved)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domain.DecodeResolvedWorkspace(encoded); err != nil {
		t.Fatalf("decode seed: %v", err)
	}
	db, err := sql.Open("sqlite", h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UnixMilli()
	if _, err := db.Exec(`INSERT INTO workspace_resolutions(spec_id, attempt_id, space_short, encoded, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
		"spec_ok", "att_ok", workspaceSpaceShortForTest(h.spaceID), encoded, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO worktrees(worktree_id, spec_id, repo_id, attempt_id, base_sha, head_sha, tree_sha, branch, path, status, clean, conflict, cleaned, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, "wt_ok", "spec_ok", "repo_a", "att_ok", "0123456789abcdef0123456789abcdef01234567", "0123456789abcdef0123456789abcdef01234567", "0123456789abcdef0123456789abcdef01234567", "branch", wtDir, domain.WorktreeStatusReady, 1, 0, 0, now, now); err != nil {
		t.Fatal(err)
	}
	scenario, _ := json.Marshal(map[string]any{
		"lemonade_workspace": map[string]any{"mode": "attempt", "spec_id": "spec_ok", "attempt_id": "att_ok", "repo_id": "repo_a"},
	})
	sid, _ := h.startSession(scenario)
	var cfgRaw []byte
	if err := db.QueryRow(`SELECT adapter_config FROM sessions WHERE session_id=?`, sid).Scan(&cfgRaw); err != nil {
		t.Fatal(err)
	}
	var eff map[string]any
	_ = json.Unmarshal(cfgRaw, &eff)
	if eff["cwd"] != wtDir || eff["sandbox"] != "workspace-write" {
		t.Fatalf("attempt effective scenario=%v", eff)
	}
}

func workspaceSpaceShortForTest(spaceID string) string { return spaceID }

func TestSuperbotAttemptBindingAcceptsSymlinkedWorkspaceRoot(t *testing.T) {
	realRoot := filepath.Join(t.TempDir(), "real-workspaces")
	wsRoot := filepath.Join(realRoot, "worktrees", "space", "repo_a", "att_sym")
	if err := os.MkdirAll(wsRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias-workspaces")
	if err := os.Symlink(realRoot, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	h := newHarnessWith(t, func(hh *harness, cfg *runtime.Config) {
		cfg.WorkspaceRoot = alias
	})
	resolved := domain.ResolvedWorkspace{
		SpecID: "spec_sym", AttemptID: "att_sym", SpaceShort: workspaceSpaceShortForTest(h.spaceID),
		Prefixes: map[string][]string{"repo_a": {"src"}},
		Worktrees: []domain.Worktree{{
			WorktreeID: "wt_sym", RepositoryID: "repo_a", AttemptID: "att_sym",
			BaseSHA: "0123456789abcdef0123456789abcdef01234567", HeadSHA: "0123456789abcdef0123456789abcdef01234567",
			TreeSHA: "89abcdef0123456789abcdef0123456789abcdef", Branch: "lemonade/test/repo_a/att_sym",
			Path: wsRoot, Status: domain.WorktreeStatusReady, Clean: true,
		}},
	}
	encoded, err := domain.EncodeResolvedWorkspace(resolved)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UnixMilli()
	if _, err := db.Exec(`INSERT INTO workspace_resolutions(spec_id, attempt_id, space_short, encoded, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
		"spec_sym", "att_sym", workspaceSpaceShortForTest(h.spaceID), encoded, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO worktrees(worktree_id, spec_id, repo_id, attempt_id, base_sha, head_sha, tree_sha, branch, path, status, clean, conflict, cleaned, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, "wt_sym", "spec_sym", "repo_a", "att_sym", "0123456789abcdef0123456789abcdef01234567", "0123456789abcdef0123456789abcdef01234567", "0123456789abcdef0123456789abcdef01234567", "branch", wsRoot, domain.WorktreeStatusReady, 1, 0, 0, now, now); err != nil {
		t.Fatal(err)
	}
	scenario, _ := json.Marshal(map[string]any{
		"lemonade_workspace": map[string]any{"mode": "attempt", "spec_id": "spec_sym", "attempt_id": "att_sym", "repo_id": "repo_a"},
	})
	sid, _ := h.startSession(scenario)
	if sid == "" {
		t.Fatal("expected session start under symlinked workspace root")
	}
}
