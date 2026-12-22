package adapter

import (
	"context"
	"encoding/hex"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// Fake is a pure, in-memory, deterministic adapter. It holds no state and
// never touches a database, event log or runtime package.
type Fake struct{}

func NewFake() *Fake { return &Fake{} }

var _ Adapter = (*Fake)(nil)
var _ domain.ToolPort = (*Fake)(nil)

func (f *Fake) Name() string               { return NameFake }
func (f *Fake) Version() string            { return VersionFake }
func (f *Fake) Capabilities() Capabilities { return DefaultCapabilities() }

func (f *Fake) StartSession(ctx context.Context, sessionID string, scenario []byte) (StartResult, error) {
	if err := ctx.Err(); err != nil {
		return StartResult{}, err
	}
	if _, err := ParseScenario(scenario); err != nil {
		return StartResult{}, err
	}
	return StartResult{
		NativeSessionRef: "fake:" + sessionID,
		Capabilities:     DefaultCapabilities(),
	}, nil
}

func (f *Fake) SendPrompt(ctx context.Context, req PromptRequest) (PromptResult, error) {
	sc, err := ParseScenario(req.Scenario)
	if err != nil {
		return PromptResult{}, err
	}
	if sc.DelayMS > 0 {
		timer := time.NewTimer(time.Duration(sc.DelayMS) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return PromptResult{}, ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return PromptResult{}, err
	}
	if sc.Mode == ModePlain {
		text := sc.Assistant
		if text == "fake-assistant" {
			text = "fake-assistant:" + req.Text
		}
		return PromptResult{AssistantText: text}, nil
	}
	return PromptResult{Tool: &ToolRequest{
		ToolCallID:    sc.ToolCallID,
		ActionKind:    sc.ActionKind,
		ActionSummary: sc.ActionSummary,
	}}, nil
}

func (f *Fake) Pause(ctx context.Context, sessionID string) error {
	return ctx.Err()
}

func (f *Fake) Resume(ctx context.Context, sessionID string, newIncarnation bool) error {
	return ctx.Err()
}

func (f *Fake) Stop(ctx context.Context, sessionID string) error {
	return ctx.Err()
}

// CanonicalAction returns stable canonical bytes for a tool request. The
// runtime stores these bytes with the approval request and re-derives them
// before execution to detect tampering or input changes.
func (f *Fake) CanonicalAction(spec domain.ToolSpec) ([]byte, error) {
	if spec.ToolCallID == "" || spec.ActionKind == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	b, err := domain.Encode(domain.StructValue(
		domain.F(1, domain.TextValue("fake.tool-action.v1")),
		domain.F(2, domain.TextValue(spec.ToolCallID)),
		domain.F(3, domain.TextValue(spec.ActionKind)),
		domain.F(4, domain.TextValue(spec.ActionSummary)),
	))
	if err != nil {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	return b, nil
}

// ExecuteTool returns a stable result for the execution's effect key. It is a
// pure function and never writes an effect ledger; the runtime records the
// effect transactionally keyed by execution_id.
func (f *Fake) ExecuteTool(exec domain.ToolExecution) (domain.ToolResult, error) {
	if exec.EffectKey == "" || exec.ToolCallID == "" || len(exec.InputHash) == 0 {
		return domain.ToolResult{}, domain.Err(domain.CodeInvalidPayload)
	}
	h := exec.InputHash
	if len(h) > 8 {
		h = h[:8]
	}
	return domain.ToolResult{
		Status:     "completed",
		ResultCode: "ok",
		Output:     "fake-effect:" + exec.ToolCallID + ":" + hex.EncodeToString(h),
	}, nil
}

// Descriptor makes the built-in fake driver's test-only status explicit. It
// must never appear in production discovery or replace a real Driver.
func (f *Fake) Descriptor() DriverDescriptor {
	caps := DefaultCapabilities()
	return DriverDescriptor{
		DriverID: DriverIDFake, AgentName: NameFake,
		Protocol: "in-memory", ProtocolVersions: []string{"1"},
		StaticCapabilities: caps, StaticCapabilityIDs: caps.List(),
		SupportedEntryKinds: []string{
			ObservedKindMessageUser, ObservedKindMessageAssistant,
			ObservedKindToolCall, ObservedKindToolResult, ObservedKindApprovalSettled,
		},
		ProbeMethod: "test_only", ControlMode: ControlManaged, TestOnly: true,
		Restrictions: []string{"test_only", "never_in_production"},
	}
}
