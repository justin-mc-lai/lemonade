package mobile

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func cloneProjection(p MobileProjection) MobileProjection {
	data, err := json.Marshal(p)
	if err != nil {
		return p
	}
	var out MobileProjection
	if err := json.Unmarshal(data, &out); err != nil {
		return p
	}
	if out.Nodes == nil {
		out.Nodes = []MobileNodeSummary{}
	}
	if out.Tickets == nil {
		out.Tickets = []MobileTicketSummary{}
	}
	if out.PendingRefresh == nil {
		out.PendingRefresh = []string{}
	}
	return out
}

func (s *Service) Projection() MobileProjection {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneProjection(s.proj)
}

func (s *Service) saveProjectionLocked(ctx context.Context, p MobileProjection) {
	p.Nodes = nonNilNodes(p.Nodes)
	p.Tickets = nonNilTickets(p.Tickets)
	p.PendingRefresh = nonNilStrings(p.PendingRefresh)
	normalizeProjectionVocab(&p)
	s.proj = p
	_ = s.db.setJSON(ctx, metaProjectionKey, p)
}

func normalizeProjectionVocab(p *MobileProjection) {
	applyErrorVocab(p)
	for ti := range p.Tickets {
		t := &p.Tickets[ti]
		tv := localspace.TicketStateVocab(t.State)
		t.StateLabel, t.StateIcon, t.StateStatus = tv.Label, tv.Icon, tv.Status
		if t.ReviewState != "" || t.ReviewLabel == "" {
			rv := localspace.ReviewOrDeliveryVocab(t.ReviewState)
			t.ReviewLabel, t.ReviewIcon, t.ReviewStatus = rv.Label, rv.Icon, rv.Status
		}
		for mi := range t.Milestones {
			mv := localspace.MilestoneStateVocab(t.Milestones[mi].State)
			t.Milestones[mi].StateLabel, t.Milestones[mi].StateIcon, t.Milestones[mi].StateStatus = mv.Label, mv.Icon, mv.Status
		}
		for ai := range t.Attempts {
			av := localspace.AttemptStateVocab(t.Attempts[ai].State)
			t.Attempts[ai].StateLabel, t.Attempts[ai].StateIcon, t.Attempts[ai].StateStatus = av.Label, av.Icon, av.Status
		}
		for gi := range t.EvidenceGroups {
			ev := localspace.EvidenceStateVocab(t.EvidenceGroups[gi].State)
			t.EvidenceGroups[gi].StateLabel, t.EvidenceGroups[gi].StateIcon, t.EvidenceGroups[gi].StateStatus = ev.Label, ev.Icon, ev.Status
		}
	}
}

func nonNilNodes(v []MobileNodeSummary) []MobileNodeSummary {
	if v == nil {
		return []MobileNodeSummary{}
	}
	return v
}

func nonNilTickets(v []MobileTicketSummary) []MobileTicketSummary {
	if v == nil {
		return []MobileTicketSummary{}
	}
	return v
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (s *Service) clearProjectionLocked(ctx context.Context, pairingState, memberState, code string) {
	var member *MobileMember
	if s.proj.Member != nil {
		cp := *s.proj.Member
		if memberState != "" {
			cp.MemberState = memberState
		}
		member = &cp
	}
	p := MobileProjection{
		SpaceID: s.meta.SpaceID, SpaceLabel: s.meta.SpaceLabel,
		Freshness: string(localspace.Offline), ControlPlaneStatus: s.controlStatusLocked(),
		Nodes: []MobileNodeSummary{}, Tickets: []MobileTicketSummary{},
		PendingRefresh: []string{}, ErrorCode: code, PairingState: pairingState, Member: member,
		LastSyncAt: s.proj.LastSyncAt,
	}
	if code != "" {
		p.NextAction = ptrAction(guidanceFor(code).NextAction)
	}
	s.saveProjectionLocked(ctx, p)
}

// RefreshProjection performs signed directory, node and ticket reads. Control
// offline keeps the last-known projection marked stale; expired credentials
// fail closed and clear visible content.
func (s *Service) RefreshProjection(ctx context.Context) (MobileProjection, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshProjectionLocked(ctx)
}

func (s *Service) refreshProjectionLocked(ctx context.Context) (MobileProjection, *ErrorView) {
	if s.meta.SpaceID == "" || s.conn == nil || s.gate == nil {
		s.proj.PairingState = "unpaired"
		s.proj.Nodes = []MobileNodeSummary{}
		s.proj.Tickets = []MobileTicketSummary{}
		s.proj.Freshness = string(localspace.Stale)
		s.proj.ControlPlaneStatus = s.controlStatusLocked()
		s.saveProjectionLocked(ctx, s.proj)
		return cloneProjection(s.proj), nil
	}
	cache := s.conn.Cache()
	prev := cloneProjection(s.proj)
	refreshErr := cache.Refresh(ctx)
	controlReachable := refreshErr == nil && cache.Source() == "directory"
	if refreshErr != nil {
		code := codeOf(refreshErr, domain.CodeInternal)
		if code == domain.CodeControlPlaneOffline || isControlUnreachableErr(refreshErr) {
			_ = s.gate.Offline()
			controlReachable = false
		} else if code == domain.CodeConflict {
			s.proj.ErrorCode = code
			s.proj.NextAction = ptrAction(guidanceFor(code).NextAction)
			s.proj.Freshness = string(localspace.Stale)
			s.proj.ControlPlaneStatus = s.controlStatusLocked()
			s.proj.PairingState = s.derivedPairingStateLocked()
			s.saveProjectionLocked(ctx, s.proj)
			return cloneProjection(s.proj), errorViewFor(code, "")
		} else if code == domain.CodeMembershipNotActive && (s.meta.ClaimID != "" || len(s.pending) > 0) && s.meta.MemberState != domain.StatusActive {
			// Pending claim: control is reachable but the device is not active
			// yet. Replay a paused claim if needed and keep the derived
			// confirming_owner view without an error.
			if len(s.pending) > 0 {
				_ = s.replayAllPendingLocked(ctx)
			}
			s.markConfirmingOwnerLocked(ctx)
			s.proj.Freshness = string(localspace.Fresh)
			s.proj.LastSyncAt = s.nowMillis()
			s.saveProjectionLocked(ctx, s.proj)
			return cloneProjection(s.proj), nil
		} else if code == domain.CodeMembershipRevoked || code == domain.CodeMembershipNotActive ||
			code == domain.CodeRoleDenied || code == domain.CodeInvalidSignature || code == domain.CodeSpaceMismatch ||
			code == domain.CodeKeyMismatch || code == domain.CodeCredentialExpired || code == domain.CodeAuthorizationUnavailable {
			if cache.Source() != "" && cache.Expired() {
				code = domain.CodeCredentialExpired
			}
			if code == domain.CodeMembershipRevoked {
				if s.proj.Member != nil && s.proj.Member.MemberState == domain.StatusActive {
					s.audit(ctx, s.identity.ID, "member_revoked", "device", s.identity.ID, "signed_directory", "observed", code, "")
				}
				s.meta.MemberState = domain.StatusRevoked
				_ = s.db.setJSON(ctx, metaPairingKey, s.meta)
				s.clearProjectionLocked(ctx, "revoked", domain.StatusRevoked, code)
				return cloneProjection(s.proj), errorViewFor(code, "")
			}
			if code == domain.CodeCredentialExpired {
				s.clearProjectionLocked(ctx, "revoked", "", code)
				return cloneProjection(s.proj), errorViewFor(code, "")
			}
			s.clearProjectionLocked(ctx, s.proj.PairingState, "", code)
			return cloneProjection(s.proj), errorViewFor(code, "")
		}
	}
	hasSnapshot := cache.Source() != ""
	if hasSnapshot && cache.Expired() {
		s.clearProjectionLocked(ctx, "revoked", "", domain.CodeCredentialExpired)
		return cloneProjection(s.proj), errorViewFor(domain.CodeCredentialExpired, "")
	}
	if !controlReachable && s.gate.State().Freshness == localspace.Offline && !s.hasPendingClaimLocked() {
		// The offline credential reuse window expired: fail closed.
		s.clearProjectionLocked(ctx, "revoked", "", domain.CodeCredentialExpired)
		return cloneProjection(s.proj), errorViewFor(domain.CodeCredentialExpired, "")
	}
	signed, err := cache.SignedSnapshot()
	if err != nil {
		code := codeOf(err, domain.CodeAuthorizationUnavailable)
		if hasSnapshot && cache.Expired() {
			code = domain.CodeCredentialExpired
		}
		if code == domain.CodeCredentialExpired {
			s.clearProjectionLocked(ctx, "revoked", "", code)
			return cloneProjection(s.proj), errorViewFor(code, "")
		}
		// No cache yet and control unreachable: keep stale empty projection.
		if !controlReachable {
			s.proj.Freshness = string(localspace.Stale)
			s.proj.ControlPlaneStatus = s.controlStatusLocked()
			s.proj.PairingState = s.derivedPairingStateLocked()
			s.saveProjectionLocked(ctx, s.proj)
			return cloneProjection(s.proj), nil
		}
		s.clearProjectionLocked(ctx, s.proj.PairingState, "", code)
		return cloneProjection(s.proj), errorViewFor(code, "")
	}
	member, snap, merr := s.memberFromSnapshot(signed)
	if merr != nil {
		code := codeOf(merr, domain.CodeAuthorizationUnavailable)
		if code == domain.CodeMembershipRevoked {
			if s.proj.Member != nil && s.proj.Member.MemberState == domain.StatusActive {
				s.audit(ctx, s.identity.ID, "member_revoked", "device", s.identity.ID, "signed_directory", "observed", code, "")
			}
			s.meta.MemberState = domain.StatusRevoked
			_ = s.db.setJSON(ctx, metaPairingKey, s.meta)
			s.clearProjectionLocked(ctx, "revoked", domain.StatusRevoked, code)
			return cloneProjection(s.proj), errorViewFor(code, "")
		}
		if code == domain.CodeMembershipNotActive && (s.meta.ClaimID != "" || len(s.pending) > 0) {
			s.markConfirmingOwnerLocked(ctx)
			s.proj.Freshness = string(localspace.Fresh)
			s.proj.LastSyncAt = s.nowMillis()
			s.saveProjectionLocked(ctx, s.proj)
			return cloneProjection(s.proj), nil
		}
		if code == domain.CodeCredentialExpired {
			s.clearProjectionLocked(ctx, "revoked", "", code)
			return cloneProjection(s.proj), errorViewFor(code, "")
		}
		s.clearProjectionLocked(ctx, s.proj.PairingState, "", code)
		return cloneProjection(s.proj), errorViewFor(code, "")
	}
	if controlReachable {
		if err := s.gate.ObserveSnapshot(signed); err != nil {
			code := codeOf(err, domain.CodeStaleEpoch)
			pairing := s.proj.PairingState
			if code == domain.CodeCredentialExpired {
				pairing = "revoked"
			}
			s.clearProjectionLocked(ctx, pairing, "", code)
			return cloneProjection(s.proj), errorViewFor(code, "")
		}
		if s.gate.State().State != localspace.ControlOnline {
			// The signed directory read just proved an active, monotone Space
			// membership. Reconnect through the verified gate so offline pending
			// work is drained and the projection regains fresh/online state.
			if _, rerr := s.gate.Reconnect(ctx); rerr == nil {
				if replayed := s.replayAllPendingLocked(ctx); replayed > 0 {
					s.audit(ctx, s.identity.ID, "reconnect", "space", s.meta.SpaceID, "signed_directory", "success", "", "")
				}
			}
		}
	}
	spaceMember, _ := localspace.MemberFromSnapshot(signed, mustHex32(s.meta.AuthorityPublicKey), s.identity.ID, s.nowMillis())
	authorized := localspace.AuthorizedNodes(snap, spaceMember)
	nodeNames := map[string]string{}
	for _, n := range snap.Nodes {
		nodeNames[n.NodeID] = n.Name
	}
	gateOnline := s.gate.AllowGlobalWrite()
	controlStatus := s.controlStatusLocked()
	fresh := string(localspace.Stale)
	if controlReachable && gateOnline {
		fresh = string(localspace.Fresh)
	}
	prevNodes := map[string]MobileNodeSummary{}
	for _, n := range prev.Nodes {
		prevNodes[n.NodeID] = n
	}
	nodes := make([]MobileNodeSummary, 0, len(authorized))
	for _, nodeID := range authorized {
		label := nodeNames[nodeID]
		if label == "" {
			label = "节点"
		}
		prevNode, hasPrev := prevNodes[nodeID]
		var pn *MobileNodeSummary
		if hasPrev {
			pn = &prevNode
		}
		nodes = append(nodes, s.readNodeLocked(ctx, nodeID, label, pn, controlStatus, fresh))
	}
	var tickets []MobileTicketSummary
	var pendingRefresh []string
	if controlReachable {
		var terr *ErrorView
		tickets, terr = s.readTicketsLocked(ctx)
		if terr != nil {
			if terr.Code == domain.CodeRoleDenied || terr.Code == domain.CodeCredentialExpired || terr.Code == domain.CodeMembershipRevoked || terr.Code == domain.CodeAuthorizationUnavailable {
				tickets = []MobileTicketSummary{}
				pendingRefresh = append(pendingRefresh, "tickets")
			} else {
				tickets = prev.Tickets
				pendingRefresh = append(pendingRefresh, "tickets")
			}
		}
	} else {
		tickets = prev.Tickets
		pendingRefresh = append(pendingRefresh, "tickets", "nodes")
	}
	if tickets == nil {
		tickets = []MobileTicketSummary{}
	}
	// Associate ticket refs with nodes through attempt ownership.
	ticketRefs := map[string][]string{}
	for _, t := range tickets {
		seen := map[string]bool{}
		for _, a := range t.Attempts {
			if a.NodeID != "" && !seen[a.NodeID] {
				seen[a.NodeID] = true
				ticketRefs[a.NodeID] = append(ticketRefs[a.NodeID], t.TicketID)
			}
		}
	}
	for i := range nodes {
		nodes[i].TicketRefs = nonNilStrings(ticketRefs[nodes[i].NodeID])
	}
	lastSync := prev.LastSyncAt
	if controlReachable {
		lastSync = s.nowMillis()
	}
	p := MobileProjection{
		SpaceID: s.meta.SpaceID, SpaceLabel: s.meta.SpaceLabel,
		AuthVersion: signed.AuthVersion, DirectorySeq: signed.DirectorySeq,
		Freshness: fresh, ControlPlaneStatus: controlStatus,
		Nodes: nodes, Tickets: tickets, LastSyncAt: lastSync,
		PendingRefresh: nonNilStrings(pendingRefresh), Member: member,
		PairingState: "active",
	}
	if signed.DirectorySeq == 0 {
		p.DirectorySeq = snap.DirectorySeq
	}
	if signed.AuthVersion == 0 {
		p.AuthVersion = snap.AuthVersion
	}
	if controlReachable && gateOnline {
		// Control came back online while the gate is already online.
		p.NextAction = ptrAction(action("refresh", "refresh", "刷新", "/api/refresh"))
	} else {
		p.NextAction = ptrAction(guidanceFor(domain.CodeOfflineWritePaused).NextAction)
	}
	if len(pendingRefresh) > 0 && controlReachable {
		p.NextAction = ptrAction(action("refresh", "refresh", "刷新", "/api/refresh"))
	}
	wasActive := s.meta.MemberState == domain.StatusActive
	if !wasActive {
		s.audit(ctx, s.identity.ID, "pairing_active", "device", s.identity.ID, "signed_directory", "success", "", s.meta.ClaimID)
	}
	s.meta.MemberState = domain.StatusActive
	if s.meta.InviteState != domain.InviteAccepted {
		s.meta.InviteState = domain.InviteAccepted
	}
	if s.meta.ClaimState != domain.ClaimApproved {
		s.meta.ClaimState = domain.ClaimApproved
	}
	metaData, _ := json.Marshal(s.meta)
	_ = s.db.setMeta(ctx, metaPairingKey, metaData)
	s.saveProjectionLocked(ctx, p)
	return cloneProjection(s.proj), nil
}

func mustHex32(v string) []byte {
	b, _ := parseHex32(v)
	return b
}

func (s *Service) derivedPairingStateLocked() string {
	if s.proj.Member != nil {
		switch s.proj.Member.MemberState {
		case domain.StatusActive:
			return "active"
		case domain.StatusRevoked:
			return "revoked"
		}
	}
	if s.meta.ClaimID != "" && (s.meta.ClaimState == domain.ClaimPending || s.meta.ClaimState == "") {
		return "confirming_owner"
	}
	return "unpaired"
}

func (s *Service) readNodeLocked(ctx context.Context, nodeID, label string, prev *MobileNodeSummary, controlStatus, fresh string) MobileNodeSummary {
	summary := MobileNodeSummary{
		NodeID: nodeID, Label: label, ConnectionStatus: string(localspace.ConnectionOffline),
		ConnectionText:     localspace.StatusText(string(localspace.ConnectionOffline)).Label,
		ConnectionIcon:     localspace.StatusText(string(localspace.ConnectionOffline)).Icon,
		ControlPlaneStatus: controlStatus, Freshness: fresh,
		Agents: []MobileAgentView{}, TicketRefs: []string{}, Sessions: []MobileSessionSummary{}, Approvals: []MobileApproval{},
		NextAction: action("refresh", "refresh", "刷新", "/api/refresh"),
	}
	view, node, err := s.conn.Connect(ctx, nodeID)
	if err == nil && view.Conn != nil {
		defer func() { _ = view.Conn.Close() }()
	}
	if err != nil {
		code := codeOf(err, domain.CodePathUnavailable)
		if code == domain.CodePathUnavailable && view.Diagnostics.ReasonCode != "" {
			code = view.Diagnostics.ReasonCode
		}
		summary.ReasonCode = code
		summary.Diagnostics = diagnosticsFromView(view)
		summary.NextAction = guidanceFor(code).NextAction
		if code == domain.CodePathUnavailable || code == domain.CodeControlPlaneOffline || code == domain.CodeRelayUnavailable {
			if prev != nil {
				summary.Agents = prev.Agents
				summary.Sessions = prev.Sessions
				summary.Approvals = prev.Approvals
				summary.PauseReason = prev.PauseReason
				summary.ModelGuidance = prev.ModelGuidance
				summary.Freshness = string(localspace.Stale)
			}
		}
		return summary
	}
	summary.Online = true
	kind, text, icon := normalizeConnection(view)
	summary.ConnectionStatus, summary.ConnectionText, summary.ConnectionIcon = kind, text, icon
	summary.Diagnostics = diagnosticsFromView(view)
	if view.Freshness != "" {
		summary.Freshness = string(view.Freshness)
	}
	if view.Control != "" {
		summary.ControlPlaneStatus = string(view.Control)
	}
	// Agents: read-only ListAgents probe labels.
	agents, agentErr := s.readAgents(ctx, node, nodeID)
	if agentErr != nil {
		code := codeOf(agentErr, domain.CodeAgentUnavailable)
		if code == domain.CodeCredentialExpired || code == domain.CodeMembershipRevoked || code == domain.CodeRoleDenied || code == domain.CodeNodeOutOfScope || code == domain.CodeNodeRevoked {
			summary.Online = false
			summary.ConnectionStatus = string(localspace.ConnectionOffline)
			summary.ConnectionText = localspace.StatusText(string(localspace.ConnectionOffline)).Label
			summary.ConnectionIcon = localspace.StatusText(string(localspace.ConnectionOffline)).Icon
			summary.ReasonCode = code
			summary.NextAction = guidanceFor(code).NextAction
			return summary
		}
		summary.PauseReason = "当前没有可用的模型组合，请在本机 Agent 配置模型或切换节点。"
		summary.ModelGuidance = summary.PauseReason
	} else {
		summary.Agents = agents
		if !hasAvailableModelCombo(agents) {
			summary.PauseReason = "当前没有可用的模型组合，请在本机 Agent 配置模型或切换节点。"
			summary.ModelGuidance = summary.PauseReason
			summary.NextAction = action("configure_agent", "configure_agent", "在本机 Agent 配置模型", "/api/diagnostics")
		}
	}
	sessions, approvals, serr := s.readSessions(ctx, node, nodeID)
	if serr != nil {
		code := codeOf(serr, domain.CodeInternal)
		if code == domain.CodeCredentialExpired || code == domain.CodeMembershipRevoked || code == domain.CodeRoleDenied || code == domain.CodeNodeOutOfScope || code == domain.CodeNodeRevoked {
			summary.Online = false
			summary.ConnectionStatus = string(localspace.ConnectionOffline)
			summary.ReasonCode = code
			summary.NextAction = guidanceFor(code).NextAction
			return summary
		}
	}
	summary.Sessions = sessions
	summary.Approvals = approvals
	if len(approvals) > 0 && summary.PauseReason == "" {
		summary.NextAction = action("review_approvals", "approval", "查看请求", "/api/overview")
	}
	return summary
}

func hasAvailableModelCombo(agents []MobileAgentView) bool {
	for _, a := range agents {
		if a.Available && len(a.Models) > 0 {
			return true
		}
	}
	return false
}

func (s *Service) readAgents(ctx context.Context, node *client.Node, nodeID string) ([]MobileAgentView, error) {
	rr, err := s.nodeReadRequest(nodeID, domain.RequestKindListAgents, nodeID)
	if err != nil {
		return nil, err
	}
	list, err := node.ListAgents(ctx, rr)
	if err != nil {
		return nil, err
	}
	out := make([]MobileAgentView, 0, len(list))
	for _, a := range list {
		v := MobileAgentView{
			Agent: a.GetAgent(), Version: a.GetVersion(), Installed: a.GetInstalled(),
			Available: a.GetAvailable(), Status: a.GetStatus(), ReasonCode: a.GetReasonCode(),
			Capabilities: append([]string(nil), a.GetCapabilities()...),
			Models:       []ModelLabel{}, Restrictions: append([]string(nil), a.GetRestrictions()...),
		}
		for _, m := range a.GetModels() {
			v.Models = append(v.Models, ModelLabel{ID: m.GetId(), DisplayName: m.GetDisplayName(), IsDefault: m.GetIsDefault()})
		}
		out = append(out, v)
	}
	return out, nil
}

func sessionSummary(adapter, state string) string {
	switch state {
	case domain.IncarnationWaitingApproval:
		return "等待确认"
	case domain.IncarnationWaitingInput:
		return "等待输入"
	case domain.IncarnationRunning:
		return "正在处理"
	case domain.IncarnationPaused:
		return "已暂停"
	case domain.IncarnationFailed:
		return "处理失败"
	case domain.IncarnationExited:
		return "已结束"
	case domain.IncarnationCreated:
		return "准备中"
	default:
		if adapter != "" {
			return "来自 " + adapter + " 的会话"
		}
		return "会话"
	}
}

func (s *Service) readSessions(ctx context.Context, node *client.Node, nodeID string) ([]MobileSessionSummary, []MobileApproval, error) {
	rr, err := s.nodeReadRequest(nodeID, domain.RequestKindListManaged, nodeID)
	if err != nil {
		return nil, nil, err
	}
	managed, err := node.ListManagedSessions(ctx, rr)
	if err != nil {
		return nil, nil, err
	}
	sessions := make([]MobileSessionSummary, 0, len(managed))
	approvals := make([]MobileApproval, 0)
	for _, sv := range managed {
		summary := MobileSessionSummary{
			SessionID: sv.GetSessionId(), Adapter: sv.GetAdapter(), ModelLabel: sv.GetModelLabel(),
			State: sv.GetState(), Epoch: sv.GetEpoch(), IncarnationID: sv.GetIncarnationId(),
			Summary: sessionSummary(sv.GetAdapter(), sv.GetState()), UpdatedAt: sv.GetUpdatedAt(),
		}
		// Signed snapshot is the authoritative session state and pending approvals.
		if snap, serr := s.getSnapshot(ctx, node, sv.GetSessionId()); serr == nil && snap != nil {
			if sess := snap.GetSession(); sess != nil {
				summary.State = sess.GetState()
				summary.Epoch = sess.GetEpoch()
				summary.IncarnationID = sess.GetIncarnationId()
				summary.ModelLabel = sess.GetModelLabel()
				summary.Summary = sessionSummary(sess.GetAdapter(), sess.GetState())
				summary.UpdatedAt = sess.GetUpdatedAt()
			}
			for _, ap := range snap.GetPendingApprovals() {
				if ap.GetStatus() != domain.ApprovalPending {
					continue
				}
				approvals = append(approvals, MobileApproval{
					ApprovalID: ap.GetApprovalId(), SessionID: ap.GetSessionId(),
					IncarnationID: ap.GetIncarnationId(), Epoch: ap.GetEpoch(),
					ActionKind: ap.GetActionKind(), ActionSummary: truncateText(ap.GetActionSummary(), 160),
					Status: ap.GetStatus(), ExpiresAt: ap.GetExpiresAt(),
					AllowedDecisions: append([]string(nil), ap.GetAllowedDecisions()...),
				})
			}
		} else if serr != nil {
			code := codeOf(serr, "")
			if code == domain.CodeCredentialExpired || code == domain.CodeMembershipRevoked || code == domain.CodeRoleDenied || code == domain.CodeNodeOutOfScope || code == domain.CodeNodeRevoked {
				return nil, nil, serr
			}
		}
		sessions = append(sessions, summary)
	}
	// Observed sessions: metadata only. Title, summary, cwd and event text are
	// deliberately discarded and never persisted.
	rrObs, err := s.nodeReadRequest(nodeID, domain.RequestKindListObserved, nodeID)
	if err == nil {
		if obs, oerr := node.ListObservedSessions(ctx, rrObs, ""); oerr == nil && obs != nil {
			for _, os := range obs.GetSessions() {
				adapterName := os.GetAdapter()
				nativeID := os.GetNativeSessionId()
				eventCount := os.GetEventCount()
				updatedAt := os.GetUpdatedAt()
				model := os.GetModel()
				if detail, derr := s.getObservedSession(ctx, node, adapterName, nativeID); derr == nil && detail != nil {
					if ds := detail.GetSession(); ds != nil {
						if n := ds.GetEventCount(); n > 0 {
							eventCount = n
						}
						if ts := ds.GetUpdatedAt(); ts != 0 {
							updatedAt = ts
						}
						if m := ds.GetModel(); m != "" {
							model = m
						}
					}
				}
				label := "只读会话"
				if adapterName != "" {
					label = "来自 " + adapterName + " 的只读会话"
				}
				sessions = append(sessions, MobileSessionSummary{
					SessionID: adapterName + ":" + nativeID, Adapter: adapterName, ModelLabel: model,
					State: "observed", Summary: label, Observed: true, ReadOnly: true,
					UpdatedAt: updatedAt, EventCount: eventCount,
				})
			}
		}
	}
	return sessions, approvals, nil
}

func (s *Service) getSnapshot(ctx context.Context, node *client.Node, sessionID string) (*lemonadev1.SnapshotView, error) {
	rr, err := s.nodeReadRequest("", domain.RequestKindSnapshot, sessionID)
	if err != nil {
		return nil, err
	}
	// The node requires target_id == stream_id and the Space node scope check
	// uses the signed request; stream id equals session id for managed sessions.
	return node.GetSnapshot(ctx, rr, sessionID, sessionID)
}

func (s *Service) getObservedSession(ctx context.Context, node *client.Node, adapterName, nativeID string) (*lemonadev1.GetObservedSessionResponse, error) {
	target := adapterName + ":" + nativeID
	rr, err := s.nodeReadRequest("", domain.RequestKindObservedSession, target)
	if err != nil {
		return nil, err
	}
	return node.GetObservedSession(ctx, rr, adapterName, nativeID)
}

func truncateText(v string, max int) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	v = strings.TrimSpace(v)
	r := []rune(v)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return v
}

func (s *Service) readTicketsLocked(ctx context.Context) ([]MobileTicketSummary, *ErrorView) {
	issued, expires := s.readWindow()
	raw, err := s.control.ReadTicket(ctx, s.identity, s.meta.SpaceID, domain.ReadRequestKindTicketList, s.meta.SpaceID, issued, expires)
	if err != nil {
		code := codeOf(err, domain.CodeInternal)
		return nil, errorViewFor(code, "")
	}
	var list struct {
		Tickets []struct {
			TicketID   string   `json:"ticket_id"`
			AttemptIDs []string `json:"attempt_ids"`
		} `json:"tickets"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, errorViewFor(domain.CodeInternal, "")
	}
	out := make([]MobileTicketSummary, 0, len(list.Tickets))
	for _, entry := range list.Tickets {
		summary, terr := s.readTicketSummaryLocked(ctx, entry.TicketID, entry.AttemptIDs)
		if terr != nil {
			if terr.Code == domain.CodeNodeOutOfScope || terr.Code == domain.CodeTicketNotFound || terr.Code == domain.CodeEvidenceIncomplete {
				continue
			}
			if terr.Code == domain.CodeRoleDenied || terr.Code == domain.CodeCredentialExpired || terr.Code == domain.CodeMembershipRevoked || terr.Code == domain.CodeAuthorizationUnavailable {
				return nil, terr
			}
			continue
		}
		out = append(out, summary)
	}
	return out, nil
}

func (s *Service) readTicketSummaryLocked(ctx context.Context, ticketID string, attemptIDs []string) (MobileTicketSummary, *ErrorView) {
	issued, expires := s.readWindow()
	raw, err := s.control.ReadTicket(ctx, s.identity, s.meta.SpaceID, domain.ReadRequestKindTicket, ticketID, issued, expires)
	if err != nil {
		return MobileTicketSummary{}, errorViewFor(codeOf(err, domain.CodeInternal), "")
	}
	var t domain.TicketTargetShape
	if err := json.Unmarshal(raw, &t); err != nil {
		return MobileTicketSummary{}, errorViewFor(domain.CodeInternal, "")
	}
	summary := MobileTicketSummary{
		TicketID: t.TicketID, Label: truncateText(t.Title, 80), State: t.State,
		EvidenceRefs: nonNilStrings(t.EvidenceRefs), EvidenceGroups: []EvidenceGroupView{},
		Milestones: []MilestoneView{}, Attempts: []AttemptView{}, UpdatedAt: t.UpdatedAt,
	}
	tv := localspace.TicketStateVocab(t.State)
	summary.StateLabel, summary.StateIcon, summary.StateStatus = tv.Label, tv.Icon, tv.Status
	if summary.Label == "" {
		summary.Label = "工单"
	}
	done := 0
	for _, m := range t.Milestones {
		mv := localspace.MilestoneStateVocab(m.State)
		summary.Milestones = append(summary.Milestones, MilestoneView{
			MilestoneID: m.MilestoneID, Text: truncateText(m.Text, 120), State: m.State,
			StateLabel: mv.Label, StateIcon: mv.Icon, StateStatus: mv.Status,
		})
		if m.State == "completed" || m.State == "done" {
			done++
		}
	}
	summary.Progress = progressText(t.State, done, len(t.Milestones))
	// Attempts.
	attemptIDs = append([]string(nil), attemptIDs...)
	for _, aid := range attemptIDs {
		araw, aerr := s.control.ReadTicket(ctx, s.identity, s.meta.SpaceID, domain.ReadRequestKindAttempt, aid, issued, expires)
		if aerr != nil {
			continue
		}
		var a domain.AttemptShape
		if json.Unmarshal(araw, &a) != nil {
			continue
		}
		av := localspace.AttemptStateVocab(a.State)
		summary.Attempts = append(summary.Attempts, AttemptView{
			AttemptID: a.AttemptID, NodeID: a.NodeID, Agent: a.Agent, State: a.State,
			StateLabel: av.Label, StateIcon: av.Icon, StateStatus: av.Status,
			SliceDescription: truncateText(a.Slice.Description, 120), PrimarySessionID: a.PrimarySessionID,
			UpdatedAt: a.UpdatedAt,
		})
	}
	// Evidence groups only: counts and state, never raw artifacts or diffs.
	groupCounts := map[string]int{}
	groupState := map[string]string{}
	for _, ref := range t.EvidenceRefs {
		eraw, eerr := s.control.ReadTicket(ctx, s.identity, s.meta.SpaceID, domain.ReadRequestKindEvidence, ref, issued, expires)
		if eerr != nil {
			continue
		}
		var b domain.EvidenceBundleShape
		if json.Unmarshal(eraw, &b) != nil {
			continue
		}
		addGroup := func(name string, n int) {
			if n <= 0 {
				return
			}
			groupCounts[name] += n
			groupState[name] = b.State
		}
		addGroup("提交", len(b.CommitEvidence))
		addGroup("差异", len(b.DiffEvidence))
		addGroup("测试", len(b.TestEvidence))
		addGroup("风险", len(b.RiskEvidence))
		addGroup("检查点", len(b.CheckpointRefs))
		addGroup("未解决", len(b.Unresolved))
	}
	order := []string{"提交", "差异", "测试", "风险", "检查点", "未解决"}
	for _, name := range order {
		if n := groupCounts[name]; n > 0 {
			ev := localspace.EvidenceStateVocab(groupState[name])
			summary.EvidenceGroups = append(summary.EvidenceGroups, EvidenceGroupView{
				Group: name, State: groupState[name], Count: n,
				StateLabel: ev.Label, StateIcon: ev.Icon, StateStatus: ev.Status,
			})
		}
	}
	// Review state.
	reviewState := ""
	for _, ref := range t.ReviewRefs {
		rraw, rerr := s.control.ReadTicket(ctx, s.identity, s.meta.SpaceID, domain.ReadRequestKindReview, ref, issued, expires)
		if rerr != nil {
			continue
		}
		var d domain.ReviewDecisionShape
		if json.Unmarshal(rraw, &d) != nil {
			continue
		}
		reviewState = d.State
	}
	// Signed delivery read: the delivery record is the authoritative source
	// for delivery state when no review decision exists yet.
	deliveryState := t.Delivery.State
	draw, derr := s.control.ReadTicket(ctx, s.identity, s.meta.SpaceID, domain.ReadRequestKindDelivery, ticketID, issued, expires)
	if derr != nil {
		code := codeOf(derr, "")
		if code == domain.CodeRoleDenied || code == domain.CodeCredentialExpired || code == domain.CodeMembershipRevoked || code == domain.CodeAuthorizationUnavailable {
			return MobileTicketSummary{}, errorViewFor(code, "")
		}
	} else {
		var delivery domain.DeliveryRecord
		if json.Unmarshal(draw, &delivery) == nil && delivery.State != "" {
			deliveryState = delivery.State
		}
	}
	if reviewState == "" && deliveryState != "" {
		reviewState = deliveryState
	}
	summary.ReviewState = reviewState
	rv := localspace.ReviewOrDeliveryVocab(reviewState)
	summary.ReviewLabel, summary.ReviewIcon, summary.ReviewStatus = rv.Label, rv.Icon, rv.Status
	// Risk summary from case records and risk evidence presence.
	risks := make([]string, 0)
	for _, c := range t.CaseRecords {
		if c.Kind == domain.CaseKindRisk && strings.TrimSpace(c.Text) != "" {
			risks = append(risks, truncateText(c.Text, 80))
		}
	}
	for _, ref := range t.EvidenceRefs {
		eraw, eerr := s.control.ReadTicket(ctx, s.identity, s.meta.SpaceID, domain.ReadRequestKindEvidence, ref, issued, expires)
		if eerr != nil {
			continue
		}
		var b domain.EvidenceBundleShape
		if json.Unmarshal(eraw, &b) == nil {
			for _, r := range b.RiskEvidence {
				risks = append(risks, truncateText(r.Text, 80))
			}
			if len(b.Unresolved) > 0 {
				risks = append(risks, fmt.Sprintf("%d 项未解决", len(b.Unresolved)))
			}
		}
	}
	if len(risks) > 0 {
		summary.Risk = strings.Join(risks, "；")
	} else {
		summary.Risk = "暂无已知风险"
	}
	// Next action.
	switch t.State {
	case domain.TicketReview, domain.TicketDelivered, domain.TicketClosed:
		summary.NextAction = action("view_evidence", "evidence", "查看证据", "/api/overview")
	case domain.TicketBlocked:
		summary.NextAction = action("refresh", "refresh", "刷新", "/api/refresh")
	default:
		summary.NextAction = action("refresh", "refresh", "刷新", "/api/refresh")
	}
	return summary, nil
}

func progressText(state string, done, total int) string {
	switch state {
	case domain.TicketDelivered:
		return "已交付"
	case domain.TicketCancelled:
		return "已取消"
	case domain.TicketReview:
		return "等待查看证据"
	case domain.TicketBlocked:
		return "暂时受阻"
	}
	if total > 0 {
		return fmt.Sprintf("已完成 %d/%d 个里程碑", done, total)
	}
	return "进行中"
}

// ConnectNode runs the real connector for one authorized node and returns its
// redacted path view. The projection is refreshed separately.
func (s *Service) ConnectNode(ctx context.Context, nodeID string) (localspace.PathResultView, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta.SpaceID == "" || s.conn == nil || s.gate == nil {
		return localspace.PathResultView{}, errorViewFor(domain.CodeMembershipNotActive, "")
	}
	if nodeID == "" {
		return localspace.PathResultView{}, errorViewFor(domain.CodeInvalidPayload, "")
	}
	if s.proj.Member != nil && s.proj.Member.MemberState == domain.StatusRevoked {
		return localspace.PathResultView{}, errorViewFor(domain.CodeMembershipRevoked, "")
	}
	if s.gate.State().Freshness == localspace.Offline && !s.hasPendingClaimLocked() {
		s.clearProjectionLocked(ctx, "revoked", "", domain.CodeCredentialExpired)
		return localspace.PathResultView{}, errorViewFor(domain.CodeCredentialExpired, "")
	}
	// Authorize scope from the signed directory before attempting a path.
	if err := s.conn.Cache().Refresh(ctx); err != nil {
		if isControlUnreachableErr(err) || codeOf(err, "") == domain.CodeControlPlaneOffline {
			_ = s.gate.Offline()
		}
	}
	if s.gate.State().Freshness == localspace.Offline && !s.hasPendingClaimLocked() {
		s.clearProjectionLocked(ctx, "revoked", "", domain.CodeCredentialExpired)
		return localspace.PathResultView{}, errorViewFor(domain.CodeCredentialExpired, "")
	}
	view, _, err := s.conn.Connect(ctx, nodeID)
	if err == nil && view.Conn != nil {
		defer func() { _ = view.Conn.Close() }()
	}
	if err != nil {
		code := codeOf(err, domain.CodePathUnavailable)
		if view.Diagnostics.ReasonCode != "" {
			code = view.Diagnostics.ReasonCode
		}
		if code == domain.CodeCredentialExpired {
			s.clearProjectionLocked(ctx, "revoked", "", code)
		}
		_ = s.db.appendAudit(ctx, AuditEntry{
			At: s.nowMillis(), Actor: s.identity.ID, Action: "connect", TargetKind: "node", TargetID: nodeID,
			Basis: "signed_directory", Result: "denied", ReasonCode: code,
		})
		v := view
		v.Diagnostics = v.Diagnostics.Redacted()
		return v, errorViewFor(code, "")
	}
	s.audit(ctx, s.identity.ID, "connect", "node", nodeID, string(view.Kind), "success", "", "")
	return view, nil
}

// Diagnostics returns only redacted connection diagnostics for collapsed UI.
func (s *Service) Diagnostics() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	nodes := make([]map[string]any, 0, len(s.proj.Nodes))
	for _, n := range s.proj.Nodes {
		nodes = append(nodes, map[string]any{
			"label": n.Label, "connection_status": n.ConnectionStatus,
			"reason_code": n.ReasonCode, "diagnostics": n.Diagnostics,
		})
	}
	state := map[string]any{}
	if s.gate != nil {
		gs := s.gate.State()
		state["state"] = string(gs.State)
		state["freshness"] = string(gs.Freshness)
		state["pending_count"] = len(gs.Pending)
		state["last_sync_at"] = gs.LastSyncAt.UnixMilli()
	}
	return map[string]any{
		"nodes": nodes, "control": state, "redacted": true,
		"attempts": []string{},
	}
}
