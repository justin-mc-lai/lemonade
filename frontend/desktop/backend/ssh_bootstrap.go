package desktop

import (
	"context"
	"sync"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/sshbootstrap"
)

// AddMachineView is the ordinary user-facing add-machine screen. It exposes
// only the two product decisions (choose target, confirm plan) and never
// includes internal object names or credential fields.
type AddMachineView struct {
	Step           string      `json:"step"`
	Title          string      `json:"title"`
	Machines       []string    `json:"machines"`
	ManualInput    bool        `json:"manual_input"`
	AliasListError string      `json:"alias_list_error,omitempty"`
	Plan           *PlanView   `json:"plan,omitempty"`
	Status         StatusText  `json:"status"`
	Progress       string      `json:"progress"`
	Risk           string      `json:"risk"`
	NextAction     NextAction  `json:"next_action"`
	Error          *ErrorView  `json:"error,omitempty"`
	DecisionCount  int         `json:"decision_count"`
	NewConcepts    int         `json:"new_concepts"`
	Diagnostics    Diagnostics `json:"diagnostics,omitempty"`
}

// PlanView is the confirmation screen. Its digest binds the artifact fields
// and the existing daemon version so a stale confirmation cannot authorize a
// different artifact.
type PlanView struct {
	ArtifactName          string   `json:"artifact_name"`
	ArtifactVersion       string   `json:"artifact_version"`
	ArtifactSHA256        string   `json:"artifact_sha256"`
	ArtifactPlatform      string   `json:"artifact_platform"`
	ArtifactArch          string   `json:"artifact_arch"`
	SignatureState        string   `json:"signature_state"`
	ExistingDaemonVersion string   `json:"existing_daemon_version"`
	OS                    string   `json:"os"`
	Arch                  string   `json:"arch"`
	RunUser               string   `json:"run_user"`
	SUDORequired          bool     `json:"sudo_required"`
	ServiceMode           string   `json:"service_mode"`
	DiskOK                bool     `json:"disk_ok"`
	NetworkPaths          []string `json:"network_paths"`
	Writes                []string `json:"writes"`
	ServiceChanges        []string `json:"service_changes"`
	EnrollmentAction      string   `json:"-"`
	Rollback              string   `json:"rollback"`
	Uninstall             string   `json:"uninstall"`
	PlanDigest            string   `json:"plan_digest"`
}

// ErrorView gives user vocabulary for a stable code and exactly one primary
// next action.
type ErrorView struct {
	// Code stays out of the ordinary JSON view; it is shown only through the
	// collapsed diagnostics endpoint. User copy carries the meaning.
	Code         string     `json:"-"`
	Title        string     `json:"title"`
	WhatHappened string     `json:"what_happened"`
	Kept         string     `json:"kept"`
	NextAction   NextAction `json:"next_action"`
}

// SelectTargetRequest accepts either a configured alias or manual input.
type SelectTargetRequest struct {
	Alias     string `json:"alias,omitempty"`
	Target    string `json:"target,omitempty"`
	Bootstrap string `json:"bootstrap,omitempty"`
}

// ConfirmPlanRequest binds confirmation to the displayed plan digest.
type ConfirmPlanRequest struct {
	PlanDigest string `json:"plan_digest"`
}

// SSHFlow is the backend boundary for the add-machine flow.
type SSHFlow interface {
	Initial(ctx context.Context) (AddMachineView, error)
	SelectTarget(ctx context.Context, req SelectTargetRequest) (AddMachineView, error)
	ConfirmPlan(ctx context.Context, req ConfirmPlanRequest) (AddMachineView, error)
	Cancel(ctx context.Context) (AddMachineView, error)
	Diagnostics(ctx context.Context) (Diagnostics, error)
}

// FriendlyErrorFor maps every stable code to user vocabulary and one primary
// next action. No stable code maps to more than one primary action.
func FriendlyErrorFor(code string) ErrorView {
	view := ErrorView{Code: code}
	switch code {
	case sshbootstrap.CodeConfigParseFailed:
		view.Title, view.WhatHappened = "无法读取本机 SSH 配置", "系统 OpenSSH 拒绝或无法解析当前配置，仍可手工输入机器地址。"
		view.NextAction = NextAction{ID: "retry_config", Kind: "retry", Label: "重新读取配置", Enabled: true}
	case sshbootstrap.CodeSSHConnectFailed:
		view.Title, view.WhatHappened = "无法连接到机器", "系统 OpenSSH 未能建立连接，已保留原有机器和计划。"
		view.NextAction = NextAction{ID: "retry_connect", Kind: "retry", Label: "重试连接", Enabled: true}
	case sshbootstrap.CodeAuthFailed:
		view.Title, view.WhatHappened = "登录被拒绝", "系统 OpenSSH 认证没有通过，已保留原有机器和计划。"
		view.NextAction = NextAction{ID: "retry_auth", Kind: "retry", Label: "重试连接", Enabled: true}
	case sshbootstrap.CodeHostKeyUnknown:
		view.Title, view.WhatHappened = "尚未确认这台机器", "请在本机终端按系统提示确认机器身份。"
		view.NextAction = NextAction{ID: "open_terminal", Kind: "open_terminal", Label: "在本机终端确认", Enabled: true}
	case sshbootstrap.CodeHostKeyChanged:
		view.Title, view.WhatHappened = "机器身份发生变化", "系统 OpenSSH 发现记录不一致，已在写入前中止。"
		view.NextAction = NextAction{ID: "open_terminal_host_key", Kind: "open_terminal", Label: "在本机终端处理机器身份", Enabled: true}
	case sshbootstrap.CodeUnsupportedOS:
		view.Title, view.WhatHappened = "这台机器暂不支持自动安装", "系统不在 macOS 或 Linux 范围，尚未做任何写入。"
		view.NextAction = NextAction{ID: "view_manual", Kind: "view_diagnostics", Label: "查看手动安装说明", Enabled: true}
	case sshbootstrap.CodeMissingSudo:
		view.Title, view.WhatHappened = "需要系统级权限", "目标机器没有可用的系统级提权，尚未写入。"
		view.NextAction = NextAction{ID: "retry_sudo", Kind: "retry", Label: "配置系统权限后重试", Enabled: true}
	case sshbootstrap.CodeNodeConflict:
		view.Title, view.WhatHappened = "这台机器已有其他身份", "已停止覆盖并保留原有身份。"
		view.NextAction = NextAction{ID: "adopt_existing", Kind: "adopt_existing", Label: "采用已有机器", Enabled: true}
	case sshbootstrap.CodeArtifactSignatureInvalid:
		view.Title, view.WhatHappened = "安装包签名无效", "未请求权限、未传输、未写入机器。"
		view.NextAction = NextAction{ID: "retry_artifact", Kind: "retry", Label: "重新获取安装包后重试", Enabled: true}
	case sshbootstrap.CodeArtifactChecksumMismatch:
		view.Title, view.WhatHappened = "安装包校验不一致", "未请求权限、未传输、未写入机器。"
		view.NextAction = NextAction{ID: "retry_artifact", Kind: "retry", Label: "重新获取安装包后重试", Enabled: true}
	case sshbootstrap.CodeNodeKeyMismatch:
		view.Title, view.WhatHappened = "机器身份与记录不一致", "已拒绝登记并保留原有记录。"
		view.NextAction = NextAction{ID: "view_diag_node_key", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodeServiceNotStarted:
		view.Title, view.WhatHappened = "服务没有启动成功", "已停止半成品服务、清理临时文件，旧版本保持不变。"
		view.NextAction = NextAction{ID: "retry_service", Kind: "retry", Label: "重试安装", Enabled: true}
	case sshbootstrap.CodeRuntimePathUnreachable:
		view.Title, view.WhatHappened = "服务暂时无法通过运行时路径连接", "安装已完成，但健康检查未通过。"
		view.NextAction = NextAction{ID: "retry_health", Kind: "retry_health", Label: "重试健康检查", Enabled: true}
	case sshbootstrap.CodeTicketReused:
		view.Title, view.WhatHappened = "本次接入已完成，不能重复使用", "不创建新机器。"
		view.NextAction = NextAction{ID: "view_diag_reused", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodeTicketExpired:
		view.Title, view.WhatHappened = "本次接入授权已过期", "不创建新机器。"
		view.NextAction = NextAction{ID: "view_diag_expired", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodeTicketRevoked:
		view.Title, view.WhatHappened = "本次接入授权已撤销", "不创建新机器。"
		view.NextAction = NextAction{ID: "view_diag_revoked", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodeTicketSpaceMismatch:
		view.Title, view.WhatHappened = "接入授权与当前空间不匹配", "不创建新机器。"
		view.NextAction = NextAction{ID: "view_diag_space", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodeTicketDeviceMismatch:
		view.Title, view.WhatHappened = "接入授权与当前设备不匹配", "不创建新机器。"
		view.NextAction = NextAction{ID: "view_diag_device", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodeTicketOperatorMismatch:
		view.Title, view.WhatHappened = "接入授权与当前操作者不匹配", "不创建新机器。"
		view.NextAction = NextAction{ID: "view_diag_operator", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodeTicketRegionMismatch:
		view.Title, view.WhatHappened = "接入授权与目标区域不匹配", "不创建新机器。"
		view.NextAction = NextAction{ID: "view_diag_region", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodePermissionCeilingExceeded:
		view.Title, view.WhatHappened = "请求的权限超出本次接入上限", "不创建新机器，不扩大权限。"
		view.NextAction = NextAction{ID: "view_diag_ceiling", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	case sshbootstrap.CodeInsufficientRole:
		view.Title, view.WhatHappened = "当前角色不足以登记这台机器", "不创建新机器，不扩大权限。"
		view.NextAction = NextAction{ID: "view_diag_role", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	default:
		view.Title, view.WhatHappened = "操作没有完成", "已保留原有机器和信息。"
		view.NextAction = NextAction{ID: "view_diag_generic", Kind: "view_diagnostics", Label: "查看诊断", Enabled: true}
	}
	view.Kept = "原有版本和原有机器保持不变。"
	return view
}

// PlanViewFrom maps the bootstrap plan into the user-facing confirmation view.
func PlanViewFrom(p sshbootstrap.InstallPlan) *PlanView {
	return &PlanView{
		ArtifactName: p.ArtifactName, ArtifactVersion: p.ArtifactVersion,
		ArtifactSHA256: p.ArtifactSHA256, ArtifactPlatform: p.ArtifactPlatform,
		ArtifactArch: p.ArtifactArch, SignatureState: p.SignatureState,
		ExistingDaemonVersion: p.ExistingDaemonVersion,
		OS:                    p.OS, Arch: p.Arch, RunUser: p.RunUser, SUDORequired: p.SUDORequired,
		ServiceMode: p.ServiceMode, DiskOK: p.DiskOK,
		NetworkPaths:     append([]string(nil), p.NetworkPaths...),
		Writes:           append([]string(nil), p.Writes...),
		ServiceChanges:   append([]string(nil), p.ServiceChanges...),
		EnrollmentAction: p.EnrollmentAction, Rollback: p.Rollback, Uninstall: p.Uninstall,
		PlanDigest: sshbootstrap.PlanDigest(p),
	}
}

// NewAddMachineView builds the initial screen. Alias listing failures never
// block manual input and show the stable config_parse_failed reason.
func NewAddMachineView(aliases []string, aliasErr error) AddMachineView {
	v := AddMachineView{
		Step: "choose_target", Title: "添加一台机器",
		Machines: aliases, ManualInput: true,
		Status: statusText(StatusEmpty), Progress: "选择要接入的机器",
		Risk: "还没有写入任何机器", DecisionCount: 1, NewConcepts: 0,
		NextAction: NextAction{ID: "choose_target", Kind: "choose_target", Label: "选择机器", Enabled: true},
	}
	if aliasErr != nil {
		v.AliasListError = sshbootstrap.CodeConfigParseFailed
		v.Error = ptrError(FriendlyErrorFor(sshbootstrap.CodeConfigParseFailed))
		v.NextAction = v.Error.NextAction
	}
	return v
}

func ptrError(e ErrorView) *ErrorView { return &e }

// RedactedAddMachineDiagnostics returns only diagnostic-safe fields.
func RedactedAddMachineDiagnostics(j *sshbootstrap.NodeBootstrap) Diagnostics {
	if j == nil {
		return Diagnostics{}
	}
	raw := j.RedactedDiagnostics()
	d := Diagnostics{ReasonCode: stringify(raw["error_code"])}
	if state, ok := raw["state"].(string); ok {
		d.ProtocolStatus = state
	}
	if j.Result.RuntimeCheck.PathKind != "" {
		d.ConnectionPath = j.Result.RuntimeCheck.PathKind
	}
	d.ReasonNote = reasonNote(d.ReasonCode)
	d.KeyFingerprint = "[redacted]"
	return d
}

func stringify(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// SystemSSHFlow is the desktop-owned flow: alias listing, manual target
// parsing, system `ssh -G` resolution, and read-only probe. Remote writes are
// not performed until a plan is confirmed, and are delegated to ConfirmFunc.
type SystemSSHFlow struct {
	Home      string
	Runner    sshbootstrap.CommandRunner
	AliasesFn func() ([]string, error)
	ConfirmFn func(ctx context.Context, digest string) (*sshbootstrap.InstallPlan, string, error)
	// Production is the real desktop bootstrap flow. When set, SelectTarget and
	// ConfirmPlan run the production flow instead of the legacy stub Runner.
	Production    *sshbootstrap.ProductionFlow
	ConfigErrCode string

	mu          sync.Mutex
	planView    *PlanView
	plan        *sshbootstrap.InstallPlan
	job         *sshbootstrap.NodeBootstrap
	bootstrapID string
}

func (f *SystemSSHFlow) Initial(ctx context.Context) (AddMachineView, error) {
	var aliases []string
	var err error
	if f.AliasesFn != nil {
		aliases, err = f.AliasesFn()
	} else {
		aliases, err = sshbootstrap.ListHostAliases(f.Home)
	}
	return NewAddMachineView(aliases, err), nil
}

func (f *SystemSSHFlow) SelectTarget(ctx context.Context, req SelectTargetRequest) (AddMachineView, error) {
	var target sshbootstrap.Target
	if req.Alias != "" {
		target = sshbootstrap.Target{Alias: req.Alias}
	} else {
		parsed, err := sshbootstrap.ParseManualTarget(req.Target)
		if err != nil {
			return errorView(err), nil
		}
		target = parsed
	}
	if f.Production == nil && f.ConfigErrCode != "" {
		return errorViewForJob(f.ConfigErrCode, nil), nil
	}
	if f.Production != nil {
		job, plan, err := f.Production.Prepare(ctx, req.Bootstrap, target)
		if err != nil {
			code := errorCodeOf(err)
			f.mu.Lock()
			if job != nil {
				f.job = job
				f.plan = job.Plan
				f.bootstrapID = job.BootstrapID
				if job.Plan != nil {
					f.planView = PlanViewFrom(*job.Plan)
				}
			}
			f.mu.Unlock()
			return errorViewForJob(code, job), nil
		}
		f.mu.Lock()
		f.plan = &plan
		f.job = job
		f.bootstrapID = job.BootstrapID
		f.planView = PlanViewFrom(plan)
		f.mu.Unlock()
		return AddMachineView{
			Step: "confirm_plan", Title: "确认安装计划",
			Plan: f.planView, ManualInput: true,
			Status: statusText(StatusInProgress), Progress: "已读取机器信息，等待确认安装计划",
			Risk: "确认后才会写入机器", DecisionCount: 2, NewConcepts: 0,
			NextAction:  NextAction{ID: "confirm_plan", Kind: "confirm_plan", Label: "确认安装计划", Enabled: true},
			Diagnostics: RedactedAddMachineDiagnostics(job),
		}, nil
	}
	if f.Runner == nil {
		return errorView(&sshbootstrap.CanonicalError{Code: sshbootstrap.CodeSSHConnectFailed, Stage: "probe"}), nil
	}
	resolved, err := sshbootstrap.ResolveTarget(ctx, f.Runner, target)
	if err != nil {
		return errorView(err), nil
	}
	probe, err := sshbootstrap.ProbeOverSSH(ctx, f.Runner, target, resolved)
	if err != nil {
		return errorView(err), nil
	}
	job := sshbootstrap.NewNodeBootstrap(req.Bootstrap, "", "", "", target)
	plan, err := probeToPlan(probe)
	if err != nil {
		return errorView(err), nil
	}
	job.Plan = &plan
	f.mu.Lock()
	f.plan = &plan
	f.job = job
	f.planView = PlanViewFrom(plan)
	f.mu.Unlock()
	v := AddMachineView{
		Step: "confirm_plan", Title: "确认安装计划",
		Plan: f.planView, ManualInput: true,
		Status: statusText(StatusInProgress), Progress: "已读取机器信息，等待确认安装计划",
		Risk: "确认后才会写入机器", DecisionCount: 2, NewConcepts: 0,
		NextAction:  NextAction{ID: "confirm_plan", Kind: "confirm_plan", Label: "确认安装计划", Enabled: true},
		Diagnostics: RedactedAddMachineDiagnostics(job),
	}
	return v, nil
}

func probeToPlan(p sshbootstrap.ProbeResult) (sshbootstrap.InstallPlan, error) {
	if p.OS != "darwin" && p.OS != "linux" {
		return sshbootstrap.InstallPlan{}, &sshbootstrap.CanonicalError{Code: sshbootstrap.CodeUnsupportedOS, Stage: "probe"}
	}
	if p.RunUser != p.SSHLoginUser {
		return sshbootstrap.InstallPlan{}, &sshbootstrap.CanonicalError{Code: sshbootstrap.CodeMissingSudo, Stage: "probe"}
	}
	return sshbootstrap.InstallPlan{
		OS: p.OS, Arch: p.Arch, DiskOK: p.DiskOK, NetworkPaths: p.NetworkPaths,
		ExistingDaemonVersion: p.ExistingDaemonVersion, ExistingNodeIdentity: p.ExistingNodeIdentity,
		InstallDir: p.InstallDir, ServiceMode: p.ServiceMode, RunUser: p.RunUser,
		SUDORequired: p.SUDORequired, Writes: p.Writes, ServiceChanges: p.ServiceChanges,
		EnrollmentAction: p.EnrollmentAction, Rollback: p.Rollback, Uninstall: p.Uninstall,
		SignatureState: sshbootstrap.SignatureUnverified,
	}, nil
}

func (f *SystemSSHFlow) ConfirmPlan(ctx context.Context, req ConfirmPlanRequest) (AddMachineView, error) {
	f.mu.Lock()
	plan := f.plan
	job := f.job
	bootstrapID := f.bootstrapID
	f.mu.Unlock()
	if f.Production != nil {
		if bootstrapID == "" {
			return errorViewForJob(sshbootstrap.CodeArtifactSignatureInvalid, job), nil
		}
		updatedJob, updatedPlan, err := f.Production.Confirm(ctx, bootstrapID, req.PlanDigest)
		if err != nil {
			code := errorCodeOf(err)
			diagJob := updatedJob
			if diagJob != nil {
				clone := *diagJob
				clone.Result.ErrorCode = code
				diagJob = &clone
			} else if job != nil {
				clone := *job
				clone.Result.ErrorCode = code
				diagJob = &clone
			}
			f.mu.Lock()
			if diagJob != nil {
				f.job = diagJob
			}
			f.mu.Unlock()
			return errorViewForJob(code, diagJob), nil
		}
		f.mu.Lock()
		f.job = updatedJob
		f.plan = &updatedPlan
		f.planView = PlanViewFrom(updatedPlan)
		f.mu.Unlock()
		return AddMachineView{
			Step: "done", Title: "机器已接入",
			Plan: PlanViewFrom(updatedPlan), Status: statusText(StatusSuccess),
			Progress: "机器已接入并保持在线", Risk: "可以关闭本窗口", DecisionCount: 2, NewConcepts: 0,
			NextAction:  NextAction{ID: "done", Kind: "done", Label: "完成", Enabled: true},
			Diagnostics: RedactedAddMachineDiagnostics(updatedJob),
		}, nil
	}
	if plan == nil || req.PlanDigest == "" || req.PlanDigest != sshbootstrap.PlanDigest(*plan) {
		return errorView(&sshbootstrap.CanonicalError{Code: sshbootstrap.CodeArtifactSignatureInvalid, Stage: "plan_ack"}), nil
	}
	if f.ConfirmFn == nil {
		return errorView(&sshbootstrap.CanonicalError{Code: sshbootstrap.CodeServiceNotStarted, Stage: "confirm"}), nil
	}
	updated, code, err := f.ConfirmFn(ctx, req.PlanDigest)
	if err != nil {
		if code == "" {
			code = sshbootstrap.CodeServiceNotStarted
		}
		return errorView(&sshbootstrap.CanonicalError{Code: code, Stage: "confirm"}), nil
	}
	if updated != nil {
		plan = updated
	}
	v := AddMachineView{
		Step: "done", Title: "机器已接入",
		Plan: PlanViewFrom(*plan), Status: statusText(StatusSuccess),
		Progress: "机器已接入并保持在线", Risk: "可以关闭本窗口", DecisionCount: 2, NewConcepts: 0,
		NextAction:  NextAction{ID: "done", Kind: "done", Label: "完成", Enabled: true},
		Diagnostics: RedactedAddMachineDiagnostics(job),
	}
	return v, nil
}

// Cancel stops the active bootstrap through the production flow, clears local
// view state, and returns the initial screen. It is safe before any job exists.
func (f *SystemSSHFlow) Cancel(ctx context.Context) (AddMachineView, error) {
	f.mu.Lock()
	bootstrapID := f.bootstrapID
	job := f.job
	f.plan = nil
	f.job = nil
	f.planView = nil
	f.bootstrapID = ""
	f.mu.Unlock()
	code := ""
	if f.Production != nil && bootstrapID != "" {
		cancelled, err := f.Production.Cancel(ctx, bootstrapID)
		if err != nil {
			code = errorCodeOf(err)
		}
		if cancelled != nil {
			job = cancelled
		}
	}
	view := NewAddMachineView(nil, nil)
	view.Progress = "已取消，未保留半成品"
	view.Risk = "原有版本和原有机器保持不变。"
	if code != "" && code != sshbootstrap.CodeTicketReused {
		view.Error = ptrError(FriendlyErrorFor(code))
		view.NextAction = view.Error.NextAction
		view.Diagnostics = RedactedAddMachineDiagnostics(job)
	}
	return view, nil
}

func (f *SystemSSHFlow) Diagnostics(ctx context.Context) (Diagnostics, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return RedactedAddMachineDiagnostics(f.job), nil
}

func errorCodeOf(err error) string {
	code := sshbootstrap.CodeSSHConnectFailed
	if ce, ok := err.(*sshbootstrap.CanonicalError); ok && ce.Code != "" {
		return ce.Code
	}
	if de, ok := domain.AsError(err); ok && de.Code != "" {
		return de.Code
	}
	return code
}

func errorViewForJob(code string, job *sshbootstrap.NodeBootstrap) AddMachineView {
	if code == "" {
		code = sshbootstrap.CodeSSHConnectFailed
	}
	ev := FriendlyErrorFor(code)
	diag := RedactedAddMachineDiagnostics(job)
	if job == nil {
		diag = Diagnostics{ReasonCode: code, ReasonNote: reasonNote(code), KeyFingerprint: "[redacted]"}
	}
	return AddMachineView{
		Step: "choose_target", Title: "添加一台机器",
		ManualInput: true, Status: statusText(StatusFailure),
		Progress: "没有写入任何机器", Risk: ev.WhatHappened,
		DecisionCount: 1, NewConcepts: 0,
		NextAction: ev.NextAction, Error: &ev,
		Diagnostics: diag,
	}
}

func errorView(err error) AddMachineView {
	code := "ssh_connect_failed"
	if ce, ok := err.(*sshbootstrap.CanonicalError); ok {
		code = ce.Code
	}
	ev := FriendlyErrorFor(code)
	return AddMachineView{
		Step: "choose_target", Title: "添加一台机器",
		ManualInput: true, Status: statusText(StatusFailure),
		Progress: "没有写入任何机器", Risk: ev.WhatHappened,
		DecisionCount: 1, NewConcepts: 0,
		NextAction: ev.NextAction, Error: &ev,
	}
}
