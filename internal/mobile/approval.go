package mobile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

type ApprovalSubmitRequest struct {
	ApprovalID    string  `json:"approval_id"`
	Decision      string  `json:"decision"`
	NodeID        string  `json:"node_id,omitempty"`
	SessionID     string  `json:"session_id,omitempty"`
	IncarnationID string  `json:"incarnation_id,omitempty"`
	Epoch         *uint64 `json:"epoch,omitempty"`
	State         string  `json:"state,omitempty"`
}

type PauseSubmitRequest struct {
	NodeID        string  `json:"node_id,omitempty"`
	SessionID     string  `json:"session_id"`
	IncarnationID string  `json:"incarnation_id,omitempty"`
	Epoch         *uint64 `json:"epoch,omitempty"`
	State         string  `json:"state,omitempty"`
}

func approvalCommandID(spaceID, approvalID, decision string, epoch uint64, sessionID, incarnationID, state string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("lemonade.mobile.approval.v1|%s|%s|%s|%d|%s|%s|%s",
		spaceID, approvalID, decision, epoch, sessionID, incarnationID, state)))
	return "mob_apr_" + hex.EncodeToString(sum[:12])
}

func pauseCommandID(spaceID, sessionID, incarnationID string, epoch uint64, state string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("lemonade.mobile.pause.v1|%s|%s|%s|%d|%s",
		spaceID, sessionID, incarnationID, epoch, state)))
	return "mob_pause_" + hex.EncodeToString(sum[:12])
}

func normalizeDecision(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "approve":
		return "approve", true
	case "deny":
		return "deny", true
	default:
		return "", false
	}
}

func expectedResolvedStatus(decision string) string {
	if decision == "approve" {
		return domain.ApprovalApproved
	}
	return domain.ApprovalDenied
}

func expectedConfirmedState(decision string) string {
	if decision == "approve" {
		return "confirmed_approved"
	}
	return "confirmed_denied"
}

func (s *Service) commandViewLocked(rec *commandRecord) MobileCommandView {
	if rec == nil {
		return MobileCommandView{}
	}
	v := MobileCommandView{
		CommandID: rec.CommandID, Kind: rec.Kind, ApprovalID: rec.ApprovalID, NodeID: rec.NodeID,
		SessionID: rec.SessionID, IncarnationID: rec.IncarnationID, Epoch: rec.Epoch,
		TargetEpoch: rec.TargetEpoch, Decision: rec.Decision, State: rec.State,
		AuthoritativeSource: rec.AuthoritativeSource, ReasonCode: rec.ReasonCode,
		SubmittedAt: rec.SubmittedAt, ConfirmedAt: rec.ConfirmedAt,
	}
	if s.proj.Member != nil && rec.Kind == "approval.resolve" {
		for _, n := range s.proj.Nodes {
			for _, ap := range n.Approvals {
				if ap.ApprovalID == rec.ApprovalID {
					v.ActionSummary = ap.ActionSummary
					break
				}
			}
		}
	}
	switch rec.State {
	case "confirmed_approved":
		v.DisplayState, v.UserText = "已批准", "已批准"
		v.NextAction = ptrAction(action("refresh", "refresh", "刷新", "/api/refresh"))
	case "confirmed_denied":
		v.DisplayState, v.UserText = "已拒绝", "已拒绝"
		v.NextAction = ptrAction(action("refresh", "refresh", "刷新", "/api/refresh"))
	case "confirmed_paused":
		v.DisplayState, v.UserText = "已暂停", "已暂停"
		v.NextAction = ptrAction(action("refresh", "refresh", "刷新", "/api/refresh"))
	case "failed":
		v.DisplayState, v.UserText = "未完成", "未完成"
		code := rec.ReasonCode
		if code == "" {
			code = domain.CodeInternal
		}
		ev := errorViewFor(code, "")
		v.Error = ev
		v.NextAction = &ev.NextAction
	case "unconfirmed":
		v.DisplayState, v.UserText = "已发送，等待确认", "已发送，等待确认"
		ev := errorViewFor(CodeApprovalUnconfirmed, "/api/approvals/"+rec.CommandID+"/reconcile")
		v.Error = ev
		v.NextAction = &ev.NextAction
	default:
		// sending / awaiting_confirmation
		v.State = "awaiting_confirmation"
		v.DisplayState, v.UserText = "已发送，等待确认", "已发送，等待确认"
		v.NextAction = ptrAction(action("reconcile", "reconcile", "查询确认", "/api/approvals/"+rec.CommandID+"/reconcile"))
	}
	return v
}

func (s *Service) Approvals() []MobileCommandView {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, err := s.db.listCommands(context.Background())
	if err != nil {
		return []MobileCommandView{}
	}
	out := make([]MobileCommandView, 0, len(recs))
	for i := range recs {
		out = append(out, s.commandViewLocked(&recs[i]))
	}
	return out
}

func (s *Service) Approval(commandID string) (MobileCommandView, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.db.getCommand(context.Background(), commandID)
	if err != nil {
		code := codeOf(err, domain.CodeNotFound)
		return MobileCommandView{}, errorViewFor(code, "")
	}
	if rec == nil {
		return MobileCommandView{}, errorViewFor(domain.CodeNotFound, "")
	}
	return s.commandViewLocked(rec), nil
}

func (s *Service) lookupApprovalLocked(approvalID string) (nodeID, sessionID, incarnationID, state string, epoch uint64, actionSummary string, found bool) {
	for _, n := range s.proj.Nodes {
		for _, ap := range n.Approvals {
			if ap.ApprovalID != approvalID {
				continue
			}
			nodeID, sessionID, incarnationID = n.NodeID, ap.SessionID, ap.IncarnationID
			epoch = ap.Epoch
			actionSummary = ap.ActionSummary
			for _, sess := range n.Sessions {
				if sess.SessionID == ap.SessionID {
					state = sess.State
					break
				}
			}
			return nodeID, sessionID, incarnationID, state, epoch, actionSummary, true
		}
	}
	return "", "", "", "", 0, "", false
}

func (s *Service) lookupSessionLocked(sessionID string) (nodeID, incarnationID, state string, epoch uint64, found bool) {
	for _, n := range s.proj.Nodes {
		for _, sess := range n.Sessions {
			if sess.SessionID == sessionID {
				return n.NodeID, sess.IncarnationID, sess.State, sess.Epoch, true
			}
		}
	}
	return "", "", "", 0, false
}

func (s *Service) markCommandFailedLocked(ctx context.Context, rec *commandRecord, code, basis string) {
	rec.State = "failed"
	rec.ReasonCode = code
	rec.AuthoritativeSource = basis
	rec.UpdatedAt = s.nowMillis()
	_ = s.db.saveCommand(ctx, *rec)
	_ = s.db.appendAudit(ctx, AuditEntry{
		At: rec.UpdatedAt, Actor: s.identity.ID, Action: "approval_failed", TargetKind: "approval",
		TargetID: rec.ApprovalID, Basis: basis, Result: "failed", ReasonCode: code, CorrelationID: rec.CommandID,
	})
}

func (s *Service) markUnconfirmedLocked(ctx context.Context, rec *commandRecord, basis string) {
	rec.State = "unconfirmed"
	rec.ReasonCode = CodeApprovalUnconfirmed
	rec.AuthoritativeSource = basis
	rec.UpdatedAt = s.nowMillis()
	_ = s.db.saveCommand(ctx, *rec)
	_ = s.db.appendAudit(ctx, AuditEntry{
		At: rec.UpdatedAt, Actor: s.identity.ID, Action: "approval_unconfirmed", TargetKind: "approval",
		TargetID: rec.ApprovalID, Basis: basis, Result: "unconfirmed", ReasonCode: CodeApprovalUnconfirmed, CorrelationID: rec.CommandID,
	})
}

// SubmitApproval submits approval.resolve (approve/deny only). A transport
// receipt never confirms the decision; the returned view stays awaiting node
// confirmation until Reconcile verifies the event and signed snapshot.
func (s *Service) SubmitApproval(ctx context.Context, req ApprovalSubmitRequest) (MobileCommandView, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta.SpaceID == "" || s.conn == nil || s.gate == nil {
		return MobileCommandView{}, errorViewFor(domain.CodeMembershipNotActive, "")
	}
	if code := s.commandAuthGuardLocked(); code != "" {
		s.audit(ctx, s.identity.ID, "approval_submit", "approval", req.ApprovalID, "local_authorization", "denied", code, "")
		return MobileCommandView{}, errorViewFor(code, "")
	}
	decision, ok := normalizeDecision(req.Decision)
	if !ok {
		s.audit(ctx, s.identity.ID, "approval_submit", "approval", req.ApprovalID, "local_validation", "denied", domain.CodeInvalidPayload, "")
		return MobileCommandView{}, errorViewFor(domain.CodeInvalidPayload, "")
	}
	approvalID := strings.TrimSpace(req.ApprovalID)
	if approvalID == "" || len(approvalID) > 128 {
		return MobileCommandView{}, errorViewFor(domain.CodeInvalidPayload, "")
	}
	nodeID, sessionID, incarnationID, state := strings.TrimSpace(req.NodeID), strings.TrimSpace(req.SessionID), strings.TrimSpace(req.IncarnationID), strings.TrimSpace(req.State)
	epoch := uint64(0)
	hasEpoch := false
	if req.Epoch != nil {
		epoch = *req.Epoch
		hasEpoch = true
	}
	if n, sess, inc, st, ep, _, found := s.lookupApprovalLocked(approvalID); found {
		if nodeID == "" {
			nodeID = n
		}
		if sessionID == "" {
			sessionID = sess
		}
		if incarnationID == "" {
			incarnationID = inc
		}
		if !hasEpoch {
			epoch = ep
			hasEpoch = true
		}
		if state == "" {
			state = st
		}
	}
	if sessionID != "" {
		if n, inc, st, ep, found := s.lookupSessionLocked(sessionID); found {
			if nodeID == "" {
				nodeID = n
			}
			if incarnationID == "" {
				incarnationID = inc
			}
			if !hasEpoch {
				epoch = ep
				hasEpoch = true
			}
			if state == "" {
				state = st
			}
		}
	}
	if nodeID == "" || sessionID == "" {
		s.audit(ctx, s.identity.ID, "approval_submit", "approval", approvalID, "local_validation", "denied", domain.CodeInvalidPayload, "")
		return MobileCommandView{}, errorViewFor(domain.CodeInvalidPayload, "")
	}
	commandID := approvalCommandID(s.meta.SpaceID, approvalID, decision, epoch, sessionID, incarnationID, state)
	if existing, _ := s.db.getCommand(ctx, commandID); existing != nil {
		return s.idempotentResultLocked(ctx, existing)
	}
	latest, _ := s.db.findLatestCommandByApproval(ctx, approvalID)
	if latest != nil && latest.Kind == "approval.resolve" && latest.Decision == decision && latest.State != "failed" {
		return s.idempotentResultLocked(ctx, latest)
	}
	now := s.nowMillis()
	payload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: decision})
	env, err := s.identity.SignedCommand(s.meta.SpaceID, commandID, domain.CommandTypeApprovalResolve,
		domain.CommandTarget{NodeID: nodeID, SessionID: sessionID, IncarnationID: incarnationID},
		domain.CommandPreconditions{Epoch: epoch, State: state}, payload, now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return MobileCommandView{}, errorViewFor(domain.CodeInvalidPayload, "")
	}
	rec := &commandRecord{
		CommandID: commandID, Kind: "approval.resolve", ApprovalID: approvalID, NodeID: nodeID,
		SessionID: sessionID, IncarnationID: incarnationID, Epoch: epoch, Decision: decision,
		TargetState: expectedResolvedStatus(decision), State: "sending", AuthoritativeSource: "local",
		SubmittedAt: now, UpdatedAt: now, Envelope: env,
	}
	if err := s.db.saveCommand(ctx, *rec); err != nil {
		return MobileCommandView{}, errorViewFor(domain.CodeInternal, "")
	}
	s.audit(ctx, s.identity.ID, "approval_submitted", "approval", approvalID, "signed_command", "submitted", "", commandID)
	view, node, cleanup, connErr := s.connectForCommandLocked(ctx, rec)
	if connErr != nil {
		return view, nil
	}
	defer cleanup()
	resp, err := node.SubmitCommand(ctx, env)
	if err != nil {
		code := codeOf(err, domain.CodeInternal)
		if code == domain.CodePathUnavailable || code == domain.CodeControlPlaneOffline || code == domain.CodeRelayUnavailable || code == domain.CodeInternal || isControlUnreachableErr(err) {
			s.markUnconfirmedLocked(ctx, rec, "transport")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		s.markCommandFailedLocked(ctx, rec, code, "node_result")
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	if resp.GetStatus() == "rejected" || resp.GetOutcome() == domain.OutcomeFailed {
		code := strings.TrimSpace(resp.GetReasonCode())
		if code == "" {
			code = domain.CodeInvalidState
		}
		s.markCommandFailedLocked(ctx, rec, code, "node_result")
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	// Accepted/completed transport result is not confirmation. Keep awaiting.
	rec.State = "awaiting_confirmation"
	rec.AuthoritativeSource = "local"
	rec.ReasonCode = ""
	rec.UpdatedAt = s.nowMillis()
	_ = s.db.saveCommand(ctx, *rec)
	v := s.commandViewLocked(rec)
	return v, nil
}

func (s *Service) freshSessionStateLocked(ctx context.Context, nodeID, sessionID string) (incarnationID, state string, epoch uint64, ok bool) {
	if nodeID == "" || sessionID == "" {
		return "", "", 0, false
	}
	view, node, err := s.conn.Connect(ctx, nodeID)
	if err != nil || node == nil {
		return "", "", 0, false
	}
	if view.Conn != nil {
		defer func() { _ = view.Conn.Close() }()
	}
	snap, err := s.getSnapshot(ctx, node, sessionID)
	if err != nil || snap == nil || snap.GetSession() == nil {
		return "", "", 0, false
	}
	sess := snap.GetSession()
	if sess.GetSessionId() != sessionID {
		return "", "", 0, false
	}
	return sess.GetIncarnationId(), sess.GetState(), sess.GetEpoch(), true
}

func (s *Service) commandAuthGuardLocked() string {
	if s.gate != nil && s.gate.State().Freshness == localspace.Offline {
		return domain.CodeCredentialExpired
	}
	if s.proj.ErrorCode == domain.CodeCredentialExpired {
		return domain.CodeCredentialExpired
	}
	if s.proj.Member == nil {
		return domain.CodeMembershipNotActive
	}
	if s.proj.PairingState == "revoked" {
		if s.proj.Member.MemberState == domain.StatusRevoked {
			return domain.CodeMembershipRevoked
		}
		return domain.CodeCredentialExpired
	}
	switch s.proj.Member.MemberState {
	case domain.StatusRevoked:
		return domain.CodeMembershipRevoked
	case domain.StatusActive:
	default:
		return domain.CodeMembershipNotActive
	}
	if s.proj.Member.Role == string(domain.RoleViewer) {
		return domain.CodeRoleDenied
	}
	return ""
}

func (s *Service) connectForCommandLocked(ctx context.Context, rec *commandRecord) (MobileCommandView, *client.Node, func(), *ErrorView) {
	view, node, err := s.conn.Connect(ctx, rec.NodeID)
	if err == nil && node != nil {
		cleanup := func() {
			if view.Conn != nil {
				_ = view.Conn.Close()
			}
		}
		return MobileCommandView{}, node, cleanup, nil
	}
	code := codeOf(err, domain.CodePathUnavailable)
	if code == domain.CodePathUnavailable || code == domain.CodeControlPlaneOffline || code == domain.CodeRelayUnavailable || code == domain.CodeOfflineWritePaused {
		s.markUnconfirmedLocked(ctx, rec, "transport")
		v := s.commandViewLocked(rec)
		return v, nil, nil, v.Error
	}
	if code == "" {
		code = domain.CodeInternal
	}
	s.markCommandFailedLocked(ctx, rec, code, "local_authorization")
	v := s.commandViewLocked(rec)
	return v, nil, nil, v.Error
}

func (s *Service) idempotentResultLocked(ctx context.Context, rec *commandRecord) (MobileCommandView, *ErrorView) {
	switch rec.State {
	case "confirmed_approved", "confirmed_denied", "confirmed_paused":
		v := s.commandViewLocked(rec)
		v.Idempotent = true
		return v, nil
	case "failed":
		v := s.commandViewLocked(rec)
		v.Idempotent = true
		return v, v.Error
	default:
		v, ev := s.reconcileLocked(ctx, rec)
		v.Idempotent = true
		return v, ev
	}
}

// Reconcile queries the node by command_id and confirms only when the signed
// command result, approval.resolved event and signed snapshot all match.
func (s *Service) Reconcile(ctx context.Context, commandID string) (MobileCommandView, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.db.getCommand(ctx, commandID)
	if err != nil {
		return MobileCommandView{}, errorViewFor(codeOf(err, domain.CodeNotFound), "")
	}
	if rec == nil {
		return MobileCommandView{}, errorViewFor(domain.CodeNotFound, "")
	}
	if rec.State == "confirmed_approved" || rec.State == "confirmed_denied" || rec.State == "confirmed_paused" {
		return s.commandViewLocked(rec), nil
	}
	if rec.State == "failed" {
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	return s.reconcileLocked(ctx, rec)
}

func (s *Service) reconcileLocked(ctx context.Context, rec *commandRecord) (MobileCommandView, *ErrorView) {
	if code := s.commandAuthGuardLocked(); code != "" {
		s.markCommandFailedLocked(ctx, rec, code, "local_authorization")
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	view, node, err := s.conn.Connect(ctx, rec.NodeID)
	if err != nil || node == nil {
		code := codeOf(err, domain.CodePathUnavailable)
		if code == domain.CodePathUnavailable || code == domain.CodeControlPlaneOffline || code == domain.CodeRelayUnavailable || code == domain.CodeOfflineWritePaused {
			s.markUnconfirmedLocked(ctx, rec, "transport")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		if code == "" {
			code = domain.CodeInternal
		}
		s.markCommandFailedLocked(ctx, rec, code, "local_authorization")
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	if view.Conn != nil {
		defer func() { _ = view.Conn.Close() }()
	}
	rr, rerr := s.nodeReadRequest(rec.NodeID, domain.RequestKindCommandResult, rec.CommandID)
	if rerr != nil {
		return s.commandViewLocked(rec), nil
	}
	res, gerr := node.GetCommandResult(ctx, rr, rec.CommandID)
	if gerr != nil {
		code := codeOf(gerr, domain.CodeNotFound)
		if code == domain.CodeNotFound {
			if s.nowMillis()-rec.SubmittedAt > s.cfg.ConfirmTimeout.Milliseconds() {
				s.markUnconfirmedLocked(ctx, rec, "timeout")
				v := s.commandViewLocked(rec)
				return v, v.Error
			}
			return s.commandViewLocked(rec), nil
		}
		if code == domain.CodePathUnavailable || code == domain.CodeControlPlaneOffline || code == domain.CodeRelayUnavailable || code == domain.CodeInternal {
			s.markUnconfirmedLocked(ctx, rec, "transport")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		s.markCommandFailedLocked(ctx, rec, code, "node_result")
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	if res == nil {
		return s.commandViewLocked(rec), nil
	}
	if res.GetStatus() == "rejected" || res.GetOutcome() == domain.OutcomeFailed || res.GetOutcome() == domain.OutcomeInterrupted {
		code := strings.TrimSpace(res.GetReasonCode())
		if code == "" {
			code = domain.CodeInvalidState
		}
		s.markCommandFailedLocked(ctx, rec, code, "node_result")
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	if rec.Kind == "session.pause" {
		return s.reconcilePauseLocked(ctx, rec, node, res)
	}
	return s.reconcileApprovalLocked(ctx, rec, node, res)
}

func (s *Service) reconcileApprovalLocked(ctx context.Context, rec *commandRecord, node *client.Node, res *lemonadev1.SubmitCommandResponse) (MobileCommandView, *ErrorView) {
	expectedStatus := expectedResolvedStatus(rec.Decision)
	matched, eventErr := s.findApprovalResolvedEvent(ctx, node, rec, expectedStatus)
	if eventErr != nil {
		code := codeOf(eventErr, "")
		if code == domain.CodeCredentialExpired || code == domain.CodeMembershipRevoked || code == domain.CodeRoleDenied || code == domain.CodeNodeOutOfScope || code == domain.CodeNodeRevoked {
			s.markCommandFailedLocked(ctx, rec, code, "node_result")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
	}
	if !matched {
		if s.nowMillis()-rec.SubmittedAt > s.cfg.ConfirmTimeout.Milliseconds() {
			s.markUnconfirmedLocked(ctx, rec, "timeout")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		return s.commandViewLocked(rec), nil
	}
	transitioned := false
	for i := 0; i < 12; i++ {
		snap, serr := s.getSnapshot(ctx, node, rec.SessionID)
		if serr == nil && snapshotConfirmsApproval(snap, rec) {
			transitioned = true
			break
		}
		if serr != nil {
			code := codeOf(serr, "")
			if code == domain.CodeCredentialExpired || code == domain.CodeMembershipRevoked || code == domain.CodeRoleDenied || code == domain.CodeNodeOutOfScope || code == domain.CodeNodeRevoked {
				s.markCommandFailedLocked(ctx, rec, code, "node_result")
				v := s.commandViewLocked(rec)
				return v, v.Error
			}
		}
		if i < 11 {
			select {
			case <-ctx.Done():
				i = 12
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	if !transitioned {
		if s.nowMillis()-rec.SubmittedAt > s.cfg.ConfirmTimeout.Milliseconds() {
			s.markUnconfirmedLocked(ctx, rec, "snapshot_unmatched")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		return s.commandViewLocked(rec), nil
	}
	now := s.nowMillis()
	rec.State = expectedConfirmedState(rec.Decision)
	rec.AuthoritativeSource = "node_result_and_snapshot"
	rec.ReasonCode = ""
	rec.ConfirmedAt = now
	rec.UpdatedAt = now
	_ = s.db.saveCommand(ctx, *rec)
	_ = s.db.appendAudit(ctx, AuditEntry{
		At: now, Actor: s.identity.ID, Action: "approval_confirmed", TargetKind: "approval",
		TargetID: rec.ApprovalID, Basis: "command_result+approval.resolved+snapshot", Result: rec.State,
		CorrelationID: rec.CommandID,
	})
	v := s.commandViewLocked(rec)
	return v, nil
}

func snapshotConfirmsApproval(snap *lemonadev1.SnapshotView, rec *commandRecord) bool {
	if snap == nil || snap.GetSession() == nil {
		return false
	}
	sess := snap.GetSession()
	if sess.GetSessionId() != rec.SessionID || sess.GetEpoch() != rec.Epoch {
		return false
	}
	if sess.GetState() == domain.IncarnationWaitingApproval {
		return false
	}
	for _, ap := range snap.GetPendingApprovals() {
		if ap.GetApprovalId() == rec.ApprovalID && ap.GetStatus() == domain.ApprovalPending {
			return false
		}
	}
	return true
}

type resolvedEventPayload struct {
	ApprovalID string `json:"approval_id"`
	Epoch      uint64 `json:"epoch"`
	Status     string `json:"status"`
}

func (s *Service) findApprovalResolvedEvent(ctx context.Context, node *client.Node, rec *commandRecord, expectedStatus string) (bool, error) {
	rr, err := s.nodeReadRequest(rec.NodeID, domain.RequestKindSubscribeEvents, rec.SessionID)
	if err != nil {
		return false, err
	}
	streamCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	stream, err := node.SubscribeEvents(streamCtx, rr, rec.SessionID, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = stream.Close() }()
	for stream.Receive() {
		msg := stream.Msg()
		ev := msg.GetEvent()
		if ev == nil {
			continue
		}
		if ev.GetType() != "approval.resolved" {
			continue
		}
		var payload resolvedEventPayload
		if err := json.Unmarshal(ev.GetPayload(), &payload); err != nil {
			continue
		}
		if ev.GetCausationId() == rec.CommandID && payload.ApprovalID == rec.ApprovalID &&
			payload.Epoch == rec.Epoch && payload.Status == expectedStatus {
			return true, nil
		}
	}
	if streamCtx.Err() == context.DeadlineExceeded {
		return false, nil
	}
	return false, stream.Err()
}

func (s *Service) reconcilePauseLocked(ctx context.Context, rec *commandRecord, node *client.Node, res *lemonadev1.SubmitCommandResponse) (MobileCommandView, *ErrorView) {
	var result struct {
		State string `json:"state"`
		Epoch uint64 `json:"epoch"`
	}
	if len(res.GetResultJson()) > 0 {
		_ = json.Unmarshal(res.GetResultJson(), &result)
	}
	resultOK := res.GetStatus() == "completed" && result.State == domain.IncarnationPaused && result.Epoch == rec.Epoch+1
	if !resultOK {
		if s.nowMillis()-rec.SubmittedAt > s.cfg.ConfirmTimeout.Milliseconds() {
			s.markUnconfirmedLocked(ctx, rec, "timeout")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		return s.commandViewLocked(rec), nil
	}
	snap, serr := s.getSnapshot(ctx, node, rec.SessionID)
	if serr != nil {
		if s.nowMillis()-rec.SubmittedAt > s.cfg.ConfirmTimeout.Milliseconds() {
			s.markUnconfirmedLocked(ctx, rec, "timeout")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		return s.commandViewLocked(rec), nil
	}
	if snap == nil || snap.GetSession() == nil || snap.GetSession().GetSessionId() != rec.SessionID ||
		snap.GetSession().GetState() != domain.IncarnationPaused || snap.GetSession().GetEpoch() != rec.Epoch+1 {
		if s.nowMillis()-rec.SubmittedAt > s.cfg.ConfirmTimeout.Milliseconds() {
			s.markUnconfirmedLocked(ctx, rec, "snapshot_unmatched")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		return s.commandViewLocked(rec), nil
	}
	now := s.nowMillis()
	rec.State = "confirmed_paused"
	rec.TargetEpoch = rec.Epoch + 1
	rec.AuthoritativeSource = "node_result_and_snapshot"
	rec.ReasonCode = ""
	rec.ConfirmedAt = now
	rec.UpdatedAt = now
	_ = s.db.saveCommand(ctx, *rec)
	_ = s.db.appendAudit(ctx, AuditEntry{
		At: now, Actor: s.identity.ID, Action: "pause_confirmed", TargetKind: "session",
		TargetID: rec.SessionID, Basis: "command_result+snapshot", Result: "confirmed_paused", CorrelationID: rec.CommandID,
	})
	v := s.commandViewLocked(rec)
	return v, nil
}

// SubmitPause submits the independent session.pause command.
func (s *Service) SubmitPause(ctx context.Context, req PauseSubmitRequest) (MobileCommandView, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta.SpaceID == "" || s.conn == nil || s.gate == nil {
		return MobileCommandView{}, errorViewFor(domain.CodeMembershipNotActive, "")
	}
	if code := s.commandAuthGuardLocked(); code != "" {
		s.audit(ctx, s.identity.ID, "pause_submit", "session", req.SessionID, "local_authorization", "denied", code, "")
		return MobileCommandView{}, errorViewFor(code, "")
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" || len(sessionID) > 128 {
		return MobileCommandView{}, errorViewFor(domain.CodeInvalidPayload, "")
	}
	nodeID, incarnationID, state := strings.TrimSpace(req.NodeID), strings.TrimSpace(req.IncarnationID), strings.TrimSpace(req.State)
	explicitInc := incarnationID != ""
	explicitState := state != ""
	epoch := uint64(0)
	hasEpoch := false
	if req.Epoch != nil {
		epoch = *req.Epoch
		hasEpoch = true
	}
	explicitEpoch := hasEpoch
	if n, inc, st, ep, found := s.lookupSessionLocked(sessionID); found {
		if nodeID == "" {
			nodeID = n
		}
		if incarnationID == "" {
			incarnationID = inc
		}
		if !hasEpoch {
			epoch = ep
			hasEpoch = true
		}
		if state == "" {
			state = st
		}
	}
	if nodeID == "" {
		return MobileCommandView{}, errorViewFor(domain.CodeInvalidPayload, "")
	}
	// Prefer the node's signed snapshot over the cached projection so pause
	// preconditions reflect the session's current state and epoch.
	freshState := ""
	if freshInc, st, freshEpoch, ok := s.freshSessionStateLocked(ctx, nodeID, sessionID); ok {
		if !explicitInc {
			incarnationID = freshInc
		}
		if !explicitState {
			state = st
		}
		if !explicitEpoch {
			epoch = freshEpoch
			hasEpoch = true
		}
		freshState = st
	}
	commandID := pauseCommandID(s.meta.SpaceID, sessionID, incarnationID, epoch, state)
	if existing, _ := s.db.getCommand(ctx, commandID); existing != nil {
		return s.idempotentResultLocked(ctx, existing)
	}
	latest, _ := s.db.findLatestPause(ctx, sessionID)
	if latest != nil && latest.State != "failed" {
		if latest.State != "confirmed_paused" || freshState == domain.IncarnationPaused {
			return s.idempotentResultLocked(ctx, latest)
		}
	}
	now := s.nowMillis()
	payload := domain.EncodeSessionPausePayload()
	env, err := s.identity.SignedCommand(s.meta.SpaceID, commandID, domain.CommandTypeSessionPause,
		domain.CommandTarget{NodeID: nodeID, SessionID: sessionID, IncarnationID: incarnationID},
		domain.CommandPreconditions{Epoch: epoch, State: state}, payload, now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return MobileCommandView{}, errorViewFor(domain.CodeInvalidPayload, "")
	}
	rec := &commandRecord{
		CommandID: commandID, Kind: "session.pause", NodeID: nodeID, SessionID: sessionID,
		IncarnationID: incarnationID, Epoch: epoch, Decision: "pause", TargetState: "paused",
		State: "sending", AuthoritativeSource: "local", SubmittedAt: now, UpdatedAt: now, Envelope: env,
	}
	if err := s.db.saveCommand(ctx, *rec); err != nil {
		return MobileCommandView{}, errorViewFor(domain.CodeInternal, "")
	}
	s.audit(ctx, s.identity.ID, "pause_submitted", "session", sessionID, "signed_command", "submitted", "", commandID)
	view, node, cleanup, connErr := s.connectForCommandLocked(ctx, rec)
	if connErr != nil {
		return view, nil
	}
	defer cleanup()
	resp, err := node.SubmitCommand(ctx, env)
	if err != nil {
		code := codeOf(err, domain.CodeInternal)
		if code == domain.CodePathUnavailable || code == domain.CodeControlPlaneOffline || code == domain.CodeRelayUnavailable || code == domain.CodeInternal || isControlUnreachableErr(err) {
			s.markUnconfirmedLocked(ctx, rec, "transport")
			v := s.commandViewLocked(rec)
			return v, v.Error
		}
		s.markCommandFailedLocked(ctx, rec, code, "node_result")
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	if resp.GetStatus() == "rejected" || resp.GetOutcome() == domain.OutcomeFailed {
		code := strings.TrimSpace(resp.GetReasonCode())
		if code == "" {
			code = domain.CodeInvalidState
		}
		s.markCommandFailedLocked(ctx, rec, code, "node_result")
		v := s.commandViewLocked(rec)
		return v, v.Error
	}
	rec.State = "awaiting_confirmation"
	rec.AuthoritativeSource = "local"
	rec.ReasonCode = ""
	rec.UpdatedAt = s.nowMillis()
	_ = s.db.saveCommand(ctx, *rec)
	v := s.commandViewLocked(rec)
	return v, nil
}
