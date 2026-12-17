package e2e

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func startSessionScenario(t *testing.T, node *client.Node, dev *client.Identity, spaceID, nodeID, scenario string) (string, string) {
	t.Helper()
	now := time.Now().UnixMilli()
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: []byte(scenario)})
	env, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeSessionStart,
		domain.CommandTarget{NodeID: nodeID}, domain.CommandPreconditions{}, payload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	res := submitCommand(t, node, env)
	if res.GetStatus() == domain.CommandRejected || res.GetSessionId() == "" {
		t.Fatalf("session.start failed: %+v", res)
	}
	return res.GetSessionId(), res.GetIncarnationId()
}

func signedSendPromptEnv(t *testing.T, dev *client.Identity, spaceID, nodeID, sessionID string, sess *lemonadev1.SessionView, text string) domain.CommandEnvelope {
	t.Helper()
	now := time.Now().UnixMilli()
	payload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: text})
	env, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeSessionSend,
		domain.CommandTarget{NodeID: nodeID, SessionID: sessionID, IncarnationID: sess.GetIncarnationId()},
		domain.CommandPreconditions{Epoch: sess.GetEpoch(), State: sess.GetState()},
		payload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func waitCommandResult(t *testing.T, node *client.Node, dev *client.Identity, spaceID, commandID, want string, timeout time.Duration) *lemonadev1.SubmitCommandResponse {
	t.Helper()
	rr := deviceReadReq(t, dev, spaceID, domain.TargetServiceNode, domain.RequestKindCommandResult, commandID, 5*time.Minute)
	var last *lemonadev1.SubmitCommandResponse
	waitFor(t, timeout, "command result "+want, func() (bool, error) {
		res, err := node.GetCommandResult(context.Background(), rr, commandID)
		if err != nil {
			return false, err
		}
		last = res
		return res.GetStatus() == want, nil
	})
	return last
}

func TestCoreRecoveryAndRevocation_RenewalOffline(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	ctrlProc, ctrlSock := startControl(t, tmp, "--offline-grace", "2s", "--renewal-lead", "1s")
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Offline Home")
	spaceID := initRes.GetSpaceId()
	authHex := hex.EncodeToString(initRes.GetAuthorityPublicKey())
	nodeID := "node_home"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, "node", "keys"), "Home Mac")
	_, nodeSock := startDaemon(t, tmp, nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex})
	node := client.DialNode(nodeSock)

	sessionID, _ := startSessionScenario(t, node, owner, spaceID, nodeID, `{"mode":"plain","assistant":"pong"}`)
	waitSessionStateIn(t, node, owner, spaceID, sessionID, []string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)

	cdb := openReadOnly(t, filepath.Join(tmp, "control", "control.db"))
	initialSeq := queryInt(t, cdb, `SELECT directory_seq FROM directory_snapshots ORDER BY directory_seq DESC LIMIT 1`)
	initialAuth := queryInt(t, cdb, `SELECT auth_version FROM directory_snapshots ORDER BY directory_seq DESC LIMIT 1`)
	initialValid := queryInt(t, cdb, `SELECT valid_until FROM directory_snapshots ORDER BY directory_seq DESC LIMIT 1`)

	// Snapshot renewal: once inside the renewal lead window, a node read fetches
	// a new directory_seq with the same auth_version and a later valid_until.
	time.Sleep(1150 * time.Millisecond)
	renewedSnap := getNodeSnapshot(t, node, owner, spaceID, sessionID)
	renewedSession := renewedSnap.GetSession()
	cdb2 := openReadOnly(t, filepath.Join(tmp, "control", "control.db"))
	renewedSeq := queryInt(t, cdb2, `SELECT directory_seq FROM directory_snapshots ORDER BY directory_seq DESC LIMIT 1`)
	renewedAuth := queryInt(t, cdb2, `SELECT auth_version FROM directory_snapshots ORDER BY directory_seq DESC LIMIT 1`)
	renewedValid := queryInt(t, cdb2, `SELECT valid_until FROM directory_snapshots ORDER BY directory_seq DESC LIMIT 1`)
	if renewedSeq <= initialSeq || renewedAuth != initialAuth || renewedValid <= initialValid {
		t.Fatalf("renewal mismatch: seq %d->%d auth %d->%d valid %d->%d", initialSeq, renewedSeq, initialAuth, renewedAuth, initialValid, renewedValid)
	}

	// Baseline online command completes.
	promptRes, promptEnv := sendPrompt(t, node, owner, spaceID, nodeID, sessionID, "online prompt")
	if promptRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("online prompt rejected: %+v", promptRes)
	}
	waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)

	// Control goes offline. Commands still work while the last verified
	// snapshot is valid, and an old command retry returns its stored result.
	ctrlProc.stop(true)
	offlineRes, offlineEnv := sendPrompt(t, node, owner, spaceID, nodeID, sessionID, "offline prompt")
	if offlineRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("offline prompt rejected while snapshot valid: %+v", offlineRes)
	}
	waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)
	if res := waitCommandResult(t, node, owner, spaceID, offlineEnv.CommandID, domain.CommandCompleted, 3*time.Second); res.GetCommandId() != offlineEnv.CommandID {
		t.Fatalf("offline command result mismatch: %+v", res)
	}
	retry := submitCommand(t, node, promptEnv)
	if retry.GetStatus() != domain.CommandCompleted {
		t.Fatalf("old command retry while offline: %+v", retry)
	}

	// After snapshot expiry, new commands fail with retryable authorization_unavailable
	// and leave no inbox row.
	waitMs := renewedValid - int(time.Now().UnixMilli()) + 250
	if waitMs > 0 {
		time.Sleep(time.Duration(waitMs) * time.Millisecond)
	}
	snap := &lemonadev1.SnapshotView{Session: renewedSession}
	expiredEnv := signedSendPromptEnv(t, owner, spaceID, nodeID, sessionID, snap.GetSession(), "after expiry")
	if _, err := node.SubmitCommand(ctx, expiredEnv); err == nil || connectErrCode(err) != domain.CodeAuthorizationUnavailable {
		t.Fatalf("expired offline command: got %v code=%s", err, connectErrCode(err))
	}
	ndb := openReadOnly(t, filepath.Join(tmp, "node", "node.db"))
	if n := queryInt(t, ndb, `SELECT COUNT(*) FROM command_inbox WHERE command_id = ?`, expiredEnv.CommandID); n != 0 {
		t.Fatalf("expired offline command wrote inbox row: %d", n)
	}

	// Control returns; the node renews its snapshot and accepts new commands.
	_, ctrlSock2 := startControl(t, tmp, "--offline-grace", "2s", "--renewal-lead", "1s")
	if ctrlSock2 != ctrlSock {
		t.Fatalf("control socket changed: %s vs %s", ctrlSock2, ctrlSock)
	}
	recoveredRes, _ := sendPrompt(t, node, owner, spaceID, nodeID, sessionID, "back online")
	if recoveredRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("command after control recovery rejected: %+v", recoveredRes)
	}
	waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)
}

func TestCoreRecoveryAndRevocation_RevocationSubscription(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Revocation Home")
	spaceID := initRes.GetSpaceId()
	authHex := hex.EncodeToString(initRes.GetAuthorityPublicKey())
	now := time.Now().UnixMilli()

	invReq, err := owner.SignedIssueInviteRequest(spaceID, "op_inv", "collaborator", domain.NodeScope{All: true}, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	invRes, err := ctrl.IssueInvite(ctx, invReq)
	if err != nil {
		t.Fatal(err)
	}
	collab := newIdentity(t, filepath.Join(tmp, "collab-keys"), "dev_collab")
	claimReq, err := collab.SignedClaimRequest(invRes.GetToken(), "nonce-rev", now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	claimRes, err := ctrl.ClaimInvite(ctx, claimReq)
	if err != nil {
		t.Fatal(err)
	}
	approveReq, err := owner.SignedApproveInviteClaimRequest(spaceID, "op_approve", claimRes.GetClaimId(), now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.ApproveInviteClaim(ctx, approveReq); err != nil {
		t.Fatal(err)
	}

	nodeID := "node_home"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, "node", "keys"), "Home Mac")
	_, nodeSock := startDaemon(t, tmp, nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex})
	node := client.DialNode(nodeSock)

	sessionID, _ := startSessionScenario(t, node, owner, spaceID, nodeID, `{"mode":"plain","assistant":"pong"}`)
	waitSessionStateIn(t, node, owner, spaceID, sessionID, []string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)

	// Collaborator prompt before revocation succeeds and its envelope is kept.
	view := getNodeSnapshot(t, node, owner, spaceID, sessionID).GetSession()
	collabEnv := signedSendPromptEnv(t, collab, spaceID, nodeID, sessionID, view, "collab before revoke")
	collabRes := submitCommand(t, node, collabEnv)
	if collabRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("collaborator prompt rejected before revoke: %+v", collabRes)
	}
	waitCommandResult(t, node, collab, spaceID, collabEnv.CommandID, domain.CommandCompleted, 3*time.Second)
	waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)

	// Open an active collaborator subscription from the current head.
	head := getNodeSnapshot(t, node, owner, spaceID, sessionID).GetSnapshotSeq()
	subRR := deviceReadReq(t, collab, spaceID, domain.TargetServiceNode, domain.RequestKindSubscribeEvents, sessionID, 5*time.Minute)
	type subMsg struct {
		ev        *lemonadev1.EventView
		errorCode string
		err       error
		done      bool
	}
	subCtx, cancelSub := context.WithCancel(context.Background())
	defer cancelSub()
	subCh := make(chan subMsg, 128)
	go func() {
		stream, err := node.SubscribeEvents(subCtx, subRR, sessionID, head)
		if err != nil {
			subCh <- subMsg{err: err, done: true}
			return
		}
		for stream.Receive() {
			m := stream.Msg()
			if ev := m.GetEvent(); ev != nil {
				subCh <- subMsg{ev: ev}
			}
			if code := m.GetErrorCode(); code != "" {
				subCh <- subMsg{errorCode: code}
			}
		}
		subCh <- subMsg{err: stream.Err(), done: true}
	}()

	// Pre-revocation event: subscription must deliver up to the new head.
	preRes, _ := sendPrompt(t, node, owner, spaceID, nodeID, sessionID, "pre-revoke event")
	if preRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("pre-revoke prompt rejected: %+v", preRes)
	}
	waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)
	head2 := getNodeSnapshot(t, node, owner, spaceID, sessionID).GetSnapshotSeq()
	if head2 <= head {
		t.Fatalf("expected new events: head %d head2 %d", head, head2)
	}
	reached := false
	deadline := time.After(3 * time.Second)
	for !reached {
		select {
		case m := <-subCh:
			if m.err != nil || m.done {
				t.Fatalf("subscription ended before reaching head2: %+v", m)
			}
			if m.ev != nil && m.ev.GetSeq() >= head2 {
				reached = true
			}
		case <-deadline:
			t.Fatal("timeout waiting for subscription to reach head2")
		}
	}

	// Revoke collaborator; trigger a new owner event. The active subscription
	// must close before sending anything beyond head2.
	now2 := time.Now().UnixMilli()
	revReq, err := owner.SignedRevokeDeviceRequest(spaceID, "op_revoke", collab.ID, now2, now2+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.RevokeDevice(ctx, revReq); err != nil {
		t.Fatalf("revoke device: %v", err)
	}
	postRes, _ := sendPrompt(t, node, owner, spaceID, nodeID, sessionID, "post-revoke event")
	if postRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("post-revoke owner prompt rejected: %+v", postRes)
	}
	waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)

	var subErrCode string
	var subErr error
	subDone := false
	deadline = time.After(3 * time.Second)
	for !subDone {
		select {
		case m := <-subCh:
			if m.ev != nil && m.ev.GetSeq() > head2 {
				t.Fatalf("subscription delivered event after revocation: seq %d > %d", m.ev.GetSeq(), head2)
			}
			if m.errorCode != "" {
				subErrCode = m.errorCode
			}
			if m.done {
				subErr = m.err
				subDone = true
			}
		case <-deadline:
			t.Fatal("subscription did not close after revocation")
		}
	}
	if subErrCode != domain.CodeMembershipRevoked {
		t.Fatalf("subscription close code: %q err=%v", subErrCode, subErr)
	}
	if subErr != nil && connectErrCode(subErr) != domain.CodeMembershipRevoked {
		t.Fatalf("subscription unexpected error: %v", subErr)
	}

	// Revoked device reads and new commands fail with stable codes.
	rr := deviceReadReq(t, collab, spaceID, domain.TargetServiceNode, domain.RequestKindSnapshot, sessionID, 5*time.Minute)
	if _, err := node.GetSnapshot(ctx, rr, sessionID, sessionID); err == nil || connectErrCode(err) != domain.CodeMembershipRevoked {
		t.Fatalf("revoked read: got %v code=%s", err, connectErrCode(err))
	}
	ndb := openReadOnly(t, filepath.Join(tmp, "node", "node.db"))
	eventsBefore := queryInt(t, ndb, `SELECT COUNT(*) FROM events WHERE stream_id = ?`, sessionID)
	ownerSnap := getNodeSnapshot(t, node, owner, spaceID, sessionID)
	newEnv := signedSendPromptEnv(t, collab, spaceID, nodeID, sessionID, ownerSnap.GetSession(), "collab after revoke")
	newRes := submitCommand(t, node, newEnv)
	if newRes.GetStatus() != domain.CommandRejected || newRes.GetReasonCode() != domain.CodeMembershipRevoked {
		t.Fatalf("revoked new command: %+v", newRes)
	}
	// Retrying the old command returns the stored terminal result without reauth.
	oldRetry := submitCommand(t, node, collabEnv)
	if oldRetry.GetStatus() != domain.CommandCompleted {
		t.Fatalf("old command retry after revoke: %+v", oldRetry)
	}
	if got := queryInt(t, ndb, `SELECT COUNT(*) FROM events WHERE stream_id = ?`, sessionID); got != eventsBefore+1 {
		t.Fatalf("revoked retry appended events: before=%d after=%d", eventsBefore, got)
	}

	// Expired read request is rejected.
	expiredRR := deviceReadReq(t, owner, spaceID, domain.TargetServiceNode, domain.RequestKindSnapshot, sessionID, 120*time.Millisecond)
	time.Sleep(180 * time.Millisecond)
	if _, err := node.GetSnapshot(ctx, expiredRR, sessionID, sessionID); err == nil || connectErrCode(err) != domain.CodeReadExpired {
		t.Fatalf("expired read request: got %v code=%s", err, connectErrCode(err))
	}

	// The last owner cannot revoke itself.
	selfReq, err := owner.SignedRevokeDeviceRequest(spaceID, "op_self", owner.ID, now2, now2+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.RevokeDevice(ctx, selfReq); err == nil || connectErrCode(err) != domain.CodeLastOwnerRequired {
		t.Fatalf("self revoke last owner: got %v code=%s", err, connectErrCode(err))
	}
}

func TestCoreRecoveryAndRevocation_CrashNoReplay(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Crash Home")
	spaceID := initRes.GetSpaceId()
	authHex := hex.EncodeToString(initRes.GetAuthorityPublicKey())
	nodeID := "node_home"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, "node", "keys"), "Home Mac")
	opts := nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex}
	daemon, nodeSock := startDaemon(t, tmp, opts)
	node := client.DialNode(nodeSock)

	// waiting_approval crash: recovery converges to waiting_input, bumps epoch,
	// supersedes the old approval, and never executes it.
	sessionID, _, _ := startToolSession(t, node, owner, spaceID, nodeID, "tool-1", "Crash action")
	waitSessionStateIn(t, node, owner, spaceID, sessionID, []string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)
	sendPrompt(t, node, owner, spaceID, nodeID, sessionID, "trigger approval")
	snapWait := waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingApproval, 5*time.Second)
	if len(snapWait.GetPendingApprovals()) != 1 {
		t.Fatalf("expected pending approval before crash, got %d", len(snapWait.GetPendingApprovals()))
	}
	approvalA := snapWait.GetPendingApprovals()[0]
	incarnationID := snapWait.GetSession().GetIncarnationId()

	daemon.stop(true)
	daemon2, nodeSock2 := startDaemon(t, tmp, opts)
	node2 := client.DialNode(nodeSock2)
	_ = daemon2

	snapAfter := waitSessionState(t, node2, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)
	if snapAfter.GetSession().GetEpoch() != 2 {
		t.Fatalf("expected epoch 2 after recovery, got %d", snapAfter.GetSession().GetEpoch())
	}
	if len(snapAfter.GetPendingApprovals()) != 0 {
		t.Fatalf("pending approvals not cleared: %+v", snapAfter.GetPendingApprovals())
	}
	ndb := openReadOnly(t, filepath.Join(tmp, "node", "node.db"))
	if status := queryString(t, ndb, `SELECT status FROM approval_requests WHERE approval_id = ?`, approvalA.GetApprovalId()); status != domain.ApprovalSuperseded {
		t.Fatalf("old approval status: %s", status)
	}
	if n := queryInt(t, ndb, `SELECT COUNT(*) FROM fake_effects`); n != 0 {
		t.Fatalf("crash recovery executed an effect: %d", n)
	}

	// Old-epoch approval resolve is rejected stale_epoch.
	now := time.Now().UnixMilli()
	oldPayload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalA.GetApprovalId(), Decision: "approve"})
	oldEnv, err := owner.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeApprovalResolve,
		domain.CommandTarget{NodeID: nodeID, SessionID: sessionID, IncarnationID: incarnationID},
		domain.CommandPreconditions{Epoch: 1, State: domain.IncarnationWaitingApproval}, oldPayload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if res := submitCommand(t, node2, oldEnv); res.GetStatus() != domain.CommandRejected || res.GetReasonCode() != domain.CodeStaleEpoch {
		t.Fatalf("old-epoch approval resolve: %+v", res)
	}
	// Even under the current epoch, the superseded approval cannot execute.
	if res := resolveApproval(t, node2, owner, spaceID, nodeID, sessionID, approvalA.GetApprovalId(), "approve"); res.GetStatus() != domain.CommandRejected || res.GetReasonCode() != domain.CodeApprovalNotPending {
		t.Fatalf("superseded approval resolve: %+v", res)
	}
	if n := queryInt(t, ndb, `SELECT COUNT(*) FROM fake_effects`); n != 0 {
		t.Fatalf("superseded approval produced an effect: %d", n)
	}

	// New approval under the new epoch with the same tool_call_id can be
	// created and approved exactly once.
	_, _ = sendPrompt(t, node2, owner, spaceID, nodeID, sessionID, "retry after restart")
	snapNew := waitSessionState(t, node2, owner, spaceID, sessionID, domain.IncarnationWaitingApproval, 5*time.Second)
	if len(snapNew.GetPendingApprovals()) != 1 {
		t.Fatalf("expected one new pending approval, got %d", len(snapNew.GetPendingApprovals()))
	}
	approvalB := snapNew.GetPendingApprovals()[0]
	if approvalB.GetToolCallId() != "tool-1" || approvalB.GetApprovalId() == approvalA.GetApprovalId() || approvalB.GetEpoch() != 2 {
		t.Fatalf("unexpected new approval: %+v", approvalB)
	}
	resolveApproval(t, node2, owner, spaceID, nodeID, sessionID, approvalB.GetApprovalId(), "approve")
	waitSessionState(t, node2, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)
	if n := queryInt(t, ndb, `SELECT COUNT(*) FROM fake_effects`); n != 1 {
		t.Fatalf("expected one effect after new approval, got %d", n)
	}
	if n := queryInt(t, ndb, `SELECT COUNT(*) FROM approval_requests WHERE session_id = ?`, sessionID); n != 2 {
		t.Fatalf("expected two approval rows, got %d", n)
	}

	// In-flight plain command crash: accepted command becomes interrupted, no
	// assistant event or replay happens after restart.
	delayedID, _ := startSessionScenario(t, node2, owner, spaceID, nodeID, `{"mode":"plain","delay_ms":1500,"assistant":"late"}`)
	waitSessionStateIn(t, node2, owner, spaceID, delayedID, []string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)
	delayedSnap := getNodeSnapshot(t, node2, owner, spaceID, delayedID)
	delayedEnv := signedSendPromptEnv(t, owner, spaceID, nodeID, delayedID, delayedSnap.GetSession(), "slow prompt")
	delayedRes := submitCommand(t, node2, delayedEnv)
	if delayedRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("delayed prompt rejected: %+v", delayedRes)
	}
	daemon2.stop(true)

	daemon3, nodeSock3 := startDaemon(t, tmp, opts)
	node3 := client.DialNode(nodeSock3)
	_ = daemon3
	interrupted := waitCommandResult(t, node3, owner, spaceID, delayedEnv.CommandID, domain.CommandInterrupted, 5*time.Second)
	if interrupted.GetOutcome() != domain.OutcomeInterrupted {
		t.Fatalf("interrupted command outcome: %+v", interrupted)
	}
	ndb2 := openReadOnly(t, filepath.Join(tmp, "node", "node.db"))
	if n := queryInt(t, ndb2, `SELECT COUNT(*) FROM events WHERE stream_id = ? AND type = 'message.assistant.completed'`, delayedID); n != 0 {
		t.Fatalf("delayed command produced assistant event: %d", n)
	}
	// Wait past the adapter delay to prove the command is not replayed.
	time.Sleep(1700 * time.Millisecond)
	if n := queryInt(t, ndb2, `SELECT COUNT(*) FROM events WHERE stream_id = ? AND type = 'message.assistant.completed'`, delayedID); n != 0 {
		t.Fatalf("delayed command replayed after restart: %d", n)
	}
	retry := submitCommand(t, node3, delayedEnv)
	if retry.GetStatus() != domain.CommandInterrupted {
		t.Fatalf("interrupted command retry: %+v", retry)
	}
	if n := queryInt(t, ndb2, `SELECT COUNT(*) FROM fake_effects`); n != 1 {
		t.Fatalf("crash recovery changed effects: %d", n)
	}
	_ = ctx
}

func TestCoreRecoveryAndRevocation_RetentionReset(t *testing.T) {
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Retention Home")
	spaceID := initRes.GetSpaceId()
	authHex := hex.EncodeToString(initRes.GetAuthorityPublicKey())
	nodeID := "node_home"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, "node", "keys"), "Home Mac")
	opts := nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex,
		extra: []string{"--retention-count", "2", "--retention-duration", "1ms"}}
	daemon, nodeSock := startDaemon(t, tmp, opts)
	node := client.DialNode(nodeSock)

	sessionID, _ := startSessionScenario(t, node, owner, spaceID, nodeID, `{"mode":"plain","assistant":"pong"}`)
	waitSessionStateIn(t, node, owner, spaceID, sessionID, []string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)
	promptRes, _ := sendPrompt(t, node, owner, spaceID, nodeID, sessionID, "prune me")
	if promptRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("prompt rejected: %+v", promptRes)
	}
	waitSessionState(t, node, owner, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)

	ndb := openReadOnly(t, filepath.Join(tmp, "node", "node.db"))
	var pruned, lastSeq int
	waitFor(t, 5*time.Second, "events pruned", func() (bool, error) {
		pruned = queryInt(t, ndb, `SELECT COALESCE(pruned_through_seq, 0) FROM stream_heads WHERE stream_id = ?`, sessionID)
		lastSeq = queryInt(t, ndb, `SELECT last_seq FROM stream_heads WHERE stream_id = ?`, sessionID)
		return pruned > 0, nil
	})
	if pruned >= lastSeq {
		t.Fatalf("unexpected prune watermark: pruned=%d last=%d", pruned, lastSeq)
	}

	// Restart: the retention watermark survives and a stale cursor receives a
	// reset frame with the current snapshot instead of a silent gap.
	daemon.stop(true)
	_, nodeSock2 := startDaemon(t, tmp, opts)
	node2 := client.DialNode(nodeSock2)
	ndb2 := openReadOnly(t, filepath.Join(tmp, "node", "node.db"))
	if got := queryInt(t, ndb2, `SELECT pruned_through_seq FROM stream_heads WHERE stream_id = ?`, sessionID); got < pruned {
		t.Fatalf("prune watermark lost across restart: %d < %d", got, pruned)
	}
	if got := queryInt(t, ndb2, `SELECT last_seq FROM stream_heads WHERE stream_id = ?`, sessionID); got != lastSeq {
		t.Fatalf("last_seq changed across restart: %d != %d", got, lastSeq)
	}

	rr := deviceReadReq(t, owner, spaceID, domain.TargetServiceNode, domain.RequestKindSubscribeEvents, sessionID, 5*time.Minute)
	subCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := node2.SubscribeEvents(subCtx, rr, sessionID, 0)
	if err != nil {
		t.Fatalf("subscribe after restart: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("missing reset frame: %v", stream.Err())
	}
	first := stream.Msg()
	if !first.GetReset_() || first.GetSnapshot() == nil {
		t.Fatalf("expected reset frame with snapshot, got %+v", first)
	}
	if got := int(first.GetSnapshot().GetSnapshotSeq()); got != lastSeq {
		t.Fatalf("reset snapshot seq: %d != %d", got, lastSeq)
	}
	if got := int(first.GetSnapshot().GetPrunedThroughSeq()); got < pruned {
		t.Fatalf("reset pruned seq: %d < %d", got, pruned)
	}

	// New events after the reset continue from snapshot_seq+1.
	if res, _ := sendPrompt(t, node2, owner, spaceID, nodeID, sessionID, "after reset"); res.GetStatus() == domain.CommandRejected {
		t.Fatalf("post-reset prompt rejected: %+v", res)
	}
	var next *lemonadev1.EventView
	for stream.Receive() {
		if ev := stream.Msg().GetEvent(); ev != nil {
			next = ev
			break
		}
	}
	if next == nil {
		t.Fatalf("no event after reset: %v", stream.Err())
	}
	if next.GetSeq() != uint64(lastSeq)+1 {
		t.Fatalf("first event after reset seq=%d want=%d", next.GetSeq(), lastSeq+1)
	}
	cancel()
}
