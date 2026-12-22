package desktop

// BuildSessionDetail projects an on-demand session read into the detail view.
// Observed sessions never receive controls. Managed sessions expose only the
// capabilities reported by the node, not capabilities inferred from names.
// Each content area carries its own status so an unavailable stream/file/diff
// read is shown as unsupported instead of filled with invented content.
func BuildSessionDetail(s SessionView, terminal []TerminalLine, files []FileEntry, diff DiffPreview, approvals []ApprovalView, diagnostics Diagnostics) SessionDetailView {
	caps := append([]string(nil), s.Capabilities...)
	controls := []string{}
	if !s.IsObserved {
		// Node capability declarations use dotted names. Map them to the
		// user-action kinds the UI understands, without inferring from names.
		for _, c := range caps {
			switch c {
			case "session.send_prompt", "send_prompt":
				controls = appendUnique(controls, "send_prompt")
			case "session.pause", "pause":
				controls = appendUnique(controls, "pause")
			case "session.resume", "resume":
				controls = appendUnique(controls, "resume")
			case "session.stop", "stop":
				controls = appendUnique(controls, "stop")
			case "session.interrupt", "interrupt":
				controls = appendUnique(controls, "interrupt")
			case "approval.intercept", "approval.resolve", "resolve_approval":
				controls = appendUnique(controls, "resolve_approval")
			}
		}
	}
	if s.IsObserved {
		diff.Status = StatusUnsupported
		diff.Hunks = nil
		controls = []string{}
	}
	if s.WritePaused {
		controls = []string{}
		if s.WorkspaceBinding.Status == bindingStale {
			s.CapabilityNotes = append(s.CapabilityNotes, "执行位置需要重新确认，写操作已暂停")
		}
	}
	if len(controls) == 0 && !s.IsObserved && !s.WritePaused {
		s.CapabilityNotes = append(s.CapabilityNotes, "当前会话没有可用操作")
	}
	tv := TerminalView{Lines: append([]TerminalLine{}, terminal...)}
	filesOut := append([]FileEntry{}, files...)
	approvalsOut := append([]ApprovalView{}, approvals...)
	return SessionDetailView{
		Session:        s,
		Terminal:       tv,
		FileTree:       filesOut,
		FileTreeStatus: StatusUnsupported,
		FileTreeNote:   "暂不支持浏览文件树",
		DiffPreview:    diff,
		Approvals:      approvalsOut,
		Capabilities:   controls,
		ObservedEvents: []ObservedEventView{},
		Diagnostics:    diagnostics,
		RiskActions:    BuildRiskActions(s),
	}
}

func appendUnique(list []string, v string) []string {
	for _, existing := range list {
		if existing == v {
			return list
		}
	}
	return append(list, v)
}

// TerminalUnsupported replaces terminal lines with the spec's unsupported
// state. It is used when no authoritative terminal stream is available for
// the session, so no fake or stale lines are ever shown as current.
func TerminalUnsupported(note string) TerminalView {
	return TerminalView{Status: StatusUnsupported, Note: note, Lines: []TerminalLine{}}
}
