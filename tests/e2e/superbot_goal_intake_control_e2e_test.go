package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

func (h *sbHarness) rawSignedReadSigned(rr domain.ReadRequest) (*lemonadev1.ReadSuperBotResponse, error) {
	wire := &lemonadev1.ReadRequestWire{
		SchemaVersion: rr.SchemaVersion, SpaceId: rr.SpaceID, RequestId: rr.RequestID,
		SignerKind: rr.SignerKind, SignerId: rr.SignerID, TargetService: rr.TargetService,
		RequestKind: rr.RequestKind, TargetId: rr.TargetID, Query: rr.Query,
		IssuedAt: rr.IssuedAt, ExpiresAt: rr.ExpiresAt, Signature: rr.Signature,
	}
	res, err := h.control.Raw().ReadSuperBot(context.Background(), connect.NewRequest(&lemonadev1.ReadSuperBotRequest{ReadRequest: wire}))
	if err != nil {
		return nil, clientDomainErr(err)
	}
	return res.Msg, nil
}

func clientDomainErr(err error) error {
	return client.DomainErrorFromConnect(err)
}

func TestSuperBotGoalIntakeSignedEnvelopeAuthAuditCheckpointE2E(t *testing.T) {
	h := startSBHarness(t)
	h.setDraftJSON(sbDraftTemplate(h.nodeID))
	now := time.Now().UnixMilli()

	// Raw signed submit envelope, exact replay, then field mutations with the
	// same command id all conflict before signature verification.
	submitPayload := map[string]any{"request": map[string]any{"raw_goal": "签名信封目标"}}
	submitEnv := h.signedEnvelope(h.owner, "cmd_sb_submit_raw_1", superbot.CommandSubmitGoal, submitPayload, now, now+5*60*1000)
	res1, err := h.rawSubmit(submitEnv)
	if err != nil || res1.GetGoalId() == "" {
		t.Fatalf("raw submit: err=%v res=%+v", err, res1)
	}
	goalID := res1.GetGoalId()
	resReplay, err := h.rawSubmit(submitEnv)
	if err != nil || resReplay.GetGoalId() != goalID || !resReplay.GetReplayed() {
		t.Fatalf("raw submit replay: err=%v res=%+v", err, resReplay)
	}
	if n := h.goalCount(); n != 1 {
		t.Fatalf("replayed envelope created goals=%d", n)
	}
	changedTime := submitEnv
	changedTime.IssuedAt++
	if _, err := h.rawSubmit(changedTime); sbErrCode(err) != domain.CodeCommandIDConflict {
		t.Fatalf("changed timestamp code=%q err=%v", sbErrCode(err), err)
	}
	changedSig := submitEnv
	changedSig.Signature = append([]byte(nil), submitEnv.Signature...)
	changedSig.Signature[0] ^= 0xFF
	if _, err := h.rawSubmit(changedSig); sbErrCode(err) != domain.CodeCommandIDConflict {
		t.Fatalf("changed signature code=%q err=%v", sbErrCode(err), err)
	}
	badSig := h.signedEnvelope(h.owner, "cmd_sb_bad_sig", superbot.CommandSubmitGoal, submitPayload, now, now+5*60*1000)
	badSig.Signature[0] ^= 0xFF
	if _, err := h.rawSubmit(badSig); sbErrCode(err) != domain.CodeInvalidSignature {
		t.Fatalf("tampered signature code=%q err=%v", sbErrCode(err), err)
	}
	expired := h.signedEnvelope(h.owner, "cmd_sb_expired", superbot.CommandSubmitGoal, submitPayload, now-10*60*1000, now-5*60*1000)
	if _, err := h.rawSubmit(expired); sbErrCode(err) != domain.CodeCommandExpired {
		t.Fatalf("expired command code=%q err=%v", sbErrCode(err), err)
	}

	rec := h.waitDraftReady(goalID)
	if rec.Goal.RawGoal != "签名信封目标" || rec.Goal.DraftDigest == "" {
		t.Fatalf("raw goal draft=%+v", rec.Goal)
	}

	// Signed raw confirm envelope replay is fully idempotent: one ticket, one
	// attempt, one ticket_created and session_started reminder.
	confirmPayload := map[string]any{"goal_id": goalID, "draft_digest": rec.Goal.DraftDigest}
	confirmEnv := h.signedEnvelope(h.owner, "cmd_sb_confirm_raw_1", superbot.CommandConfirmGoal, confirmPayload, now, now+5*60*1000)
	cres, err := h.rawSubmit(confirmEnv)
	if err != nil || cres.GetTicketId() == "" || cres.GetAttemptId() == "" {
		t.Fatalf("raw confirm: err=%v res=%+v", err, cres)
	}
	active := h.waitActive(goalID)
	cresReplay, err := h.rawSubmit(confirmEnv)
	if err != nil || !cresReplay.GetReplayed() || cresReplay.GetTicketId() != cres.GetTicketId() || cresReplay.GetAttemptId() != cres.GetAttemptId() {
		t.Fatalf("confirm replay: err=%v res=%+v", err, cresReplay)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets WHERE ticket_id=?`, active.Goal.TicketID); n != 1 {
		t.Fatalf("replayed confirm tickets=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts WHERE attempt_id=?`, active.Goal.AttemptID); n != 1 {
		t.Fatalf("replayed confirm attempts=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind='ticket_created'`, goalID); n != 1 {
		t.Fatalf("ticket_created reminders=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind='session_started'`, goalID); n != 1 {
		t.Fatalf("session_started reminders=%d", n)
	}

	// Signed reads: missing goal is not_found; tampered signature rejected;
	// viewer can read but cannot write; scoped and revoked devices are denied.
	if _, err := h.readSignedGoal(h.owner, "goal_missing_xyz"); sbErrCode(err) != domain.CodeNotFound {
		t.Fatalf("missing read code=%q err=%v", sbErrCode(err), err)
	}
	tamperRR := deviceReadReq(t, h.owner, h.spaceID, domain.TargetServiceControl, superbot.ReadKindGoal, goalID, 5*time.Minute)
	tamperRR.Signature[0] ^= 0xFF
	if _, err := h.rawSignedReadSigned(tamperRR); sbErrCode(err) != domain.CodeInvalidSignature {
		t.Fatalf("tampered read code=%q err=%v", sbErrCode(err), err)
	}
	viewer := h.addDevice("dev_viewer", "viewer", domain.NodeScope{All: true})
	if view, err := h.readSignedGoal(viewer, goalID); err != nil || view.GoalID != goalID {
		t.Fatalf("viewer read: err=%v view=%+v", err, view)
	}
	viewerEnv := h.signedEnvelope(viewer, domain.NewID("cmd"), superbot.CommandSubmitGoal, submitPayload, now, now+5*60*1000)
	if _, err := h.rawSubmit(viewerEnv); sbErrCode(err) != domain.CodeInsufficientRole {
		t.Fatalf("viewer write code=%q err=%v", sbErrCode(err), err)
	}
	scoped := h.addDevice("dev_scoped", "collaborator", domain.NodeScope{NodeIDs: []string{"node_outside"}})
	if _, err := h.readSignedGoal(scoped, goalID); sbErrCode(err) != domain.CodeNodeOutOfScope {
		t.Fatalf("scoped read code=%q err=%v", sbErrCode(err), err)
	}
	scopePayload, _ := json.Marshal(submitPayload)
	scopeEnv, err := scoped.SignedCommand(h.spaceID, domain.NewID("cmd"), superbot.CommandSubmitGoal,
		domain.CommandTarget{NodeID: h.nodeID}, domain.CommandPreconditions{}, scopePayload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.rawSubmit(scopeEnv); sbErrCode(err) != domain.CodeNodeOutOfScope {
		t.Fatalf("scoped write code=%q err=%v", sbErrCode(err), err)
	}
	revoked := h.addDevice("dev_revoked", "collaborator", domain.NodeScope{All: true})
	if _, err := h.readSignedGoal(revoked, goalID); err != nil {
		t.Fatalf("pre-revoke read: %v", err)
	}
	revokeDeviceNow(t, h.control, h.owner, h.spaceID, revoked.ID)
	if _, err := h.readSignedGoal(revoked, goalID); sbErrCode(err) != domain.CodeMembershipRevoked {
		t.Fatalf("revoked read code=%q err=%v", sbErrCode(err), err)
	}
	revokedEnv := h.signedEnvelope(revoked, domain.NewID("cmd"), superbot.CommandSubmitGoal, submitPayload, now, now+5*60*1000)
	if _, err := h.rawSubmit(revokedEnv); sbErrCode(err) != domain.CodeMembershipRevoked {
		t.Fatalf("revoked write code=%q err=%v", sbErrCode(err), err)
	}

	// All persisted node actions carry complete signed envelopes with the
	// superbot actor and goal id; node events/audit prove the same actor.
	type actionRow struct {
		actionID, commandID, commandType, kind, state string
		blob                                          []byte
	}
	rows, err := h.ctrlDB.Query(`SELECT action_id, command_id, command_type, kind, state, envelope_blob FROM superbot_actions WHERE goal_id=?`, goalID)
	if err != nil {
		t.Fatal(err)
	}
	var actions []actionRow
	for rows.Next() {
		var a actionRow
		if err := rows.Scan(&a.actionID, &a.commandID, &a.commandType, &a.kind, &a.state, &a.blob); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, a)
	}
	rows.Close()
	if len(actions) < 8 {
		t.Fatalf("persisted actions=%d", len(actions))
	}
	kinds := map[string]bool{}
	for _, a := range actions {
		var env domain.CommandEnvelope
		if err := json.Unmarshal(a.blob, &env); err != nil {
			t.Fatalf("action %s envelope decode: %v", a.actionID, err)
		}
		if err := domain.VerifyCommandEnvelope(ed25519.PublicKey(h.owner.EdPub), env); err != nil {
			t.Fatalf("action %s envelope verify: %v", a.actionID, err)
		}
		if env.CommandID != a.commandID || env.CommandID != a.actionID || env.Type != a.commandType ||
			env.Actor.Kind != "superbot" || env.Actor.ID != goalID || env.Actor.DeviceID != h.deviceID ||
			env.SignerID != h.deviceID || env.SpaceID != h.spaceID ||
			!bytes.Equal(env.PayloadHash, domain.SHA256(env.Payload)) || len(env.Signature) == 0 {
			t.Fatalf("action %s envelope mismatch: %+v", a.actionID, env)
		}
		kinds[a.kind] = true
	}
	for _, want := range []string{"draft_start", "draft_prompt", "draft_stop", "resolve", "start", "lease", "prompt", "checkpoint"} {
		if !kinds[want] {
			t.Fatalf("missing persisted action kind %s in %v", want, kinds)
		}
	}

	// Checkpoint uses the authoritative GetSessionCursor value persisted in
	// both the action metadata and node checkpoints table.
	sessionID := active.Goal.SessionID
	cpDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(cpDeadline) {
		if queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind='checkpoint' AND state='completed'`, goalID) >= 1 &&
			queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM checkpoints`) >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cursor := queryString(t, h.nodeDB, `SELECT event_cursor FROM checkpoints ORDER BY created_at DESC, rowid DESC LIMIT 1`)
	prefix := "session:" + sessionID + ":"
	if !strings.HasPrefix(cursor, prefix) {
		t.Fatalf("checkpoint cursor=%q want prefix %q", cursor, prefix)
	}
	seq, err := strconv.ParseUint(strings.TrimPrefix(cursor, prefix), 10, 64)
	if err != nil || seq == 0 {
		t.Fatalf("checkpoint cursor seq invalid: %q err=%v", cursor, err)
	}
	if cur := h.snapshotSeq(sessionID); seq > cur {
		t.Fatalf("checkpoint cursor seq=%d ahead of snapshot=%d", seq, cur)
	}
	metaJSON := queryString(t, h.ctrlDB, `SELECT body_json FROM superbot_actions WHERE goal_id=? AND kind='checkpoint' LIMIT 1`, goalID)
	if !strings.Contains(metaJSON, `"event_cursor":"`+cursor+`"`) || !strings.Contains(metaJSON, `"target_session_id":"`+sessionID+`"`) {
		t.Fatalf("checkpoint action meta=%s cursor=%s", metaJSON, cursor)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind='checkpoint' AND state='completed'`, goalID); n < 1 {
		t.Fatalf("completed checkpoint actions=%d", n)
	}

	// Resolve result does not fill attempt refs; the running attempt transaction
	// writes refs only after leases are active.
	resolveResult := queryString(t, h.ctrlDB, `SELECT result_json FROM superbot_actions WHERE goal_id=? AND kind='resolve' LIMIT 1`, goalID)
	if strings.Contains(resolveResult, `"lease_refs"`) || strings.Contains(resolveResult, `"checkpoint_refs"`) {
		t.Fatalf("resolve result wrote refs: %s", resolveResult)
	}
	attemptBody := queryString(t, h.ctrlDB, `SELECT body_json FROM delivery_attempts WHERE attempt_id=?`, active.Goal.AttemptID)
	if !strings.Contains(attemptBody, `"workspace_resolution_ref":"`) || !strings.Contains(attemptBody, `"lease_refs":["les_`) ||
		!strings.Contains(attemptBody, `"primary_session_id":"`+sessionID+`"`) {
		t.Fatalf("running attempt missing refs: %s", attemptBody)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM leases WHERE session_id=? AND state='active'`, sessionID); n != 1 {
		t.Fatalf("active leases for session=%d", n)
	}

	// Reminder seq/event ids are unique and ordered.
	msgRows, err := h.ctrlDB.Query(`SELECT event_id, seq, reminder_kind, emission_key, reason_code FROM superbot_messages WHERE goal_id=? ORDER BY seq`, goalID)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	var eventIDs []string
	for msgRows.Next() {
		var eid, kind, key, reason string
		var s int64
		if err := msgRows.Scan(&eid, &s, &kind, &key, &reason); err != nil {
			t.Fatal(err)
		}
		if want := superbot.MessageEventID(goalID, kind, reason, s); eid != want || key == "" {
			t.Fatalf("message event_id=%q want=%q seq=%d kind=%s key=%s", eid, want, s, kind, key)
		}
		seqs = append(seqs, s)
		eventIDs = append(eventIDs, eid)
	}
	msgRows.Close()
	if len(seqs) < 3 {
		t.Fatalf("messages=%v", seqs)
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] != seqs[i-1]+1 {
			t.Fatalf("message seq not consecutive: %v", seqs)
		}
	}
	seen := map[string]bool{}
	for _, id := range eventIDs {
		if seen[id] {
			t.Fatalf("duplicate event_id %s", id)
		}
		seen[id] = true
	}

	// Audit: autonomous actions carry superbot actor goal id, user commands
	// carry device actor; denials are appended with stable codes.
	autoAudit := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM audit_log WHERE action LIKE 'superbot.%' AND actor_kind='superbot' AND actor_id=?`, goalID)
	if autoAudit == 0 {
		t.Fatalf("missing superbot auto audits")
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM audit_log WHERE action LIKE 'superbot.%' AND actor_kind='superbot' AND actor_id<>?`, goalID); n != 0 {
		t.Fatalf("superbot audits with foreign goal actor=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM audit_log WHERE action='superbot.goal.submit' AND actor_kind='device' AND actor_id=? AND result='ok' AND correlation_id='cmd_sb_submit_raw_1'`, h.deviceID); n != 1 {
		t.Fatalf("successful user submit audit count=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM audit_log WHERE actor_id=? AND reason_code='insufficient_role'`, viewer.ID); n < 1 {
		t.Fatalf("viewer denial audit missing")
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM audit_log WHERE actor_id=? AND reason_code='membership_revoked'`, revoked.ID); n < 1 {
		t.Fatalf("revoked denial audit missing")
	}

	// Node events and command inbox: SuperBot node actions are authored by
	// superbot/goal id, while the transport signer stays the executor device.
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM events WHERE actor_kind='superbot' AND actor_id=?`, goalID); n < 4 {
		t.Fatalf("node superbot events=%d", n)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM events WHERE actor_kind='superbot' AND actor_id<>?`, goalID); n != 0 {
		t.Fatalf("node events with foreign superbot actor=%d", n)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(DISTINCT signer_id) FROM command_inbox WHERE signer_id=?`, h.deviceID); n != 1 {
		t.Fatalf("command inbox signer=%d", n)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM command_inbox WHERE signer_id<>?`, h.deviceID); n != 0 {
		t.Fatalf("command inbox foreign signers=%d", n)
	}

	// Restart recovery keeps the active goal and replaying the original signed
	// submit/confirm envelopes still returns the same ids without duplicate
	// tickets, attempts, sessions or reminders.
	goalBeforeRestart := h.waitGoalID(goalID, func(r sbGoalRecordView) bool { return r.Goal.State == superbot.GoalStateActive })
	ticketsBefore := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`)
	attemptsBefore := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts`)
	sessionsBefore := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM session_incarnations`)
	messagesBefore := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages`)
	h.restart()
	afterRestart := h.waitGoalID(goalID, func(r sbGoalRecordView) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.SessionID == goalBeforeRestart.Goal.SessionID &&
			r.Goal.AttemptID == goalBeforeRestart.Goal.AttemptID
	})
	if afterRestart.Goal.TicketID != goalBeforeRestart.Goal.TicketID || afterRestart.Goal.SessionID != sessionID {
		t.Fatalf("restart changed goal=%+v", afterRestart.Goal)
	}
	resReplay2, err := h.rawSubmit(submitEnv)
	if err != nil || !resReplay2.GetReplayed() || resReplay2.GetGoalId() != goalID {
		t.Fatalf("post-restart submit replay err=%v res=%+v", err, resReplay2)
	}
	confirmReplay2, err := h.rawSubmit(confirmEnv)
	if err != nil || !confirmReplay2.GetReplayed() || confirmReplay2.GetTicketId() != cres.GetTicketId() ||
		confirmReplay2.GetAttemptId() != cres.GetAttemptId() {
		t.Fatalf("post-restart confirm replay err=%v res=%+v", err, confirmReplay2)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`); got != ticketsBefore {
		t.Fatalf("restart tickets=%d want %d", got, ticketsBefore)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts`); got != attemptsBefore {
		t.Fatalf("restart attempts=%d want %d", got, attemptsBefore)
	}
	if got := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM session_incarnations`); got != sessionsBefore {
		t.Fatalf("restart sessions=%d want %d", got, sessionsBefore)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages`); got != messagesBefore {
		t.Fatalf("restart messages=%d want %d", got, messagesBefore)
	}
}
