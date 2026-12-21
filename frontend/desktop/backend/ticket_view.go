package desktop

import (
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

// TicketReviewView is the user-facing ticket detail and review view. It uses
// only machine/project/ticket/session/progress/risk/next-step vocabulary and
// never exposes internal IDs, worktree, lease, endpoint or protocol terms.
type TicketReviewView struct {
	Status         Status                `json:"status"`
	StatusIcon     string                `json:"status_icon,omitempty"`
	Goal           string                `json:"goal"`
	Progress       string                `json:"progress"`
	Risk           string                `json:"risk"`
	Steps          []ReviewStep          `json:"steps"`
	Concept        string                `json:"concept"`
	Milestones     []TicketMilestoneView `json:"milestones"`
	Delivery       *TicketDeliveryView   `json:"delivery,omitempty"`
	Catalog        []TicketCatalogEntry  `json:"catalog"`
	CurrentKey     string                `json:"current_key,omitempty"`
	Evidence       *EvidenceView         `json:"evidence,omitempty"`
	EvidenceStatus Status                `json:"evidence_status,omitempty"`
	EvidenceNote   string                `json:"evidence_note,omitempty"`
	Approvals      []ApprovalView        `json:"approvals"`
	ApprovalStatus Status                `json:"approval_status,omitempty"`
	ApprovalNote   string                `json:"approval_note,omitempty"`
	ScheduleState  Status                `json:"schedule_state,omitempty"`
	ScheduleNote   string                `json:"schedule_note,omitempty"`
	NextAction     NextAction            `json:"next_action"`
	Diagnostic     string                `json:"diagnostic,omitempty"`
}

type ReviewStep struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Done  bool   `json:"done"`
}

// TicketCatalogEntry is one safe summary row in the ticket catalog.
type TicketCatalogEntry struct {
	Key            string `json:"key"`
	Title          string `json:"title"`
	Goal           string `json:"goal"`
	StateLabel     string `json:"state_label"`
	StateIcon      string `json:"state_icon"`
	StateStatus    string `json:"state_status"`
	MilestoneDone  int    `json:"milestone_done"`
	MilestoneTotal int    `json:"milestone_total"`
	NextHint       string `json:"next_hint"`
	Current        bool   `json:"current"`
}

// TicketMilestoneView is one milestone row with user vocabulary.
type TicketMilestoneView struct {
	Text       string `json:"text"`
	StateLabel string `json:"state_label"`
	StateIcon  string `json:"state_icon"`
}

// TicketDeliveryView is the safe delivery summary. It never carries bundle,
// delivery, attempt or decision identifiers.
type TicketDeliveryView struct {
	State      string `json:"state"`
	StateLabel string `json:"state_label"`
	StateIcon  string `json:"state_icon"`
	Note       string `json:"note"`
}

type EvidenceView struct {
	Commits []EvidenceRow `json:"commits"`
	Diffs   []EvidenceRow `json:"diffs"`
	Tests   []EvidenceRow `json:"tests"`
	Risks   []EvidenceRow `json:"risks"`
	Open    []EvidenceRow `json:"open"`
}

type EvidenceRow struct {
	Label  string `json:"label"`
	Source string `json:"source"`
	Result string `json:"result"`
}

func reviewSteps() []ReviewStep {
	return []ReviewStep{
		{ID: "goal", Label: "查看目标与进展", Done: true},
		{ID: "evidence", Label: "评审证据", Done: false},
		{ID: "decision", Label: "验收或退回", Done: false},
		{ID: "result", Label: "查看交付结果", Done: false},
	}
}

// BuildTicketReviewView maps a control-plane ticket and optional evidence
// bundle into the four-step review view. Safety confirmations are separate.
func BuildTicketReviewView(t *domain.TicketTargetShape, bundle *domain.EvidenceBundleShape, offline bool) TicketReviewView {
	if t == nil {
		t = &domain.TicketTargetShape{State: domain.TicketOpen, RawGoal: "暂无工单"}
	}
	v := TicketReviewView{
		Status: StatusInProgress, Goal: t.RawGoal, Concept: "工单是一次目标的完整记录，包含目标、进展和验收结果。",
		Steps:         reviewSteps(),
		Milestones:    []TicketMilestoneView{},
		Catalog:       []TicketCatalogEntry{},
		Approvals:     []ApprovalView{},
		ScheduleState: StatusUnsupported, ScheduleNote: ScheduleNote,
	}
	stateVocab := localspace.TicketStateVocab(t.State)
	v.StatusIcon = stateVocab.Icon
	for _, m := range t.Milestones {
		mv := localspace.MilestoneStateVocab(m.State)
		v.Milestones = append(v.Milestones, TicketMilestoneView{Text: m.Text, StateLabel: mv.Label, StateIcon: mv.Icon})
	}
	deliveryState := t.Delivery.State
	if deliveryState == "" {
		deliveryState = "none"
	}
	dv := localspace.DeliveryStateVocab(deliveryState)
	v.Delivery = &TicketDeliveryView{State: deliveryState, StateLabel: dv.Label, StateIcon: dv.Icon, Note: dv.Meaning}
	if offline {
		v.Status = StatusOffline
		v.StatusIcon = "cloud-off"
		v.NextAction = NextAction{ID: "retry", Kind: "retry", Label: "重试读取", Enabled: true}
		v.Risk = "连接中断，已保留上次内容"
		v.ApprovalStatus = StatusOffline
		v.ApprovalNote = "暂时无法读取待处理审批"
		return v
	}
	switch t.State {
	case domain.TicketDelivered:
		v.Status = Status(stateVocab.Status)
		v.Progress = stateVocab.Label
		v.NextAction = NextAction{ID: "result", Kind: "result", Label: "查看交付结果", Enabled: true}
	case domain.TicketClosed, domain.TicketCancelled:
		v.Status = Status(stateVocab.Status)
		v.Progress = "目标已结束"
		v.NextAction = NextAction{ID: "new", Kind: "new_ticket", Label: "创建新目标", Enabled: true}
	case domain.TicketReview:
		v.Status = Status(stateVocab.Status)
		v.Progress = stateVocab.Label
		v.Steps[1].Done = true
		v.NextAction = NextAction{ID: "accept", Kind: "review_accept", Label: "验收交付", Enabled: true}
	default:
		v.Status = Status(stateVocab.Status)
		v.Progress = stateVocab.Label
		v.NextAction = NextAction{ID: "refresh", Kind: "refresh", Label: "查看最新进展", Enabled: true}
	}
	var risks []string
	for _, r := range t.CaseRecords {
		if r.Kind == domain.CaseKindRisk {
			risks = append(risks, r.Text)
		}
	}
	if len(risks) == 0 {
		risks = []string{"暂无已知风险"}
	}
	v.Risk = joinStrings(risks, "；")
	if bundle != nil {
		v.Evidence = buildEvidenceView(bundle)
		v.EvidenceStatus = StatusSuccess
	}
	return v
}

func buildEvidenceView(bundle *domain.EvidenceBundleShape) *EvidenceView {
	ev := &EvidenceView{Commits: []EvidenceRow{}, Diffs: []EvidenceRow{}, Tests: []EvidenceRow{}, Risks: []EvidenceRow{}, Open: []EvidenceRow{}}
	for _, c := range bundle.CommitEvidence {
		row := EvidenceRow{Label: "提交记录", Source: "本机记录", Result: "成功"}
		if c.ExitCode != 0 {
			row.Result = "失败"
		}
		ev.Commits = append(ev.Commits, row)
	}
	for _, d := range bundle.DiffEvidence {
		row := EvidenceRow{Label: "变更内容", Source: "本机记录", Result: "成功"}
		if d.ExitCode != 0 {
			row.Result = "失败"
		}
		ev.Diffs = append(ev.Diffs, row)
	}
	for _, tst := range bundle.TestEvidence {
		ev.Tests = append(ev.Tests, EvidenceRow{Label: "测试", Source: "本机执行", Result: statusWord(tst.Status)})
	}
	for _, r := range bundle.RiskEvidence {
		ev.Risks = append(ev.Risks, EvidenceRow{Label: r.Text, Source: "本机记录", Result: "需关注"})
	}
	for _, u := range bundle.Unresolved {
		ev.Open = append(ev.Open, EvidenceRow{Label: u.Text, Source: "目标记录", Result: "未完成"})
	}
	return ev
}

func statusWord(s string) string {
	switch s {
	case "passed":
		return "通过"
	case "failed":
		return "失败"
	default:
		return "未运行"
	}
}

func joinStrings(items []string, sep string) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += sep
		}
		out += item
	}
	return out
}

// RedactForDiagnostics keeps only safe identifiers in the collapsed view.
func RedactForDiagnostics(raw string) string {
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "诊断信息不可用"
	}
	_ = payload
	return "诊断信息已脱敏，仅保留连接状态"
}
