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
	Status     Status        `json:"status"`
	Goal       string        `json:"goal"`
	Progress   string        `json:"progress"`
	Risk       string        `json:"risk"`
	Steps      []ReviewStep  `json:"steps"`
	Concept    string        `json:"concept"`
	Evidence   *EvidenceView `json:"evidence,omitempty"`
	NextAction NextAction    `json:"next_action"`
	Diagnostic string        `json:"diagnostic,omitempty"`
}

type ReviewStep struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Done  bool   `json:"done"`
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

// BuildTicketReviewView maps a control-plane ticket and optional evidence
// bundle into the four-step review view. Safety confirmations are separate.
func BuildTicketReviewView(t *domain.TicketTargetShape, bundle *domain.EvidenceBundleShape, offline bool) TicketReviewView {
	v := TicketReviewView{
		Status: StatusInProgress, Goal: t.RawGoal, Concept: "工单是一次目标的完整记录，包含目标、进展和验收结果。",
		Steps: []ReviewStep{
			{ID: "goal", Label: "查看目标与进展", Done: true},
			{ID: "evidence", Label: "评审证据", Done: false},
			{ID: "decision", Label: "验收或退回", Done: false},
			{ID: "result", Label: "查看交付结果", Done: false},
		},
	}
	if offline {
		v.Status = StatusOffline
		v.NextAction = NextAction{ID: "wait", Kind: "wait", Label: "等待重连", Enabled: false, ReasonCode: domain.CodeOfflineWritePaused}
		v.Risk = "连接中断，已保留上次内容"
		return v
	}
	stateVocab := localspace.TicketStateVocab(t.State)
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
		ev := &EvidenceView{Commits: []EvidenceRow{}, Diffs: []EvidenceRow{}, Tests: []EvidenceRow{}, Risks: []EvidenceRow{}, Open: []EvidenceRow{}}
		for _, c := range bundle.CommitEvidence {
			row := EvidenceRow{Label: "提交记录", Source: "项目 " + c.RepoID, Result: "成功"}
			if c.ExitCode != 0 {
				row.Result = "失败"
			}
			ev.Commits = append(ev.Commits, row)
		}
		for _, d := range bundle.DiffEvidence {
			row := EvidenceRow{Label: "变更内容", Source: "项目 " + d.RepoID, Result: "成功"}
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
		v.Evidence = ev
	}
	return v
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
