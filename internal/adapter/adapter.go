package adapter

import (
	"context"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	NameFake    = "fake"
	VersionFake = "1.0.0"

	CapSessionStart         = "session.start"
	CapSessionSendPrompt    = "session.send_prompt"
	CapSessionPause         = "session.pause"
	CapSessionResume        = "session.resume"
	CapSessionStop          = "session.stop"
	CapApprovalInterception = "approval.intercept"

	CapFork       = "fork"
	CapCheckpoint = "checkpoint"
	CapProbe      = "probe"
)

// Capabilities describes what an adapter can actually do. Callers must not
// infer capabilities from an adapter or agent name.
type Capabilities struct {
	SessionStart         bool
	SendPrompt           bool
	Pause                bool
	Resume               bool
	Stop                 bool
	ApprovalInterception bool
	Fork                 bool
	Checkpoint           bool
	Probe                bool
}

// DefaultCapabilities is the fake adapter's declared capability set: the
// minimal session command catalog plus approval interception. fork,
// checkpoint and probe are deliberately not declared.
func DefaultCapabilities() Capabilities {
	return Capabilities{
		SessionStart:         true,
		SendPrompt:           true,
		Pause:                true,
		Resume:               true,
		Stop:                 true,
		ApprovalInterception: true,
	}
}

func (c Capabilities) List() []string {
	var out []string
	if c.SessionStart {
		out = append(out, CapSessionStart)
	}
	if c.SendPrompt {
		out = append(out, CapSessionSendPrompt)
	}
	if c.Pause {
		out = append(out, CapSessionPause)
	}
	if c.Resume {
		out = append(out, CapSessionResume)
	}
	if c.Stop {
		out = append(out, CapSessionStop)
	}
	if c.ApprovalInterception {
		out = append(out, CapApprovalInterception)
	}
	if c.Fork {
		out = append(out, CapFork)
	}
	if c.Checkpoint {
		out = append(out, CapCheckpoint)
	}
	if c.Probe {
		out = append(out, CapProbe)
	}
	return out
}

// Supports reports whether the capability set covers commandType.
func (c Capabilities) Supports(commandType string) bool {
	switch commandType {
	case CapSessionStart:
		return c.SessionStart
	case CapSessionSendPrompt:
		return c.SendPrompt
	case CapSessionPause:
		return c.Pause
	case CapSessionResume:
		return c.Resume
	case CapSessionStop:
		return c.Stop
	case "approval.resolve":
		return c.ApprovalInterception
	default:
		return false
	}
}

// Scenario is the adapter-private configuration passed in session.start
// payload bytes. It is not part of the domain model.
type Scenario struct {
	Mode          string `json:"mode"`
	DelayMS       int    `json:"delay_ms"`
	ToolCallID    string `json:"tool_call_id"`
	ActionKind    string `json:"action_kind"`
	ActionSummary string `json:"action_summary"`
	Assistant     string `json:"assistant"`
}

const (
	ModePlain = "plain"
	ModeTool  = "tool"
	ModeBlock = "block"
)

// ParseScenario parses scenario JSON and applies deterministic defaults.
// Empty input selects the default "tool" mode.
func ParseScenario(raw []byte) (Scenario, error) {
	var sc Scenario
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &sc); err != nil {
			return Scenario{}, domain.Err(domain.CodeInvalidPayload)
		}
	}
	if sc.Mode == "" {
		sc.Mode = ModeTool
	}
	switch sc.Mode {
	case ModePlain, ModeTool, ModeBlock:
	default:
		return Scenario{}, domain.Err(domain.CodeInvalidPayload)
	}
	if sc.DelayMS < 0 {
		sc.DelayMS = 0
	}
	if sc.Mode == ModePlain {
		if sc.Assistant == "" {
			sc.Assistant = "fake-assistant"
		}
		return sc, nil
	}
	if sc.ToolCallID == "" {
		sc.ToolCallID = "tool-1"
	}
	if sc.Mode == ModeBlock {
		if sc.ActionKind == "" {
			sc.ActionKind = "blocked"
		}
		if sc.ActionSummary == "" {
			sc.ActionSummary = "Blocked demo action"
		}
	} else {
		if sc.ActionKind == "" {
			sc.ActionKind = "shell"
		}
		if sc.ActionSummary == "" {
			sc.ActionSummary = "Run demo action"
		}
	}
	return sc, nil
}

type StartResult struct {
	NativeSessionRef string
	Capabilities     Capabilities
}

type PromptRequest struct {
	SessionID        string
	IncarnationID    string
	NativeSessionRef string
	Epoch            uint64
	Text             string
	Scenario         []byte
}

type ToolRequest struct {
	ToolCallID    string
	ActionKind    string
	ActionSummary string
}

type PromptResult struct {
	AssistantText string
	Tool          *ToolRequest
}

// Adapter is the pure in-memory port between the runtime and an agent. It
// never receives database, transaction or event-writer handles.
type Adapter interface {
	Name() string
	Version() string
	Capabilities() Capabilities
	StartSession(ctx context.Context, sessionID string, scenario []byte) (StartResult, error)
	SendPrompt(ctx context.Context, req PromptRequest) (PromptResult, error)
	Pause(ctx context.Context, sessionID string) error
	Resume(ctx context.Context, sessionID string, newIncarnation bool) error
	Stop(ctx context.Context, sessionID string) error
}
