package mobile

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

const superbotUnknownNextAction = "重试或返回"

// MobileSuperBotProjection is the read-only mobile view of SuperBot goals,
// drafts, clarifications and reminders. It never carries goal/ticket/attempt/
// session/event/command identifiers, raw reason codes, evidence references,
// emission keys or assistant text.
type MobileSuperBotProjection struct {
	SpaceLabel         string               `json:"space_label,omitempty"`
	Freshness          string               `json:"freshness"`
	ControlPlaneStatus string               `json:"control_plane_status"`
	Goals              []MobileSuperBotGoal `json:"goals"`
}

type MobileSuperBotGoal struct {
	Title             string                        `json:"title"`
	StateLabel        string                        `json:"state_label"`
	StateIcon         string                        `json:"state_icon"`
	StateStatus       string                        `json:"state_status"`
	StateMeaning      string                        `json:"state_meaning,omitempty"`
	ReasonLabel       string                        `json:"reason_label,omitempty"`
	ReasonMeaning     string                        `json:"reason_meaning,omitempty"`
	ReasonDescription string                        `json:"reason_description,omitempty"`
	ReasonIcon        string                        `json:"reason_icon,omitempty"`
	ReasonStatus      string                        `json:"reason_status,omitempty"`
	NextAction        *MobileSuperBotNextAction     `json:"next_action,omitempty"`
	Draft             *MobileSuperBotDraft          `json:"draft,omitempty"`
	Clarifications    []MobileSuperBotClarification `json:"clarifications"`
	Reminders         []MobileSuperBotReminder      `json:"reminders"`
}

type MobileSuperBotNextAction struct {
	Label string `json:"label"`
}

type MobileSuperBotStructuredGoal struct {
	Summary      string   `json:"summary"`
	Constraints  []string `json:"constraints"`
	Deliverables []string `json:"deliverables"`
}

type MobileSuperBotCriterion struct {
	Text       string `json:"text"`
	VerifiedBy string `json:"verified_by,omitempty"`
}

type MobileSuperBotMilestone struct {
	Text string `json:"text"`
}

type MobileSuperBotWorkspaceRoot struct {
	RepoID     string `json:"repo_id,omitempty"`
	PathPrefix string `json:"path_prefix,omitempty"`
	BaseRef    string `json:"base_ref,omitempty"`
	Role       string `json:"role,omitempty"`
	Purpose    string `json:"purpose,omitempty"`
}

type MobileSuperBotWorkspaceSpec struct {
	Roots []MobileSuperBotWorkspaceRoot `json:"roots"`
}

type MobileSuperBotDraft struct {
	Title              string                        `json:"title"`
	StructuredGoal     MobileSuperBotStructuredGoal  `json:"structured_goal"`
	AcceptanceCriteria []MobileSuperBotCriterion     `json:"acceptance_criteria"`
	Milestones         []MobileSuperBotMilestone     `json:"milestones"`
	WorkspaceSpec      MobileSuperBotWorkspaceSpec   `json:"workspace_spec"`
	WorkspaceRoots     []MobileSuperBotWorkspaceRoot `json:"workspace_roots"`
}

type MobileSuperBotClarification struct {
	Question string `json:"question"`
	Answer   string `json:"answer,omitempty"`
}

type MobileSuperBotReminder struct {
	ReminderKind  string `json:"reminder_kind"`
	ReminderLabel string `json:"reminder_label"`
	Icon          string `json:"icon"`
	Status        string `json:"status"`
	ObjectKind    string `json:"object_kind"`
	ObjectLabel   string `json:"object_label"`
	StateHint     string `json:"state_hint"`
	NextAction    string `json:"next_action"`
	SpaceLabel    string `json:"space_label"`
	OccurredAt    int64  `json:"occurred_at"`
	Seq           int64  `json:"seq"`
}

func cloneSuperBotProjection(p MobileSuperBotProjection) MobileSuperBotProjection {
	data, err := json.Marshal(p)
	if err != nil {
		return p
	}
	var out MobileSuperBotProjection
	if err := json.Unmarshal(data, &out); err != nil {
		return p
	}
	if out.Goals == nil {
		out.Goals = []MobileSuperBotGoal{}
	}
	return out
}

// ReadSuperBotProjection performs a signed read-only SuperBot list request and
// returns the safe projection. When control is unreachable or the offline gate
// is paused, the last successful projection is returned marked offline; expired
// or revoked credentials fail closed and clear the cached projection.
func (s *Service) ReadSuperBotProjection(ctx context.Context) (MobileSuperBotProjection, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readSuperBotProjectionLocked(ctx)
}

func (s *Service) readSuperBotProjectionLocked(ctx context.Context) (MobileSuperBotProjection, *ErrorView) {
	if s.meta.SpaceID == "" {
		return MobileSuperBotProjection{
			SpaceLabel: s.meta.SpaceLabel, Freshness: string(localspace.Stale),
			ControlPlaneStatus: s.controlStatusLocked(), Goals: []MobileSuperBotGoal{},
		}, nil
	}
	if s.hasPendingClaimLocked() {
		return MobileSuperBotProjection{
			SpaceLabel: s.meta.SpaceLabel, Freshness: string(localspace.Stale),
			ControlPlaneStatus: s.controlStatusLocked(), Goals: []MobileSuperBotGoal{},
		}, nil
	}
	if s.control == nil || s.identity == nil {
		return MobileSuperBotProjection{}, errorViewFor(domain.CodeControlPlaneOffline, "")
	}
	issued, expires := s.readWindow()
	raw, err := s.control.ReadSuperBot(ctx, s.identity, s.meta.SpaceID, superbot.ReadKindList, s.meta.SpaceID, issued, expires)
	if err != nil {
		code := codeOf(err, domain.CodeInternal)
		if isControlUnreachableErr(err) || code == domain.CodeControlPlaneOffline || code == domain.CodeOfflineWritePaused ||
			(s.isGateOfflineLocked() && !superbotFailClosedCode(code)) {
			if s.gate != nil {
				_ = s.gate.Offline()
			}
			if s.superbotCache != nil {
				p := cloneSuperBotProjection(*s.superbotCache)
				p.Freshness = string(localspace.Offline)
				p.ControlPlaneStatus = s.controlStatusLocked()
				if p.ControlPlaneStatus == string(localspace.ControlOnline) {
					p.ControlPlaneStatus = string(localspace.ControlDegradedOffline)
				}
				return p, nil
			}
			return MobileSuperBotProjection{}, errorViewFor(domain.CodeControlPlaneOffline, "")
		}
		if superbotFailClosedCode(code) {
			s.superbotCache = nil
		}
		return MobileSuperBotProjection{}, errorViewFor(code, "")
	}
	var payload struct {
		Goals []superbot.GoalView `json:"goals"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return MobileSuperBotProjection{}, errorViewFor(domain.CodeInternal, "")
	}
	goals := make([]MobileSuperBotGoal, 0, len(payload.Goals))
	for i := range payload.Goals {
		goals = append(goals, mobileSuperBotGoal(payload.Goals[i]))
	}
	fresh := string(localspace.Fresh)
	if s.isGateOfflineLocked() {
		fresh = string(localspace.Stale)
	}
	proj := MobileSuperBotProjection{
		SpaceLabel: s.meta.SpaceLabel, Freshness: fresh,
		ControlPlaneStatus: s.controlStatusLocked(), Goals: goals,
	}
	cached := cloneSuperBotProjection(proj)
	s.superbotCache = &cached
	return cloneSuperBotProjection(proj), nil
}

func superbotFailClosedCode(code string) bool {
	switch code {
	case domain.CodeMembershipRevoked, domain.CodeMembershipNotActive, domain.CodeRoleDenied,
		domain.CodeInvalidSignature, domain.CodeSpaceMismatch, domain.CodeKeyMismatch,
		domain.CodeCredentialExpired, domain.CodeAuthorizationUnavailable, domain.CodeInsufficientRole:
		return true
	}
	return false
}

func mobileSuperBotGoal(v superbot.GoalView) MobileSuperBotGoal {
	st := superbot.StateTextFor(v.State)
	stateLabel := sanitizeVocabularyText(st.Label)
	if stateLabel == "" || stateLabel == v.State {
		stateLabel = superbot.UnknownStatus
	}
	stateIcon := st.Icon
	if stateIcon == "" {
		stateIcon = "help-circle"
	}
	stateStatus := st.Status
	if stateStatus == "" {
		stateStatus = superbot.StatusNeutral
	}
	g := MobileSuperBotGoal{
		Title:          superbotGoalTitle(v),
		StateLabel:     stateLabel,
		StateIcon:      stateIcon,
		StateStatus:    stateStatus,
		StateMeaning:   sanitizeVocabularyText(st.Meaning),
		Clarifications: []MobileSuperBotClarification{},
		Reminders:      []MobileSuperBotReminder{},
	}
	if strings.TrimSpace(v.ReasonCode) != "" {
		rv := superbot.ReasonTextFor(v.ReasonCode)
		meaning := sanitizeVocabularyText(rv.Description)
		g.ReasonLabel = sanitizeVocabularyText(rv.Label)
		g.ReasonMeaning = meaning
		g.ReasonDescription = meaning
		g.ReasonIcon = rv.Icon
		if g.ReasonIcon == "" {
			g.ReasonIcon = "help-circle"
		}
		g.ReasonStatus = rv.Status
		if g.ReasonStatus == "" {
			g.ReasonStatus = superbot.StatusNeutral
		}
	}
	g.NextAction = mobileSuperBotNextAction(v.State, v.ReasonCode, v.NextAction)
	if v.Draft != nil {
		g.Draft = mobileSuperBotDraft(v.Draft)
	}
	for _, c := range v.Clarifications {
		if strings.TrimSpace(c.Question) == "" && strings.TrimSpace(c.Answer) == "" {
			continue
		}
		g.Clarifications = append(g.Clarifications, MobileSuperBotClarification{
			Question: c.Question, Answer: c.Answer,
		})
	}
	for _, m := range v.Messages {
		rt := superbot.ReminderTextFor(m.ReminderKind)
		label := sanitizeVocabularyText(rt.Label)
		if label == "" || label == m.ReminderKind {
			label = superbot.UnknownStatus
		}
		icon := rt.Icon
		if icon == "" {
			icon = "help-circle"
		}
		status := rt.Status
		if status == "" {
			status = superbot.StatusNeutral
		}
		g.Reminders = append(g.Reminders, MobileSuperBotReminder{
			ReminderKind:  m.ReminderKind,
			ReminderLabel: label,
			Icon:          icon,
			Status:        status,
			ObjectKind:    sanitizeVocabularyText(m.ObjectKind),
			ObjectLabel:   truncateText(m.ObjectLabel, 160),
			StateHint:     sanitizeVocabularyText(m.StateHint),
			NextAction:    sanitizeVocabularyText(m.NextAction),
			SpaceLabel:    m.SpaceLabel,
			OccurredAt:    m.OccurredAt,
			Seq:           m.Seq,
		})
	}
	return g
}

func superbotGoalTitle(v superbot.GoalView) string {
	if v.Draft != nil && strings.TrimSpace(v.Draft.Title) != "" {
		return truncateText(v.Draft.Title, 80)
	}
	if strings.TrimSpace(v.Request.Title) != "" {
		return truncateText(v.Request.Title, 80)
	}
	return "目标"
}

func mobileSuperBotNextAction(state, reasonCode string, server *superbot.NextAction) *MobileSuperBotNextAction {
	st := superbot.StateTextFor(state)
	stateKnown := st.Value != "unknown"
	reasonKnown := true
	if strings.TrimSpace(reasonCode) != "" {
		reasonKnown = superbot.ReasonTextFor(reasonCode).Value != "unknown"
	}
	if !stateKnown || !reasonKnown {
		return &MobileSuperBotNextAction{Label: superbotUnknownNextAction}
	}
	var label string
	if strings.TrimSpace(reasonCode) != "" {
		label = superbot.ReasonTextFor(reasonCode).NextAction.Label
	} else if server != nil && safeVocabularyLabel(server.Label) {
		label = server.Label
	}
	if !safeVocabularyLabel(label) {
		return nil
	}
	return &MobileSuperBotNextAction{Label: sanitizeVocabularyText(label)}
}

func safeVocabularyLabel(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" || strings.Contains(v, "_") {
		return false
	}
	return v != "unknown"
}

func mobileSuperBotDraft(d *superbot.Draft) *MobileSuperBotDraft {
	if d == nil {
		return nil
	}
	out := &MobileSuperBotDraft{
		Title: truncateText(d.Title, 160),
		StructuredGoal: MobileSuperBotStructuredGoal{
			Summary:      d.StructuredGoal.Summary,
			Constraints:  nonNilStrings(d.StructuredGoal.Constraints),
			Deliverables: nonNilStrings(d.StructuredGoal.Deliverables),
		},
		AcceptanceCriteria: []MobileSuperBotCriterion{},
		Milestones:         []MobileSuperBotMilestone{},
		WorkspaceRoots:     []MobileSuperBotWorkspaceRoot{},
		WorkspaceSpec:      MobileSuperBotWorkspaceSpec{Roots: []MobileSuperBotWorkspaceRoot{}},
	}
	for _, c := range d.AcceptanceCriteria {
		out.AcceptanceCriteria = append(out.AcceptanceCriteria, MobileSuperBotCriterion{Text: c.Text, VerifiedBy: c.VerifiedBy})
	}
	for _, m := range d.Milestones {
		out.Milestones = append(out.Milestones, MobileSuperBotMilestone{Text: m.Text})
	}
	for _, r := range d.WorkspaceSpec.Roots {
		root := MobileSuperBotWorkspaceRoot{
			RepoID: r.RepoID, PathPrefix: r.PathPrefix, BaseRef: r.BaseRef, Role: r.Role, Purpose: r.Purpose,
		}
		out.WorkspaceRoots = append(out.WorkspaceRoots, root)
		out.WorkspaceSpec.Roots = append(out.WorkspaceSpec.Roots, root)
	}
	return out
}

func sanitizeVocabularyText(v string) string {
	return vocabularySanitizer.Replace(v)
}

var vocabularySanitizer = strings.NewReplacer(
	"Agent 协议错误", "Agent 返回异常",
	"协议错误", "返回异常",
	"协议", "返回",
	"写入租约", "写入占用",
	"工作区租约", "工作区占用",
	"租约", "占用",
	"票据", "工单",
	"worktree", "工作区", "Worktree", "工作区", "WORKTREE", "工作区",
	"endpoint", "连接", "Endpoint", "连接",
	"node_id", "节点", "ticket_id", "工单", "attempt_id", "执行", "session_id", "会话",
	"goal_id", "目标", "command_id", "操作", "event_id", "提醒",
	"mdns", "本地", "mDNS", "本地",
	"TXT", "meta",
	"Noise", "安全连接", "noise", "安全连接",
	"Provider", "服务提供方", "provider", "服务提供方",
	"API Key", "访问配置", "api_key", "访问配置", "api key", "访问配置",
	"模型密钥", "访问配置", "密钥", "访问配置",
)

func superbotReasonVocab() map[string]superbot.ReasonText {
	raw := superbot.Dictionary()
	reasons, _ := raw["reasons"].(map[string]superbot.ReasonText)
	if reasons == nil {
		return map[string]superbot.ReasonText{}
	}
	return reasons
}

func safeSuperBotDictionary() map[string]any {
	raw := superbot.Dictionary()
	states := map[string]superbot.StateText{}
	if src, ok := raw["states"].(map[string]superbot.StateText); ok {
		for k, v := range src {
			v.Label = sanitizeVocabularyText(v.Label)
			v.Meaning = sanitizeVocabularyText(v.Meaning)
			states[k] = v
		}
	}
	reasons := map[string]superbot.ReasonText{}
	if src, ok := raw["reasons"].(map[string]superbot.ReasonText); ok {
		for k, v := range src {
			v.Label = sanitizeVocabularyText(v.Label)
			v.Description = sanitizeVocabularyText(v.Description)
			v.NextAction.Label = sanitizeVocabularyText(v.NextAction.Label)
			reasons[k] = v
		}
	}
	reminders := map[string]superbot.ReminderText{}
	if src, ok := raw["reminders"].(map[string]superbot.ReminderText); ok {
		for k, v := range src {
			v.Label = sanitizeVocabularyText(v.Label)
			reminders[k] = v
		}
	}
	nextActions := map[string]superbot.NextAction{}
	if src, ok := raw["next_actions"].(map[string]superbot.NextAction); ok {
		for k, v := range src {
			v.Label = sanitizeVocabularyText(v.Label)
			nextActions[k] = v
		}
	}
	unknown, _ := raw["unknown_label"].(string)
	unknown = sanitizeVocabularyText(unknown)
	if unknown == "" {
		unknown = superbot.UnknownStatus
	}
	return map[string]any{
		"states": states, "reasons": reasons, "reminders": reminders,
		"unknown_label": unknown, "next_actions": nextActions,
	}
}
