package desktop

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

// SuperBotNextAction is the single primary next step rendered by the panel.
type SuperBotNextAction struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}

type SuperBotClarificationView struct {
	Question string `json:"question"`
	Answer   string `json:"answer,omitempty"`
}

type SuperBotStructuredGoalView struct {
	Summary      string   `json:"summary"`
	Constraints  []string `json:"constraints"`
	Deliverables []string `json:"deliverables"`
}

type SuperBotAcceptanceCriterionView struct {
	Text       string `json:"text"`
	VerifiedBy string `json:"verified_by,omitempty"`
}

type SuperBotMilestoneView struct {
	Text string `json:"text"`
}

type SuperBotWorkspaceRootView struct {
	RepoID     string `json:"repo_id"`
	PathPrefix string `json:"path_prefix,omitempty"`
	BaseRef    string `json:"base_ref,omitempty"`
	Role       string `json:"role,omitempty"`
	Purpose    string `json:"purpose,omitempty"`
}

type SuperBotWorkspaceSpecView struct {
	Roots []SuperBotWorkspaceRootView `json:"roots"`
}

type SuperBotDraftView struct {
	Title              string                            `json:"title"`
	StructuredGoal     SuperBotStructuredGoalView        `json:"structured_goal"`
	AcceptanceCriteria []SuperBotAcceptanceCriterionView `json:"acceptance_criteria"`
	Milestones         []SuperBotMilestoneView           `json:"milestones"`
	WorkspaceSpec      SuperBotWorkspaceSpecView         `json:"workspace_spec"`
	WorkspaceRoots     []SuperBotWorkspaceRootView       `json:"workspace_roots"`
	StopConditions     []string                          `json:"stop_conditions"`
}

type SuperBotReminderView struct {
	ReminderKind  string `json:"reminder_kind"`
	ReminderLabel string `json:"reminder_label"`
	Icon          string `json:"icon"`
	Status        string `json:"status"`
	ObjectKind    string `json:"object_kind,omitempty"`
	ObjectLabel   string `json:"object_label,omitempty"`
	StateHint     string `json:"state_hint,omitempty"`
	NextAction    string `json:"next_action,omitempty"`
	OccurredAt    int64  `json:"occurred_at"`
	Seq           int64  `json:"seq"`
	SpaceLabel    string `json:"space_label,omitempty"`
}

// SuperBotGoalView is the safe projection of one goal. Internal IDs, digests,
// node IDs, paths and raw reason codes never enter this shape.
type SuperBotGoalView struct {
	RawGoal               string                      `json:"raw_goal,omitempty"`
	Progress              string                      `json:"progress,omitempty"`
	StateLabel            string                      `json:"state_label"`
	StateIcon             string                      `json:"state_icon"`
	StateStatus           string                      `json:"state_status"`
	StateMeaning          string                      `json:"state_meaning,omitempty"`
	ReasonLabel           string                      `json:"reason_label,omitempty"`
	ReasonMeaning         string                      `json:"reason_meaning,omitempty"`
	ReasonIcon            string                      `json:"reason_icon,omitempty"`
	ReasonStatus          string                      `json:"reason_status,omitempty"`
	NextAction            *SuperBotNextAction         `json:"next_action,omitempty"`
	Draft                 *SuperBotDraftView          `json:"draft,omitempty"`
	Clarifications        []SuperBotClarificationView `json:"clarifications,omitempty"`
	ClarificationQuestion string                      `json:"clarification_question,omitempty"`
	Reminders             []SuperBotReminderView      `json:"reminders,omitempty"`
	SpaceLabel            string                      `json:"space_label,omitempty"`
}

// SuperBotView is the HTTP response for the desktop SuperBot panel. The flat
// fields mirror the current goal for simple consumers; Goal carries the same
// safe projection nested.
type SuperBotView struct {
	Empty                 bool                        `json:"empty,omitempty"`
	RawGoal               string                      `json:"raw_goal,omitempty"`
	Progress              string                      `json:"progress,omitempty"`
	StateLabel            string                      `json:"state_label,omitempty"`
	StateIcon             string                      `json:"state_icon,omitempty"`
	StateStatus           string                      `json:"state_status,omitempty"`
	StateMeaning          string                      `json:"state_meaning,omitempty"`
	ReasonLabel           string                      `json:"reason_label,omitempty"`
	ReasonMeaning         string                      `json:"reason_meaning,omitempty"`
	ReasonIcon            string                      `json:"reason_icon,omitempty"`
	ReasonStatus          string                      `json:"reason_status,omitempty"`
	NextAction            *SuperBotNextAction         `json:"next_action,omitempty"`
	Draft                 *SuperBotDraftView          `json:"draft,omitempty"`
	Clarifications        []SuperBotClarificationView `json:"clarifications,omitempty"`
	ClarificationQuestion string                      `json:"clarification_question,omitempty"`
	Reminders             []SuperBotReminderView      `json:"reminders"`
	SpaceLabel            string                      `json:"space_label,omitempty"`
	Goal                  *SuperBotGoalView           `json:"goal,omitempty"`
	Dictionary            map[string]any              `json:"dictionary,omitempty"`
	Executor              *SuperBotExecutorView       `json:"executor,omitempty"`
}

// SuperBotExecutorView is the only executor object exposed to the UI. It
// carries user-facing labels and status, never node IDs, paths or credentials.
type SuperBotExecutorView struct {
	Label       string                  `json:"label"`
	Agent       string                  `json:"agent,omitempty"`
	Model       string                  `json:"model,omitempty"`
	Machine     string                  `json:"machine,omitempty"`
	Status      string                  `json:"status"`
	Meaning     string                  `json:"meaning"`
	Reason      string                  `json:"reason,omitempty"`
	Key         string                  `json:"key,omitempty"`
	CanChange   bool                    `json:"can_change"`
	ChangeSteps []string                `json:"change_steps"`
	NextAction  *SuperBotNextAction     `json:"next_action,omitempty"`
	Current     *ExecutorCandidateView  `json:"current,omitempty"`
	Candidates  []ExecutorCandidateView `json:"candidates"`
}

// SuperBotErrorView returns a stable machine code for backend callers and the
// shared Chinese vocabulary for the UI. The UI never renders Error.
type SuperBotErrorView struct {
	Error      string              `json:"error"`
	Label      string              `json:"label"`
	Icon       string              `json:"icon"`
	Status     string              `json:"status"`
	Meaning    string              `json:"meaning"`
	NextAction *SuperBotNextAction `json:"next_action,omitempty"`
}

func emptySuperBotView() *SuperBotView {
	return &SuperBotView{
		Empty:      true,
		Reminders:  []SuperBotReminderView{},
		Dictionary: superbot.Dictionary(),
	}
}

func buildSuperBotView(gv *superbot.GoalView, dict map[string]any) *SuperBotView {
	if dict == nil {
		dict = superbot.Dictionary()
	}
	view := &SuperBotView{
		Empty:      gv == nil,
		Reminders:  []SuperBotReminderView{},
		Dictionary: dict,
	}
	if gv == nil {
		return view
	}
	safe := safeGoalFromView(gv)
	view.Executor = executorViewFromGoal(gv)
	view.Goal = safe
	view.RawGoal = safe.RawGoal
	view.Progress = safe.Progress
	view.StateLabel = safe.StateLabel
	view.StateIcon = safe.StateIcon
	view.StateStatus = safe.StateStatus
	view.StateMeaning = safe.StateMeaning
	view.ReasonLabel = safe.ReasonLabel
	view.ReasonMeaning = safe.ReasonMeaning
	view.ReasonIcon = safe.ReasonIcon
	view.ReasonStatus = safe.ReasonStatus
	view.NextAction = safe.NextAction
	view.Draft = safe.Draft
	view.Clarifications = safe.Clarifications
	view.ClarificationQuestion = safe.ClarificationQuestion
	view.SpaceLabel = safe.SpaceLabel
	if len(safe.Reminders) > 0 {
		view.Reminders = safe.Reminders
	}
	return view
}

func safeGoalFromView(gv *superbot.GoalView) *SuperBotGoalView {
	if gv == nil {
		return nil
	}
	st := superbot.StateTextFor(gv.State)
	v := &SuperBotGoalView{
		RawGoal:        gv.RawGoal,
		StateLabel:     firstNonEmpty(gv.StateLabel, st.Label),
		StateIcon:      firstNonEmpty(gv.StateIcon, st.Icon),
		StateStatus:    firstNonEmpty(gv.StateStatus, st.Status),
		StateMeaning:   st.Meaning,
		Clarifications: safeClarifications(gv.Clarifications),
	}
	v.Progress = v.StateLabel
	if gv.ReasonCode != "" {
		rv := superbot.ReasonTextFor(gv.ReasonCode)
		v.ReasonLabel = firstNonEmpty(gv.ReasonLabel, rv.Label)
		v.ReasonMeaning = firstNonEmpty(gv.ReasonMeaning, rv.Description)
		v.ReasonIcon = firstNonEmpty(gv.ReasonIcon, rv.Icon)
		v.ReasonStatus = firstNonEmpty(gv.ReasonStatus, rv.Status)
	}
	var na *superbot.NextAction
	if gv.NextAction != nil {
		copied := *gv.NextAction
		na = &copied
	} else {
		fallback := superbot.ViewFor(superbot.Goal{State: gv.State, ReasonCode: gv.ReasonCode}, nil)
		na = fallback.NextAction
	}
	if na != nil {
		v.NextAction = &SuperBotNextAction{ID: na.ID, Kind: na.Kind, Label: na.Label, Enabled: na.Enabled}
	}
	if gv.Draft != nil {
		v.Draft = safeDraftFrom(gv.Draft)
	}
	v.ClarificationQuestion = latestUnansweredQuestion(gv.Clarifications)
	v.Reminders = safeReminders(gv.Messages)
	for _, m := range gv.Messages {
		if strings.TrimSpace(m.SpaceLabel) != "" {
			v.SpaceLabel = m.SpaceLabel
		}
	}
	return v
}

func safeDraftFrom(d *superbot.Draft) *SuperBotDraftView {
	if d == nil {
		return nil
	}
	v := &SuperBotDraftView{
		Title: d.Title,
		StructuredGoal: SuperBotStructuredGoalView{
			Summary:      d.StructuredGoal.Summary,
			Constraints:  nonNilStrings(d.StructuredGoal.Constraints),
			Deliverables: nonNilStrings(d.StructuredGoal.Deliverables),
		},
		AcceptanceCriteria: make([]SuperBotAcceptanceCriterionView, 0, len(d.AcceptanceCriteria)),
		Milestones:         make([]SuperBotMilestoneView, 0, len(d.Milestones)),
		WorkspaceSpec:      SuperBotWorkspaceSpecView{Roots: make([]SuperBotWorkspaceRootView, 0, len(d.WorkspaceSpec.Roots))},
		WorkspaceRoots:     make([]SuperBotWorkspaceRootView, 0, len(d.WorkspaceSpec.Roots)),
		StopConditions:     nonNilStrings(d.StopConditions),
	}
	for _, c := range d.AcceptanceCriteria {
		v.AcceptanceCriteria = append(v.AcceptanceCriteria, SuperBotAcceptanceCriterionView{Text: c.Text, VerifiedBy: c.VerifiedBy})
	}
	for _, m := range d.Milestones {
		v.Milestones = append(v.Milestones, SuperBotMilestoneView{Text: m.Text})
	}
	for _, r := range d.WorkspaceSpec.Roots {
		root := SuperBotWorkspaceRootView{
			RepoID:     r.RepoID,
			PathPrefix: safePathPrefix(r.PathPrefix),
			BaseRef:    r.BaseRef,
			Role:       r.Role,
			Purpose:    r.Purpose,
		}
		v.WorkspaceSpec.Roots = append(v.WorkspaceSpec.Roots, root)
		v.WorkspaceRoots = append(v.WorkspaceRoots, root)
	}
	return v
}

func safeClarifications(in []superbot.Clarification) []SuperBotClarificationView {
	if len(in) == 0 {
		return nil
	}
	out := make([]SuperBotClarificationView, 0, len(in))
	for _, c := range in {
		out = append(out, SuperBotClarificationView{Question: c.Question, Answer: c.Answer})
	}
	return out
}

func latestUnansweredQuestion(in []superbot.Clarification) string {
	for i := len(in) - 1; i >= 0; i-- {
		if strings.TrimSpace(in[i].Answer) == "" {
			return in[i].Question
		}
	}
	return ""
}

func safeReminders(in []superbot.MessageView) []SuperBotReminderView {
	if len(in) == 0 {
		return nil
	}
	out := make([]SuperBotReminderView, 0, len(in))
	for _, m := range in {
		rt := superbot.ReminderTextFor(m.ReminderKind)
		out = append(out, SuperBotReminderView{
			ReminderKind:  m.ReminderKind,
			ReminderLabel: firstNonEmpty(m.ReminderLabel, rt.Label),
			Icon:          firstNonEmpty(m.Icon, rt.Icon),
			Status:        firstNonEmpty(m.Status, rt.Status),
			ObjectKind:    m.ObjectKind,
			ObjectLabel:   m.ObjectLabel,
			StateHint:     m.StateHint,
			NextAction:    m.NextAction,
			OccurredAt:    m.OccurredAt,
			Seq:           m.Seq,
			SpaceLabel:    m.SpaceLabel,
		})
	}
	return out
}

func safePathPrefix(p string) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || strings.HasPrefix(p, `\`) {
		return ""
	}
	if len(p) >= 2 && p[1] == ':' {
		return ""
	}
	for _, part := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if part == ".." {
			return ""
		}
	}
	return p
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return append([]string(nil), in...)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func newSuperBotErrorView(code string) SuperBotErrorView {
	rv := superbot.ReasonTextFor(code)
	view := SuperBotErrorView{
		Error: code, Label: rv.Label, Icon: rv.Icon, Status: rv.Status, Meaning: rv.Description,
	}
	na := rv.NextAction
	view.NextAction = &SuperBotNextAction{ID: na.ID, Kind: na.Kind, Label: na.Label, Enabled: na.Enabled}
	return view
}

func writeSuperBotError(w http.ResponseWriter, err error) {
	code := domain.CodeInternal
	if c, ok := domainError(err); ok {
		code = c
	}
	writeJSON(w, http.StatusBadRequest, newSuperBotErrorView(code))
}

func decodeSuperBotJSON(r *http.Request, out any, allowEmpty bool) error {
	if r == nil || r.Body == nil {
		if allowEmpty {
			return nil
		}
		return domain.Err(domain.CodeInvalidPayload)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return domain.Err(domain.CodeInvalidPayload)
	}
	return superbot.DecodeStrictJSON(trimmed, out)
}

// SetSuperBotControl wires the signed SuperBot reader and writer. Passing a
// nil control returns the panel to its simulated empty state.
func (a *App) SetSuperBotControl(ctrl SuperBotControl, identity *client.Identity, spaceID string) {
	if ctrl == nil {
		a.superBot = nil
		return
	}
	a.superBot = NewSuperBotController(ctrl, identity, spaceID, domain.RealClock{})
}

func (a *App) superbotPanel(w http.ResponseWriter, r *http.Request) {
	if a.superBot == nil {
		writeJSON(w, http.StatusOK, emptySuperBotView())
		return
	}
	view, err := a.superBot.ReadPanel(r.Context())
	if err != nil {
		writeSuperBotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type superBotGoalRequest struct {
	Goal            string          `json:"goal,omitempty"`
	RawGoal         string          `json:"raw_goal,omitempty"`
	Title           string          `json:"title,omitempty"`
	AllowedNodes    []string        `json:"allowed_nodes,omitempty"`
	RepoRoots       json.RawMessage `json:"repo_roots,omitempty"`
	AgentPreference string          `json:"agent_preference,omitempty"`
	Budget          string          `json:"budget,omitempty"`
	Deadline        int64           `json:"deadline,omitempty"`
	StopConditions  []string        `json:"stop_conditions,omitempty"`
	AutonomyLevel   string          `json:"autonomy_level,omitempty"`
}

func parseSuperBotRepoRootsRaw(raw json.RawMessage) ([]superbot.RepoRoot, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	var roots []superbot.RepoRoot
	if err := superbot.DecodeStrictJSON(trimmed, &roots); err != nil {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	return roots, nil
}

func (a *App) superbotSubmit(w http.ResponseWriter, r *http.Request) {
	if a.superBot == nil {
		writeSuperBotError(w, domain.Err(domain.CodeOfflineWritePaused))
		return
	}
	var req superBotGoalRequest
	if err := decodeSuperBotJSON(r, &req, false); err != nil {
		writeSuperBotError(w, err)
		return
	}
	rawGoal := req.Goal
	if strings.TrimSpace(rawGoal) == "" {
		rawGoal = req.RawGoal
	}
	if strings.TrimSpace(rawGoal) == "" {
		writeSuperBotError(w, domain.Err(domain.CodeInvalidPayload))
		return
	}
	goalReq := superbot.GoalRequest{
		RawGoal: rawGoal, Title: req.Title,
		AllowedNodes: req.AllowedNodes, AgentPreference: req.AgentPreference,
		Budget: req.Budget, Deadline: req.Deadline, StopConditions: req.StopConditions,
		AutonomyLevel: req.AutonomyLevel,
	}
	if len(bytes.TrimSpace(req.RepoRoots)) > 0 {
		roots, err := parseSuperBotRepoRootsRaw(req.RepoRoots)
		if err != nil {
			writeSuperBotError(w, err)
			return
		}
		goalReq.RepoRootsSet = true
		goalReq.RepoRoots = append([]superbot.RepoRoot{}, roots...)
	}
	view, err := a.superBot.Submit(r.Context(), goalReq)
	if err != nil {
		writeSuperBotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *App) superbotConfirm(w http.ResponseWriter, r *http.Request) {
	if a.superBot == nil {
		writeSuperBotError(w, domain.Err(domain.CodeOfflineWritePaused))
		return
	}
	var body struct{}
	if err := decodeSuperBotJSON(r, &body, true); err != nil {
		writeSuperBotError(w, err)
		return
	}
	view, err := a.superBot.Confirm(r.Context())
	if err != nil {
		writeSuperBotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type superBotRetryRequest struct {
	ClarificationAnswer *string `json:"clarification_answer,omitempty"`
}

func (a *App) superbotRetry(w http.ResponseWriter, r *http.Request) {
	if a.superBot == nil {
		writeSuperBotError(w, domain.Err(domain.CodeOfflineWritePaused))
		return
	}
	var req superBotRetryRequest
	if err := decodeSuperBotJSON(r, &req, true); err != nil {
		writeSuperBotError(w, err)
		return
	}
	answer := ""
	if req.ClarificationAnswer != nil {
		answer = *req.ClarificationAnswer
	}
	view, err := a.superBot.Retry(r.Context(), answer)
	if err != nil {
		writeSuperBotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *App) superbotReplace(w http.ResponseWriter, r *http.Request) {
	if a.superBot == nil {
		writeSuperBotError(w, domain.Err(domain.CodeOfflineWritePaused))
		return
	}
	var body struct{}
	if err := decodeSuperBotJSON(r, &body, true); err != nil {
		writeSuperBotError(w, err)
		return
	}
	view, err := a.superBot.Replace(r.Context())
	if err != nil {
		writeSuperBotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func executorViewFromGoal(gv *superbot.GoalView) *SuperBotExecutorView {
	if gv == nil {
		return nil
	}
	sel := gv.ExecutorSelection
	agent, model, machine := gv.SelectedAgent, gv.SelectedModelLabel, "当前机器"
	reason, confirm := "", ""
	canChange := false
	if sel != nil {
		agent = firstNonEmpty(sel.AgentLabel, sel.Agent, agent)
		model = firstNonEmpty(sel.ModelDisplayName, sel.ModelLabel, model)
		machine = firstNonEmpty(sel.MachineLabel, machine)
		confirm = sel.ConfirmState
		reason = firstNonEmpty(sel.ConfirmFailureReason, sel.ConfirmFailureLabel(), sel.Reason)
		canChange = sel.CanChange()
	}
	if agent == "" && model == "" {
		return nil
	}
	label := strings.TrimSpace(agent)
	if model != "" {
		if label == "" {
			label = model
		} else {
			label += " · " + model
		}
	}
	status, meaning := "未确认", "执行器尚未获得节点确认"
	switch confirm {
	case superbot.ConfirmStateConfirmed, superbot.ConfirmStateActive:
		status, meaning = "已确认", "节点已确认当前执行器"
	case superbot.ConfirmStatePending:
		status, meaning = "等待确认", "选择已下发，正在等待节点确认"
	case superbot.ConfirmStateUnavailable:
		status, meaning = "不可用", "当前执行器不可用，SuperBot 已暂停"
	case superbot.ConfirmStatePaused:
		status, meaning = "已暂停", "当前执行器已暂停，等待你处理位置或状态"
	}
	if gv.ReasonLabel != "" {
		reason = gv.ReasonLabel
	}
	candidate := ExecutorCandidateView{Label: label, Agent: agent, Model: model, Machine: machine, Current: true}
	keySeed := agent + "\x00" + model
	if sel != nil {
		keySeed += "\x00" + sel.SelectionKey
	}
	out := &SuperBotExecutorView{
		Label: label, Agent: agent, Model: model, Machine: machine,
		Status: status, Meaning: meaning,
		Key:         "executor_" + Fingerprint([]byte(keySeed)),
		CanChange:   canChange,
		ChangeSteps: executorChangeSteps(status),
		Current:     &candidate,
		Candidates:  []ExecutorCandidateView{candidate},
	}
	if reason != "" {
		out.Reason = reason
	}
	na := gv.NextAction
	if na == nil {
		na = superbot.ViewFor(superbot.Goal{State: gv.State, ReasonCode: gv.ReasonCode}, nil).NextAction
	}
	if na != nil {
		out.NextAction = &SuperBotNextAction{ID: na.ID, Kind: na.Kind, Label: na.Label, Enabled: na.Enabled}
	}
	return out
}

func executorChangeSteps(status string) []string {
	switch status {
	case "等待确认":
		return []string{"等待当前选择确认完成", "确认后再改选执行器"}
	case "已暂停":
		return []string{"重新确认位置 / 另开新会话"}
	}
	return []string{"从权威可用组合中选择一个执行器", "确认影响并替换当前会话"}
}
