package mobile

import (
	desktop "github.com/lemonade-app/lemonade/frontend/desktop/backend"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

type ErrorVocabEntry struct {
	Value      string              `json:"value"`
	Label      string              `json:"label"`
	Icon       string              `json:"icon"`
	Status     string              `json:"status"`
	Meaning    string              `json:"meaning,omitempty"`
	NextAction *desktop.NextAction `json:"next_action,omitempty"`
}

var errorVocabTable = map[string]localspace.VocabEntry{
	domain.CodeInviteUnavailable:        {Label: "邀请已失效", Icon: "alert", Status: "failure"},
	domain.CodeInviteExpired:            {Label: "邀请已过期", Icon: "history", Status: "stale"},
	domain.CodeInviteConsumed:           {Label: "邀请已使用", Icon: "alert", Status: "failure"},
	domain.CodeMembershipNotActive:      {Label: "等待主人确认", Icon: "clock", Status: "in_progress"},
	domain.CodeInvalidSignature:         {Label: "身份验证失败", Icon: "alert", Status: "failure"},
	domain.CodeSpaceMismatch:            {Label: "空间不匹配", Icon: "alert", Status: "failure"},
	domain.CodeKeyMismatch:              {Label: "机器身份不一致", Icon: "alert", Status: "failure"},
	domain.CodeMembershipRevoked:        {Label: "访问已撤销", Icon: "alert", Status: "failure"},
	domain.CodeRoleDenied:               {Label: "权限不足", Icon: "alert", Status: "failure"},
	domain.CodeNodeOutOfScope:           {Label: "机器不在范围内", Icon: "alert", Status: "failure"},
	domain.CodeCredentialExpired:        {Label: "访问已过期", Icon: "alert", Status: "failure"},
	domain.CodePathUnavailable:          {Label: "暂时无法连接", Icon: "cloud-off", Status: "offline"},
	domain.CodeRelayUnavailable:         {Label: "中继暂时不可用", Icon: "cloud-off", Status: "offline"},
	domain.CodeOfflineWritePaused:       {Label: "写入已暂停", Icon: "cloud-off", Status: "offline"},
	domain.CodeControlPlaneOffline:      {Label: "控制面离线", Icon: "cloud-off", Status: "offline"},
	domain.CodeStaleEpoch:               {Label: "内容已更新", Icon: "history", Status: "stale"},
	domain.CodeApprovalExpired:          {Label: "请求已过期", Icon: "history", Status: "stale"},
	domain.CodeApprovalNotPending:       {Label: "请求已处理", Icon: "info", Status: "empty"},
	domain.CodeApprovalConflict:         {Label: "请求已有结果", Icon: "alert", Status: "failure"},
	domain.CodeInvalidState:             {Label: "当前状态不允许", Icon: "alert", Status: "failure"},
	domain.CodeUnsupportedCapability:    {Label: "暂不支持", Icon: "info", Status: "unsupported"},
	domain.CodeEvidenceIncomplete:       {Label: "证据不完整", Icon: "alert", Status: "failure"},
	domain.CodeReviewRequired:           {Label: "需要人工查看", Icon: "clock", Status: "in_progress"},
	domain.CodeBundleStale:              {Label: "证据已过期", Icon: "history", Status: "stale"},
	domain.CodeIllegalTransition:        {Label: "状态不能变更", Icon: "alert", Status: "failure"},
	CodeApprovalUnconfirmed:             {Label: "等待设备确认", Icon: "clock", Status: "in_progress"},
	CodeUnknownPushEvent:                {Label: "通知已忽略", Icon: "info", Status: "empty"},
	domain.CodeInvalidPayload:           {Label: "内容不符合要求", Icon: "alert", Status: "failure"},
	domain.CodeNodeRevoked:              {Label: "机器已移出", Icon: "alert", Status: "failure"},
	domain.CodeAuthorizationUnavailable: {Label: "授权暂不可用", Icon: "history", Status: "stale"},
	domain.CodeTicketNotFound:           {Label: "工单暂不可见", Icon: "info", Status: "empty"},
	domain.CodeEvidenceDigestMismatch:   {Label: "证据校验不一致", Icon: "alert", Status: "failure"},
	domain.CodePolicyNotApplicable:      {Label: "规则不适用", Icon: "info", Status: "unsupported"},
	domain.CodeAttemptNotActive:         {Label: "执行已结束", Icon: "info", Status: "empty"},
	domain.CodeScopeUnchanged:           {Label: "范围没有变化", Icon: "info", Status: "empty"},
	domain.CodeCommandExpired:           {Label: "操作已过期", Icon: "history", Status: "stale"},
	domain.CodePreconditionFailed:       {Label: "操作前检查未通过", Icon: "alert", Status: "failure"},
	domain.CodeCommandIDConflict:        {Label: "操作内容不一致", Icon: "alert", Status: "failure"},
	domain.CodeInvalidReadRequest:       {Label: "读取请求无效", Icon: "alert", Status: "failure"},
	domain.CodeReadExpired:              {Label: "读取请求已过期", Icon: "history", Status: "stale"},
	domain.CodeInvalidRole:              {Label: "角色设置无效", Icon: "alert", Status: "failure"},
	domain.CodeInvalidScope:             {Label: "范围设置无效", Icon: "alert", Status: "failure"},
	domain.CodeAgentUnavailable:         {Label: "Agent 暂不可用", Icon: "alert", Status: "failure"},
	domain.CodeAgentProtocolError:       {Label: "Agent 返回异常", Icon: "alert", Status: "failure"},
	domain.CodeNotFound:                 {Label: "内容不存在", Icon: "info", Status: "empty"},
	domain.CodeUnauthenticated:          {Label: "需要先配对", Icon: "alert", Status: "failure"},
	domain.CodeForbidden:                {Label: "不能执行这项操作", Icon: "alert", Status: "failure"},
	domain.CodeConflict:                 {Label: "内容已更新", Icon: "history", Status: "stale"},
	domain.CodeInternal:                 {Label: "暂时出现问题", Icon: "alert", Status: "failure"},
	domain.CodeApprovalSkipped:          {Label: "审批已跳过", Icon: "info", Status: "empty"},
	domain.CodeApprovalInputChanged:     {Label: "操作内容已变化", Icon: "history", Status: "stale"},
	domain.CodeSlowConsumer:             {Label: "正在重新读取", Icon: "history", Status: "stale"},
	domain.CodeIdempotencyConflict:      {Label: "重复提交不一致", Icon: "alert", Status: "failure"},
	domain.CodeRequestExpired:           {Label: "请求已过期", Icon: "history", Status: "stale"},
	domain.CodeLastOwnerRequired:        {Label: "需要保留主人", Icon: "alert", Status: "failure"},
	domain.CodeInsufficientRole:         {Label: "权限不足", Icon: "alert", Status: "failure"},
	domain.CodeNodeKeyMismatch:          {Label: "机器身份不一致", Icon: "alert", Status: "failure"},
}

func errorVocab(code string) localspace.VocabEntry {
	if entry, ok := errorVocabTable[code]; ok {
		entry.Value = code
		if g, has := guidanceTable[code]; has {
			entry.Meaning = g.description
		}
		return entry
	}
	meaning := "操作没有成功，已保留现有内容。"
	if g, ok := guidanceTable[code]; ok {
		meaning = g.description
	}
	return localspace.VocabEntry{Value: code, Label: "需要处理", Icon: "alert", Status: "failure", Meaning: meaning}
}

func errorVocabulary() map[string]ErrorVocabEntry {
	out := make(map[string]ErrorVocabEntry, len(guidanceTable)+16)
	for _, code := range guidanceCodes() {
		entry := errorVocab(code)
		g := guidanceFor(code)
		out[code] = ErrorVocabEntry{
			Value: code, Label: entry.Label, Icon: entry.Icon, Status: entry.Status,
			Meaning: entry.Meaning, NextAction: ptrAction(g.NextAction),
		}
	}
	for code, rt := range superbotReasonVocab() {
		if _, exists := out[code]; exists {
			continue
		}
		na := desktop.NextAction{
			ID: rt.NextAction.ID, Kind: rt.NextAction.Kind,
			Label: sanitizeVocabularyText(rt.NextAction.Label), Enabled: rt.NextAction.Enabled,
		}
		out[code] = ErrorVocabEntry{
			Value: code, Label: sanitizeVocabularyText(rt.Label), Icon: rt.Icon, Status: rt.Status,
			Meaning: sanitizeVocabularyText(rt.Description), NextAction: &na,
		}
	}
	return out
}

func applyErrorVocab(p *MobileProjection) {
	if p.ErrorCode == "" {
		p.ErrorLabel, p.ErrorIcon, p.ErrorStatus = "", "", ""
		return
	}
	entry := errorVocab(p.ErrorCode)
	p.ErrorLabel, p.ErrorIcon, p.ErrorStatus = entry.Label, entry.Icon, entry.Status
}
