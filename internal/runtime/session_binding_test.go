package runtime_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

func newManagedBindingHarness(t *testing.T, adapters map[string]adapter.Adapter, tweak func(*runtime.Config)) (*harness, string) {
	t.Helper()
	wsRoot := filepath.Join(t.TempDir(), "workspaces")
	if err := os.MkdirAll(wsRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	h := newHarnessWith(t, func(hh *harness, cfg *runtime.Config) {
		cfg.WorkspaceRoot = wsRoot
		cfg.Adapters = adapters
		if tweak != nil {
			tweak(cfg)
		}
	})
	return h, wsRoot
}

func startManagedWithCommand(t *testing.T, h *harness, adapterName string, scenario []byte) (*runtime.CommandResult, string) {
	t.Helper()
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: adapterName, Scenario: scenario})
	env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	res := h.mustSubmit(env)
	if res.Status == domain.CommandCompleted && res.Outcome == domain.OutcomeCompleted {
		return res, env.CommandID
	}
	if res.Status != domain.CommandAccepted {
		t.Fatalf("managed session.start status=%s reason=%s, want accepted", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("managed session.start terminal=%+v", term)
	}
	return term, env.CommandID
}

func readSessionConfig(t *testing.T, h *harness, sessionID string) map[string]any {
	t.Helper()
	db, err := sql.Open("sqlite", h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw []byte
	if err := db.QueryRow(`SELECT adapter_config FROM sessions WHERE session_id=?`, sessionID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var eff map[string]any
	if err := json.Unmarshal(raw, &eff); err != nil {
		t.Fatal(err)
	}
	return eff
}

func TestSessionModeBindingAllocatesIsolatedSandboxAndCleansUp(t *testing.T) {
	ad := newManagedAdapter("managed", managedAllCaps())
	var gotScenario []byte
	ad.startFn = func(ctx context.Context, sessionID string, scenario []byte) (adapter.StartResult, error) {
		gotScenario = append([]byte(nil), scenario...)
		return adapter.StartResult{NativeSessionRef: "managed:" + sessionID, Capabilities: ad.caps, ModelLabel: "model-managed"}, nil
	}
	h, wsRoot := newManagedBindingHarness(t, map[string]adapter.Adapter{"managed": ad}, nil)
	scenario := []byte(`{"lemonade_workspace":{"mode":"session","sandbox":"workspace-write","approval_policy":"never"},"model":"model-x"}`)
	term, cmdID := startManagedWithCommand(t, h, "managed", scenario)
	dir := filepath.Join(wsRoot, "sessions", h.spaceID, cmdID)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("session sandbox missing at %s: %v", dir, err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("session sandbox perm=%o, want 700", info.Mode().Perm())
	}
	eff := readSessionConfig(t, h, term.SessionID)
	if eff["cwd"] != dir || eff["sandbox"] != "workspace-write" || eff["approval_policy"] != "never" || eff["model"] != "model-x" {
		t.Fatalf("effective session scenario=%v (dir=%s)", eff, dir)
	}
	var passed map[string]any
	if err := json.Unmarshal(gotScenario, &passed); err != nil {
		t.Fatal(err)
	}
	if passed["cwd"] != dir || passed["approval_policy"] != "never" || passed["sandbox"] != "workspace-write" {
		t.Fatalf("adapter scenario=%v", passed)
	}
	stopRes := h.stop(term.SessionID, "user")
	if stopRes.Status != domain.CommandAccepted && stopRes.Status != domain.CommandCompleted {
		t.Fatalf("stop status=%s reason=%s", stopRes.Status, stopRes.ReasonCode)
	}
	h.waitIdle()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("empty session sandbox should be removed after stop, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(wsRoot, "sessions", h.spaceID)); !os.IsNotExist(err) {
		t.Fatalf("empty per-space parent should be removed, err=%v", err)
	}

	// Non-empty sandbox is retained.
	term2, cmdID2 := startManagedWithCommand(t, h, "managed", []byte(`{"lemonade_workspace":{"mode":"session"}}`))
	dir2 := filepath.Join(wsRoot, "sessions", h.spaceID, cmdID2)
	eff2 := readSessionConfig(t, h, term2.SessionID)
	if eff2["sandbox"] != "workspace-write" || eff2["approval_policy"] != "on-request" {
		t.Fatalf("default session scenario=%v", eff2)
	}
	if err := os.WriteFile(filepath.Join(dir2, "keep.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.stop(term2.SessionID, "user")
	h.waitIdle()
	if _, err := os.Stat(dir2); err != nil {
		t.Fatalf("non-empty session sandbox should be retained: %v", err)
	}

	// danger-full-access is a valid enum value.
	term3 := startManaged(t, h, "managed", []byte(`{"lemonade_workspace":{"mode":"session","sandbox":"danger-full-access","approval_policy":"never"}}`))
	eff3 := readSessionConfig(t, h, term3.SessionID)
	if eff3["sandbox"] != "danger-full-access" || eff3["approval_policy"] != "never" {
		t.Fatalf("danger session scenario=%v", eff3)
	}
}

func TestSessionModeBindingRejectsInvalidInputs(t *testing.T) {
	ad := newManagedAdapter("managed", managedAllCaps())
	h, _ := newManagedBindingHarness(t, map[string]adapter.Adapter{"managed": ad}, nil)
	cases := []struct {
		name     string
		scenario string
		code     string
	}{
		{"caller cwd", `{"lemonade_workspace":{"mode":"session"},"cwd":"/tmp"}`, domain.CodeInvalidPayload},
		{"unknown binding field", `{"lemonade_workspace":{"mode":"session","extra":true}}`, domain.CodeInvalidPayload},
		{"invalid sandbox", `{"lemonade_workspace":{"mode":"session","sandbox":"full"}}`, domain.CodeInvalidPayload},
		{"invalid approval policy", `{"lemonade_workspace":{"mode":"session","approval_policy":"always"}}`, domain.CodeInvalidPayload},
		{"wrong mode value", `{"lemonade_workspace":{"mode":"session"}}`, ""},
	}
	for _, tc := range cases {
		if tc.code == "" {
			continue
		}
		payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "managed", Scenario: []byte(tc.scenario)})
		env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
		res := h.mustSubmit(env)
		if res.Status != domain.CommandRejected || res.ReasonCode != tc.code {
			t.Fatalf("%s: status=%s reason=%s, want rejected/%s", tc.name, res.Status, res.ReasonCode, tc.code)
		}
	}
	// No sandbox directory should have been left behind by rejected commands.
	entries, err := os.ReadDir(filepath.Join(h.cfg.WorkspaceRoot, "sessions"))
	if err == nil && len(entries) > 0 {
		t.Fatalf("rejected session commands created sandbox dirs: %v", entries)
	}
}

func TestSessionModeBindingRejectsMissingOrSymlinkedWorkspaceRoot(t *testing.T) {
	ad := newManagedAdapter("managed", managedAllCaps())
	// Relative workspace root is rejected before the node opens; a missing root
	// is filled by node config with an absolute per-node directory.
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "managed", Scenario: []byte(`{"lemonade_workspace":{"mode":"session"}}`)})
	if _, err := runtime.Open(context.Background(), runtime.Config{
		DataDir: filepath.Join(t.TempDir(), "node"), NodeID: "node_rel", SpaceID: "spc_1",
		WorkspaceRoot: "relative-workspaces",
	}); err == nil {
		t.Fatalf("relative workspace root must be rejected")
	}
	_ = os.RemoveAll("relative-workspaces")

	// Symlinked workspace root is rejected for session/observed bindings.
	realRoot := filepath.Join(t.TempDir(), "real-workspaces")
	if err := os.MkdirAll(realRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias-workspaces")
	if err := os.Symlink(realRoot, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	hSym := newHarnessWith(t, func(hh *harness, cfg *runtime.Config) {
		cfg.WorkspaceRoot = alias
		cfg.Adapters = map[string]adapter.Adapter{"managed": ad}
	})
	envSym := hSym.newCommand(hSym.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	hSym.mustReject(envSym, domain.CodeInvalidState)

	// Regular file at workspace root is rejected before the node opens.
	fileRoot := filepath.Join(t.TempDir(), "workspace-file")
	if err := os.WriteFile(fileRoot, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Open(context.Background(), runtime.Config{
		DataDir: filepath.Join(t.TempDir(), "node"), NodeID: "node_file", SpaceID: "spc_1",
		WorkspaceRoot: fileRoot,
	}); err == nil {
		t.Fatalf("file workspace root must be rejected")
	}
}

func TestObservedModeBindingOnRestoreUsesIsolatedSandbox(t *testing.T) {
	ad := newManagedAdapter("managed", managedAllCaps())
	var restoreScenario []byte
	ad.restoreFn = func(ctx context.Context, sessionID, observedNativeID string, scenario []byte) (adapter.StartResult, error) {
		restoreScenario = append([]byte(nil), scenario...)
		return adapter.StartResult{NativeSessionRef: "managed:" + observedNativeID, Capabilities: ad.caps, ModelLabel: "restored-model"}, nil
	}
	h, wsRoot := newManagedBindingHarness(t, map[string]adapter.Adapter{"managed": ad}, nil)
	payload := domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{
		Adapter: "managed", NativeSessionID: "obs-99",
		Scenario: []byte(`{"lemonade_workspace":{"mode":"observed","sandbox":"read-only","approval_policy":"on-request"}}`),
	})
	env := h.newCommand(h.owner, domain.CommandTypeSessionRestore, "", "", domain.CommandPreconditions{}, payload)
	res := h.mustSubmit(env)
	if res.Status != domain.CommandAccepted {
		t.Fatalf("restore status=%s reason=%s, want accepted", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.SessionID == "" {
		t.Fatalf("restore terminal=%+v", term)
	}
	dir := filepath.Join(wsRoot, "sessions", h.spaceID, env.CommandID)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("observed sandbox missing at %s: %v", dir, err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("observed sandbox perm=%o, want 700", info.Mode().Perm())
	}
	eff := readSessionConfig(t, h, term.SessionID)
	if eff["cwd"] != dir || eff["sandbox"] != "read-only" || eff["approval_policy"] != "on-request" {
		t.Fatalf("effective observed scenario=%v (dir=%s)", eff, dir)
	}
	var passed map[string]any
	if err := json.Unmarshal(restoreScenario, &passed); err != nil {
		t.Fatal(err)
	}
	if passed["cwd"] != dir {
		t.Fatalf("adapter restore scenario cwd=%v, want %s", passed["cwd"], dir)
	}
	if passed["cwd"] == "/tmp" {
		t.Fatalf("restore must not reuse caller cwd")
	}
	stopRes := h.stop(term.SessionID, "user")
	if stopRes.Status != domain.CommandAccepted && stopRes.Status != domain.CommandCompleted {
		t.Fatalf("stop status=%s reason=%s", stopRes.Status, stopRes.ReasonCode)
	}
	h.waitIdle()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("empty observed sandbox should be removed after stop, err=%v", err)
	}

	// Rejected restore scenarios never reach the adapter.
	for _, tc := range []struct {
		name     string
		scenario string
		code     string
	}{
		{"caller cwd", `{"lemonade_workspace":{"mode":"observed"},"cwd":"/tmp"}`, domain.CodeInvalidPayload},
		{"unknown field", `{"lemonade_workspace":{"mode":"observed","extra":1}}`, domain.CodeInvalidPayload},
		{"invalid sandbox", `{"lemonade_workspace":{"mode":"observed","sandbox":"nope"}}`, domain.CodeInvalidPayload},
		{"invalid approval", `{"lemonade_workspace":{"mode":"observed","approval_policy":"nope"}}`, domain.CodeInvalidPayload},
	} {
		badPayload := domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{
			Adapter: "managed", NativeSessionID: "obs-100", Scenario: []byte(tc.scenario),
		})
		badEnv := h.newCommand(h.owner, domain.CommandTypeSessionRestore, "", "", domain.CommandPreconditions{}, badPayload)
		badRes := h.mustSubmit(badEnv)
		if badRes.Status != domain.CommandRejected || badRes.ReasonCode != tc.code {
			t.Fatalf("%s: status=%s reason=%s, want rejected/%s", tc.name, badRes.Status, badRes.ReasonCode, tc.code)
		}
	}
	// Raw restore scenario without lemonade_workspace passes through unchanged.
	rawPayload := domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{
		Adapter: "managed", NativeSessionID: "obs-raw", Scenario: []byte(`{"cwd":"/tmp"}`),
	})
	rawEnv := h.newCommand(h.owner, domain.CommandTypeSessionRestore, "", "", domain.CommandPreconditions{}, rawPayload)
	rawRes := h.mustSubmit(rawEnv)
	if rawRes.Status != domain.CommandAccepted {
		t.Fatalf("raw restore status=%s reason=%s, want accepted", rawRes.Status, rawRes.ReasonCode)
	}
	h.waitIdle()
	rawTerm := h.commandResult(rawEnv.CommandID)
	if rawTerm.Status != domain.CommandCompleted {
		t.Fatalf("raw restore terminal=%+v", rawTerm)
	}
	rawEff := readSessionConfig(t, h, rawTerm.SessionID)
	if rawEff["cwd"] != "/tmp" {
		t.Fatalf("raw restore scenario must pass through unchanged: %v", rawEff)
	}
}
