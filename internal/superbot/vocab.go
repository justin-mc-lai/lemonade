package superbot

import (
	"crypto/sha256"
	"encoding/hex"
)

const (
	StatusGood       = "good"
	StatusActive     = "active"
	StatusPending    = "pending"
	StatusPaused     = "paused"
	StatusError      = "error"
	StatusNeutral    = "neutral"
	UnknownStatus    = "状态未知"
	EventTypeMessage = "superbot_message"
)

func StateTextFor(state string) StateText {
	switch state {
	case GoalStateDrafting:
		return StateText{Value: state, Label: "正在整理目标", Icon: "sparkles", Status: StatusPending, Meaning: "SuperBot 正在生成目标草案"}
	case GoalStateAwaitingConfirmation:
		return StateText{Value: state, Label: "等待确认草案", Icon: "check-circle", Status: StatusPending, Meaning: "草案已就绪，等待你确认后创建目标"}
	case GoalStateStarting:
		return StateText{Value: state, Label: "正在启动", Icon: "rocket", Status: StatusPending, Meaning: "正在准备工作区并启动会话"}
	case GoalStateActive:
		return StateText{Value: state, Label: "进行中", Icon: "play-circle", Status: StatusActive, Meaning: "目标正在会话中推进"}
	case GoalStatePaused:
		return StateText{Value: state, Label: "已暂停", Icon: "pause-circle", Status: StatusPaused, Meaning: "目标已暂停，等待你的下一步"}
	default:
		return StateText{Value: "unknown", Label: UnknownStatus, Icon: "help-circle", Status: StatusNeutral, Meaning: "当前状态无法识别，请返回或重试"}
	}
}

var reasonVocab = map[string]ReasonText{
	// SuperBot new codes.
	"executor_unavailable": {
		Value: "executor_unavailable", Label: "当前执行器不可用", Icon: "plug-off", Status: StatusError,
		Description: "节点确认前没有可用执行器，SuperBot 已暂停且没有切换到其他 Agent。请在设置与诊断检查本机 Agent 后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry_executor", Kind: "retry", Label: "检查后重试", Enabled: true},
	},
	"model_not_available": {
		Value: "model_not_available", Label: "所选模型已不可用", Icon: "alert-triangle", Status: StatusError,
		Description: "节点最新官方模型列表中没有所选模型，SuperBot 已暂停且没有静默换模型。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "reselect_model", Kind: "reselect", Label: "重新选择模型", Enabled: true},
	},
	"executor_fallback_exhausted": {
		Value: "executor_fallback_exhausted", Label: "已达自动替换上限", Icon: "repeat", Status: StatusError,
		Description: "显式允许的替换次数已用完，SuperBot 已暂停。请人工选择一个执行器后再继续。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "choose_executor", Kind: "choose_executor", Label: "手动选择执行器", Enabled: true},
	},
	"executor_confirmation_pending": {
		Value: "executor_confirmation_pending", Label: "等待节点确认执行器", Icon: "clock", Status: StatusPaused,
		Description: "选择已下发，节点尚未确认实际 Driver 与模型；确认前不会标记为运行中。", RetainedState: GoalStateStarting,
		NextAction: NextAction{ID: "wait", Kind: "wait", Label: "等待节点确认", Enabled: false},
	},
	"workspace_drift_detected": {
		Value: "workspace_drift_detected", Label: "位置已漂移，已暂停", Icon: "map-pin-off", Status: StatusPaused,
		Description: "节点复核发现工作区位置与本次下发时不一致，未创建会话、未切换执行器，已完成内容已保留。请重新确认位置或另开新会话。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "reconfirm_location_or_new_session", Kind: "reconfirm_location", Label: "重新确认位置 / 另开新会话", Enabled: true},
	},
	"workspace_stale": {
		Value: "workspace_stale", Label: "位置已过期，已暂停", Icon: "history", Status: StatusPaused,
		Description: "节点报告工作区绑定已过期，未创建会话、未切换执行器，已完成内容已保留。请重新确认位置或另开新会话。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "reconfirm_location_or_new_session", Kind: "reconfirm_location", Label: "重新确认位置 / 另开新会话", Enabled: true},
	},
	"goal_draft_changed": {
		Value: "goal_draft_changed", Label: "草案已更新", Icon: "refresh-cw", Status: StatusPaused,
		Description: "确认的草案摘要与当前草案不一致，需要重新确认最新草案。", RetainedState: GoalStateAwaitingConfirmation,
		NextAction: NextAction{ID: "confirm_latest_draft", Kind: "confirm_draft", Label: "确认最新草案", Enabled: true},
	},
	"no_available_agent_model": {
		Value: "no_available_agent_model", Label: "没有可用的 Agent 和默认模型", Icon: "alert-circle", Status: StatusError,
		Description: "授权节点上没有同时可用且配置了默认模型的 Agent。请先在本机 Agent CLI 配置默认模型，或选择其他节点。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "configure_agent_or_node", Kind: "configure_agent", Label: "配置本机 Agent 或切换节点", Enabled: true},
	},
	"superbot_executor_unavailable": {
		Value: "superbot_executor_unavailable", Label: "自动执行不可用", Icon: "plug-off", Status: StatusError,
		Description: "当前没有可用的授权节点执行器来代表 SuperBot 执行动作。请确认桌面端在线并已连接节点后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry_executor", Kind: "retry", Label: "重试", Enabled: true},
	},
	"superbot_timeout": {
		Value: "superbot_timeout", Label: "执行超时", Icon: "clock", Status: StatusError,
		Description: "节点上的 Agent 在限定时间内没有返回权威结果。可以重试或替换会话。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"agent_approval_required": {
		Value: "agent_approval_required", Label: "需要处理 Agent 审批", Icon: "shield-alert", Status: StatusPaused,
		Description: "Agent 请求工具审批，SuperBot 不会替你自动批准。请在会话审批中处理后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "review_approval", Kind: "review_approval", Label: "处理审批", Enabled: true},
	},
	"goal_draft_invalid": {
		Value: "goal_draft_invalid", Label: "草案无效", Icon: "file-x", Status: StatusError,
		Description: "Agent 返回的草案不完整或不合法。可以重试生成新草案。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry_draft", Kind: "retry", Label: "重试生成草案", Enabled: true},
	},
	"goal_clarification_required": {
		Value: "goal_clarification_required", Label: "需要补充信息", Icon: "message-circle", Status: StatusPaused,
		Description: "SuperBot 需要你补充一个信息才能继续整理目标。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "answer_clarification", Kind: "answer_clarification", Label: "补充信息", Enabled: true},
	},
	"model_label_mismatch": {
		Value: "model_label_mismatch", Label: "启动的模型与选择不一致", Icon: "alert-triangle", Status: StatusError,
		Description: "节点实际启动的默认模型与探测选择的模型不一致，SuperBot 未发送任何内容并已暂停。请检查 Agent CLI 默认模型后重试或替换会话。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "replace_session", Kind: "replace_session", Label: "替换会话", Enabled: true},
	},
	"session_replace_failed": {
		Value: "session_replace_failed", Label: "替换会话失败", Icon: "repeat", Status: StatusError,
		Description: "替换会话未能完成，原目标状态与会话已保留。可以重试替换。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry_replace", Kind: "replace_session", Label: "重试替换会话", Enabled: true},
	},
	"superbot_interrupted": {
		Value: "superbot_interrupted", Label: "执行被中断", Icon: "power-off", Status: StatusPaused,
		Description: "控制面在目标执行过程中重启，已暂停并保留目标。可以重试继续。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},

	// Shared change 1/6/7/8 codes.
	"invalid_signature": {
		Value: "invalid_signature", Label: "签名无效", Icon: "shield-x", Status: StatusError,
		Description: "请求签名无法验证。请重新确认设备身份或重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"space_mismatch": {
		Value: "space_mismatch", Label: "不属于当前空间", Icon: "alert-triangle", Status: StatusError,
		Description: "请求与当前空间不一致。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"membership_revoked": {
		Value: "membership_revoked", Label: "设备授权已撤销", Icon: "shield-x", Status: StatusError,
		Description: "当前设备授权已被撤销，请重新配对后再操作。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "repair_pairing", Kind: "repair_pairing", Label: "重新配对设备", Enabled: true},
	},
	"membership_not_active": {
		Value: "membership_not_active", Label: "设备当前不可用", Icon: "shield-off", Status: StatusError,
		Description: "当前设备成员资格尚未生效或已停用。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"insufficient_role": {
		Value: "insufficient_role", Label: "权限不足", Icon: "lock", Status: StatusError,
		Description: "当前设备没有执行该操作的权限。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"node_out_of_scope": {
		Value: "node_out_of_scope", Label: "节点超出授权范围", Icon: "map-pin-off", Status: StatusError,
		Description: "目标或请求包含当前设备无权访问的节点。请调整节点选择后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "choose_node", Kind: "choose_node", Label: "选择授权节点", Enabled: true},
	},
	"invalid_payload": {
		Value: "invalid_payload", Label: "输入内容无效", Icon: "file-x", Status: StatusError,
		Description: "请求字段格式或取值不符合要求，请检查后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "修正后重试", Enabled: true},
	},
	"command_id_conflict": {
		Value: "command_id_conflict", Label: "重复命令内容冲突", Icon: "copy-x", Status: StatusError,
		Description: "同一个命令编号被用于不同内容，本次操作未执行。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重新发起", Enabled: true},
	},
	"command_expired": {
		Value: "command_expired", Label: "命令已过期", Icon: "clock", Status: StatusError,
		Description: "命令在节点确认前已超过有效时间，SuperBot 不会假装成功。请重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"request_expired": {
		Value: "request_expired", Label: "请求已过期", Icon: "clock", Status: StatusError,
		Description: "签名请求已超过有效期，请重新刷新后再操作。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重新刷新", Enabled: true},
	},
	"invalid_state": {
		Value: "invalid_state", Label: "当前状态不允许此操作", Icon: "ban", Status: StatusError,
		Description: "目标、会话或工作区当前状态不允许该操作。请查看目标状态后选择可用的下一步。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"not_found": {
		Value: "not_found", Label: "未找到对象", Icon: "search-x", Status: StatusError,
		Description: "请求的目标或对象不存在。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"offline_write_paused": {
		Value: "offline_write_paused", Label: "控制面离线，写入已暂停", Icon: "wifi-off", Status: StatusPaused,
		Description: "当前无法连接控制面，所有写入已暂停，现有状态会保留。恢复连接后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "恢复连接后重试", Enabled: true},
	},
	"agent_unavailable": {
		Value: "agent_unavailable", Label: "Agent 不可用", Icon: "plug-off", Status: StatusError,
		Description: "节点上的 Agent 当前不可用。请检查本机 Agent CLI 或选择其他节点后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "configure_agent", Kind: "configure_agent", Label: "配置本机 Agent 或切换节点", Enabled: true},
	},
	"agent_protocol_error": {
		Value: "agent_protocol_error", Label: "Agent 返回异常", Icon: "alert-triangle", Status: StatusError,
		Description: "与 Agent CLI 通信时出现异常，可以重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"unsupported_capability": {
		Value: "unsupported_capability", Label: "当前不支持该操作", Icon: "ban", Status: StatusError,
		Description: "当前端或节点不支持该操作。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "返回", Enabled: true},
	},
	"path_unavailable": {
		Value: "path_unavailable", Label: "连接路径不可用", Icon: "wifi-off", Status: StatusError,
		Description: "到节点或控制面的连接暂时不可用，稍后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"node_revoked": {
		Value: "node_revoked", Label: "节点已撤销", Icon: "server-off", Status: StatusError,
		Description: "目标节点已从当前空间撤销，请选择其他授权节点。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "choose_node", Kind: "choose_node", Label: "选择其他节点", Enabled: true},
	},
	"credential_expired": {
		Value: "credential_expired", Label: "凭证已过期", Icon: "key-round", Status: StatusError,
		Description: "目录凭证已过期，请刷新后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "刷新后重试", Enabled: true},
	},
	"authorization_unavailable": {
		Value: "authorization_unavailable", Label: "暂时无法验证授权", Icon: "shield-question", Status: StatusError,
		Description: "当前无法读取授权目录，操作已暂停并保留。请稍后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"lease_conflict": {
		Value: "lease_conflict", Label: "工作区正被占用", Icon: "lock", Status: StatusError,
		Description: "目标工作区正被其他任务占用，SuperBot 未继续启动。请稍后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"lease_not_active": {
		Value: "lease_not_active", Label: "工作区使用已失效", Icon: "lock-open", Status: StatusError,
		Description: "工作区占用当前不是有效状态，可以重试或替换会话。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"stale_lease": {
		Value: "stale_lease", Label: "工作区版本已过期", Icon: "history", Status: StatusError,
		Description: "工作区占用状态已变化，SuperBot 未继续推进。可以重试或替换会话。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"invalid_base_ref": {
		Value: "invalid_base_ref", Label: "基础分支无效", Icon: "git-branch", Status: StatusError,
		Description: "工作区仓库的基础分支无法使用，请调整仓库配置后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"unsafe_workspace_path": {
		Value: "unsafe_workspace_path", Label: "工作区路径不安全", Icon: "alert-triangle", Status: StatusError,
		Description: "节点拒绝了一个不安全的工作区路径，未启动会话。请检查节点工作区配置。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"worktree_conflict": {
		Value: "worktree_conflict", Label: "工作区存在冲突", Icon: "git-merge", Status: StatusError,
		Description: "节点上的工作区存在冲突，SuperBot 已暂停。请稍后重试。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"dirty_workspace": {
		Value: "dirty_workspace", Label: "工作区有未提交改动", Icon: "file-warning", Status: StatusPaused,
		Description: "工作区仍有未提交改动，已保留内容未清理。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
	"checkpoint_limit": {
		Value: "checkpoint_limit", Label: "检查点数量已达上限", Icon: "layers", Status: StatusError,
		Description: "工作区检查点达到上限，无法记录新的进度。请稍后重试或替换会话。", RetainedState: GoalStatePaused,
		NextAction: NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
	},
}

var genericNextAction = NextAction{ID: "retry", Kind: "retry", Label: "重试或返回", Enabled: true}

func ReasonTextFor(code string) ReasonText {
	if rt, ok := reasonVocab[code]; ok {
		return rt
	}
	return ReasonText{
		Value: "unknown", Label: UnknownStatus, Icon: "help-circle", Status: StatusNeutral,
		Description: "出现了无法识别的原因，请重试或返回上一层。", RetainedState: "",
		NextAction: genericNextAction,
	}
}

func ReminderTextFor(kind string) ReminderText {
	switch kind {
	case ReminderDraftReady:
		return ReminderText{Value: kind, Label: "草案已就绪", Icon: "file-check", Status: StatusPending}
	case ReminderGoalPaused:
		return ReminderText{Value: kind, Label: "目标已暂停", Icon: "pause-circle", Status: StatusPaused}
	case ReminderTicketCreated:
		return ReminderText{Value: kind, Label: "目标已创建", Icon: "clipboard-check", Status: StatusPending}
	case ReminderSessionStarted:
		return ReminderText{Value: kind, Label: "会话已启动", Icon: "play-circle", Status: StatusActive}
	case ReminderApprovalRequired:
		return ReminderText{Value: kind, Label: "需要处理审批", Icon: "shield-alert", Status: StatusPaused}
	case ReminderSessionReplaced:
		return ReminderText{Value: kind, Label: "会话已替换", Icon: "repeat", Status: StatusActive}
	case ReminderReplaceFailed:
		return ReminderText{Value: kind, Label: "替换会话失败", Icon: "repeat", Status: StatusError}
	default:
		return ReminderText{Value: "unknown", Label: UnknownStatus, Icon: "help-circle", Status: StatusNeutral}
	}
}

func ReminderCategory(kind string) string {
	switch kind {
	case ReminderDraftReady, ReminderTicketCreated, ReminderSessionStarted, ReminderSessionReplaced:
		return "progress"
	default:
		return "reminder"
	}
}

func MessageEventID(goalID, kind, reasonCode string, seq int64) string {
	sum := sha256.Sum256([]byte(goalID + "|" + kind + "|" + reasonCode + "|" + itoa64(seq)))
	return "evt_" + hex.EncodeToString(sum[:])[:24]
}

func itoa64(n int64) string {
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

// ViewFor fills the server-rendered vocabulary fields on a goal view.
func ViewFor(g Goal, messages []Message) GoalView {
	st := StateTextFor(g.State)
	rv := ReasonTextFor(g.ReasonCode)
	v := GoalView{
		Goal: g, StateLabel: st.Label, StateIcon: st.Icon, StateStatus: st.Status,
		ReasonLabel: rv.Label, ReasonMeaning: rv.Description, ReasonIcon: rv.Icon,
		ReasonStatus: rv.Status, ReminderCount: len(messages),
	}
	if g.ReasonCode != "" {
		na := rv.NextAction
		v.NextAction = &na
	} else if na, ok := nextActionForState(g); ok {
		v.NextAction = &na
	}
	for _, m := range messages {
		rt := ReminderTextFor(m.ReminderKind)
		v.Messages = append(v.Messages, MessageView{Message: m, ReminderLabel: rt.Label, Icon: rt.Icon, Status: rt.Status})
	}
	return v
}

func nextActionForState(g Goal) (NextAction, bool) {
	switch g.State {
	case GoalStateAwaitingConfirmation:
		return NextAction{ID: "confirm_draft", Kind: "confirm_draft", Label: "确认草案", Enabled: true}, true
	case GoalStateDrafting:
		return NextAction{ID: "wait", Kind: "wait", Label: "等待整理完成", Enabled: false}, true
	case GoalStateStarting:
		return NextAction{ID: "wait", Kind: "wait", Label: "正在启动", Enabled: false}, true
	case GoalStateActive:
		return NextAction{ID: "open_session", Kind: "open_session", Label: "查看会话进展", Enabled: true}, true
	}
	return NextAction{}, false
}

// Dictionary returns the shared SuperBot vocabulary for HTTP /api/dictionary.
func Dictionary() map[string]any {
	states := map[string]StateText{}
	for _, s := range []string{GoalStateDrafting, GoalStateAwaitingConfirmation, GoalStateStarting, GoalStateActive, GoalStatePaused} {
		states[s] = StateTextFor(s)
	}
	reasons := map[string]ReasonText{}
	for k, v := range reasonVocab {
		reasons[k] = v
	}
	reminders := map[string]ReminderText{}
	for _, k := range []string{ReminderDraftReady, ReminderGoalPaused, ReminderTicketCreated, ReminderSessionStarted, ReminderApprovalRequired, ReminderSessionReplaced, ReminderReplaceFailed} {
		reminders[k] = ReminderTextFor(k)
	}
	return map[string]any{
		"states": states, "reasons": reasons, "reminders": reminders,
		"unknown_label": UnknownStatus,
		"next_actions": map[string]NextAction{
			"retry": NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true},
		},
	}
}

// ConfirmFailureLabel returns the stable user-facing reason for a node
// confirmation failure. Raw protocol codes never reach the read model.
func ConfirmFailureLabel(code string) string {
	if code == "" {
		return ""
	}
	rt := ReasonTextFor(code)
	if rt.Value == "unknown" {
		return "执行器未能确认，请检查后重试"
	}
	return rt.Label
}

// NextActionForCode exposes the single primary next action for a code.
func NextActionForCode(code string) NextAction {
	return ReasonTextFor(code).NextAction
}
