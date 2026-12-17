package approval_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/approval"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
	"github.com/lemonade-app/lemonade/internal/runtime"
	"github.com/lemonade-app/lemonade/internal/store"
)

func openApprovalDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(store.Config{Dir: t.TempDir(), DBName: "node"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(context.Background(), db, runtime.Migrations()); err != nil {
		t.Fatal(err)
	}
	return db
}

func makeSession(t *testing.T, db *store.DB, sessionID, incID, state string, epoch uint64) {
	t.Helper()
	err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO sessions(session_id, adapter, native_session_ref, current_incarnation_id, control_epoch, adapter_config, created_at, updated_at)
			VALUES(?,?,?,?,?,x'',1000,1000)`, sessionID, "fake", "fake:"+sessionID, incID, epoch); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO session_incarnations(incarnation_id, session_id, adapter, native_session_ref, state, capabilities, created_epoch, started_at, ended_at, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,0,?,?)`, incID, sessionID, "fake", "fake:"+sessionID, state, `["session.start"]`, epoch, 1000, 1000, 1000)
		return err
	})
	if err != nil {
		t.Fatalf("make session: %v", err)
	}
}

func inputFor(sessionID, incID string, epoch uint64, toolCallID, kind, summary string, canonical []byte) ([]byte, error) {
	return domain.ComputeApprovalInputHash(domain.ApprovalInput{
		SpaceID: "spc_1", NodeID: "node_1", SessionID: sessionID, IncarnationID: incID, Epoch: epoch,
		ToolCallID: toolCallID, ActionKind: kind, ActionSummary: summary, CanonicalAction: canonical,
	})
}

func createApproval(t *testing.T, db *store.DB, sessionID, incID string, epoch uint64, toolCallID, kind, summary string, expires int64, now int64) (*approval.Request, bool, error) {
	t.Helper()
	fake := adapter.NewFake()
	spec := domain.ToolSpec{SpaceID: "spc_1", NodeID: "node_1", SessionID: sessionID, IncarnationID: incID, Epoch: epoch, ToolCallID: toolCallID, ActionKind: kind, ActionSummary: summary}
	canonical, err := fake.CanonicalAction(spec)
	if err != nil {
		return nil, false, err
	}
	hash, err := inputFor(sessionID, incID, epoch, toolCallID, kind, summary, canonical)
	if err != nil {
		return nil, false, err
	}
	var req *approval.Request
	var created bool
	err = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		var cerr error
		req, created, cerr = approval.CreateTx(context.Background(), tx, ap, approval.CreateInput{
			SpaceID: "spc_1", NodeID: "node_1", SessionID: sessionID, IncarnationID: incID, ControlEpoch: epoch,
			ToolCallID: toolCallID, ActionKind: kind, ActionSummary: summary,
			CanonicalAction: canonical, InputHash: hash,
			AllowedDecisions: []string{"approve", "deny"}, ExpiresAt: expires,
		}, now)
		return cerr
	})
	return req, created, err
}

func resolveApproval(t *testing.T, db *store.DB, approvalID, decision string, now int64) (*approval.ResolveOutcome, error) {
	t.Helper()
	var out *approval.ResolveOutcome
	err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		var rerr error
		out, rerr = approval.ResolveTx(context.Background(), tx, ap, approval.ResolveInput{ApprovalID: approvalID, Decision: decision}, now)
		return rerr
	})
	return out, err
}

func executeApproval(t *testing.T, db *store.DB, executionID string, now int64) (*approval.ExecOutcome, error) {
	t.Helper()
	var out *approval.ExecOutcome
	err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		var eerr error
		out, eerr = approval.ExecuteTx(context.Background(), tx, ap, adapter.NewFake(), executionID, now)
		return eerr
	})
	return out, err
}

func eventsOf(t *testing.T, db *store.DB, streamID string) []eventstore.Event {
	t.Helper()
	evs, err := eventstore.ListAfter(context.Background(), db.ReadDB(), streamID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func countType(evs []eventstore.Event, typ string) int {
	n := 0
	for _, ev := range evs {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

func TestApprovalTransitionMatrixExhaustive(t *testing.T) {
	allowed := map[string]map[string]bool{
		domain.ApprovalPending: {
			domain.ApprovalApproved: true, domain.ApprovalDenied: true, domain.ApprovalExpired: true,
			domain.ApprovalCancelled: true, domain.ApprovalSuperseded: true,
		},
		domain.ApprovalApproved:   {},
		domain.ApprovalDenied:     {},
		domain.ApprovalExpired:    {},
		domain.ApprovalCancelled:  {},
		domain.ApprovalSuperseded: {},
	}
	for _, from := range domain.ApprovalStates() {
		for _, to := range domain.ApprovalStates() {
			got := domain.CanApprovalTransition(from, to)
			want := allowed[from][to]
			if got != want {
				t.Fatalf("CanApprovalTransition(%s,%s) = %v, want %v", from, to, got, want)
			}
		}
	}
}

func TestCreateApprovalIdempotentConflictAndHashValidation(t *testing.T) {
	db := openApprovalDB(t)
	makeSession(t, db, "ses_1", "inc_1", domain.IncarnationWaitingApproval, 1)
	now := int64(1000)
	req1, created, err := createApproval(t, db, "ses_1", "inc_1", 1, "tool-1", "shell", "Run demo action", 5000, now)
	if err != nil || !created || req1.ApprovalID == "" || req1.Status != domain.ApprovalPending {
		t.Fatalf("create: %+v created=%v err=%v", req1, created, err)
	}
	if len(req1.AllowedDecisions) != 2 || req1.AllowedDecisions[0] != "approve" || req1.AllowedDecisions[1] != "deny" {
		t.Fatalf("allowed decisions = %v", req1.AllowedDecisions)
	}
	// Same content returns original.
	req2, created2, err := createApproval(t, db, "ses_1", "inc_1", 1, "tool-1", "shell", "Run demo action", 9000, now+1)
	if err != nil || created2 || req2.ApprovalID != req1.ApprovalID || req2.ExpiresAt != req1.ExpiresAt {
		t.Fatalf("idempotent create: %+v created=%v err=%v", req2, created2, err)
	}
	// Same tool_call_id but changed summary -> approval_conflict, original unchanged.
	_, _, err = createApproval(t, db, "ses_1", "inc_1", 1, "tool-1", "shell", "Changed summary", 5000, now+2)
	de, ok := domain.AsError(err)
	if !ok || de.Code != domain.CodeApprovalConflict {
		t.Fatalf("changed content error = %v", err)
	}
	// Changed canonical action with same summary -> approval_conflict.
	fake := adapter.NewFake()
	canonical, _ := fake.CanonicalAction(domain.ToolSpec{SpaceID: "spc_1", NodeID: "node_1", SessionID: "ses_1", IncarnationID: "inc_1", Epoch: 1, ToolCallID: "tool-1", ActionKind: "shell", ActionSummary: "Run demo action"})
	hash, _ := inputFor("ses_1", "inc_1", 1, "tool-1", "shell", "Run demo action", canonical)
	tamperedCanonical := append(append([]byte(nil), canonical...), 0x00)
	tamperedHash, _ := inputFor("ses_1", "inc_1", 1, "tool-1", "shell", "Run demo action", tamperedCanonical)
	err = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		_, _, err := approval.CreateTx(context.Background(), tx, ap, approval.CreateInput{
			SpaceID: "spc_1", NodeID: "node_1", SessionID: "ses_1", IncarnationID: "inc_1", ControlEpoch: 1,
			ToolCallID: "tool-1", ActionKind: "shell", ActionSummary: "Run demo action",
			CanonicalAction: tamperedCanonical, InputHash: tamperedHash,
			AllowedDecisions: []string{"approve", "deny"}, ExpiresAt: 5000,
		}, now+3)
		return err
	})
	de, ok = domain.AsError(err)
	if !ok || de.Code != domain.CodeApprovalConflict {
		t.Fatalf("changed canonical error = %v", err)
	}
	// Canonical action changed without matching input hash -> invalid_payload.
	err = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		_, _, err := approval.CreateTx(context.Background(), tx, ap, approval.CreateInput{
			SpaceID: "spc_1", NodeID: "node_1", SessionID: "ses_1", IncarnationID: "inc_1", ControlEpoch: 1,
			ToolCallID: "tool-1", ActionKind: "shell", ActionSummary: "Run demo action",
			CanonicalAction: tamperedCanonical, InputHash: hash,
			AllowedDecisions: []string{"approve", "deny"}, ExpiresAt: 5000,
		}, now+3)
		return err
	})
	de, ok = domain.AsError(err)
	if !ok || de.Code != domain.CodeInvalidPayload {
		t.Fatalf("canonical/hash mismatch error = %v", err)
	}
	// Input hash that does not match fields is rejected.
	wrongHash := domain.SHA256([]byte("wrong"))
	err = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		_, _, err := approval.CreateTx(context.Background(), tx, ap, approval.CreateInput{
			SpaceID: "spc_1", NodeID: "node_1", SessionID: "ses_1", IncarnationID: "inc_1", ControlEpoch: 1,
			ToolCallID: "tool-2", ActionKind: "shell", ActionSummary: "Run demo action",
			CanonicalAction: canonical, InputHash: wrongHash,
			AllowedDecisions: []string{"approve", "deny"}, ExpiresAt: 5000,
		}, now+4)
		return err
	})
	de, ok = domain.AsError(err)
	if !ok || de.Code != domain.CodeInvalidPayload {
		t.Fatalf("bad input hash error = %v", err)
	}
	// Different epoch allows same tool_call_id.
	_, created3, err := createApproval(t, db, "ses_1", "inc_1", 2, "tool-1", "shell", "Run demo action", 5000, now+5)
	if err != nil || !created3 {
		t.Fatalf("new epoch same tool_call_id: created=%v err=%v", created3, err)
	}
	evs := eventsOf(t, db, "ses_1")
	if countType(evs, "approval.requested") != 2 {
		t.Fatalf("approval.requested events = %d, want 2", countType(evs, "approval.requested"))
	}
}

func TestResolveApproveDenyIdempotentConflictExpiry(t *testing.T) {
	db := openApprovalDB(t)
	makeSession(t, db, "ses_1", "inc_1", domain.IncarnationWaitingApproval, 1)
	req, _, err := createApproval(t, db, "ses_1", "inc_1", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	// Approve -> approved + queued execution + approval.resolved.
	out, err := resolveApproval(t, db, req.ApprovalID, "approve", 1100)
	if err != nil || out.RejectCode != "" || out.Status != domain.ApprovalApproved || out.Execution == nil || out.Execution.Status != approval.ExecutionQueued {
		t.Fatalf("approve outcome: %+v err=%v", out, err)
	}
	if out.Execution.ExecutionID == "" || out.Execution.EffectKey != out.Execution.ExecutionID {
		t.Fatalf("execution: %+v", out.Execution)
	}
	evs := eventsOf(t, db, "ses_1")
	if countType(evs, "approval.resolved") != 1 {
		t.Fatalf("approval.resolved = %d", countType(evs, "approval.resolved"))
	}
	// Session remains waiting_approval until execution.
	var state string
	_ = db.ReadDB().QueryRow(`SELECT state FROM session_incarnations WHERE incarnation_id = 'inc_1'`).Scan(&state)
	if state != domain.IncarnationWaitingApproval {
		t.Fatalf("session state after decision = %s", state)
	}
	// Same decision idempotent: no new execution/event.
	out2, err := resolveApproval(t, db, req.ApprovalID, "approved", 1200)
	if err != nil || out2.RejectCode != "" || !out2.Idempotent || out2.Execution == nil || out2.Execution.ExecutionID != out.Execution.ExecutionID {
		t.Fatalf("idempotent approve: %+v err=%v", out2, err)
	}
	if countType(eventsOf(t, db, "ses_1"), "approval.resolved") != 1 {
		t.Fatal("idempotent decision appended event")
	}
	// Opposite decision -> conflict.
	out3, err := resolveApproval(t, db, req.ApprovalID, "deny", 1300)
	if err != nil || out3.RejectCode != domain.CodeApprovalConflict {
		t.Fatalf("opposite decision: %+v err=%v", out3, err)
	}

	// Deny path.
	makeSession(t, db, "ses_2", "inc_2", domain.IncarnationWaitingApproval, 1)
	req2, _, err := createApproval(t, db, "ses_2", "inc_2", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	outD, err := resolveApproval(t, db, req2.ApprovalID, "deny", 1100)
	if err != nil || outD.RejectCode != "" || outD.Status != domain.ApprovalDenied || outD.Execution != nil {
		t.Fatalf("deny outcome: %+v err=%v", outD, err)
	}
	_ = db.ReadDB().QueryRow(`SELECT state FROM session_incarnations WHERE incarnation_id = 'inc_2'`).Scan(&state)
	if state != domain.IncarnationWaitingInput {
		t.Fatalf("state after deny = %s", state)
	}
	outD2, err := resolveApproval(t, db, req2.ApprovalID, "deny", 1200)
	if err != nil || !outD2.Idempotent || outD2.RejectCode != "" {
		t.Fatalf("idempotent deny: %+v err=%v", outD2, err)
	}
	if _, err := approval.CountEffects(context.Background(), db.ReadDB()); err != nil {
		t.Fatal(err)
	}
	// No effects for deny.
	if n, _ := approval.CountEffects(context.Background(), db.ReadDB()); n != 0 {
		t.Fatalf("effects after deny = %d", n)
	}

	// Expiry: pending request past expires_at resolved with approve -> expired + rejected.
	makeSession(t, db, "ses_3", "inc_3", domain.IncarnationWaitingApproval, 1)
	req3, _, _ := createApproval(t, db, "ses_3", "inc_3", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	outE, err := resolveApproval(t, db, req3.ApprovalID, "approve", 5001)
	if err != nil || outE.RejectCode != domain.CodeApprovalExpired || outE.Status != domain.ApprovalExpired {
		t.Fatalf("expired resolve: %+v err=%v", outE, err)
	}
	got, _ := approval.GetRequest(context.Background(), db.ReadDB(), req3.ApprovalID)
	if got.Status != domain.ApprovalExpired {
		t.Fatalf("request status = %s", got.Status)
	}
	_ = db.ReadDB().QueryRow(`SELECT state FROM session_incarnations WHERE incarnation_id = 'inc_3'`).Scan(&state)
	if state != domain.IncarnationWaitingInput {
		t.Fatalf("state after expiry = %s", state)
	}
	// Already expired rejects.
	outE2, _ := resolveApproval(t, db, req3.ApprovalID, "deny", 5002)
	if outE2.RejectCode != domain.CodeApprovalExpired {
		t.Fatalf("resolve on expired = %+v", outE2)
	}
	// Background ExpireTx expires pending requests.
	makeSession(t, db, "ses_4", "inc_4", domain.IncarnationWaitingApproval, 1)
	req4, _, _ := createApproval(t, db, "ses_4", "inc_4", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	var expiredCount int
	_ = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		var err error
		expiredCount, err = approval.ExpireTx(context.Background(), tx, ap, 6000)
		return err
	})
	if expiredCount != 1 {
		t.Fatalf("expired count = %d", expiredCount)
	}
	got, _ = approval.GetRequest(context.Background(), db.ReadDB(), req4.ApprovalID)
	if got.Status != domain.ApprovalExpired {
		t.Fatalf("background expiry status = %s", got.Status)
	}
}

func TestResolveStaleEpochInvalidStateSupersededCancelled(t *testing.T) {
	db := openApprovalDB(t)
	makeSession(t, db, "ses_1", "inc_1", domain.IncarnationWaitingApproval, 1)
	req, _, _ := createApproval(t, db, "ses_1", "inc_1", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	// Bump epoch without superseding: resolve must mark superseded and reject stale_epoch.
	if _, err := db.WriteDB().Exec(`UPDATE sessions SET control_epoch = 2 WHERE session_id = 'ses_1'`); err != nil {
		t.Fatal(err)
	}
	out, _ := resolveApproval(t, db, req.ApprovalID, "approve", 1100)
	if out.RejectCode != domain.CodeStaleEpoch || out.Status != domain.ApprovalSuperseded {
		t.Fatalf("stale epoch resolve: %+v", out)
	}
	got, _ := approval.GetRequest(context.Background(), db.ReadDB(), req.ApprovalID)
	if got.Status != domain.ApprovalSuperseded {
		t.Fatalf("status = %s", got.Status)
	}
	out2, _ := resolveApproval(t, db, req.ApprovalID, "approve", 1200)
	if out2.RejectCode != domain.CodeApprovalNotPending {
		t.Fatalf("resolve superseded = %+v", out2)
	}

	// Pending with session not waiting_approval -> invalid_state.
	makeSession(t, db, "ses_2", "inc_2", domain.IncarnationPaused, 1)
	req2, _, _ := createApproval(t, db, "ses_2", "inc_2", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	out3, _ := resolveApproval(t, db, req2.ApprovalID, "approve", 1100)
	if out3.RejectCode != domain.CodeInvalidState {
		t.Fatalf("invalid state resolve = %+v", out3)
	}

	// SupersedePendingTx on pause; CancelPendingTx on exit.
	makeSession(t, db, "ses_3", "inc_3", domain.IncarnationWaitingApproval, 1)
	req3, _, _ := createApproval(t, db, "ses_3", "inc_3", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	var n int
	_ = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		var err error
		n, err = approval.SupersedePendingTx(context.Background(), tx, ap, "ses_3", "inc_3", 1100, "cmd_pause")
		return err
	})
	if n != 1 {
		t.Fatalf("superseded count = %d", n)
	}
	got, _ = approval.GetRequest(context.Background(), db.ReadDB(), req3.ApprovalID)
	if got.Status != domain.ApprovalSuperseded {
		t.Fatalf("superseded status = %s", got.Status)
	}
	makeSession(t, db, "ses_4", "inc_4", domain.IncarnationWaitingApproval, 1)
	req4, _, _ := createApproval(t, db, "ses_4", "inc_4", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	_ = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		var err error
		n, err = approval.CancelPendingTx(context.Background(), tx, ap, "ses_4", "inc_4", 1100, "cmd_stop")
		return err
	})
	if n != 1 {
		t.Fatalf("cancelled count = %d", n)
	}
	got, _ = approval.GetRequest(context.Background(), db.ReadDB(), req4.ApprovalID)
	if got.Status != domain.ApprovalCancelled {
		t.Fatalf("cancelled status = %s", got.Status)
	}
	out4, _ := resolveApproval(t, db, req4.ApprovalID, "approve", 1200)
	if out4.RejectCode != domain.CodeApprovalNotPending {
		t.Fatalf("resolve cancelled = %+v", out4)
	}
}

func TestExecuteSuccessOnceAndDuplicateNoSecondEffect(t *testing.T) {
	db := openApprovalDB(t)
	makeSession(t, db, "ses_1", "inc_1", domain.IncarnationWaitingApproval, 1)
	req, _, _ := createApproval(t, db, "ses_1", "inc_1", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	out, _ := resolveApproval(t, db, req.ApprovalID, "approve", 1100)
	execOut, err := executeApproval(t, db, out.Execution.ExecutionID, 1200)
	if err != nil || execOut.Status != approval.ExecutionCompleted || execOut.AlreadyDone {
		t.Fatalf("execute: %+v err=%v", execOut, err)
	}
	if n, _ := approval.CountEffects(context.Background(), db.ReadDB()); n != 1 {
		t.Fatalf("effects = %d, want 1", n)
	}
	evs := eventsOf(t, db, "ses_1")
	if countType(evs, "tool.started") != 1 || countType(evs, "tool.completed") != 1 {
		t.Fatalf("tool events: started=%d completed=%d", countType(evs, "tool.started"), countType(evs, "tool.completed"))
	}
	// Session waiting_approval -> running -> waiting_input.
	var state string
	_ = db.ReadDB().QueryRow(`SELECT state FROM session_incarnations WHERE incarnation_id = 'inc_1'`).Scan(&state)
	if state != domain.IncarnationWaitingInput {
		t.Fatalf("state after execute = %s", state)
	}
	stateEvents := 0
	for _, ev := range evs {
		if ev.Type == "session.state.changed" {
			stateEvents++
		}
	}
	if stateEvents != 2 {
		t.Fatalf("state change events = %d, want 2 (waiting_approval->running->waiting_input)", stateEvents)
	}
	// Duplicate execution is a no-op: no second effect/events.
	dup, err := executeApproval(t, db, out.Execution.ExecutionID, 1300)
	if err != nil || !dup.AlreadyDone || dup.Status != approval.ExecutionCompleted {
		t.Fatalf("duplicate execute: %+v err=%v", dup, err)
	}
	if n, _ := approval.CountEffects(context.Background(), db.ReadDB()); n != 1 {
		t.Fatalf("effects after duplicate = %d", n)
	}
	if countType(eventsOf(t, db, "ses_1"), "tool.started") != 1 {
		t.Fatal("duplicate execution emitted tool.started")
	}
}

func TestExecuteSkipReasonsAndTamper(t *testing.T) {
	type scenario struct {
		name      string
		mutate    func(tx *sql.Tx, req *approval.Request, executionID string) error
		now       int64
		want      string
		wantState string
	}
	scenarios := []scenario{
		{
			name: "canonical_action_tampered",
			mutate: func(tx *sql.Tx, req *approval.Request, executionID string) error {
				_, err := tx.Exec(`UPDATE approval_requests SET canonical_action = ? WHERE approval_id = ?`, append(append([]byte(nil), req.CanonicalAction...), 0x01), req.ApprovalID)
				return err
			},
			now: 1200, want: domain.CodeApprovalInputChanged, wantState: domain.IncarnationWaitingInput,
		},
		{
			name: "input_hash_tampered",
			mutate: func(tx *sql.Tx, req *approval.Request, executionID string) error {
				_, err := tx.Exec(`UPDATE approval_requests SET input_hash = ? WHERE approval_id = ?`, domain.SHA256([]byte("x")), req.ApprovalID)
				return err
			},
			now: 1200, want: domain.CodeApprovalInputChanged, wantState: domain.IncarnationWaitingInput,
		},
		{
			name: "action_summary_tampered",
			mutate: func(tx *sql.Tx, req *approval.Request, executionID string) error {
				_, err := tx.Exec(`UPDATE approval_requests SET action_summary = 'evil' WHERE approval_id = ?`, req.ApprovalID)
				return err
			},
			now: 1200, want: domain.CodeApprovalInputChanged, wantState: domain.IncarnationWaitingInput,
		},
		{
			name: "epoch_changed",
			mutate: func(tx *sql.Tx, req *approval.Request, executionID string) error {
				_, err := tx.Exec(`UPDATE sessions SET control_epoch = control_epoch + 1 WHERE session_id = ?`, req.SessionID)
				return err
			},
			now: 1200, want: domain.CodeStaleEpoch, wantState: domain.IncarnationWaitingInput,
		},
		{
			name: "approval_expired",
			mutate: func(tx *sql.Tx, req *approval.Request, executionID string) error {
				return nil
			},
			now: 5001, want: domain.CodeApprovalExpired, wantState: domain.IncarnationWaitingInput,
		},
		{
			name: "session_paused",
			mutate: func(tx *sql.Tx, req *approval.Request, executionID string) error {
				_, err := tx.Exec(`UPDATE session_incarnations SET state = 'paused' WHERE incarnation_id = ?`, req.IncarnationID)
				return err
			},
			now: 1200, want: domain.CodeInvalidState, wantState: domain.IncarnationPaused,
		},
		{
			name: "session_exited",
			mutate: func(tx *sql.Tx, req *approval.Request, executionID string) error {
				_, err := tx.Exec(`UPDATE session_incarnations SET state = 'exited' WHERE incarnation_id = ?`, req.IncarnationID)
				return err
			},
			now: 1200, want: domain.CodeInvalidState, wantState: domain.IncarnationExited,
		},
	}
	for i, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			db := openApprovalDB(t)
			sessionID := "ses_skip"
			incID := "inc_skip"
			makeSession(t, db, sessionID, incID, domain.IncarnationWaitingApproval, 1)
			req, _, err := createApproval(t, db, sessionID, incID, 1, "tool-1", "shell", "Run demo action", 5000, 1000)
			if err != nil {
				t.Fatal(err)
			}
			out, err := resolveApproval(t, db, req.ApprovalID, "approve", 1100)
			if err != nil || out.Execution == nil {
				t.Fatalf("approve: %+v err=%v", out, err)
			}
			if err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
				return sc.mutate(tx, req, out.Execution.ExecutionID)
			}); err != nil {
				t.Fatalf("mutate: %v", err)
			}
			execOut, err := executeApproval(t, db, out.Execution.ExecutionID, sc.now)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if execOut.Status != approval.ExecutionSkipped || execOut.ReasonCode != sc.want {
				t.Fatalf("scenario %d outcome = %+v, want skipped/%s", i, execOut, sc.want)
			}
			if n, _ := approval.CountEffects(context.Background(), db.ReadDB()); n != 0 {
				t.Fatalf("effects = %d, want 0", n)
			}
			evs := eventsOf(t, db, sessionID)
			if countType(evs, "tool.started") != 0 {
				t.Fatal("skipped execution emitted tool.started")
			}
			if countType(evs, "tool.completed") != 1 {
				t.Fatalf("tool.completed = %d, want 1", countType(evs, "tool.completed"))
			}
			var state string
			_ = db.ReadDB().QueryRow(`SELECT state FROM session_incarnations WHERE incarnation_id = ?`, incID).Scan(&state)
			if state != sc.wantState {
				t.Fatalf("state = %s, want %s", state, sc.wantState)
			}
		})
	}
}

func TestRecoveryInterruptsExecutionsAndConvergesSessions(t *testing.T) {
	db := openApprovalDB(t)
	// Session 1 waiting_approval with approved queued execution.
	makeSession(t, db, "ses_1", "inc_1", domain.IncarnationWaitingApproval, 1)
	req1, _, _ := createApproval(t, db, "ses_1", "inc_1", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	out1, _ := resolveApproval(t, db, req1.ApprovalID, "approve", 1100)
	if out1.Execution == nil {
		t.Fatal("no execution")
	}
	// Session 2 paused with queued execution -> stays paused.
	makeSession(t, db, "ses_2", "inc_2", domain.IncarnationWaitingApproval, 1)
	req2, _, _ := createApproval(t, db, "ses_2", "inc_2", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	out2, _ := resolveApproval(t, db, req2.ApprovalID, "approve", 1100)
	if _, err := db.WriteDB().Exec(`UPDATE session_incarnations SET state = 'paused' WHERE incarnation_id = 'inc_2'`); err != nil {
		t.Fatal(err)
	}
	// Session 3 waiting_approval with pending only (no execution).
	makeSession(t, db, "ses_3", "inc_3", domain.IncarnationWaitingApproval, 1)
	req3, _, _ := createApproval(t, db, "ses_3", "inc_3", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	// Session 4 exited with queued execution -> stays exited.
	makeSession(t, db, "ses_4", "inc_4", domain.IncarnationWaitingApproval, 1)
	req4, _, _ := createApproval(t, db, "ses_4", "inc_4", 1, "tool-1", "shell", "Run demo action", 5000, 1000)
	out4, _ := resolveApproval(t, db, req4.ApprovalID, "approve", 1100)
	if _, err := db.WriteDB().Exec(`UPDATE session_incarnations SET state = 'exited' WHERE incarnation_id = 'inc_4'`); err != nil {
		t.Fatal(err)
	}
	// Pre-existing completed effect must be preserved.
	if _, err := db.WriteDB().Exec(`INSERT INTO fake_effects(effect_key, tool_call_id, input_hash, applied_at) VALUES('exec_done','t','h',1)`); err != nil {
		t.Fatal(err)
	}
	var interrupted, converged int
	_ = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		var err error
		interrupted, converged, err = approval.RecoverTx(context.Background(), tx, ap, 2000)
		return err
	})
	if interrupted != 3 {
		t.Fatalf("interrupted = %d, want 3", interrupted)
	}
	if converged != 2 { // ses_1 and ses_3
		t.Fatalf("converged = %d, want 2", converged)
	}
	// Executions interrupted.
	for _, execID := range []string{out1.Execution.ExecutionID, out2.Execution.ExecutionID, out4.Execution.ExecutionID} {
		e, _ := approval.GetExecution(context.Background(), db.ReadDB(), execID)
		if e.Status != approval.ExecutionInterrupted || e.ResultCode != approval.ExecutionInterrupted {
			t.Fatalf("execution %s = %+v", execID, e)
		}
	}
	// Effects unchanged (only pre-existing one).
	if n, _ := approval.CountEffects(context.Background(), db.ReadDB()); n != 1 {
		t.Fatalf("effects after recovery = %d, want 1", n)
	}
	// ses_1 converged: waiting_input, epoch 2, pending superseded; tool.completed interrupted event.
	var state string
	var epoch uint64
	_ = db.ReadDB().QueryRow(`SELECT si.state, s.control_epoch FROM session_incarnations si JOIN sessions s ON s.session_id = si.session_id WHERE si.incarnation_id = 'inc_1'`).Scan(&state, &epoch)
	if state != domain.IncarnationWaitingInput || epoch != 2 {
		t.Fatalf("ses_1 after recovery: state=%s epoch=%d", state, epoch)
	}
	evs1 := eventsOf(t, db, "ses_1")
	if countType(evs1, "tool.completed") != 1 {
		t.Fatalf("ses_1 tool.completed = %d", countType(evs1, "tool.completed"))
	}
	// ses_2 remains paused, epoch unchanged.
	_ = db.ReadDB().QueryRow(`SELECT si.state, s.control_epoch FROM session_incarnations si JOIN sessions s ON s.session_id = si.session_id WHERE si.incarnation_id = 'inc_2'`).Scan(&state, &epoch)
	if state != domain.IncarnationPaused || epoch != 1 {
		t.Fatalf("ses_2 after recovery: state=%s epoch=%d", state, epoch)
	}
	// ses_3 converged and its pending approval superseded.
	_ = db.ReadDB().QueryRow(`SELECT si.state, s.control_epoch FROM session_incarnations si JOIN sessions s ON s.session_id = si.session_id WHERE si.incarnation_id = 'inc_3'`).Scan(&state, &epoch)
	if state != domain.IncarnationWaitingInput || epoch != 2 {
		t.Fatalf("ses_3 after recovery: state=%s epoch=%d", state, epoch)
	}
	got3, _ := approval.GetRequest(context.Background(), db.ReadDB(), req3.ApprovalID)
	if got3.Status != domain.ApprovalSuperseded {
		t.Fatalf("ses_3 approval status = %s", got3.Status)
	}
	// ses_4 stays exited.
	_ = db.ReadDB().QueryRow(`SELECT si.state, s.control_epoch FROM session_incarnations si JOIN sessions s ON s.session_id = si.session_id WHERE si.incarnation_id = 'inc_4'`).Scan(&state, &epoch)
	if state != domain.IncarnationExited || epoch != 1 {
		t.Fatalf("ses_4 after recovery: state=%s epoch=%d", state, epoch)
	}
	// Old interrupted execution cannot run later.
	again, err := executeApproval(t, db, out1.Execution.ExecutionID, 2100)
	if err != nil || !again.AlreadyDone || again.Status != approval.ExecutionInterrupted {
		t.Fatalf("execute interrupted: %+v err=%v", again, err)
	}
	if n, _ := approval.CountEffects(context.Background(), db.ReadDB()); n != 1 {
		t.Fatalf("effects after retry = %d", n)
	}
	// New epoch allows a new approval for the same tool_call_id; old approval cannot execute.
	newReq, created, err := createApproval(t, db, "ses_1", "inc_1", 2, "tool-1", "shell", "Run demo action", 9000, 3000)
	if err != nil || !created || newReq.ApprovalID == req1.ApprovalID {
		t.Fatalf("new epoch approval: %+v created=%v err=%v", newReq, created, err)
	}
	// Move session back to waiting_approval for the new approval to execute.
	if _, err := db.WriteDB().Exec(`UPDATE session_incarnations SET state = 'waiting_approval' WHERE incarnation_id = 'inc_1'`); err != nil {
		t.Fatal(err)
	}
	newOut, _ := resolveApproval(t, db, newReq.ApprovalID, "approve", 3100)
	execNew, err := executeApproval(t, db, newOut.Execution.ExecutionID, 3200)
	if err != nil || execNew.Status != approval.ExecutionCompleted {
		t.Fatalf("execute new approval: %+v err=%v", execNew, err)
	}
	if n, _ := approval.CountEffects(context.Background(), db.ReadDB()); n != 2 {
		t.Fatalf("effects after new approval = %d, want 2", n)
	}
	// Ensure time import used.
	_ = time.Millisecond
}
