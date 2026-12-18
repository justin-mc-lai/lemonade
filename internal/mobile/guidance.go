package mobile

import (
	desktop "github.com/lemonade-app/lemonade/frontend/desktop/backend"
	"github.com/lemonade-app/lemonade/internal/domain"
)

type guidance struct {
	description   string
	retainedState string
	next          desktop.NextAction
}

func action(id, kind, label, target string) desktop.NextAction {
	return desktop.NextAction{ID: id, Kind: kind, Label: label, Target: target, Enabled: true}
}

var guidanceTable = map[string]guidance{
	domain.CodeInviteUnavailable: {
		"这个邀请已失效，无法继续配对。", "当前仍是未配对状态，没有新增设备。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeInviteExpired: {
		"这个邀请已过期。", "当前仍是未配对状态，没有新增设备。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeInviteConsumed: {
		"这个邀请已经被使用过。", "当前仍是未配对状态，没有新增设备。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeMembershipNotActive: {
		"这台手机还没有获得确认。", "已保留这次请求，等待主人在另一台设备上确认。",
		action("wait_owner", "refresh", "等待确认", "/api/pairing"),
	},
	domain.CodeInvalidSignature: {
		"无法验证这台机器或这次配对的身份。", "已保留现有内容，没有连接新的机器。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeSpaceMismatch: {
		"这个邀请属于另一个空间。", "已保留当前空间，没有连接新的机器。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeKeyMismatch: {
		"这台机器的身份与目录记录不一致。", "已保留现有内容，没有连接这台机器。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeMembershipRevoked: {
		"这台手机访问这个空间的权限已被撤销。", "已清空可见内容，没有保留节点或工单列表。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeRoleDenied: {
		"当前角色没有执行这项操作的权限。", "查看内容仍然可用，请求没有改变任何状态。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeNodeOutOfScope: {
		"这台机器不在当前设备的可见范围内。", "已保留现有内容，没有显示这台机器的信息。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeCredentialExpired: {
		"访问凭证或离线有效期已到期，需要重新验证身份。", "已停止显示旧内容，没有建立新连接或发送命令。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodePathUnavailable: {
		"暂时无法连接到这台机器。", "已保留上次已知内容，没有显示为最新。",
		action("retry", "retry", "重试", "/api/connect"),
	},
	domain.CodeRelayUnavailable: {
		"暂时无法通过中继连接。", "已保留上次已知内容，没有显示为最新。",
		action("retry", "retry", "重试", "/api/connect"),
	},
	domain.CodeOfflineWritePaused: {
		"控制面离线，新的配对和全局写入已暂停。", "已保留待补操作和上次内容，直连查看与已有会话继续。",
		action("reconnect", "reconnect", "等待重连", "/api/reconnect"),
	},
	domain.CodeControlPlaneOffline: {
		"控制面离线，新的配对和全局写入已暂停。", "已保留待补操作和上次内容，直连查看与已有会话继续。",
		action("reconnect", "reconnect", "等待重连", "/api/reconnect"),
	},
	domain.CodeStaleEpoch: {
		"这个请求基于旧的会话状态。", "没有改变会话或审批状态。",
		action("retry", "retry", "重试", "/api/refresh"),
	},
	domain.CodeApprovalExpired: {
		"这个审批请求已经过期。", "没有批准任何操作，当前会话状态保持不变。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeApprovalNotPending: {
		"这个审批请求已经不再等待处理。", "没有批准任何操作，当前会话状态保持不变。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeApprovalConflict: {
		"这个审批请求已由另一个决定处理。", "没有覆盖已有决定，当前会话状态保持不变。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeInvalidState: {
		"当前会话状态不允许这项操作。", "没有改变会话或审批状态。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeUnsupportedCapability: {
		"当前设备或会话暂不支持这项操作。", "已保留现有内容，没有执行操作。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeEvidenceIncomplete: {
		"交付证据还不完整。", "已保留工单当前状态，没有改变审批或交付结果。",
		action("evidence", "evidence", "查看证据", "/api/overview"),
	},
	domain.CodeReviewRequired: {
		"需要人工查看证据后才能继续。", "已保留工单当前状态，没有自动确认交付。",
		action("evidence", "evidence", "查看证据", "/api/overview"),
	},
	domain.CodeBundleStale: {
		"交付证据已过期，需要重新收集。", "已保留工单当前状态，没有改变审批或交付结果。",
		action("evidence", "evidence", "查看证据", "/api/overview"),
	},
	domain.CodeIllegalTransition: {
		"当前状态不能直接变成目标状态。", "已保留工单当前状态，没有写入更改。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	CodeApprovalUnconfirmed: {
		"已发送，等待确认。还没有收到设备确认，结果尚未确定。", "已保留等待确认状态，可以按本次提交查询真实结果。",
		action("query_confirmation", "reconcile", "查询确认", "/api/approvals/reconcile"),
	},
	CodeUnknownPushEvent: {
		"收到一条无法识别的通知，已忽略。", "已保留现有状态，没有根据通知改变任何内容。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeInvalidPayload: {
		"提交的内容不符合要求。", "已保留现有状态，没有执行操作。",
		action("retry", "retry", "重试", "/api/refresh"),
	},
	domain.CodeNodeRevoked: {
		"这台机器已被移出空间。", "已保留现有内容，没有连接这台机器。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeAuthorizationUnavailable: {
		"暂时无法确认授权信息。", "已保留上次内容，没有建立新连接。",
		action("retry", "retry", "重试", "/api/refresh"),
	},
	domain.CodeTicketNotFound: {
		"这个工单暂时不可见。", "已保留现有工单列表。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeEvidenceDigestMismatch: {
		"证据校验结果不一致。", "已保留工单当前状态，没有确认交付。",
		action("evidence", "evidence", "查看证据", "/api/overview"),
	},
	domain.CodePolicyNotApplicable: {
		"当前规则不适用于这张工单。", "已保留工单当前状态，没有自动确认交付。",
		action("evidence", "evidence", "查看证据", "/api/overview"),
	},
	domain.CodeAttemptNotActive: {
		"这次执行已不在进行中。", "已保留工单当前状态。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeScopeUnchanged: {
		"范围没有变化。", "已保留当前范围。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeCommandExpired: {
		"这次操作已超过有效期。", "没有执行操作，已保留现有状态。",
		action("retry", "retry", "重试", "/api/refresh"),
	},
	domain.CodePreconditionFailed: {
		"操作前检查没有通过。", "没有执行操作，已保留现有状态。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeCommandIDConflict: {
		"这次操作与之前提交的内容不一致。", "没有覆盖之前的操作，已保留现有状态。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeInvalidReadRequest: {
		"这次读取请求无效。", "已保留现有内容，没有读取新数据。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeReadExpired: {
		"这次读取请求已过期。", "已保留现有内容，没有读取新数据。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeInvalidRole: {
		"当前角色设置无效。", "已保留现有内容，没有执行操作。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeInvalidScope: {
		"当前可见范围设置无效。", "已保留现有内容，没有执行操作。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeAgentUnavailable: {
		"这台机器上的 Agent 暂时不可用。", "人工查看与审批仍然可用，没有编造可用性。",
		action("configure_agent", "configure_agent", "在本机 Agent 配置模型", "/api/diagnostics"),
	},
	domain.CodeAgentProtocolError: {
		"Agent 返回了无法理解的结果。", "人工查看与审批仍然可用，没有编造可用性。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeNotFound: {
		"没有找到对应的内容。", "已保留现有内容。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeUnauthenticated: {
		"需要先完成配对。", "当前仍是未配对状态。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
	domain.CodeForbidden: {
		"当前身份不能执行这项操作。", "已保留现有内容，没有执行操作。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeConflict: {
		"内容已被其他操作更新。", "已保留现有状态，没有覆盖更新。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeInternal: {
		"暂时出现内部问题。", "已保留现有内容，没有执行操作。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeApprovalSkipped: {
		"这次审批已跳过。", "没有批准任何操作。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeApprovalInputChanged: {
		"审批对应的操作内容已变化。", "没有批准任何操作，已保留现有状态。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeSlowConsumer: {
		"事件推送跟不上，正在重新读取。", "已保留现有内容，没有显示为最新。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeIdempotencyConflict: {
		"重复提交的内容与之前不一致。", "没有覆盖之前的操作。",
		action("refresh", "refresh", "刷新", "/api/refresh"),
	},
	domain.CodeRequestExpired: {
		"这次请求已过期。", "没有执行操作，已保留现有状态。",
		action("retry", "retry", "重试", "/api/refresh"),
	},
	domain.CodeLastOwnerRequired: {
		"空间至少需要保留一位主人。", "没有移除最后一位主人。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeInsufficientRole: {
		"当前角色权限不足。", "已保留现有内容，没有执行操作。",
		action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	},
	domain.CodeNodeKeyMismatch: {
		"这台机器的身份与目录记录不一致。", "已保留现有内容，没有连接这台机器。",
		action("rescan", "rescan", "重新扫码", "/pair"),
	},
}

func guidanceFor(code string) ErrorView {
	if code == "" {
		code = domain.CodeInternal
	}
	if g, ok := guidanceTable[code]; ok {
		return ErrorView{Code: code, Description: g.description, RetainedState: g.retainedState, NextAction: g.next}
	}
	return ErrorView{
		Code:          code,
		Description:   "操作没有成功，已保留现有内容。",
		RetainedState: "已保留上次已知状态，没有执行更改。",
		NextAction:    action("diagnostics", "diagnostics", "查看诊断", "/api/diagnostics"),
	}
}

// guidanceCodes returns every code with user copy and one primary next step.
func guidanceCodes() []string {
	out := make([]string, 0, len(guidanceTable))
	for code := range guidanceTable {
		out = append(out, code)
	}
	return out
}

func errorViewFor(code string, overrideTarget string) *ErrorView {
	if code == "" {
		return nil
	}
	v := guidanceFor(code)
	if overrideTarget != "" {
		v.NextAction.Target = overrideTarget
	}
	return &v
}

// isKnownGuidanceCode reports whether code has explicit user copy.
func isKnownGuidanceCode(code string) bool {
	_, ok := guidanceTable[code]
	return ok
}
