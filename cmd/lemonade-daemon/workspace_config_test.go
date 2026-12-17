package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func codeOf(t *testing.T, err error) string {
	t.Helper()
	e, ok := domain.AsError(err)
	if !ok {
		t.Fatalf("expected domain error, got %v", err)
	}
	return e.Code
}

func TestBuildWorkspaceAssemblyDefaults(t *testing.T) {
	dataDir := t.TempDir()
	a, err := buildWorkspaceAssembly("", "git", "", nil, nil, dataDir, "node_1")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dataDir, "workspaces", "node_1")
	if a.WorkspaceRoot != want {
		t.Fatalf("workspace root = %q, want %q", a.WorkspaceRoot, want)
	}
	if a.GitPath != "git" {
		t.Fatalf("git path = %q, want git", a.GitPath)
	}
	if !filepath.IsAbs(a.WorkspaceRoot) {
		t.Fatal("default root must be absolute")
	}
}

func TestBuildWorkspaceAssemblyRejectsUnsafeInput(t *testing.T) {
	dataDir := t.TempDir()
	if _, err := buildWorkspaceAssembly("relative/path", "git", "", nil, nil, dataDir, "n"); codeOf(t, err) != domain.CodeUnsafeWorkspacePath {
		t.Fatal("relative workspace root accepted")
	}
	if _, err := buildWorkspaceAssembly("", "git", "", []string{"repo=/outside/path"}, nil, dataDir, "n"); codeOf(t, err) != domain.CodeUnsafeWorkspacePath {
		t.Fatal("out-of-root repo source accepted")
	}
	if _, err := buildWorkspaceAssembly("", "git", "", nil, []string{"relative/checkout"}, dataDir, "n"); codeOf(t, err) != domain.CodeUnsafeWorkspacePath {
		t.Fatal("relative user checkout accepted")
	}
	if _, err := buildWorkspaceAssembly("", "git", "", []string{"bad-flag"}, nil, dataDir, "n"); codeOf(t, err) != domain.CodeInvalidPayload {
		t.Fatal("malformed repo source accepted")
	}
}

func TestBuildWorkspaceAssemblyRepoSourceAndCheckout(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, "workspaces", "node_1")
	src := filepath.Join(root, "repos", "repo_a")
	a, err := buildWorkspaceAssembly(root, "git", "", []string{"repo_a=" + src}, []string{"/Users/shared/checkout"}, dataDir, "node_1")
	if err != nil {
		t.Fatal(err)
	}
	got := a.RepoSources["repo_a"]
	if got.RepoID != "repo_a" || got.Path != src {
		t.Fatalf("repo source = %+v", got)
	}
	if len(a.UserCheckoutPaths) != 1 || a.UserCheckoutPaths[0] != "/Users/shared/checkout" {
		t.Fatalf("user checkouts = %v", a.UserCheckoutPaths)
	}
}

func TestLoadWorkspaceConfigFile(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "workspace.json")
	content := `{"workspace_root":"/tmp/ws","git_bin":"/usr/bin/git","repo_sources":[{"repo_id":"repo_a","path":"/tmp/ws/repo_a"}],"user_checkout_paths":["/Users/main"]}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadWorkspaceConfigFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WorkspaceRoot != "/tmp/ws" || cfg.GitBin != "/usr/bin/git" || len(cfg.RepoSources) != 1 || len(cfg.UserCheckoutPaths) != 1 {
		t.Fatalf("config = %+v", cfg)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"unknown":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadWorkspaceConfigFile(cfgPath); codeOf(t, err) != domain.CodeInvalidPayload {
		t.Fatal("unknown config field accepted")
	}
}
