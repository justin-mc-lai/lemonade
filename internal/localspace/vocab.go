package localspace

import "github.com/lemonade-app/lemonade/internal/domain"

// VocabEntry is one user-facing label and icon for a status value shared by
// desktop and mobile surfaces. Clients render Label/Icon and never raw Value.
type VocabEntry struct {
	Value   string `json:"value"`
	Label   string `json:"label"`
	Icon    string `json:"icon"`
	Status  string `json:"status"`
	Meaning string `json:"meaning,omitempty"`
}

var ticketStateVocab = []VocabEntry{
	{domain.TicketOpen, "待处理", "inbox", "in_progress", "工单已创建，等待开始"},
	{domain.TicketReady, "准备就绪", "clock", "in_progress", "工单已准备好，可以开始"},
	{domain.TicketInProgress, "正在处理", "clock", "in_progress", "工单正在处理中"},
	{domain.TicketBlocked, "暂时受阻", "alert", "failure", "工单暂时受阻，需要处理"},
	{domain.TicketReview, "等待验收", "clock", "in_progress", "工单正在等待查看证据"},
	{domain.TicketDelivered, "已交付", "check", "success", "工单已交付"},
	{domain.TicketClosed, "已结束", "inbox", "empty", "工单已结束"},
	{domain.TicketCancelled, "已取消", "inbox", "empty", "工单已取消"},
}

var milestoneStateVocab = []VocabEntry{
	{"pending", "待开始", "clock", "in_progress", "里程碑尚未开始"},
	{"in_progress", "进行中", "clock", "in_progress", "里程碑正在推进"},
	{"running", "进行中", "clock", "in_progress", "里程碑正在推进"},
	{"blocked", "受阻", "alert", "failure", "里程碑暂时受阻"},
	{"completed", "已完成", "check", "success", "里程碑已完成"},
	{"done", "已完成", "check", "success", "里程碑已完成"},
	{"failed", "失败", "alert", "failure", "里程碑没有完成"},
	{"cancelled", "已取消", "inbox", "empty", "里程碑已取消"},
}

var attemptStateVocab = []VocabEntry{
	{domain.AttemptQueued, "排队中", "clock", "in_progress", "这次执行正在等待开始"},
	{domain.AttemptRunning, "进行中", "clock", "in_progress", "这次执行正在处理"},
	{domain.AttemptBlocked, "受阻", "alert", "failure", "这次执行暂时受阻"},
	{domain.AttemptCompleted, "已完成", "check", "success", "这次执行已完成"},
	{domain.AttemptFailed, "失败", "alert", "failure", "这次执行没有成功"},
	{domain.AttemptCancelled, "已取消", "inbox", "empty", "这次执行已取消"},
}

var evidenceStateVocab = []VocabEntry{
	{domain.BundleCollecting, "收集中", "clock", "in_progress", "交付证据正在收集"},
	{domain.BundleReady, "已收集", "check", "success", "交付证据已就绪"},
	{domain.BundleStale, "已过期", "history", "stale", "交付证据已过期"},
	{domain.BundleArchived, "已归档", "inbox", "empty", "交付证据已归档"},
}

var reviewStateVocab = []VocabEntry{
	{domain.DecisionPending, "等待查看", "clock", "in_progress", "验收结果尚未产生"},
	{domain.DecisionAccepted, "已接受", "check", "success", "交付已被接受"},
	{domain.DecisionRejected, "已拒绝", "alert", "failure", "交付被拒绝"},
	{domain.DecisionChangesRequested, "需要修改", "alert", "failure", "交付需要修改后重新提交"},
	{domain.DecisionSuperseded, "已失效", "history", "stale", "这条验收结果已被新的结果替代"},
}

var deliveryStateVocab = []VocabEntry{
	{"none", "尚未开始", "inbox", "empty", "还没有开始交付"},
	{"candidate", "等待验收", "clock", "in_progress", "交付正在等待验收"},
	{"accepted", "已接受", "check", "success", "交付已被接受"},
	{"rejected", "已拒绝", "alert", "failure", "交付被拒绝"},
}

func vocabLookup(entries []VocabEntry, value string) VocabEntry {
	for _, entry := range entries {
		if entry.Value == value {
			return entry
		}
	}
	return VocabEntry{Value: value, Label: "状态未知", Icon: "help", Status: "unsupported", Meaning: "当前状态暂无说明"}
}

func TicketStateVocab(state string) VocabEntry    { return vocabLookup(ticketStateVocab, state) }
func MilestoneStateVocab(state string) VocabEntry { return vocabLookup(milestoneStateVocab, state) }
func AttemptStateVocab(state string) VocabEntry   { return vocabLookup(attemptStateVocab, state) }
func EvidenceStateVocab(state string) VocabEntry  { return vocabLookup(evidenceStateVocab, state) }
func ReviewStateVocab(state string) VocabEntry    { return vocabLookup(reviewStateVocab, state) }
func DeliveryStateVocab(state string) VocabEntry  { return vocabLookup(deliveryStateVocab, state) }

// ReviewOrDeliveryVocab maps a review state first and falls back to delivery
// states because the ticket summary merges the two into one display value.
func ReviewOrDeliveryVocab(state string) VocabEntry {
	for _, entry := range reviewStateVocab {
		if entry.Value == state {
			return entry
		}
	}
	for _, entry := range deliveryStateVocab {
		if entry.Value == state {
			return entry
		}
	}
	return VocabEntry{Value: state, Label: "状态未知", Icon: "help", Status: "unsupported", Meaning: "当前状态暂无说明"}
}

// VocabDictionary exposes every shared status group for client dictionaries.
func VocabDictionary() map[string][]VocabEntry {
	return map[string][]VocabEntry{
		"ticket_states":    append([]VocabEntry(nil), ticketStateVocab...),
		"milestone_states": append([]VocabEntry(nil), milestoneStateVocab...),
		"attempt_states":   append([]VocabEntry(nil), attemptStateVocab...),
		"evidence_states":  append([]VocabEntry(nil), evidenceStateVocab...),
		"review_states":    append([]VocabEntry(nil), reviewStateVocab...),
		"delivery_states":  append([]VocabEntry(nil), deliveryStateVocab...),
	}
}
