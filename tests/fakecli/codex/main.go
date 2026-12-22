package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type thread struct {
	ID        string           `json:"id"`
	Name      string           `json:"name,omitempty"`
	Preview   string           `json:"preview,omitempty"`
	Cwd       string           `json:"cwd,omitempty"`
	Model     string           `json:"model,omitempty"`
	UpdatedAt int64            `json:"updatedAt,omitempty"`
	Turns     []map[string]any `json:"turns,omitempty"`
	NextTurn  int              `json:"nextTurn,omitempty"`
}

type state struct {
	NextThread int                `json:"nextThread"`
	Threads    map[string]*thread `json:"threads"`
}

type server struct {
	state      state
	stateFile  string
	logFile    *os.File
	out        *bufio.Writer
	in         *bufio.Scanner
	secret     string
	nextReqID  int64
	active     *activeTurn
	pending    *pendingApproval
	nextServer int
}

type activeTurn struct {
	threadID string
	turnID   string
	behavior string
	input    string
	step     int
}

type pendingApproval struct {
	id       int64
	method   string
	params   map[string]any
	behavior string
	step     int
}

func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("codex-cli 0.178.0-fake")
		return
	}
	if len(args) >= 2 && args[0] == "app-server" && args[1] == "--listen" {
		runServer()
		return
	}
	fmt.Fprintln(os.Stderr, "unsupported arguments")
	os.Exit(2)
}

func loadState(path string) state {
	st := state{Threads: map[string]*thread{}}
	if path == "" {
		return st
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	_ = json.Unmarshal(data, &st)
	if st.Threads == nil {
		st.Threads = map[string]*thread{}
	}
	return st
}

func (s *server) saveState() {
	if s.stateFile == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.stateFile), 0o700)
	b, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return
	}
	tmp := s.stateFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err == nil {
		_ = os.Rename(tmp, s.stateFile)
	}
}

func (s *server) log(v map[string]any) {
	if s.logFile == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = s.logFile.Write(append(b, '\n'))
}

func (s *server) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = s.out.Write(append(b, '\n'))
	_ = s.out.Flush()
}

func (s *server) respond(id any, result any) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *server) respondError(id any, code int, message string) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func (s *server) notify(method string, params any) {
	s.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (s *server) request(method string, params any) int64 {
	s.nextReqID++
	id := s.nextReqID
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return id
}

func runServer() {
	secret := os.Getenv("FAKE_CODEX_SECRET")
	if secret != "" {
		fmt.Fprintln(os.Stderr, "secret "+secret)
	}
	s := &server{
		state:     loadState(os.Getenv("FAKE_CODEX_STATE_FILE")),
		stateFile: os.Getenv("FAKE_CODEX_STATE_FILE"),
		secret:    secret,
		out:       bufio.NewWriter(os.Stdout),
		in:        bufio.NewScanner(os.Stdin),
		nextReqID: 100,
	}
	s.in.Buffer(make([]byte, 64*1024), 4*1024*1024)
	if lf := os.Getenv("FAKE_CODEX_LOG_FILE"); lf != "" {
		_ = os.MkdirAll(filepath.Dir(lf), 0o700)
		if f, err := os.OpenFile(lf, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			s.logFile = f
			defer f.Close()
		}
	}
	for s.in.Scan() {
		line := strings.TrimSpace(s.in.Text())
		if line == "" {
			continue
		}
		var msg map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		methodRaw, hasMethod := msg["method"]
		if !hasMethod || len(methodRaw) == 0 || string(methodRaw) == "null" {
			s.handleResponse(msg)
			continue
		}
		var method string
		_ = json.Unmarshal(methodRaw, &method)
		idRaw, hasID := msg["id"]
		if !hasID {
			continue
		}
		s.handleRequest(idRaw, method, msg["params"])
	}
}

func (s *server) handleRequest(idRaw json.RawMessage, method string, paramsRaw json.RawMessage) {
	var id any
	_ = json.Unmarshal(idRaw, &id)
	s.log(map[string]any{"event": "method", "method": method})
	var params map[string]any
	if len(paramsRaw) > 0 {
		_ = json.Unmarshal(paramsRaw, &params)
	}
	switch method {
	case "account/read":
		if custom := os.Getenv("FAKE_CODEX_ACCOUNT_JSON"); custom != "" {
			var res map[string]any
			if json.Unmarshal([]byte(custom), &res) == nil {
				s.respond(id, res)
				return
			}
		}
		s.respond(id, map[string]any{"account": nil, "requiresOpenaiAuth": false})
	case "initialize":
		res := map[string]any{"serverInfo": map[string]any{"name": "fake-codex", "version": "0.178.0"}}
		if s.secret != "" {
			res["secret"] = s.secret
		}
		s.respond(id, res)
	case "initialized":
	case "thread/start":
		s.handleThreadStart(id, params)
	case "thread/resume":
		s.handleThreadResume(id, params)
	case "turn/start":
		s.handleTurnStart(id, params)
	case "turn/interrupt":
		s.handleTurnInterrupt(id, params)
	case "model/list":
		if os.Getenv("FAKE_CODEX_PROBE_ERROR") == "not_logged_in" {
			s.respondError(id, -32000, "not logged in: run codex login")
			return
		}
		if custom := os.Getenv("FAKE_CODEX_MODELS_JSON"); custom != "" {
			var data []map[string]any
			if json.Unmarshal([]byte(custom), &data) == nil {
				s.respond(id, map[string]any{"data": data})
				return
			}
		}
		data := []map[string]any{
			{"id": "fake-codex-model", "displayName": "Fake Codex Model", "isDefault": true, "hidden": false},
			{"id": "fake-codex-fast", "displayName": "Fake Codex Fast", "isDefault": false, "hidden": false},
			{"id": "fake-codex-hidden", "displayName": "Hidden", "isDefault": false, "hidden": true},
		}
		if s.secret != "" {
			for _, m := range data {
				m["secret"] = s.secret
			}
		}
		s.respond(id, map[string]any{"data": data})
	case "thread/list":
		s.handleThreadList(id, params)
	case "thread/read":
		s.handleThreadRead(id, params)
	default:
		s.respondError(id, -32601, "method not found")
	}
}

func str(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func threadLabel(model string) string {
	if v := os.Getenv("FAKE_CODEX_THREAD_MODEL_LABEL"); v != "" {
		return v
	}
	if model == "" {
		return "fake-codex-model"
	}
	return model
}

func isSuperbotDraftPrompt(text string) bool {
	return strings.HasPrefix(text, "You are SuperBot preparing a goal draft")
}

func recordCwd(cwd string) {
	path := os.Getenv("FAKE_CODEX_CWD_LOG")
	if path == "" || cwd == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		_, _ = f.WriteString(cwd + "\n")
		_ = f.Close()
	}
}

func writeDraftSandboxMarker(cwd string) {
	marker := os.Getenv("FAKE_CODEX_DRAFT_SANDBOX_MARKER")
	if marker == "" || !strings.Contains(filepath.ToSlash(cwd), "/drafts/") {
		return
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		return
	}
	name := strings.TrimSpace(string(raw))
	if name == "" || strings.ContainsAny(name, `/\`) {
		return
	}
	_ = os.WriteFile(filepath.Join(cwd, name), []byte("draft sandbox marker\n"), 0o600)
}

func (s *server) handleThreadStart(id any, params map[string]any) {
	s.state.NextThread++
	tid := "thr-" + strconv.Itoa(s.state.NextThread)
	model := str(params, "model")
	cwd := str(params, "cwd")
	recordCwd(cwd)
	writeDraftSandboxMarker(cwd)
	s.log(map[string]any{"event": "thread_start", "cwd": cwd, "model": model})
	now := time.Now().UnixMilli()
	th := &thread{ID: tid, Cwd: cwd, Model: model, UpdatedAt: now, NextTurn: 1}
	s.state.Threads[tid] = th
	s.saveState()
	label := threadLabel(model)
	resp := map[string]any{"thread": map[string]any{"id": tid, "cwd": cwd, "model": label}, "model": label}
	if s.secret != "" {
		resp["secret"] = s.secret
	}
	s.respond(id, resp)
}

func (s *server) handleThreadResume(id any, params map[string]any) {
	tid := str(params, "threadId")
	th := s.state.Threads[tid]
	if th == nil {
		s.respondError(id, -32000, "thread not found: "+tid)
		return
	}
	label := threadLabel(th.Model)
	s.respond(id, map[string]any{"thread": map[string]any{"id": tid, "cwd": th.Cwd, "model": label}, "model": label})
}

func (s *server) handleThreadList(id any, params map[string]any) {
	limit := 100
	if v, ok := params["limit"].(float64); ok && int(v) > 0 {
		limit = int(v)
	}
	var list []*thread
	for _, th := range s.state.Threads {
		list = append(list, th)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].UpdatedAt > list[j].UpdatedAt })
	data := make([]map[string]any, 0, len(list))
	for i, th := range list {
		if i >= limit {
			break
		}
		item := map[string]any{
			"id": th.ID, "name": th.Name, "preview": th.Preview, "cwd": th.Cwd,
			"model": th.Model, "updatedAt": th.UpdatedAt,
		}
		if s.secret != "" {
			item["secret"] = s.secret
		}
		data = append(data, item)
	}
	s.respond(id, map[string]any{"data": data})
}

func (s *server) handleThreadRead(id any, params map[string]any) {
	tid := str(params, "threadId")
	th := s.state.Threads[tid]
	if th == nil {
		s.respondError(id, -32000, "thread not found: "+tid)
		return
	}
	item := map[string]any{
		"id": th.ID, "name": th.Name, "preview": th.Preview, "cwd": th.Cwd,
		"model": th.Model, "updatedAt": th.UpdatedAt, "turns": th.Turns,
	}
	if s.secret != "" {
		item["secret"] = s.secret
	}
	s.respond(id, map[string]any{"thread": item})
}

func inputText(params map[string]any) string {
	arr, _ := params["input"].([]any)
	var parts []string
	for _, it := range arr {
		if m, ok := it.(map[string]any); ok {
			if t := str(m, "text"); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func (s *server) handleTurnStart(id any, params map[string]any) {
	tid := str(params, "threadId")
	th := s.state.Threads[tid]
	if th == nil {
		s.respondError(id, -32000, "thread not found: "+tid)
		return
	}
	if th.NextTurn == 0 {
		th.NextTurn = 1
	}
	turnID := "turn-" + strconv.Itoa(th.NextTurn)
	th.NextTurn++
	text := inputText(params)
	now := time.Now().UnixMilli()
	th.UpdatedAt = now
	if th.Preview == "" {
		th.Preview = text
	}
	th.Turns = append(th.Turns, map[string]any{
		"id": turnID,
		"items": []map[string]any{
			{"type": "userMessage", "content": []map[string]any{{"type": "text", "text": text}}},
		},
	})
	s.saveState()
	s.active = &activeTurn{threadID: tid, turnID: turnID, behavior: th.Model, input: text}
	s.respond(id, map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress"}})
	s.driveTurn()
}

func (s *server) driveTurn() {
	a := s.active
	if a == nil {
		return
	}
	if isSuperbotDraftPrompt(a.input) {
		if draft := os.Getenv("FAKE_CODEX_DRAFT_JSON"); draft != "" {
			s.finishTurn("completed", draft)
			return
		}
	}
	if override := os.Getenv("FAKE_CODEX_TURN_BEHAVIOR"); override != "" {
		switch override {
		case "approval", "waiting_approval":
			a.behavior = "fake-approve"
		case "fail", "failed":
			a.behavior = "fake-fail"
		case "complete", "completed":
			a.behavior = "complete"
		default:
			a.behavior = override
		}
	}
	switch a.behavior {
	case "hang":
		return
	case "fake-fail":
		s.finishTurn("failed", "")
	case "fake-two":
		s.startApproval(a.step, "item/commandExecution/requestApproval", map[string]any{
			"threadId": a.threadID, "turnId": a.turnID, "itemId": "item-1",
			"approvalId": "appr-" + strconv.Itoa(a.step+1), "callId": "call-" + strconv.Itoa(a.step+1),
			"command": []string{"echo", "demo"}, "reason": "Run demo command", "cwd": "/tmp",
		})
	case "fake-approve", "fake-command":
		s.startApproval(a.step, "item/commandExecution/requestApproval", map[string]any{
			"threadId": a.threadID, "turnId": a.turnID, "itemId": "item-1",
			"approvalId": "appr-1", "callId": "call-1",
			"command": []string{"echo", "demo"}, "reason": "Run demo command", "cwd": "/tmp",
		})
	case "fake-file":
		s.startApproval(a.step, "item/fileChange/requestApproval", map[string]any{
			"threadId": a.threadID, "turnId": a.turnID, "itemId": "item-file", "approvalId": "appr-file",
			"reason": "Apply file changes", "fileChanges": map[string]any{"a.txt": map[string]any{}},
		})
	case "fake-permissions":
		s.startApproval(a.step, "item/permissions/requestApproval", map[string]any{
			"threadId": a.threadID, "turnId": a.turnID, "itemId": "item-perm", "approvalId": "appr-perm",
			"reason": "Grant permissions", "cwd": "/tmp", "startedAtMs": time.Now().UnixMilli(),
			"permissions": map[string]any{
				"fileSystem": map[string]any{"read": []string{"/tmp"}, "write": []string{"/tmp"}},
				"network":    map[string]any{"enabled": false},
			},
		})
	case "fake-legacy-exec":
		s.startApproval(a.step, "execCommandApproval", map[string]any{
			"callId": "call-legacy", "conversationId": a.threadID, "cwd": "/tmp",
			"command": []string{"echo", "legacy"}, "parsedCmd": []any{}, "reason": "Legacy command",
		})
	case "fake-legacy-patch":
		s.startApproval(a.step, "applyPatchApproval", map[string]any{
			"callId": "call-patch", "conversationId": a.threadID,
			"fileChanges": map[string]any{"a.txt": map[string]any{}}, "reason": "Legacy patch",
		})
	case "fake-fail-approval":
		s.startApproval(a.step, "item/commandExecution/requestApproval", map[string]any{
			"threadId": a.threadID, "turnId": a.turnID, "itemId": "item-fail", "approvalId": "appr-fail",
			"callId": "call-fail", "command": []string{"false"}, "reason": "Will fail", "cwd": "/tmp",
		})
	default:
		s.finishTurn("completed", "fake-codex-assistant: "+a.input)
	}
}

func (s *server) startApproval(step int, method string, params map[string]any) {
	s.nextServer++
	id := int64(9000 + s.nextServer)
	s.pending = &pendingApproval{id: id, method: method, params: params, behavior: s.active.behavior, step: step}
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func (s *server) handleResponse(msg map[string]json.RawMessage) {
	var id int64
	if err := json.Unmarshal(msg["id"], &id); err != nil {
		return
	}
	if s.pending == nil || s.pending.id != id {
		return
	}
	pa := s.pending
	s.pending = nil
	var result map[string]any
	if len(msg["result"]) > 0 {
		_ = json.Unmarshal(msg["result"], &result)
	}
	s.log(map[string]any{"event": "approval_response", "id": id, "method": pa.method, "result": result})
	if s.active == nil {
		return
	}
	decision := classifyDecision(pa.method, result)
	switch decision {
	case "cancel":
		s.finishTurn("interrupted", "")
	case "deny":
		if pa.behavior == "fake-fail-approval" {
			s.finishTurn("failed", "")
			return
		}
		s.finishTurn("completed", "fake-codex-assistant: denied "+s.active.input)
	case "approve":
		if pa.behavior == "fake-two" && pa.step == 0 {
			s.active.step = 1
			s.driveTurn()
			return
		}
		if pa.behavior == "fake-fail-approval" {
			s.finishTurn("failed", "")
			return
		}
		s.finishTurn("completed", "fake-codex-assistant: "+s.active.input)
	default:
		s.finishTurn("failed", "")
	}
}

func classifyDecision(method string, result map[string]any) string {
	if result == nil {
		return "invalid"
	}
	if method == "item/permissions/requestApproval" {
		if perms, ok := result["permissions"].(map[string]any); ok && len(perms) > 0 {
			return "approve"
		}
		return "deny"
	}
	if d, ok := result["decision"].(string); ok {
		switch d {
		case "accept", "approved":
			return "approve"
		case "decline", "denied":
			return "deny"
		case "cancel", "abort":
			return "cancel"
		}
		return "invalid"
	}
	if _, ok := result["decision"].(map[string]any); ok {
		return "deny"
	}
	return "invalid"
}

func (s *server) finishTurn(status, assistant string) {
	a := s.active
	if a == nil {
		return
	}
	s.active = nil
	s.pending = nil
	th := s.state.Threads[a.threadID]
	if th != nil {
		th.UpdatedAt = time.Now().UnixMilli()
		if assistant != "" {
			if n := len(th.Turns); n > 0 {
				items, _ := th.Turns[n-1]["items"].([]map[string]any)
				items = append(items, map[string]any{"type": "agentMessage", "text": assistant})
				th.Turns[n-1]["items"] = items
			}
		}
		s.saveState()
	}
	if assistant != "" {
		s.notify("item/agentMessage/delta", map[string]any{
			"threadId": a.threadID, "turnId": a.turnID, "itemId": "item-assistant", "delta": assistant,
		})
		s.notify("item/completed", map[string]any{
			"threadId": a.threadID, "turnId": a.turnID,
			"item": map[string]any{"type": "agentMessage", "id": "item-assistant", "text": assistant},
		})
	}
	items := []map[string]any{}
	if assistant != "" {
		items = append(items, map[string]any{"type": "agentMessage", "text": assistant})
	}
	s.notify("turn/completed", map[string]any{
		"threadId": a.threadID,
		"turn":     map[string]any{"id": a.turnID, "status": status, "items": items},
	})
}

func (s *server) handleTurnInterrupt(id any, params map[string]any) {
	s.respond(id, map[string]any{})
	if s.active != nil {
		s.finishTurn("interrupted", "")
	}
}
