package adapter_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestCapabilitiesAndFakeAdapter(t *testing.T) {
	f := adapter.NewFake()
	if f.Name() != adapter.NameFake || f.Version() == "" {
		t.Fatalf("unexpected identity %q %q", f.Name(), f.Version())
	}
	caps := f.Capabilities()
	list := caps.List()
	want := []string{
		adapter.CapSessionStart, adapter.CapSessionSendPrompt, adapter.CapSessionPause,
		adapter.CapSessionResume, adapter.CapSessionStop, adapter.CapApprovalInterception,
	}
	if len(list) != len(want) {
		t.Fatalf("capabilities = %v, want %v", list, want)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Fatalf("capabilities[%d] = %q, want %q", i, list[i], want[i])
		}
	}
	for _, unsupported := range []string{adapter.CapFork, adapter.CapCheckpoint, adapter.CapProbe, "session.fork", "session.checkpoint", "agent.probe"} {
		if caps.Supports(unsupported) {
			t.Fatalf("capabilities must not support %q", unsupported)
		}
	}
	for _, supported := range []string{"session.start", "session.send_prompt", "session.pause", "session.resume", "session.stop", "approval.resolve"} {
		if !caps.Supports(supported) {
			t.Fatalf("capabilities should support %q", supported)
		}
	}

	start, err := f.StartSession(context.Background(), "ses_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if start.NativeSessionRef != "fake:ses_1" {
		t.Fatalf("native ref = %q", start.NativeSessionRef)
	}
}

func TestScenarioDefaultsAndParsing(t *testing.T) {
	sc, err := adapter.ParseScenario(nil)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Mode != adapter.ModeTool || sc.ToolCallID != "tool-1" || sc.ActionKind != "shell" || sc.ActionSummary != "Run demo action" {
		t.Fatalf("unexpected default scenario: %+v", sc)
	}
	sc, err = adapter.ParseScenario([]byte(`{"mode":"plain","assistant":"hello"}`))
	if err != nil || sc.Mode != adapter.ModePlain || sc.Assistant != "hello" {
		t.Fatalf("plain scenario: %+v err=%v", sc, err)
	}
	sc, err = adapter.ParseScenario([]byte(`{"mode":"block"}`))
	if err != nil || sc.ActionKind != "blocked" || sc.ActionSummary != "Blocked demo action" {
		t.Fatalf("block scenario: %+v err=%v", sc, err)
	}
	sc, err = adapter.ParseScenario([]byte(`{"mode":"tool","delay_ms":5,"tool_call_id":"t9","action_kind":"write","action_summary":"Write file"}`))
	if err != nil || sc.ToolCallID != "t9" || sc.ActionKind != "write" || sc.DelayMS != 5 {
		t.Fatalf("tool scenario: %+v err=%v", sc, err)
	}
	if _, err := adapter.ParseScenario([]byte(`{bad`)); err == nil {
		t.Fatal("expected invalid json error")
	}
	if _, err := adapter.ParseScenario([]byte(`{"mode":"unknown"}`)); err == nil {
		t.Fatal("expected invalid mode error")
	}
}

func TestFakeDeterministicPromptToolAndEffects(t *testing.T) {
	f := adapter.NewFake()
	ctx := context.Background()

	plainReq := adapter.PromptRequest{Text: "hi", Scenario: []byte(`{"mode":"plain","assistant":"done"}`)}
	r1, err := f.SendPrompt(ctx, plainReq)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := f.SendPrompt(ctx, plainReq)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Tool != nil || r1.AssistantText != "done" || r1.AssistantText != r2.AssistantText {
		t.Fatalf("plain result mismatch: %+v vs %+v", r1, r2)
	}

	toolReq := adapter.PromptRequest{Text: "run", Scenario: nil}
	t1, err := f.SendPrompt(ctx, toolReq)
	if err != nil {
		t.Fatal(err)
	}
	t2, err := f.SendPrompt(ctx, toolReq)
	if err != nil {
		t.Fatal(err)
	}
	if t1.Tool == nil || t1.Tool.ToolCallID != "tool-1" || t1.Tool.ActionKind != "shell" || t1.Tool.ActionSummary != "Run demo action" {
		t.Fatalf("unexpected tool request: %+v", t1)
	}
	if t1.Tool.ToolCallID != t2.Tool.ToolCallID || t1.Tool.ActionKind != t2.Tool.ActionKind ||
		t1.Tool.ActionSummary != t2.Tool.ActionSummary || len(t1.Tool.CanonicalAction) != len(t2.Tool.CanonicalAction) {
		t.Fatalf("tool request not deterministic: %+v vs %+v", t1.Tool, t2.Tool)
	}

	// Repeated tool request with the same scenario returns the same stable result.
	spec := domain.ToolSpec{
		SpaceID: "spc_1", NodeID: "node_1", SessionID: "ses_1", IncarnationID: "inc_1", Epoch: 2,
		ToolCallID: "tool-1", ActionKind: "shell", ActionSummary: "Run demo action",
	}
	ca1, err := f.CanonicalAction(spec)
	if err != nil {
		t.Fatal(err)
	}
	ca2, err := f.CanonicalAction(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(ca1) == 0 || !bytes.Equal(ca1, ca2) {
		t.Fatalf("canonical action not stable: %x vs %x", ca1, ca2)
	}
	changed := spec
	changed.ActionSummary = "Different"
	ca3, err := f.CanonicalAction(changed)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(ca1, ca3) {
		t.Fatal("canonical action must change when action summary changes")
	}
	if _, err := f.CanonicalAction(domain.ToolSpec{}); err == nil {
		t.Fatal("expected invalid payload for empty spec")
	}

	hash := domain.SHA256(ca1)
	exec := domain.ToolExecution{EffectKey: "exec_1", ToolCallID: "tool-1", InputHash: hash}
	e1, err := f.ExecuteTool(exec)
	if err != nil {
		t.Fatal(err)
	}
	e2, err := f.ExecuteTool(exec)
	if err != nil {
		t.Fatal(err)
	}
	if e1 != e2 || e1.Status != "completed" || e1.ResultCode != "ok" || e1.Output == "" {
		t.Fatalf("unstable tool result: %+v vs %+v", e1, e2)
	}
	if _, err := f.ExecuteTool(domain.ToolExecution{}); err == nil {
		t.Fatal("expected invalid payload for empty execution")
	}
}

func TestFakeDelayRespectsContext(t *testing.T) {
	f := adapter.NewFake()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := f.SendPrompt(ctx, adapter.PromptRequest{Text: "slow", Scenario: []byte(`{"mode":"plain","delay_ms":200}`)})
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}
