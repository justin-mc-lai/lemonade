package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/superbot"
)

func (h *sbHarness) cwdLines() []string {
	raw, err := os.ReadFile(filepath.Join(h.tmp, "cwd.log"))
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func TestSuperBotGoalIntakeSubmissionAndDraftMatrixE2E(t *testing.T) {
	h := startSBHarness(t)
	draft := func() map[string]any { return sbDraftTemplate(h.nodeID) }

	// Request strictness and invalid-payload forms must not create goals.
	for name, body := range map[string]string{
		"malformed":            `{"goal":`,
		"unknown_field":        `{"goal":"目标","unexpected":1}`,
		"secret_field":         `{"goal":"目标","api_key":"should-not-store"}`,
		"missing_goal":         `{"title":"只有标题"}`,
		"empty_repo_roots":     `{"goal":"目标","repo_roots":[]}`,
		"null_repo_roots":      `{"goal":"目标","repo_roots":null}`,
		"unknown_allowed_node": `{"goal":"目标","allowed_nodes":["node_missing"]}`,
	} {
		want := "invalid_payload"
		if name == "unknown_allowed_node" {
			want = "node_out_of_scope"
		}
		code, raw := h.postJSON("/api/superbot/goals", body)
		if code != http.StatusBadRequest || !strings.Contains(string(raw), `"error":"`+want+`"`) || !strings.Contains(string(raw), `"label":`) {
			t.Fatalf("%s want error %s status=%d body=%s", name, want, code, raw)
		}
	}
	if n := h.goalCount(); n != 0 {
		t.Fatalf("invalid submits created %d goals", n)
	}

	// Omitted allowed_nodes/repo_roots: resolve all visible nodes; empty draft
	// sandbox lives under workspace drafts and is removed after stop.
	h.setDraftJSON(draft())
	goal1 := h.submitGoalJSON(`{"goal":"修复登录失败"}`)
	rec1 := h.waitDraftReady(goal1)
	if rec1.Goal.RawGoal != "修复登录失败" || len(rec1.Goal.ResolvedAllowedNodes) != 1 || rec1.Goal.ResolvedAllowedNodes[0] != h.nodeID {
		t.Fatalf("goal1 resolve=%+v", rec1.Goal)
	}
	if len(rec1.Goal.Request.AllowedNodes) != 0 || len(rec1.Goal.Request.RepoRoots) != 0 {
		t.Fatalf("goal1 request should omit allowed_nodes/repo_roots: %+v", rec1.Goal.Request)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind='draft_stop' AND state='completed' AND replace_seq=0`, goal1); n < 1 {
		t.Fatalf("goal1 draft_stop not completed n=%d", n)
	}
	lines := h.cwdLines()
	if len(lines) == 0 {
		t.Fatalf("no draft cwd recorded")
	}
	draftDir1 := lines[len(lines)-1]
	if !strings.HasPrefix(draftDir1, filepath.Join(h.wsRootReal, "drafts")+string(filepath.Separator)) {
		t.Fatalf("draft1 cwd=%q not under drafts", draftDir1)
	}
	if _, err := os.Stat(draftDir1); !os.IsNotExist(err) {
		t.Fatalf("empty draft1 sandbox not removed: %v", err)
	}

	// Explicit empty allowed_nodes means all visible nodes.
	goal2 := h.submitGoalJSON(`{"goal":"空允许节点目标","allowed_nodes":[]}`)
	rec2 := h.waitDraftReady(goal2)
	if rec2.Goal.Request.AllowedNodes == nil && len(rec2.Goal.ResolvedAllowedNodes) != 1 {
		t.Fatalf("goal2 resolved=%v", rec2.Goal.ResolvedAllowedNodes)
	}
	if len(rec2.Goal.ResolvedAllowedNodes) != 1 || rec2.Goal.ResolvedAllowedNodes[0] != h.nodeID {
		t.Fatalf("goal2 resolved=%v", rec2.Goal.ResolvedAllowedNodes)
	}

	// Explicit non-empty allowed_nodes + repo_roots must match the draft roots.
	roots := []map[string]any{{
		"repo_id": "repo1", "path_prefix": "app", "base_ref": "HEAD", "role": "primary", "purpose": "主仓库",
	}}
	reqRoots, _ := json.Marshal(roots)
	explicitBody := `{"goal":"显式节点与仓库","allowed_nodes":["` + h.nodeID + `"],"repo_roots":` + string(reqRoots) + `}`
	goal3 := h.submitGoalJSON(explicitBody)
	rec3 := h.waitDraftReady(goal3)
	if len(rec3.Goal.Request.AllowedNodes) != 1 || rec3.Goal.Request.AllowedNodes[0] != h.nodeID ||
		len(rec3.Goal.Request.RepoRoots) != 1 || rec3.Goal.Request.RepoRoots[0].Purpose != "主仓库" {
		t.Fatalf("goal3 request=%+v", rec3.Goal.Request)
	}
	badRootDraft := draft()
	badRootDraft["workspace_spec"] = map[string]any{"roots": []map[string]any{{
		"repo_id": "repo1", "path_prefix": "app", "base_ref": "HEAD", "role": "primary", "purpose": "不同用途",
	}}}
	h.setDraftJSON(badRootDraft)
	goal4 := h.submitGoalJSON(explicitBody)
	h.waitPaused(goal4, "goal_draft_invalid")

	// Strict draft parsing: non-JSON, mixed clarification, secret field and
	// unauthorized node all pause with goal_draft_invalid.
	h.setDraftRaw("not-json")
	goal5 := h.submitGoalJSON(`{"goal":"非 JSON 草案"}`)
	h.waitPaused(goal5, "goal_draft_invalid")

	mixed, _ := json.Marshal(draft())
	mixedObj := map[string]any{}
	_ = json.Unmarshal(mixed, &mixedObj)
	mixedObj["clarification_question"] = "还需要什么？"
	h.setDraftJSON(mixedObj)
	goal6 := h.submitGoalJSON(`{"goal":"混合草案"}`)
	h.waitPaused(goal6, "goal_draft_invalid")

	secretDraft := draft()
	secretDraft["api_key"] = "sk-should-not-store"
	h.setDraftJSON(secretDraft)
	goal7 := h.submitGoalJSON(`{"goal":"含密钥草案"}`)
	h.waitPaused(goal7, "goal_draft_invalid")

	otherNodeDraft := draft()
	otherNodeDraft["allowed_nodes"] = []string{"node_other"}
	h.setDraftJSON(otherNodeDraft)
	goal8 := h.submitGoalJSON(`{"goal":"越权节点草案"}`)
	h.waitPaused(goal8, "goal_draft_invalid")

	// Budget/deadline must match request values when both present; the
	// confirmed ticket keeps request budget/deadline and merged stop conditions.
	deadline := time.Now().Add(24 * time.Hour).UnixMilli()
	mismatch := draft()
	mismatch["budget"] = "3h"
	mismatch["deadline"] = deadline
	h.setDraftJSON(mismatch)
	budgetBody := `{"goal":"预算与期限目标","budget":"2h","deadline":` + jsonInt(deadline) + `,"stop_conditions":["手动停止","用户要求停止"]}`
	goal9 := h.submitGoalJSON(budgetBody)
	h.waitPaused(goal9, "goal_draft_invalid")

	match := draft()
	match["budget"] = "2h"
	match["deadline"] = deadline
	h.setDraftJSON(match)
	goal10 := h.submitGoalJSON(budgetBody)
	rec10 := h.waitDraftReady(goal10)
	if rec10.Goal.Request.Budget != "2h" || rec10.Goal.Request.Deadline != deadline {
		t.Fatalf("goal10 request budget=%q deadline=%d", rec10.Goal.Request.Budget, rec10.Goal.Request.Deadline)
	}
	h.mustPostOK("/api/superbot/goals/confirm", `{}`)
	rec10Active := h.waitActive(goal10)
	ticketBody := queryString(t, h.ctrlDB, `SELECT body_json FROM delivery_tickets WHERE ticket_id=?`, rec10Active.Goal.TicketID)
	if !strings.Contains(ticketBody, `"budget":"2h"`) ||
		!strings.Contains(ticketBody, `"deadline":`+jsonInt(deadline)) {
		t.Fatalf("ticket budget/deadline mismatch: %s", ticketBody)
	}
	if !strings.Contains(ticketBody, `"手动停止"`) || !strings.Contains(ticketBody, `"用户要求停止"`) ||
		strings.Count(ticketBody, `"用户要求停止"`) != 1 {
		t.Fatalf("ticket stop conditions not merged/deduped: %s", ticketBody)
	}
	if !strings.Contains(ticketBody, `"raw_goal":"预算与期限目标"`) {
		t.Fatalf("ticket raw goal overwritten: %s", ticketBody)
	}

	// Clarification: signed read exposes the question; missing, blank and
	// overlong answers reject without side effects; a valid answer starts a new
	// draft run and completes awaiting confirmation.
	h.setDraftRaw(`{"clarification_question":"要修哪个模块？"}`)
	goal11 := h.submitGoalJSON(`{"goal":"澄清目标"}`)
	rec11 := h.waitPaused(goal11, "goal_clarification_required")
	if rec11.Goal.DraftRunSeq != 1 || len(rec11.Goal.Clarifications) != 1 ||
		rec11.Goal.Clarifications[0].Question != "要修哪个模块？" {
		t.Fatalf("clarification goal=%+v", rec11.Goal)
	}
	signed, err := h.readSignedGoal(h.owner, goal11)
	if err != nil {
		t.Fatalf("signed goal read: %v", err)
	}
	if len(signed.Clarifications) != 1 || signed.Clarifications[0].Question != "要修哪个模块？" || signed.ReasonCode != "goal_clarification_required" {
		t.Fatalf("signed clarification view=%+v", signed)
	}
	var panel sbDesktopView
	code, panelRaw := sbHTTP(t, http.MethodGet, h.url+"/api/superbot", "")
	if code != http.StatusOK || json.Unmarshal(panelRaw, &panel) != nil {
		t.Fatalf("panel status=%d body=%s", code, panelRaw)
	}
	if panel.ClarificationQuestion != "要修哪个模块？" {
		t.Fatalf("panel clarification question=%q", panel.ClarificationQuestion)
	}
	actionsBefore := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=?`, goal11)
	turnsBefore := h.codexMethodCount("turn/start")
	h.expectError("/api/superbot/goals/retry", `{}`, "goal_clarification_required")
	h.expectError("/api/superbot/goals/retry", `{"clarification_answer":"   "}`, "goal_clarification_required")
	h.expectError("/api/superbot/goals/retry", `{"clarification_answer":"`+strings.Repeat("a", 2001)+`"}`, "invalid_payload")
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=?`, goal11); got != actionsBefore {
		t.Fatalf("invalid retry side effects actions=%d want=%d", got, actionsBefore)
	}
	if got := h.codexMethodCount("turn/start"); got != turnsBefore {
		t.Fatalf("invalid retry started turns=%d want=%d", got, turnsBefore)
	}
	if rec, _ := h.loadGoal(goal11); rec.Goal.DraftRunSeq != 1 || rec.Goal.State != superbot.GoalStatePaused {
		t.Fatalf("invalid retry mutated goal=%+v", rec.Goal)
	}
	h.setDraftJSON(draft())
	h.mustPostOK("/api/superbot/goals/retry", `{"clarification_answer":"登录模块"}`)
	rec11Done := h.waitDraftReady(goal11)
	if rec11Done.Goal.DraftRunSeq != 2 || len(rec11Done.Goal.Clarifications) != 1 ||
		rec11Done.Goal.Clarifications[0].Answer != "登录模块" {
		t.Fatalf("answered clarification goal=%+v", rec11Done.Goal)
	}
	signed2, err := h.readSignedGoal(h.owner, goal11)
	if err != nil || len(signed2.Clarifications) != 1 || signed2.Clarifications[0].Answer != "登录模块" {
		t.Fatalf("signed answered view=%+v err=%v", signed2, err)
	}

	// Invalid draft pauses; supplying an answer is illegal and side-effect free;
	// empty retry starts a new run which can succeed.
	h.setDraftRaw("still-not-json")
	goal12 := h.submitGoalJSON(`{"goal":"无效草案重试目标"}`)
	rec12 := h.waitPaused(goal12, "goal_draft_invalid")
	if rec12.Goal.DraftRunSeq != 1 {
		t.Fatalf("goal12 run=%d", rec12.Goal.DraftRunSeq)
	}
	actions12 := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=?`, goal12)
	h.expectError("/api/superbot/goals/retry", `{"clarification_answer":"不应附带回答"}`, "invalid_payload")
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=?`, goal12); got != actions12 {
		t.Fatalf("illegal answer retry side effects actions=%d want=%d", got, actions12)
	}
	if rec, _ := h.loadGoal(goal12); rec.Goal.DraftRunSeq != 1 || rec.Goal.State != superbot.GoalStatePaused {
		t.Fatalf("illegal answer retry mutated goal=%+v", rec.Goal)
	}
	h.mustPostOK("/api/superbot/goals/retry", `{}`)
	h.waitGoalID(goal12, func(r sbGoalRecordView) bool {
		return r.Goal.DraftRunSeq == 2 && r.Goal.State == superbot.GoalStatePaused &&
			r.Goal.ReasonCode == "goal_draft_invalid"
	})
	rows, err := h.ctrlDB.Query(`SELECT seq, event_id, emission_key, reason_code FROM superbot_messages WHERE goal_id=? AND reminder_kind='goal_paused' ORDER BY seq`, goal12)
	if err != nil {
		t.Fatal(err)
	}
	type pausedMsg struct {
		seq  int64
		eid  string
		key  string
		code string
	}
	var pauses []pausedMsg
	for rows.Next() {
		var pm pausedMsg
		if err := rows.Scan(&pm.seq, &pm.eid, &pm.key, &pm.code); err != nil {
			t.Fatal(err)
		}
		pauses = append(pauses, pm)
	}
	rows.Close()
	if len(pauses) != 2 || pauses[0].key == pauses[1].key || pauses[0].seq == pauses[1].seq ||
		pauses[0].eid == pauses[1].eid || !strings.HasPrefix(pauses[1].key, "goal_paused:") {
		t.Fatalf("repeated pause reminders=%+v", pauses)
	}
	for _, pm := range pauses {
		if want := superbot.MessageEventID(goal12, superbot.ReminderGoalPaused, pm.code, pm.seq); pm.eid != want {
			t.Fatalf("pause event_id=%q want=%q", pm.eid, want)
		}
	}
	h.setDraftJSON(draft())
	h.mustPostOK("/api/superbot/goals/retry", `{}`)
	rec12Done := h.waitDraftReady(goal12)
	if rec12Done.Goal.DraftRunSeq != 3 || len(rec12Done.Goal.Draft) == 0 {
		t.Fatalf("retry new draft run=%+v", rec12Done.Goal)
	}

	// Non-empty draft sandbox is preserved after draft stop.
	h.keepDraftSandboxFile("keep.txt")
	h.setDraftJSON(draft())
	goal13 := h.submitGoalJSON(`{"goal":"保留草案沙箱"}`)
	h.waitDraftReady(goal13)
	allCWds := h.cwdLines()
	keepDir := allCWds[len(allCWds)-1]
	if !strings.HasPrefix(keepDir, filepath.Join(h.wsRootReal, "drafts")+string(filepath.Separator)) {
		t.Fatalf("keep draft cwd=%q", keepDir)
	}
	if data, err := os.ReadFile(filepath.Join(keepDir, "keep.txt")); err != nil || !strings.Contains(string(data), "draft sandbox marker") {
		t.Fatalf("non-empty draft sandbox not preserved: err=%v data=%q", err, data)
	}
	h.keepDraftSandboxFile("")

	// No secret sentinel leaks into desktop logs.
	if strings.Contains(h.logBuf.String(), sbMatrixSecret) {
		t.Fatalf("desktop log leaked fake agent secret sentinel")
	}
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
