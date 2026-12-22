package adapter

import (
	"context"
	"encoding/json"
	"sort"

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
	CapSessionInterrupt     = "session.interrupt"
	CapApprovalInterception = "approval.intercept"
	CapHistoryDiscovery     = "history.discover"
	CapTranscriptRead       = "transcript.read"
	CapLiveStream           = "stream.live"
	CapTakeover             = "session.takeover"
	CapModelSelect          = "session.model.select"
	CapPermissionSelect     = "session.permission.select"
	CapTerminalOutput       = "terminal.output"
	CapTerminalInput        = "terminal.input"
	CapFork                 = "fork"
	CapCheckpoint           = "checkpoint"
	CapProbe                = "probe"

	DecisionApprove = "approve"
	DecisionDeny    = "deny"

	ObservedKindMessageUser      = "message.user"
	ObservedKindMessageAssistant = "message.assistant"
	ObservedKindToolCall         = "tool.call"
	ObservedKindToolResult       = "tool.result"
	ObservedKindApprovalSettled  = "approval.settled"
	ObservedKindTerminalOutput   = "terminal.output"

	ProbeStatusAvailable    = "available"
	ProbeStatusNeedsAuth    = "needs_auth"
	ProbeStatusUnavailable  = "unavailable"
	ProbeStatusNotInstalled = "not_installed"

	ReasonNotInstalled = "agent_not_installed"
	ReasonNotLoggedIn  = "agent_not_logged_in"
	ReasonProbeFailed  = "agent_probe_failed"
)

// Capabilities describes what an adapter can actually do. Callers must not
// infer capabilities from an adapter or agent name.
type Capabilities struct {
	SessionStart         bool
	SendPrompt           bool
	Pause                bool
	Resume               bool
	Stop                 bool
	Interrupt            bool
	ApprovalInterception bool
	HistoryDiscovery     bool
	TranscriptRead       bool
	LiveStream           bool
	Takeover             bool
	ModelSelect          bool
	PermissionSelect     bool
	TerminalOutput       bool
	TerminalInput        bool
	Fork                 bool
	Checkpoint           bool
	Probe                bool
}

// Intersect returns the capability set admitted by every layer. It is the
// single implementation of DriverManifest ∩ Probe ∩ SessionNegotiation.
func (c Capabilities) Intersect(other Capabilities) Capabilities {
	return Capabilities{
		SessionStart:         c.SessionStart && other.SessionStart,
		SendPrompt:           c.SendPrompt && other.SendPrompt,
		Pause:                c.Pause && other.Pause,
		Resume:               c.Resume && other.Resume,
		Stop:                 c.Stop && other.Stop,
		Interrupt:            c.Interrupt && other.Interrupt,
		ApprovalInterception: c.ApprovalInterception && other.ApprovalInterception,
		HistoryDiscovery:     c.HistoryDiscovery && other.HistoryDiscovery,
		TranscriptRead:       c.TranscriptRead && other.TranscriptRead,
		LiveStream:           c.LiveStream && other.LiveStream,
		Takeover:             c.Takeover && other.Takeover,
		ModelSelect:          c.ModelSelect && other.ModelSelect,
		PermissionSelect:     c.PermissionSelect && other.PermissionSelect,
		TerminalOutput:       c.TerminalOutput && other.TerminalOutput,
		TerminalInput:        c.TerminalInput && other.TerminalInput,
		Fork:                 c.Fork && other.Fork,
		Checkpoint:           c.Checkpoint && other.Checkpoint,
		Probe:                c.Probe && other.Probe,
	}
}

// IsZero reports whether no capability is declared.
func (c Capabilities) IsZero() bool { return len(c.List()) == 0 }

// DefaultCapabilities is the fake adapter's declared capability set: the
// minimal session command catalog plus approval interception. fork,
// checkpoint, interrupt, history, live stream and probe are deliberately not
// declared.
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
	if c.Interrupt {
		out = append(out, CapSessionInterrupt)
	}
	if c.ApprovalInterception {
		out = append(out, CapApprovalInterception)
	}
	if c.HistoryDiscovery {
		out = append(out, CapHistoryDiscovery)
	}
	if c.TranscriptRead {
		out = append(out, CapTranscriptRead)
	}
	if c.LiveStream {
		out = append(out, CapLiveStream)
	}
	if c.Takeover {
		out = append(out, CapTakeover)
	}
	if c.ModelSelect {
		out = append(out, CapModelSelect)
	}
	if c.PermissionSelect {
		out = append(out, CapPermissionSelect)
	}
	if c.TerminalOutput {
		out = append(out, CapTerminalOutput)
	}
	if c.TerminalInput {
		out = append(out, CapTerminalInput)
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

// CapabilitiesFromList parses a persisted capability list.
func CapabilitiesFromList(list []string) Capabilities {
	var c Capabilities
	for _, item := range list {
		switch item {
		case CapSessionStart:
			c.SessionStart = true
		case CapSessionSendPrompt:
			c.SendPrompt = true
		case CapSessionPause:
			c.Pause = true
		case CapSessionResume:
			c.Resume = true
		case CapSessionStop:
			c.Stop = true
		case CapSessionInterrupt:
			c.Interrupt = true
		case CapApprovalInterception:
			c.ApprovalInterception = true
		case CapHistoryDiscovery:
			c.HistoryDiscovery = true
		case CapTranscriptRead:
			c.TranscriptRead = true
		case CapLiveStream:
			c.LiveStream = true
		case CapTakeover:
			c.Takeover = true
		case CapModelSelect:
			c.ModelSelect = true
		case CapPermissionSelect:
			c.PermissionSelect = true
		case CapTerminalOutput:
			c.TerminalOutput = true
		case CapTerminalInput:
			c.TerminalInput = true
		case CapFork:
			c.Fork = true
		case CapCheckpoint:
			c.Checkpoint = true
		case CapProbe:
			c.Probe = true
		}
	}
	return c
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
	case CapSessionInterrupt:
		return c.Interrupt
	case "approval.resolve":
		return c.ApprovalInterception
	case "session.restore":
		return c.HistoryDiscovery && c.Resume
	case "transcript.read":
		return c.TranscriptRead
	case "session.takeover":
		return c.Takeover
	case "session.set_model", "session.model.select":
		return c.ModelSelect
	case "session.set_permission_mode", "session.permission.select":
		return c.PermissionSelect
	case "terminal.output":
		return c.TerminalOutput
	case "terminal.input":
		return c.TerminalInput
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
	ModelLabel       string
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
	ToolCallID      string
	ActionKind      string
	ActionSummary   string
	CanonicalAction []byte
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

type ObservedSession struct {
	Adapter          string
	DriverID         string
	ControlMode      string
	Degraded         bool
	Restrictions     []string
	NativeSessionID  string
	Title            string
	Summary          string
	Cwd              string
	Model            string
	UpdatedAt        int64
	EventCount       int
	Cursor           string
	ReadOnly         bool
	Capabilities     []string
	RestoreSupported bool
}

type ObservedEvent struct {
	Seq               uint64
	Kind              string
	Role              string
	Text              string
	ToolName          string
	ApprovalStatus    string
	OccurredAt        int64
	TimeSource        string
	OccurredAtUnknown bool
	Cursor            string
}

// TranscriptPageRequest is a bounded, cursor-based transcript read. Cursor is
// opaque to callers and encodes the source generation plus a stable anchor.
type TranscriptPageRequest struct {
	NativeSessionID string
	Cursor          string
	Direction       string // "newer" (default) or "older"
	Limit           int
}

// TranscriptPage is one bounded page of canonical transcript entries.
type TranscriptPage struct {
	Generation  string
	Entries     []ObservedEvent
	OlderCursor string
	NewerCursor string
	HasOlder    bool
	HasNewer    bool
	Reset       bool
	PageBytes   int
}

// TranscriptPageSource is implemented by Drivers that can read transcript
// pages without materialising the whole native session in memory.
type TranscriptPageSource interface {
	ReadTranscriptPage(ctx context.Context, req TranscriptPageRequest) (TranscriptPage, error)
}

type ObservedSessionDetail struct {
	ObservedSession
	Events []ObservedEvent
}

type ModelLabel struct {
	ID          string
	DisplayName string
	IsDefault   bool
}

type ProbeResult struct {
	Agent             string
	Version           string
	Installed         bool
	Available         bool
	Status            string
	ReasonCode        string
	Capabilities      []string
	Models            []ModelLabel
	ModelSelection    string
	Restrictions      []string
	DriverID          string             `json:",omitempty"`
	ControlMode       string             `json:",omitempty"`
	Degraded          bool               `json:",omitempty"`
	CapabilitySources []CapabilitySource `json:",omitempty"`
}

type ResumeRequest struct {
	SessionID        string
	IncarnationID    string
	NativeSessionRef string
	Epoch            uint64
	Scenario         []byte
	NewIncarnation   bool
}

type ApprovalDecisionRequest struct {
	SessionID        string
	IncarnationID    string
	NativeSessionRef string
	Epoch            uint64
	ToolCallID       string
	Decision         string
}

type AgentProber interface {
	Probe(ctx context.Context) (ProbeResult, error)
}

type ObservedSessionSource interface {
	DiscoverObserved(ctx context.Context) ([]ObservedSession, error)
	ReadObserved(ctx context.Context, nativeSessionID string) (ObservedSessionDetail, error)
}

type SessionRestorer interface {
	RestoreSession(ctx context.Context, sessionID, observedNativeID string, scenario []byte) (StartResult, error)
}

type ApprovalController interface {
	ResolveApproval(ctx context.Context, req ApprovalDecisionRequest) (PromptResult, error)
}

type SessionResumer interface {
	ResumeSession(ctx context.Context, req ResumeRequest) error
}

type Interrupter interface {
	Interrupt(ctx context.Context, sessionID string) error
}

// NormalizeObservedSession fills read-only invariants and sorts events by seq.
func NormalizeObservedSession(s ObservedSession, events []ObservedEvent) ObservedSessionDetail {
	s.ReadOnly = true
	s.Capabilities = []string{}
	sorted := append([]ObservedEvent(nil), events...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Seq < sorted[j].Seq })
	s.EventCount = len(sorted)
	if len(sorted) > 0 {
		s.Cursor = sorted[len(sorted)-1].Cursor
	}
	return ObservedSessionDetail{ObservedSession: s, Events: sorted}
}
