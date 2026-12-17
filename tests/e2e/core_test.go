package e2e

import (
	"bytes"
	"context"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func getNodeSnapshot(t *testing.T, node *client.Node, dev *client.Identity, spaceID, sessionID string) *lemonadev1.SnapshotView {
	t.Helper()
	rr := deviceReadReq(t, dev, spaceID, domain.TargetServiceNode, domain.RequestKindSnapshot, sessionID, 5*time.Minute)
	snap, err := node.GetSnapshot(context.Background(), rr, sessionID, sessionID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	return snap
}

func waitSessionState(t *testing.T, node *client.Node, dev *client.Identity, spaceID, sessionID, want string, timeout time.Duration) *lemonadev1.SnapshotView {
	t.Helper()
	var last *lemonadev1.SnapshotView
	waitFor(t, timeout, "session state "+want, func() (bool, error) {
		snap := getNodeSnapshot(t, node, dev, spaceID, sessionID)
		last = snap
		if snap.GetSession() == nil {
			return false, nil
		}
		if snap.GetSession().GetState() != want {
			return false, nil
		}
		if want == domain.IncarnationWaitingApproval && len(snap.GetPendingApprovals()) == 0 {
			return false, nil
		}
		return true, nil
	})
	return last
}

func waitSessionStateIn(t *testing.T, node *client.Node, dev *client.Identity, spaceID, sessionID string, wants []string, timeout time.Duration) *lemonadev1.SnapshotView {
	t.Helper()
	var last *lemonadev1.SnapshotView
	waitFor(t, timeout, "session state in "+strings.Join(wants, "|"), func() (bool, error) {
		snap := getNodeSnapshot(t, node, dev, spaceID, sessionID)
		last = snap
		if snap.GetSession() == nil {
			return false, nil
		}
		for _, w := range wants {
			if snap.GetSession().GetState() == w {
				return true, nil
			}
		}
		return false, nil
	})
	return last
}

func submitCommand(t *testing.T, node *client.Node, env domain.CommandEnvelope) *lemonadev1.SubmitCommandResponse {
	t.Helper()
	res, err := node.SubmitCommand(context.Background(), env)
	if err != nil {
		t.Fatalf("submit command %s: %v", env.Type, err)
	}
	if res.GetCommandId() != env.CommandID {
		t.Fatalf("command id mismatch: %s vs %s", res.GetCommandId(), env.CommandID)
	}
	return res
}

func startToolSession(t *testing.T, node *client.Node, dev *client.Identity, spaceID, nodeID, toolCallID, summary string) (string, string, *lemonadev1.SubmitCommandResponse) {
	t.Helper()
	now := time.Now().UnixMilli()
	scenario := []byte(`{"mode":"tool","tool_call_id":"` + toolCallID + `","action_kind":"shell","action_summary":"` + summary + `","assistant":"done"}`)
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: scenario})
	env, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeSessionStart, domain.CommandTarget{NodeID: nodeID}, domain.CommandPreconditions{}, payload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	res := submitCommand(t, node, env)
	if res.GetSessionId() == "" {
		t.Fatalf("session.start returned no session id: %+v", res)
	}
	return res.GetSessionId(), res.GetIncarnationId(), res
}

func sendPrompt(t *testing.T, node *client.Node, dev *client.Identity, spaceID, nodeID, sessionID, text string) (*lemonadev1.SubmitCommandResponse, domain.CommandEnvelope) {
	t.Helper()
	snap := getNodeSnapshot(t, node, dev, spaceID, sessionID)
	if snap.GetSession() == nil {
		t.Fatalf("session %s missing", sessionID)
	}
	sess := snap.GetSession()
	now := time.Now().UnixMilli()
	payload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: text})
	env, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeSessionSend, domain.CommandTarget{NodeID: nodeID, SessionID: sessionID, IncarnationID: sess.GetIncarnationId()}, domain.CommandPreconditions{Epoch: sess.GetEpoch(), State: sess.GetState()}, payload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	return submitCommand(t, node, env), env
}

func resolveApproval(t *testing.T, node *client.Node, dev *client.Identity, spaceID, nodeID, sessionID, approvalID, decision string) *lemonadev1.SubmitCommandResponse {
	t.Helper()
	snap := getNodeSnapshot(t, node, dev, spaceID, sessionID)
	sess := snap.GetSession()
	now := time.Now().UnixMilli()
	payload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: decision})
	env, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeApprovalResolve, domain.CommandTarget{NodeID: nodeID, SessionID: sessionID, IncarnationID: sess.GetIncarnationId()}, domain.CommandPreconditions{Epoch: sess.GetEpoch(), State: sess.GetState()}, payload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	return submitCommand(t, node, env)
}

func TestCoreHappyAndDenialFlows(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	ctrlProc, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Home")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()
	authHex := hex.EncodeToString(authPub)
	now := time.Now().UnixMilli()

	// Invite: first response returns token once, retry keeps original token valid.
	invReq, err := owner.SignedIssueInviteRequest(spaceID, "op_inv_1", "collaborator", domain.NodeScope{All: true}, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	invRes, err := ctrl.IssueInvite(ctx, invReq)
	if err != nil {
		t.Fatalf("issue invite: %v", err)
	}
	if invRes.GetToken() == "" || !invRes.GetTokenReturned() {
		t.Fatalf("first invite response must return token once: %+v", invRes)
	}
	retryRes, err := ctrl.IssueInvite(ctx, invReq)
	if err != nil {
		t.Fatalf("invite idempotent retry: %v", err)
	}
	if retryRes.GetInviteId() != invRes.GetInviteId() || retryRes.GetToken() != "" || retryRes.GetTokenReturned() {
		t.Fatalf("invite retry must not return token again: %+v", retryRes)
	}
	invToken := invRes.GetToken()

	collab := newIdentity(t, filepath.Join(tmp, "collab-keys"), "dev_collab")
	claimReq, err := collab.SignedClaimRequest(invToken, "nonce-1", now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	claimRes, err := ctrl.ClaimInvite(ctx, claimReq)
	if err != nil {
		t.Fatalf("claim invite: %v", err)
	}
	claimRetry, err := ctrl.ClaimInvite(ctx, claimReq)
	if err != nil || claimRetry.GetClaimId() != claimRes.GetClaimId() {
		t.Fatalf("same-device claim retry mismatch: %v %+v", err, claimRetry)
	}
	approveReq, err := owner.SignedApproveInviteClaimRequest(spaceID, "op_approve_1", claimRes.GetClaimId(), now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	approveRes, err := ctrl.ApproveInviteClaim(ctx, approveReq)
	if err != nil {
		t.Fatalf("approve claim: %v", err)
	}
	if approveRes.GetAuthVersion() != 2 || approveRes.GetDirectorySeq() <= initRes.GetDirectorySeq() {
		t.Fatalf("approve must bump versions: %+v", approveRes)
	}
	other := newIdentity(t, filepath.Join(tmp, "other-keys"), "dev_other")
	consumedReq, _ := other.SignedClaimRequest(invToken, "nonce-2", now, now+5*60*1000)
	if _, err := ctrl.ClaimInvite(ctx, consumedReq); err == nil || connectErrCode(err) != domain.CodeInviteConsumed {
		t.Fatalf("consumed invite claim: got %v code=%s", err, connectErrCode(err))
	}

	// Node registration pins authority key and signed directory snapshot.
	nodeID := "node_home"
	nodeKeysDir := filepath.Join(tmp, "node", "keys")
	reg := mustRegisterNode(t, ctrl, owner, spaceID, nodeID, nodeKeysDir, "Home Mac")
	if !bytes.Equal(reg.GetAuthorityPublicKey(), authPub) {
		t.Fatal("register response authority key mismatch")
	}
	snap, err := domain.VerifyDirectorySnapshot(authPub, reg.GetSnapshot().GetSnapshotBytes(), reg.GetSnapshot().GetSignature())
	if err != nil || snap.SpaceID != spaceID || snap.AuthVersion != reg.GetAuthVersion() {
		t.Fatalf("registered snapshot invalid: %v %+v", err, snap)
	}

	daemonProc, nodeSock := startDaemon(t, tmp, nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex})
	node := client.DialNode(nodeSock)
	_ = daemonProc

	// Happy path: tool request -> approval -> single effect -> waiting_input.
	sessionID, _, startRes := startToolSession(t, node, owner, spaceID, nodeID, "tool-1", "Run demo action")
	if startRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("session.start rejected: %s", startRes.GetReasonCode())
	}
	snapStart := waitSessionStateIn(t, node, owner, spaceID, sessionID, []string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)
	incarnationID := snapStart.GetSession().GetIncarnationId()

	promptRes, promptEnv := sendPrompt(t, node, owner, spaceID, nodeID, sessionID, "please run the demo")
	if promptRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("send_prompt rejected: %s", promptRes.GetReasonCode())
	}
	snapWait := waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingApproval, 5*time.Second)
	if len(snapWait.GetPendingApprovals()) != 1 {
		t.Fatalf("expected one pending approval, got %d", len(snapWait.GetPendingApprovals()))
	}
	appr := snapWait.GetPendingApprovals()[0]
	if appr.GetToolCallId() != "tool-1" || appr.GetActionKind() != "shell" {
		t.Fatalf("unexpected approval: %+v", appr)
	}

	// Approval decision executes once.
	resolveApproval(t, node, owner, spaceID, nodeID, sessionID, appr.GetApprovalId(), "approve")
	waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)

	nodeDBPath := filepath.Join(tmp, "node", "node.db")
	db := openReadOnly(t, nodeDBPath)
	if got := queryInt(t, db, `SELECT COUNT(*) FROM fake_effects`); got != 1 {
		t.Fatalf("expected exactly one effect after approval, got %d", got)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM events WHERE stream_id=? AND type='tool.started'`, sessionID); got != 1 {
		t.Fatalf("expected one tool.started, got %d", got)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM events WHERE stream_id=? AND type='tool.completed'`, sessionID); got != 1 {
		t.Fatalf("expected one tool.completed, got %d", got)
	}

	// Event log is contiguous and deduplicated, and catch-up resumes after a cursor.
	events := collectEvents(t, node, owner, spaceID, sessionID, 0, func(e *lemonadev1.EventView) bool {
		return e.GetType() == "tool.completed"
	}, 5*time.Second)
	if len(events) < 5 {
		t.Fatalf("expected full event history, got %d", len(events))
	}
	seenIDs := map[string]bool{}
	for i, e := range events {
		if e.GetSeq() != uint64(i+1) {
			t.Fatalf("event seq gap: index %d seq %d", i, e.GetSeq())
		}
		if seenIDs[e.GetEventId()] {
			t.Fatalf("duplicate event id %s", e.GetEventId())
		}
		seenIDs[e.GetEventId()] = true
	}
	types := map[string]bool{}
	for _, e := range events {
		types[e.GetType()] = true
	}
	for _, want := range []string{"session.incarnation.created", "session.state.changed", "message.user", "approval.requested", "approval.resolved", "tool.started", "tool.completed"} {
		if !types[want] {
			t.Fatalf("missing event type %s in %v", want, types)
		}
	}
	resumed := collectEvents(t, node, owner, spaceID, sessionID, events[1].GetSeq(), func(e *lemonadev1.EventView) bool {
		return e.GetType() == "tool.completed"
	}, 5*time.Second)
	if len(resumed) != len(events)-2 || resumed[0].GetSeq() != 3 {
		t.Fatalf("resume from seq mismatch: got %d first=%d", len(resumed), resumed[0].GetSeq())
	}

	// Duplicate command after state changed returns stored terminal result without new effects/events.
	eventCountBefore := queryInt(t, db, `SELECT COUNT(*) FROM events WHERE stream_id=?`, sessionID)
	dupRes := submitCommand(t, node, promptEnv)
	if dupRes.GetCommandId() != promptRes.GetCommandId() || dupRes.GetSessionId() != promptRes.GetSessionId() || dupRes.GetIncarnationId() != promptRes.GetIncarnationId() {
		t.Fatalf("duplicate command result changed identity: first=%+v dup=%+v", promptRes, dupRes)
	}
	if dupRes.GetStatus() != domain.CommandCompleted && dupRes.GetStatus() != promptRes.GetStatus() {
		t.Fatalf("duplicate command returned unexpected status: %+v", dupRes)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM fake_effects`); got != 1 {
		t.Fatalf("duplicate command changed effects: %d", got)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM events WHERE stream_id=?`, sessionID); got != eventCountBefore {
		t.Fatalf("duplicate command appended events: %d -> %d", eventCountBefore, got)
	}

	// Same command_id with different payload conflicts without changing original row.
	conflictEnv := promptEnv
	conflictEnv.Payload = domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "different payload"})
	conflictEnv.PayloadHash = domain.SHA256(conflictEnv.Payload)
	if err := domain.SignCommandEnvelope(owner.EdPriv, &conflictEnv); err != nil {
		t.Fatal(err)
	}
	if _, err := node.SubmitCommand(ctx, conflictEnv); err == nil || connectErrCode(err) != domain.CodeCommandIDConflict {
		t.Fatalf("conflicting command id: got %v code=%s", err, connectErrCode(err))
	}
	_ = incarnationID

	// Denial path: no effect and no tool.started.
	session2, _, _ := startToolSession(t, node, owner, spaceID, nodeID, "tool-2", "Denied action")
	waitSessionStateIn(t, node, owner, spaceID, session2, []string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)
	sendPrompt(t, node, owner, spaceID, nodeID, session2, "run denied tool")
	snapDeny := waitSessionState(t, node, owner, spaceID, session2, domain.IncarnationWaitingApproval, 5*time.Second)
	denyApproval := snapDeny.GetPendingApprovals()[0]
	resolveApproval(t, node, owner, spaceID, nodeID, session2, denyApproval.GetApprovalId(), "deny")
	waitSessionState(t, node, owner, spaceID, session2, domain.IncarnationWaitingInput, 5*time.Second)
	if got := queryInt(t, db, `SELECT COUNT(*) FROM fake_effects`); got != 1 {
		t.Fatalf("denied approval produced an effect: %d", got)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM events WHERE stream_id=? AND type='tool.started'`, session2); got != 0 {
		t.Fatalf("denied approval produced tool.started: %d", got)
	}

	// Role enforcement: demoting to viewer blocks control commands with deterministic rejection.
	updReq, err := owner.SignedUpdateDeviceAuthorizationRequest(spaceID, "op_demote", collab.ID, "viewer", domain.NodeScope{All: true}, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.UpdateDeviceAuthorization(ctx, updReq); err != nil {
		t.Fatalf("update authorization: %v", err)
	}
	viewerPrompt := sendPromptAs(t, node, collab, spaceID, nodeID, sessionID, "viewer attempt")
	if viewerPrompt.GetStatus() != domain.CommandRejected || viewerPrompt.GetReasonCode() != domain.CodeRoleDenied {
		t.Fatalf("viewer control should be rejected role_denied: %+v", viewerPrompt)
	}

	// Scope narrowing: collaborator scoped to another node cannot read this node.
	scopeReq, err := owner.SignedUpdateDeviceAuthorizationRequest(spaceID, "op_scope", collab.ID, "collaborator", domain.NodeScope{NodeIDs: []string{"node_other"}}, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.UpdateDeviceAuthorization(ctx, scopeReq); err != nil {
		t.Fatalf("scope update: %v", err)
	}
	outOfScopeRR := deviceReadReq(t, collab, spaceID, domain.TargetServiceNode, domain.RequestKindSnapshot, sessionID, 5*time.Minute)
	if _, err := node.GetSnapshot(ctx, outOfScopeRR, sessionID, sessionID); err == nil || connectErrCode(err) != domain.CodeNodeOutOfScope {
		t.Fatalf("out-of-scope read: got %v code=%s", err, connectErrCode(err))
	}

	// Audit and secret scans.
	ctrlDB := filepath.Join(tmp, "control", "control.db")
	cdb := openReadOnly(t, ctrlDB)
	if queryInt(t, cdb, `SELECT COUNT(*) FROM audit_log`) == 0 {
		t.Fatal("audit_log empty")
	}
	ownerPrivHex := hex.EncodeToString(owner.EdPriv)
	scanFiles(t, "control db", []string{ctrlDB, ctrlDB + "-wal"}, []byte(invToken), []byte(ownerPrivHex), owner.EdPriv)
	scanFiles(t, "control log", []string{ctrlProc.logPath}, []byte(invToken), []byte(ownerPrivHex), owner.EdPriv)
	scanFiles(t, "node db", []string{nodeDBPath, nodeDBPath + "-wal"}, []byte(invToken), []byte(ownerPrivHex), owner.EdPriv)
	scanFiles(t, "node log", []string{daemonProc.logPath}, []byte(invToken), []byte(ownerPrivHex), owner.EdPriv)
	if strings.Contains(ctrlProc.log.String(), invToken) || strings.Contains(daemonProc.log.String(), ownerPrivHex) {
		t.Fatal("logs leaked secrets")
	}
}

func sendPromptAs(t *testing.T, node *client.Node, dev *client.Identity, spaceID, nodeID, sessionID, text string) *lemonadev1.SubmitCommandResponse {
	t.Helper()
	snap := getNodeSnapshot(t, node, dev, spaceID, sessionID)
	sess := snap.GetSession()
	now := time.Now().UnixMilli()
	payload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: text})
	env, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeSessionSend, domain.CommandTarget{NodeID: nodeID, SessionID: sessionID, IncarnationID: sess.GetIncarnationId()}, domain.CommandPreconditions{Epoch: sess.GetEpoch(), State: sess.GetState()}, payload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	return submitCommand(t, node, env)
}

func collectEvents(t *testing.T, node *client.Node, dev *client.Identity, spaceID, streamID string, afterSeq uint64, stop func(*lemonadev1.EventView) bool, timeout time.Duration) []*lemonadev1.EventView {
	t.Helper()
	rr := deviceReadReq(t, dev, spaceID, domain.TargetServiceNode, domain.RequestKindSubscribeEvents, streamID, timeout+5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	stream, err := node.SubscribeEvents(ctx, rr, streamID, afterSeq)
	if err != nil {
		t.Fatalf("subscribe events: %v", err)
	}
	var out []*lemonadev1.EventView
	for stream.Receive() {
		msg := stream.Msg()
		if msg.GetReset_() {
			continue
		}
		if msg.GetEvent() != nil {
			out = append(out, msg.GetEvent())
			if stop != nil && stop(msg.GetEvent()) {
				cancel()
				return out
			}
		}
	}
	if err := stream.Err(); err != nil && ctx.Err() == nil {
		t.Fatalf("subscribe receive: %v", err)
	}
	return out
}
