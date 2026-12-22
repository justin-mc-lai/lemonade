package superbot

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sort"
	"strings"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	GoalStateDrafting             = "drafting"
	GoalStateAwaitingConfirmation = "awaiting_confirmation"
	GoalStateStarting             = "starting"
	GoalStateActive               = "active"
	GoalStatePaused               = "paused"

	AutonomySuggest        = "suggest"
	AutonomyConfirmExecute = "confirm_execute"

	ActionStatePrepared  = "prepared"
	ActionStatePending   = "pending"
	ActionStateCompleted = "completed"
	ActionStateFailed    = "failed"
	ActionStatePlanned   = "planned"

	ReplacementStatusInProgress = "in_progress"
	ReplacementStatusCommitted  = "committed"
	ReplacementStatusFailed     = "failed"

	PhaseNewStarting = "new_starting"
	PhaseNewReady    = "new_ready"
	PhaseOldStopping = "old_stopping"
	PhaseCommitting  = "committing"
	PhaseCommitted   = "committed"
	PhaseFailed      = "failed"

	ReminderDraftReady       = "draft_ready"
	ReminderGoalPaused       = "goal_paused"
	ReminderTicketCreated    = "ticket_created"
	ReminderSessionStarted   = "session_started"
	ReminderApprovalRequired = "approval_required"
	ReminderSessionReplaced  = "session_replaced"
	ReminderReplaceFailed    = "replace_failed"

	ConfirmStatePending     = "start_pending"
	ConfirmStateConfirmed   = "confirmed"
	ConfirmStateActive      = "active"
	ConfirmStateUnavailable = "unavailable"
	ConfirmStatePaused      = "paused"

	SelectionSourceAuto     = "auto_probe"
	SelectionSourceUser     = "user_selected"
	SelectionSourceFallback = "authorized_fallback"
)

const (
	CommandSubmitGoal   = "superbot.goal.submit"
	CommandConfirmGoal  = "superbot.goal.confirm"
	CommandRetryGoal    = "superbot.goal.retry"
	CommandReplace      = "superbot.session.replace"
	ReadKindGoal        = "superbot_goal"
	ReadKindList        = "superbot_list"
	ReadRequestKindGoal = "superbot_goal"
	ReadRequestKindList = "superbot_list"
)

// Command types accepted on the wire. Short aliases are accepted so a
// desktop client can use the user-facing names; the canonical types are
// superbot.goal.* and superbot.session.replace.
func IsCommandType(t string) bool {
	switch t {
	case CommandSubmitGoal, CommandConfirmGoal, CommandRetryGoal, CommandReplace,
		"goal.submit", "goal.confirm", "goal.retry", "session.replace":
		return true
	}
	return false
}

func CanonicalCommandType(t string) string {
	switch t {
	case "goal.submit":
		return CommandSubmitGoal
	case "goal.confirm":
		return CommandConfirmGoal
	case "goal.retry":
		return CommandRetryGoal
	case "session.replace":
		return CommandReplace
	}
	return t
}

type RepoRoot struct {
	RepoID     string `json:"repo_id"`
	PathPrefix string `json:"path_prefix"`
	BaseRef    string `json:"base_ref"`
	Role       string `json:"role"`
	Purpose    string `json:"purpose"`
}

type GoalRequest struct {
	RawGoal         string     `json:"raw_goal"`
	Title           string     `json:"title,omitempty"`
	AllowedNodes    []string   `json:"allowed_nodes,omitempty"`
	RepoRoots       []RepoRoot `json:"repo_roots,omitempty"`
	RepoRootsSet    bool       `json:"-"`
	AgentPreference string     `json:"agent_preference,omitempty"`
	Budget          string     `json:"budget,omitempty"`
	Deadline        int64      `json:"deadline,omitempty"`
	StopConditions  []string   `json:"stop_conditions,omitempty"`
	AutonomyLevel   string     `json:"autonomy_level,omitempty"`
}

func (r *GoalRequest) UnmarshalJSON(data []byte) error {
	if err := rejectDuplicateAndSecretKeys(data, true); err != nil {
		return err
	}
	type alias GoalRequest
	var raw struct {
		RawGoal         string          `json:"raw_goal"`
		Title           string          `json:"title"`
		AllowedNodes    []string        `json:"allowed_nodes"`
		RepoRoots       json.RawMessage `json:"repo_roots"`
		AgentPreference string          `json:"agent_preference"`
		Budget          string          `json:"budget"`
		Deadline        int64           `json:"deadline"`
		StopConditions  []string        `json:"stop_conditions"`
		AutonomyLevel   string          `json:"autonomy_level"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if err := ensureJSONEOF(dec); err != nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	rootsSet := false
	var roots []RepoRoot
	if len(raw.RepoRoots) > 0 {
		trimmed := bytes.TrimSpace(raw.RepoRoots)
		if bytes.Equal(trimmed, []byte("null")) {
			return domain.Err(domain.CodeInvalidPayload)
		}
		rdec := json.NewDecoder(bytes.NewReader(trimmed))
		rdec.DisallowUnknownFields()
		if err := rdec.Decode(&roots); err != nil {
			return domain.Err(domain.CodeInvalidPayload)
		}
		if err := ensureJSONEOF(rdec); err != nil {
			return domain.Err(domain.CodeInvalidPayload)
		}
		rootsSet = true
	}
	*r = GoalRequest{
		RawGoal: raw.RawGoal, Title: raw.Title, AllowedNodes: raw.AllowedNodes,
		RepoRoots: roots, RepoRootsSet: rootsSet,
		AgentPreference: raw.AgentPreference, Budget: raw.Budget, Deadline: raw.Deadline,
		StopConditions: raw.StopConditions, AutonomyLevel: raw.AutonomyLevel,
	}
	return nil
}

func (r GoalRequest) MarshalJSON() ([]byte, error) {
	m := map[string]any{"raw_goal": r.RawGoal}
	if r.Title != "" {
		m["title"] = r.Title
	}
	if len(r.AllowedNodes) > 0 {
		m["allowed_nodes"] = r.AllowedNodes
	}
	if r.RepoRootsSet {
		roots := r.RepoRoots
		if roots == nil {
			roots = []RepoRoot{}
		}
		m["repo_roots"] = roots
	}
	if r.AgentPreference != "" {
		m["agent_preference"] = r.AgentPreference
	}
	if r.Budget != "" {
		m["budget"] = r.Budget
	}
	if r.Deadline != 0 {
		m["deadline"] = r.Deadline
	}
	if len(r.StopConditions) > 0 {
		m["stop_conditions"] = r.StopConditions
	}
	if r.AutonomyLevel != "" {
		m["autonomy_level"] = r.AutonomyLevel
	}
	return json.Marshal(m)
}

type StructuredGoal struct {
	Summary      string   `json:"summary"`
	Constraints  []string `json:"constraints"`
	Deliverables []string `json:"deliverables"`
}

type AcceptanceCriterion struct {
	Text       string `json:"text"`
	VerifiedBy string `json:"verified_by,omitempty"`
}

type Milestone struct {
	Text string `json:"text"`
}

type WorkspaceSpecDraft struct {
	Roots []RepoRoot `json:"roots"`
}

// Draft is the normalized, validated draft persisted on the goal. The
// unexported presence flags are only used while parsing; fields are pointers
// so a missing field is never confused with an explicitly empty value.
type Draft struct {
	Title                 string                `json:"title"`
	StructuredGoal        StructuredGoal        `json:"structured_goal"`
	AcceptanceCriteria    []AcceptanceCriterion `json:"acceptance_criteria"`
	Milestones            []Milestone           `json:"milestones"`
	WorkspaceSpec         WorkspaceSpecDraft    `json:"workspace_spec"`
	AllowedNodes          []string              `json:"allowed_nodes"`
	AgentPreference       string                `json:"agent_preference,omitempty"`
	AutonomyLevel         string                `json:"autonomy_level"`
	Budget                string                `json:"budget,omitempty"`
	Deadline              int64                 `json:"deadline,omitempty"`
	StopConditions        []string              `json:"stop_conditions"`
	ClarificationQuestion string                `json:"clarification_question,omitempty"`
}

type Clarification struct {
	Question string `json:"question"`
	Answer   string `json:"answer,omitempty"`
}

// ExecutorSelection is the single authoritative executor choice for a goal.
// It records why the candidate was chosen and whether the node has confirmed
// it; silent fallback is never implied by this type.
type ExecutorSelection struct {
	Version                     uint64 `json:"version"`
	NodeID                      string `json:"node_id,omitempty"`
	MachineLabel                string `json:"machine_label,omitempty"`
	Agent                       string `json:"agent"`
	AgentLabel                  string `json:"agent_label,omitempty"`
	DriverID                    string `json:"driver_id,omitempty"`
	ModelLabel                  string `json:"model_label"`
	ModelDisplayName            string `json:"model_display_name,omitempty"`
	ConfirmState                string `json:"confirm_state"`
	ConfirmedByNode             bool   `json:"confirmed_by_node"`
	ConfirmedAt                 int64  `json:"confirmed_at,omitempty"`
	Reason                      string `json:"reason,omitempty"`
	Source                      string `json:"source,omitempty"`
	ConfirmFailureReason        string `json:"confirm_failure_reason,omitempty"`
	ConfirmFailureCode          string `json:"confirm_failure_code,omitempty"`
	RequestedWorkspaceRef       string `json:"requested_workspace_ref,omitempty"`
	ExpectedWorkspaceGeneration uint64 `json:"expected_workspace_generation,omitempty"`
	ReasonCode                  string `json:"reason_code,omitempty"`
	SelectionKey                string `json:"selection_key,omitempty"`
	FallbackCount               int    `json:"fallback_count"`
	MaxFallbacks                int    `json:"max_fallbacks"`
	PolicyRef                   string `json:"policy_ref,omitempty"`
	CreatedAt                   int64  `json:"created_at,omitempty"`
}

// CanChange reports whether the user is allowed to reselect the executor.
// It is derived from the authoritative selection state: a dispatch awaiting
// node confirmation or a workspace-drift pause locks the current choice so no
// implicit fallback or reselection can race with it.
func (s *ExecutorSelection) CanChange() bool {
	if s == nil {
		return false
	}
	switch s.ConfirmState {
	case ConfirmStatePending, ConfirmStatePaused:
		return false
	}
	return !IsWorkspaceDriftCode(s.ConfirmFailureCode)
}

// ConfirmFailureLabel returns the stable user text for a node confirmation
// failure, never the raw protocol code.
func (s *ExecutorSelection) ConfirmFailureLabel() string {
	if s == nil {
		return ""
	}
	return ConfirmFailureLabel(s.ConfirmFailureCode)
}

// SafeView returns a read-only projection without internal node, driver,
// selection or protocol fields.
func (s ExecutorSelection) SafeView() ExecutorSelection {
	s.NodeID = ""
	s.DriverID = ""
	s.SelectionKey = ""
	s.ReasonCode = ""
	s.ConfirmFailureCode = ""
	s.RequestedWorkspaceRef = ""
	s.ExpectedWorkspaceGeneration = 0
	return s
}

// IsWorkspaceDriftCode identifies position-drift rejection codes. They must
// pause the goal and never trigger executor fallback.
func IsWorkspaceDriftCode(code string) bool {
	switch code {
	case "workspace_drift_detected", "workspace_stale":
		return true
	}
	return false
}

type Goal struct {
	GoalID                   string              `json:"goal_id"`
	State                    string              `json:"state"`
	RawGoal                  string              `json:"raw_goal"`
	Request                  GoalRequest         `json:"request"`
	ResolvedAllowedNodes     []string            `json:"resolved_allowed_nodes"`
	Draft                    *Draft              `json:"draft,omitempty"`
	DraftDigest              string              `json:"draft_digest,omitempty"`
	ReasonCode               string              `json:"reason_code,omitempty"`
	Clarifications           []Clarification     `json:"clarifications"`
	SelectedNodeID           string              `json:"selected_node_id,omitempty"`
	SelectedAgent            string              `json:"selected_agent,omitempty"`
	SelectedModelLabel       string              `json:"selected_model_label,omitempty"`
	SelectedModelDisplayName string              `json:"selected_model_display_name,omitempty"`
	SelectedModelID          string              `json:"-"` // same as label; kept for clarity internally
	ExecutorSelection        *ExecutorSelection  `json:"executor_selection,omitempty"`
	ExecutorSelectionHistory []ExecutorSelection `json:"executor_selection_history,omitempty"`
	TicketID                 string              `json:"ticket_id,omitempty"`
	AttemptID                string              `json:"attempt_id,omitempty"`
	SessionID                string              `json:"session_id,omitempty"`
	CreatedByDeviceID        string              `json:"created_by_device_id"`
	DraftRunSeq              int                 `json:"draft_run_seq"`
	ReplaceSeq               int                 `json:"replace_seq"`
	MessageSeq               int64               `json:"message_seq"`
	Generation               int                 `json:"-"`
	CreatedAt                int64               `json:"created_at"`
	UpdatedAt                int64               `json:"updated_at"`
	Version                  uint64              `json:"version"`

	// Internal bookkeeping kept out of public JSON views; control persists
	// these in its own record envelope.
	ApprovalID       string `json:"-"`
	ActiveKind       string `json:"-"`
	ActiveID         string `json:"-"`
	LastStartAttempt string `json:"-"`
}

type GoalView struct {
	Goal
	StateLabel    string        `json:"state_label"`
	StateIcon     string        `json:"state_icon"`
	StateStatus   string        `json:"state_status"`
	ReasonLabel   string        `json:"reason_label,omitempty"`
	ReasonMeaning string        `json:"reason_meaning,omitempty"`
	ReasonIcon    string        `json:"reason_icon,omitempty"`
	ReasonStatus  string        `json:"reason_status,omitempty"`
	NextAction    *NextAction   `json:"next_action,omitempty"`
	ReminderCount int           `json:"reminder_count"`
	Messages      []MessageView `json:"messages,omitempty"`
}

type Message struct {
	EventID      string `json:"event_id"`
	EventType    string `json:"event_type"`
	GoalID       string `json:"goal_id"`
	TicketID     string `json:"ticket_id,omitempty"`
	Category     string `json:"category"`
	ReminderKind string `json:"reminder_kind"`
	Seq          int64  `json:"seq"`
	EmissionKey  string `json:"emission_key"`
	ObjectKind   string `json:"object_kind"`
	ObjectLabel  string `json:"object_label"`
	StateHint    string `json:"state_hint"`
	NextAction   string `json:"next_action"`
	ReasonCode   string `json:"reason_code,omitempty"`
	EvidenceRef  string `json:"evidence_ref,omitempty"`
	SpaceLabel   string `json:"space_label"`
	OccurredAt   int64  `json:"occurred_at"`
	CreatedAt    int64  `json:"created_at"`
}

type MessageView struct {
	Message
	ReminderLabel string `json:"reminder_label"`
	Icon          string `json:"icon"`
	Status        string `json:"status"`
}

type PushProjection struct {
	EventID     string `json:"event_id"`
	EventType   string `json:"event_type"`
	SpaceLabel  string `json:"space_label"`
	ObjectKind  string `json:"object_kind"`
	ObjectLabel string `json:"object_label"`
	OccurredAt  int64  `json:"occurred_at"`
	StateHint   string `json:"state_hint"`
	NextAction  string `json:"next_action"`
}

func (m Message) PushProjection() PushProjection {
	return PushProjection{
		EventID: m.EventID, EventType: m.EventType, SpaceLabel: m.SpaceLabel,
		ObjectKind: m.ObjectKind, ObjectLabel: m.ObjectLabel, OccurredAt: m.OccurredAt,
		StateHint: m.StateHint, NextAction: m.NextAction,
	}
}

type CommandResult struct {
	GoalID      string `json:"goal_id"`
	DraftDigest string `json:"draft_digest,omitempty"`
	State       string `json:"state"`
	TicketID    string `json:"ticket_id,omitempty"`
	AttemptID   string `json:"attempt_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	ReasonCode  string `json:"reason_code,omitempty"`
	ActionState string `json:"action_state,omitempty"`
	Replayed    bool   `json:"replayed"`
}

type NextAction struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Target  string `json:"target,omitempty"`
	Enabled bool   `json:"enabled"`
}

type StateText struct {
	Value   string `json:"value"`
	Label   string `json:"label"`
	Icon    string `json:"icon"`
	Status  string `json:"status"`
	Meaning string `json:"meaning"`
}

type ReasonText struct {
	Value         string     `json:"value"`
	Label         string     `json:"label"`
	Icon          string     `json:"icon"`
	Status        string     `json:"status"`
	Description   string     `json:"description"`
	RetainedState string     `json:"retained_state"`
	NextAction    NextAction `json:"next_action"`
}

type ReminderText struct {
	Value  string `json:"value"`
	Label  string `json:"label"`
	Icon   string `json:"icon"`
	Status string `json:"status"`
}

// ---- executor boundary ----

type PrepareCommandInput struct {
	SpaceID     string
	GoalID      string
	CommandID   string
	CommandType string
	Target      domain.CommandTarget
	Actor       domain.CommandActor
	Payload     []byte
	IssuedAt    int64
	ExpiresAt   int64
}

type CommandAck struct {
	CommandID     string `json:"command_id,omitempty"`
	Status        string `json:"status,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	ReasonCode    string `json:"reason_code,omitempty"`
	ResultJSON    []byte `json:"result_json,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	IncarnationID string `json:"incarnation_id,omitempty"`
	ApprovalID    string `json:"approval_id,omitempty"`
}

func (a CommandAck) Terminal() bool {
	switch a.Status {
	case domain.CommandCompleted, domain.CommandFailed, domain.CommandRejected, domain.CommandInterrupted:
		return true
	}
	return false
}

func (a CommandAck) Succeeded() bool {
	return a.Status == domain.CommandCompleted
}

type SessionSnapshot struct {
	SessionID     string
	State         string
	IncarnationID string
	ModelLabel    string
}

type LeaseView struct {
	LeaseID       string
	WorktreeID    string
	RepositoryID  string
	AttemptID     string
	SessionID     string
	Epoch         uint64
	State         string
	ExpiresAt     int64
	CheckpointSeq uint64
}

type ModelLabel struct {
	ID          string
	DisplayName string
	IsDefault   bool
}

type AgentProbe struct {
	Agent          string
	DriverID       string
	Version        string
	Installed      bool
	Available      bool
	Status         string
	ReasonCode     string
	Capabilities   []string
	Models         []ModelLabel
	ModelSelection string
	Restrictions   []string
}

type NodeAgentProbe struct {
	NodeID string
	Agents []AgentProbe
	Error  string
}

type Candidate struct {
	NodeID           string
	MachineLabel     string
	Agent            string
	AgentLabel       string
	DriverID         string
	ModelLabel       string
	ModelName        string
	CapabilityReason string
}

type Executor interface {
	ExecutorDeviceID() string
	PrepareCommand(input PrepareCommandInput) (domain.CommandEnvelope, error)
	SubmitCommand(ctx context.Context, spaceID string, env domain.CommandEnvelope) (*CommandAck, error)
	GetCommandResult(ctx context.Context, spaceID, nodeID, commandID string) (*CommandAck, error)
	GetSession(ctx context.Context, spaceID, nodeID, sessionID string) (*SessionSnapshot, error)
	GetSessionCursor(ctx context.Context, spaceID, nodeID, sessionID string) (string, error)
	GetLease(ctx context.Context, spaceID, nodeID, leaseID string) (*LeaseView, error)
	ListAgents(ctx context.Context, spaceID string, nodeIDs []string) ([]NodeAgentProbe, error)
}

// ---- command payloads ----

type SubmitPayload struct {
	Request GoalRequest `json:"request"`
}

type ConfirmPayload struct {
	GoalID      string `json:"goal_id"`
	DraftDigest string `json:"draft_digest"`
}

type RetryPayload struct {
	GoalID              string `json:"goal_id"`
	ClarificationAnswer string `json:"clarification_answer,omitempty"`
	AnswerSet           bool   `json:"-"`
}

type ReplacePayload struct {
	GoalID        string `json:"goal_id"`
	FromSessionID string `json:"from_session_id"`
}

func DecodeSubmitPayload(raw []byte) (GoalRequest, error) {
	raw0 := append([]byte(nil), raw...)
	if err := rejectDuplicateAndSecretKeys(raw0, true); err != nil {
		return GoalRequest{}, err
	}
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(raw0))
	if err := dec.Decode(&obj); err != nil {
		return GoalRequest{}, domain.Err(domain.CodeInvalidPayload)
	}
	if err := ensureJSONEOF(dec); err != nil {
		return GoalRequest{}, domain.Err(domain.CodeInvalidPayload)
	}
	if reqRaw, ok := obj["request"]; ok && len(obj) == 1 {
		raw0 = append([]byte(nil), reqRaw...)
	} else if _, ok := obj["request"]; ok {
		return GoalRequest{}, domain.Err(domain.CodeInvalidPayload)
	}
	if err := rejectDuplicateAndSecretKeys(raw0, true); err != nil {
		return GoalRequest{}, err
	}
	var r GoalRequest
	if err := decodeStrict(raw0, &r, true); err != nil {
		return GoalRequest{}, err
	}
	return r, nil
}

// ParseRequest accepts either a direct GoalRequest object, a wrapped
// {"request": {...}} object, or a raw GoalRequest decoded earlier.
func ParseRequest(raw []byte) (GoalRequest, error) {
	raw = append([]byte(nil), raw...)
	if err := rejectDuplicateAndSecretKeys(raw, true); err != nil {
		return GoalRequest{}, err
	}
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&obj); err != nil {
		return GoalRequest{}, domain.Err(domain.CodeInvalidPayload)
	}
	if err := ensureJSONEOF(dec); err != nil {
		return GoalRequest{}, domain.Err(domain.CodeInvalidPayload)
	}
	if reqRaw, ok := obj["request"]; ok {
		if len(obj) != 1 {
			return GoalRequest{}, domain.Err(domain.CodeInvalidPayload)
		}
		raw = reqRaw
	}
	var r GoalRequest
	if err := json.Unmarshal(raw, &r); err != nil {
		return GoalRequest{}, domain.Err(domain.CodeInvalidPayload)
	}
	return r, nil
}

func DecodeConfirmPayload(raw []byte) (ConfirmPayload, error) {
	var p ConfirmPayload
	if err := decodeStrict(raw, &p, true); err != nil {
		return ConfirmPayload{}, err
	}
	if strings.TrimSpace(p.GoalID) == "" || strings.TrimSpace(p.DraftDigest) == "" {
		return ConfirmPayload{}, domain.Err(domain.CodeInvalidPayload)
	}
	return p, nil
}

func DecodeRetryPayload(raw []byte) (RetryPayload, error) {
	var p RetryPayload
	if err := decodeStrict(raw, &p, true); err != nil {
		return RetryPayload{}, err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err == nil {
		_, p.AnswerSet = keys["clarification_answer"]
	}
	if strings.TrimSpace(p.GoalID) == "" {
		return RetryPayload{}, domain.Err(domain.CodeInvalidPayload)
	}
	return p, nil
}

func DecodeReplacePayload(raw []byte) (ReplacePayload, error) {
	var p ReplacePayload
	if err := decodeStrict(raw, &p, true); err != nil {
		return ReplacePayload{}, err
	}
	if strings.TrimSpace(p.GoalID) == "" || strings.TrimSpace(p.FromSessionID) == "" {
		return ReplacePayload{}, domain.Err(domain.CodeInvalidPayload)
	}
	return p, nil
}

func encodeJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// ---- command/action ID helpers ----

func DraftCommandID(goalID string, run int, suffix string) string {
	return "sbot:" + goalID + ":draft:" + itoa(run) + ":" + suffix
}

func AttemptCommandID(goalID, attemptID string, generation int, suffix string) string {
	return "sbot:" + goalID + ":" + attemptID + ":g" + itoa(generation) + ":" + suffix
}

func ReplaceCommandID(goalID string, seq int, suffix string) string {
	return "sbot:" + goalID + ":replace:" + itoa(seq) + ":" + suffix
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [32]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func dedupeStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func ensureJSONEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}
