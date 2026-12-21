package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/lemonade-app/lemonade/internal/sshbootstrap"
)

type stubSSHFlow struct {
	mu          sync.Mutex
	initial     AddMachineView
	target      AddMachineView
	confirmed   AddMachineView
	diag        Diagnostics
	lastReq     SelectTargetRequest
	lastConfirm ConfirmPlanRequest
}

func (s *stubSSHFlow) Initial(context.Context) (AddMachineView, error) {
	return s.initial, nil
}
func (s *stubSSHFlow) SelectTarget(_ context.Context, req SelectTargetRequest) (AddMachineView, error) {
	s.mu.Lock()
	s.lastReq = req
	s.mu.Unlock()
	return s.target, nil
}
func (s *stubSSHFlow) ConfirmPlan(_ context.Context, req ConfirmPlanRequest) (AddMachineView, error) {
	s.mu.Lock()
	s.lastConfirm = req
	s.mu.Unlock()
	return s.confirmed, nil
}
func (s *stubSSHFlow) Cancel(context.Context) (AddMachineView, error)   { return s.initial, nil }
func (s *stubSSHFlow) Diagnostics(context.Context) (Diagnostics, error) { return s.diag, nil }

func newTestAppWithFlow(flow SSHFlow) *App {
	app := NewApp(nil, nil, nil, "", nil, AssetHandler())
	app.SetSSHFlow(flow)
	return app
}

func TestAddMachineHTTPAliasAndManualTarget(t *testing.T) {
	app := newTestAppWithFlow(&stubSSHFlow{
		initial: NewAddMachineView([]string{"alpha", "beta"}, nil),
		target: AddMachineView{
			Step: "confirm_plan", Title: "确认安装计划", ManualInput: true,
			Plan: &PlanView{
				ArtifactName: "lemonade-daemon", ArtifactVersion: "1.0.0",
				ArtifactSHA256: "abc123", ArtifactPlatform: "linux", ArtifactArch: "amd64",
				SignatureState: sshbootstrap.SignatureVerified, ExistingDaemonVersion: "0.9.0",
				RunUser: "alice", PlanDigest: "digest-1",
			},
			Status: statusText(StatusInProgress), DecisionCount: 2,
			NextAction: NextAction{ID: "confirm_plan", Kind: "confirm_plan", Label: "确认安装计划", Enabled: true},
		},
		confirmed: AddMachineView{
			Step: "done", Status: statusText(StatusSuccess), DecisionCount: 2,
			NextAction: NextAction{ID: "done", Kind: "done", Label: "完成", Enabled: true},
		},
	})
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/add-machine")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var initView AddMachineView
	if err := json.NewDecoder(resp.Body).Decode(&initView); err != nil {
		t.Fatal(err)
	}
	if strings.Join(initView.Machines, ",") != "alpha,beta" || !initView.ManualInput {
		t.Fatalf("initial = %+v", initView)
	}
	if initView.DecisionCount > 2 || initView.NewConcepts != 0 {
		t.Fatalf("decisions=%d new_concepts=%d", initView.DecisionCount, initView.NewConcepts)
	}

	// Manual user@host[:port] is accepted.
	body := bytes.NewBufferString(`{"target":"alice@example.internal:2222"}`)
	resp2, err := http.Post(srv.URL+"/api/add-machine/target", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var targetView AddMachineView
	if err := json.NewDecoder(resp2.Body).Decode(&targetView); err != nil {
		t.Fatal(err)
	}
	if targetView.Step != "confirm_plan" || targetView.Plan == nil || targetView.Plan.PlanDigest != "digest-1" {
		t.Fatalf("target view = %+v", targetView)
	}
	if targetView.Plan.ArtifactName != "lemonade-daemon" || targetView.Plan.ArtifactVersion != "1.0.0" ||
		targetView.Plan.ArtifactSHA256 != "abc123" || targetView.Plan.SignatureState != sshbootstrap.SignatureVerified ||
		targetView.Plan.ExistingDaemonVersion != "0.9.0" {
		t.Fatalf("plan binding fields missing = %+v", targetView.Plan)
	}

	// Confirm sends the plan digest.
	resp3, err := http.Post(srv.URL+"/api/add-machine/confirm", "application/json",
		bytes.NewBufferString(`{"plan_digest":"digest-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	var done AddMachineView
	if err := json.NewDecoder(resp3.Body).Decode(&done); err != nil {
		t.Fatal(err)
	}
	if done.Step != "done" {
		t.Fatalf("done = %+v", done)
	}
}

func TestAddMachineAliasFailureKeepsManualInput(t *testing.T) {
	view := NewAddMachineView(nil, &sshbootstrap.CanonicalError{Code: sshbootstrap.CodeConfigParseFailed})
	if view.AliasListError != sshbootstrap.CodeConfigParseFailed {
		t.Fatalf("alias error = %q", view.AliasListError)
	}
	if !view.ManualInput {
		t.Fatal("manual input must remain available")
	}
	if view.Error == nil || view.NextAction.ID == "" || !view.NextAction.Enabled {
		t.Fatalf("expected one primary next action: %+v", view.NextAction)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), `"code"`) {
		t.Fatalf("stable code leaked into ordinary view: %s", raw)
	}
}

func TestAddMachineViewsHaveNoInternalTermsOrProviderEntries(t *testing.T) {
	// Static UI assertions: default DOM and script have no internal vocabulary,
	// no Provider/API key entry, and diagnostics are collapsed by default.
	for _, p := range []string{
		"assets/index.html",
		"assets/app.js",
		"assets/app.css",
	} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		s := strings.ToLower(string(b))
		for _, banned := range []string{
			"enrollmentticket", "bootstrap_id", "worktree", "租约", "端点", "协议",
			"ticket", "provider", "api key", "api_key", "private_key", "node_id",
			"-----begin", "known_hosts", "model_key",
		} {
			if strings.Contains(s, banned) {
				t.Fatalf("%s contains banned term %q", p, banned)
			}
		}
	}
	html, err := os.ReadFile("assets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	idx := string(html)
	if !strings.Contains(idx, `<details id="diagnostics">`) || strings.Contains(idx, `<details id="diagnostics" open`) {
		t.Fatalf("diagnostics panel must be collapsed by default")
	}
	if strings.Contains(strings.ToLower(idx), "model") && strings.Contains(strings.ToLower(idx), "provider") {
		t.Fatal("provider entry must not exist")
	}

	// Every stable code yields one primary next action and user vocabulary.
	codes := []string{
		sshbootstrap.CodeConfigParseFailed, sshbootstrap.CodeSSHConnectFailed,
		sshbootstrap.CodeAuthFailed, sshbootstrap.CodeHostKeyUnknown,
		sshbootstrap.CodeHostKeyChanged, sshbootstrap.CodeUnsupportedOS,
		sshbootstrap.CodeMissingSudo, sshbootstrap.CodeNodeConflict,
		sshbootstrap.CodeArtifactSignatureInvalid, sshbootstrap.CodeArtifactChecksumMismatch,
		sshbootstrap.CodeNodeKeyMismatch, sshbootstrap.CodeServiceNotStarted,
		sshbootstrap.CodeRuntimePathUnreachable, sshbootstrap.CodeTicketReused,
		sshbootstrap.CodeTicketExpired, sshbootstrap.CodeTicketRevoked,
		sshbootstrap.CodeTicketSpaceMismatch, sshbootstrap.CodeTicketDeviceMismatch,
		sshbootstrap.CodeTicketOperatorMismatch, sshbootstrap.CodeTicketRegionMismatch,
		sshbootstrap.CodePermissionCeilingExceeded, sshbootstrap.CodeInsufficientRole,
	}
	seenActions := map[string]int{}
	for _, code := range codes {
		ev := FriendlyErrorFor(code)
		if ev.Code != code || ev.Title == "" || ev.WhatHappened == "" {
			t.Fatalf("incomplete error view for %s: %+v", code, ev)
		}
		if ev.NextAction.ID == "" || ev.NextAction.Kind == "" || ev.NextAction.Label == "" || !ev.NextAction.Enabled {
			t.Fatalf("next action missing for %s: %+v", code, ev.NextAction)
		}
		seenActions[ev.NextAction.Kind]++
		raw, _ := json.Marshal(ev)
		lower := strings.ToLower(string(raw))
		for _, banned := range []string{"enrollmentticket", "bootstrap_id", "worktree", "租约", "端点", "协议", "ticket", "provider", "api key", "api_key", "private_key", "node_id"} {
			if strings.Contains(lower, banned) {
				t.Fatalf("error view %s leaked %q: %s", code, banned, raw)
			}
		}
	}
	if len(seenActions) < 5 {
		t.Fatalf("expected distinct next-action kinds across codes, got %v", seenActions)
	}

	// Diagnostics are redacted: no hostname, username, key paths, known_hosts,
	// or ticket body.
	job := sshbootstrap.NewNodeBootstrap("boot-1", "space-1", "dev-1", "owner",
		sshbootstrap.Target{User: "alice", Host: "secret-host.internal", Port: 22})
	job.SetTicket(&sshbootstrap.EnrollmentTicket{TicketID: "tkt-1", Body: "TICKET-SECRET"})
	job.Result.ErrorCode = sshbootstrap.CodeHostKeyChanged
	diag := RedactedAddMachineDiagnostics(job)
	rawDiag, _ := json.Marshal(diag)
	for _, needle := range []string{"TICKET-SECRET", "tkt-1", "secret-host.internal", "alice", "known_hosts", ".ssh"} {
		if strings.Contains(string(rawDiag), needle) {
			t.Fatalf("diagnostics leaked %q: %s", needle, rawDiag)
		}
	}
}

func TestPlanViewDigestBindsArtifactAndExistingVersion(t *testing.T) {
	base := sshbootstrap.InstallPlan{
		ArtifactName: "lemonade-daemon", ArtifactVersion: "1.0.0",
		ArtifactSHA256: "abc", ArtifactPlatform: "linux", ArtifactArch: "amd64",
		SignatureState: sshbootstrap.SignatureVerified, ExistingDaemonVersion: "0.9.0",
	}
	v := PlanViewFrom(base)
	if v.PlanDigest == "" || v.PlanDigest != sshbootstrap.PlanDigest(base) {
		t.Fatalf("digest mismatch: %s", v.PlanDigest)
	}
	other := base
	other.ArtifactVersion = "1.0.1"
	if PlanViewFrom(other).PlanDigest == v.PlanDigest {
		t.Fatal("digest must change with artifact version")
	}
	other2 := base
	other2.ExistingDaemonVersion = "0.8.0"
	if PlanViewFrom(other2).PlanDigest == v.PlanDigest {
		t.Fatal("digest must change with existing daemon version")
	}
}

func TestSystemSSHFlowResolvesAliasAndManualTarget(t *testing.T) {
	// Exercise the desktop flow with an injected system-ssh stub: both an alias
	// and a manual user@host must resolve and probe read-only.
	runner := &stubRunner{handler: func(name string, args []string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-G" {
			return []byte("hostname example.internal\nuser alice\nport 22\n"), nil
		}
		return []byte("os=linux\narch=amd64\ndisk_free_kb=1000\nexisting_version=\nlogin_user=alice\n"), nil
	}}
	flow := &SystemSSHFlow{
		AliasesFn: func() ([]string, error) { return []string{"alpha"}, nil },
		Runner:    runner,
	}
	init, err := flow.Initial(context.Background())
	if err != nil || len(init.Machines) != 1 || init.Machines[0] != "alpha" {
		t.Fatalf("initial = %+v err=%v", init, err)
	}
	view, err := flow.SelectTarget(context.Background(), SelectTargetRequest{Alias: "alpha"})
	if err != nil || view.Step != "confirm_plan" || view.Plan == nil {
		t.Fatalf("alias view = %+v err=%v", view, err)
	}
	if !view.Plan.DiskOK || view.Plan.OS != "linux" || view.Plan.RunUser != "alice" {
		t.Fatalf("plan = %+v", view.Plan)
	}
	manual, err := flow.SelectTarget(context.Background(), SelectTargetRequest{Target: "bob@other.internal:2200"})
	if err != nil || manual.Step != "confirm_plan" {
		t.Fatalf("manual view = %+v err=%v", manual, err)
	}
	if view.Plan.PlanDigest != sshbootstrap.PlanDigest(sshbootstrap.InstallPlan{
		ArtifactName: view.Plan.ArtifactName, ArtifactVersion: view.Plan.ArtifactVersion,
		ArtifactSHA256: view.Plan.ArtifactSHA256, ArtifactPlatform: view.Plan.ArtifactPlatform,
		ArtifactArch: view.Plan.ArtifactArch, SignatureState: view.Plan.SignatureState,
		ExistingDaemonVersion: view.Plan.ExistingDaemonVersion,
	}) {
		t.Fatal("plan digest not computed")
	}
	// Confirmation binds the displayed digest.
	bad, err := flow.ConfirmPlan(context.Background(), ConfirmPlanRequest{PlanDigest: "wrong"})
	if err != nil || bad.Error == nil || bad.Error.Code != sshbootstrap.CodeArtifactSignatureInvalid {
		t.Fatalf("bad confirm = %+v err=%v", bad, err)
	}
}

type stubRunner struct {
	handler func(name string, args []string) ([]byte, error)
}

func (r *stubRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	return r.handler(name, args)
}
