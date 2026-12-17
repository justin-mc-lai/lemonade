package desktop

// BuildSessionDetail projects an on-demand session read into the detail view.
// Observed sessions never receive controls. Managed sessions expose only the
// capabilities reported by the node, not capabilities inferred from names.
func BuildSessionDetail(s SessionView, terminal []TerminalLine, files []FileEntry, diff DiffPreview, approvals []ApprovalView, diagnostics Diagnostics) SessionDetailView {
	caps := append([]string(nil), s.Capabilities...)
	controls := []string{}
	if !s.IsObserved {
		for _, c := range caps {
			switch c {
			case "send_prompt", "pause", "resume", "resolve_approval":
				controls = append(controls, c)
			}
		}
	}
	if s.IsObserved {
		if diff.Status == "" {
			diff.Status = StatusUnsupported
		}
	}
	if len(controls) == 0 && !s.IsObserved {
		s.CapabilityNotes = append(s.CapabilityNotes, "当前会话没有可用操作")
	}
	return SessionDetailView{
		Session:      s,
		Terminal:     TerminalView{Lines: append([]TerminalLine(nil), terminal...)},
		FileTree:     append([]FileEntry(nil), files...),
		DiffPreview:  diff,
		Approvals:    append([]ApprovalView(nil), approvals...),
		Capabilities: controls,
		Diagnostics:  diagnostics,
	}
}
