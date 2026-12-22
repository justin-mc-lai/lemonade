package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	AgentName    = "claude"
	AgentVersion = "1.0.0"

	probeTimeout   = 8 * time.Second
	observeTimeout = 10 * time.Second
	commandTimeout = 20 * time.Second
	scanBudget     = 5 * time.Second
	maxOutputBytes = 4 * 1024 * 1024
	maxFileBytes   = 4 * 1024 * 1024
	maxFileLines   = 2000
	maxFiles       = 200
	maxSessions    = 200
	maxEvents      = maxFileLines
	maxEventText   = 64 * 1024
	maxSummaryText = 512
	maxTitleText   = 200
)

type Adapter struct {
	bin string
}

var _ adapter.Adapter = (*Adapter)(nil)
var _ adapter.Driver = (*Adapter)(nil)
var _ adapter.AgentProber = (*Adapter)(nil)
var _ adapter.ObservedSessionSource = (*Adapter)(nil)

func New(bin string) *Adapter {
	if bin == "" {
		bin = "claude"
	}
	return &Adapter{bin: bin}
}

func (a *Adapter) Name() string    { return AgentName }
func (a *Adapter) Version() string { return AgentVersion }

func claudeCapabilities() adapter.Capabilities {
	return adapter.Capabilities{HistoryDiscovery: true, Probe: true}
}

func (a *Adapter) Capabilities() adapter.Capabilities { return claudeCapabilities() }

func claudeDescriptor() adapter.DriverDescriptor {
	caps := claudeCapabilities()
	return adapter.DriverDescriptor{
		DriverID: adapter.DriverIDClaude, AgentName: AgentName,
		Protocol: "claude-stream-json", ProtocolVersions: []string{"2.x"},
		StaticCapabilities: caps, StaticCapabilityIDs: caps.List(),
		SupportedEntryKinds: []string{
			adapter.ObservedKindMessageUser, adapter.ObservedKindMessageAssistant,
			adapter.ObservedKindToolCall, adapter.ObservedKindToolResult,
			adapter.ObservedKindApprovalSettled, adapter.ObservedKindTerminalOutput,
		},
		ProbeMethod:  "version+control.initialize+agents+auth.status",
		ControlMode:  adapter.ControlReadOnly,
		Restrictions: []string{"read_only_observation", "no_blocking_hooks"},
		Degradation:  "read_only_history",
	}
}

func (a *Adapter) Descriptor() adapter.DriverDescriptor { return claudeDescriptor() }

// NegotiateCapabilities records what the current CLI handshake allows. Until a
// capability is verified end to end it can only narrow the static manifest.
func (a *Adapter) NegotiateCapabilities() (adapter.Capabilities, error) {
	hs, err := controlHandshakeRun(context.Background(), a.bin, observeTimeout)
	if err != nil {
		return adapter.Capabilities{}, err
	}
	if !hs.ok {
		return adapter.Capabilities{}, domain.Err(domain.CodeAgentProtocolError)
	}
	return claudeCapabilities(), nil
}

type controlHandshakeResult struct {
	ok             bool
	version        string
	models         []adapter.ModelLabel
	permissionMode string
	capabilities   []string
	commands       []string
}

func isAuthMessage(err error) bool {
	if err == nil {
		return false
	}
	l := strings.ToLower(err.Error())
	return strings.Contains(l, "login") || strings.Contains(l, "not logged in") || strings.Contains(l, "auth")
}

func controlHandshakeRun(ctx context.Context, bin string, timeout time.Duration) (controlHandshakeResult, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--permission-prompt-tool", "stdio")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return controlHandshakeResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return controlHandshakeResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	errBuf := &limitedBuffer{limit: 4096}
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return controlHandshakeResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	req := []byte(`{"type":"control_request","request_id":"lemonade-init-1","request":{"subtype":"initialize"}}` + "\n")
	if _, err := stdin.Write(req); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return controlHandshakeResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	lines := make(chan []byte, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := sc.Bytes()
			var probe struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(line, &probe) == nil && probe.Type == "control_response" {
				lines <- append([]byte(nil), line...)
				return
			}
		}
		close(lines)
	}()
	var raw []byte
	select {
	case <-cctx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return controlHandshakeResult{}, domain.Err(domain.CodeAgentUnavailable)
	case line, ok := <-lines:
		if !ok || len(line) == 0 {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if isAuthMessage(errors.New(errBuf.String())) {
				return controlHandshakeResult{}, domain.Err(domain.CodeUnauthenticated)
			}
			return controlHandshakeResult{}, domain.Err(domain.CodeAgentProtocolError)
		}
		raw = line
	}
	_ = stdin.Close()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return parseControlHandshake(raw)
}

func parseControlHandshake(raw []byte) (controlHandshakeResult, error) {
	var envelope struct {
		Type     string `json:"type"`
		Response struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
			Response  struct {
				Capabilities []string `json:"capabilities"`
				Models       []struct {
					Value         string `json:"value"`
					ResolvedModel string `json:"resolvedModel"`
					DisplayName   string `json:"displayName"`
				} `json:"models"`
				CurrentPermissionMode string `json:"current_permission_mode"`
				Commands              []struct {
					Name string `json:"name"`
				} `json:"commands"`
			} `json:"response"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Type != "control_response" || envelope.Response.Subtype != "success" {
		return controlHandshakeResult{}, domain.Err(domain.CodeAgentProtocolError)
	}
	resp := envelope.Response.Response
	out := controlHandshakeResult{
		ok: true, permissionMode: resp.CurrentPermissionMode,
		capabilities: append([]string(nil), resp.Capabilities...),
	}
	seen := map[string]struct{}{}
	for _, m := range resp.Models {
		id := strings.TrimSpace(m.Value)
		if id == "" {
			id = strings.TrimSpace(m.ResolvedModel)
		}
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		display := strings.TrimSpace(m.DisplayName)
		if display == "" {
			display = id
		}
		out.models = append(out.models, adapter.ModelLabel{ID: id, DisplayName: display})
	}
	for _, c := range resp.Commands {
		if c.Name != "" {
			out.commands = append(out.commands, c.Name)
		}
	}
	return out, nil
}

func (a *Adapter) StartSession(context.Context, string, []byte) (adapter.StartResult, error) {
	return adapter.StartResult{}, domain.Err(domain.CodeUnsupportedCapability)
}

func (a *Adapter) SendPrompt(context.Context, adapter.PromptRequest) (adapter.PromptResult, error) {
	return adapter.PromptResult{}, domain.Err(domain.CodeUnsupportedCapability)
}

func (a *Adapter) Pause(context.Context, string) error {
	return domain.Err(domain.CodeUnsupportedCapability)
}

func (a *Adapter) Resume(context.Context, string, bool) error {
	return domain.Err(domain.CodeUnsupportedCapability)
}

func (a *Adapter) Stop(context.Context, string) error {
	return domain.Err(domain.CodeUnsupportedCapability)
}

func runBounded(ctx context.Context, bin string, timeout time.Duration, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Stderr = nil
	var out limitedBuffer
	out.limit = maxOutputBytes
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			b.buf.Write(p[:remain])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

// String takes a locked snapshot. os/exec copies stderr on a background
// goroutine that may still be running when the caller inspects the buffer.
func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *limitedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func normalizeMillis(v int64) int64 {
	if v <= 0 {
		return 0
	}
	switch {
	case v < 1_000_000_000_000:
		return v * 1000
	case v < 1_000_000_000_000_000:
		return v
	default:
		return v / 1_000_000
	}
}

func normalizeTimeValue(v any) int64 {
	switch x := v.(type) {
	case float64:
		return normalizeMillis(int64(x))
	case int64:
		return normalizeMillis(x)
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return normalizeMillis(i)
		}
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0
		}
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return normalizeMillis(i)
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func configDir() string {
	if v := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); v != "" {
		return v
	}
	if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
		return filepath.Join(home, ".claude")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".claude")
	}
	return ""
}

func probeVersion(ctx context.Context, bin string) (string, bool) {
	out, err := runBounded(ctx, bin, commandTimeout, "--version")
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if len(line) > 128 {
		line = line[:128]
	}
	return line, true
}

type agentEntry struct {
	ID        string
	Name      string
	Model     string
	Cwd       string
	UpdatedAt int64
}

func parseAgents(raw []byte) ([]agentEntry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var arr []map[string]any
	if err := json.Unmarshal(trimmed, &arr); err != nil {
		var obj map[string]any
		if err2 := json.Unmarshal(trimmed, &obj); err2 != nil {
			return nil, err
		}
		for _, key := range []string{"agents", "data", "sessions"} {
			if v, ok := obj[key]; ok {
				if b, err3 := json.Marshal(v); err3 == nil {
					if json.Unmarshal(b, &arr) == nil {
						break
					}
				}
			}
		}
	}
	out := make([]agentEntry, 0, len(arr))
	for _, m := range arr {
		e := agentEntry{
			ID:    firstString(m, "sessionId", "session_id", "id"),
			Name:  firstString(m, "name", "title"),
			Model: firstString(m, "model"),
			Cwd:   firstString(m, "cwd", "directory"),
		}
		if e.Model == "" {
			if mm, ok := m["model"].(map[string]any); ok {
				e.Model = firstString(mm, "id", "name")
			}
		}
		if e.ID == "" && e.Name == "" {
			continue
		}
		for _, k := range []string{"updatedAt", "updated_at", "updated", "mtime"} {
			if v, ok := m[k]; ok {
				if ms := normalizeTimeValue(v); ms > 0 {
					e.UpdatedAt = ms
					break
				}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func (a *Adapter) Probe(ctx context.Context) (adapter.ProbeResult, error) {
	desc := claudeDescriptor()
	caps := claudeCapabilities()
	res := adapter.ProbeResult{
		Agent: AgentName, DriverID: desc.DriverID, ControlMode: string(desc.ControlMode),
		Degraded: desc.Degraded, Capabilities: caps.List(),
		ModelSelection: "cli_default", Restrictions: append([]string(nil), desc.Restrictions...),
		CapabilitySources: []adapter.CapabilitySource{{Source: "manifest", Capabilities: caps.List()}},
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	version, installed := probeVersion(pctx, a.bin)
	if !installed {
		res.Status = adapter.ProbeStatusNotInstalled
		res.ReasonCode = adapter.ReasonNotInstalled
		return res, nil
	}
	res.Version = version
	res.Installed = true
	handshake, err := controlHandshakeRun(pctx, a.bin, probeTimeout)
	if err != nil {
		if de, ok := domain.AsError(err); ok && de.Code == domain.CodeUnauthenticated {
			res.Status = adapter.ProbeStatusNeedsAuth
			res.ReasonCode = adapter.ReasonNotLoggedIn
		} else {
			res.Status = adapter.ProbeStatusUnavailable
			res.ReasonCode = adapter.ReasonProbeFailed
		}
		return res, nil
	}
	agentsRaw, err := runBounded(pctx, a.bin, commandTimeout, "agents", "--json", "--all")
	if err != nil {
		res.Status = adapter.ProbeStatusUnavailable
		res.ReasonCode = adapter.ReasonProbeFailed
		return res, nil
	}
	agents, err := parseAgents(agentsRaw)
	if err != nil {
		res.Status = adapter.ProbeStatusUnavailable
		res.ReasonCode = adapter.ReasonProbeFailed
		return res, nil
	}
	authRaw, err := runBounded(pctx, a.bin, commandTimeout, "auth", "status")
	if err != nil {
		res.Status = adapter.ProbeStatusUnavailable
		res.ReasonCode = adapter.ReasonProbeFailed
		return res, nil
	}
	var auth struct {
		LoggedIn *bool  `json:"loggedIn"`
		Provider string `json:"apiProvider"`
	}
	if json.Unmarshal(bytes.TrimSpace(authRaw), &auth) != nil || auth.LoggedIn == nil {
		res.Status = adapter.ProbeStatusUnavailable
		res.ReasonCode = adapter.ReasonProbeFailed
		return res, nil
	}
	if !*auth.LoggedIn {
		res.Status = adapter.ProbeStatusNeedsAuth
		res.ReasonCode = adapter.ReasonNotLoggedIn
		return res, nil
	}
	models := map[string]adapter.ModelLabel{}
	for _, m := range handshake.models {
		models[m.ID] = m
	}
	for _, e := range agents {
		if e.Model != "" && e.Model != "inherit" {
			if _, ok := models[e.Model]; !ok {
				models[e.Model] = adapter.ModelLabel{ID: e.Model, DisplayName: e.Model}
			}
		}
	}
	ids := make([]string, 0, len(models))
	for id := range models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		res.Models = append(res.Models, models[id])
	}
	res.Available = true
	res.Status = adapter.ProbeStatusAvailable
	res.CapabilitySources = append(res.CapabilitySources, adapter.CapabilitySource{Source: "probe", Capabilities: caps.List()})
	return res, nil
}

func listSessionFiles(dir string) []string {
	if dir == "" {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(dir, "projects", "*", "*.jsonl"))
	if err != nil {
		return nil
	}
	sort.Strings(matches)
	out := make([]string, 0, len(matches))
	for _, path := range matches {
		base := filepath.Base(path)
		if strings.HasPrefix(base, "agent-") {
			continue
		}
		out = append(out, path)
		if len(out) >= maxFiles {
			break
		}
	}
	return out
}

type parsedSession struct {
	ID        string
	Path      string
	Title     string
	Summary   string
	Cwd       string
	Model     string
	UpdatedAt int64
	LineTS    int64
	Events    []adapter.ObservedEvent
}

func parseSessionFile(path string, budget context.Context) (parsedSession, bool) {
	f, err := os.Open(path)
	if err != nil {
		return parsedSession{}, false
	}
	defer f.Close()
	if budget.Err() != nil {
		return parsedSession{}, false
	}
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	ps := parsedSession{Path: path, ID: base}
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil || len(data) == 0 {
		return parsedSession{}, false
	}
	truncated := len(data) > maxFileBytes
	if truncated {
		data = data[:maxFileBytes]
	}
	lines := bytes.Split(data, []byte("\n"))
	if truncated && len(lines) > 0 {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > maxFileLines {
		// Keep the newest window: an old first-2000-lines cutoff hid the
		// current turn in long sessions.
		lines = lines[len(lines)-maxFileLines:]
	}
	var firstUser string
	for _, raw := range lines {
		if budget.Err() != nil {
			break
		}
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		var m map[string]any
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		if id := firstString(m, "sessionId", "session_id"); id != "" {
			ps.ID = id
		}
		if cwd := firstString(m, "cwd"); cwd != "" && ps.Cwd == "" {
			ps.Cwd = cwd
		}
		if ts := normalizeTimeValue(m["timestamp"]); ts > 0 {
			if ts > ps.UpdatedAt {
				ps.UpdatedAt = ts
			}
			ps.LineTS = ts
		} else {
			ps.LineTS = 0
		}
		lineType := firstString(m, "type", "role")
		var msg map[string]any
		if v, ok := m["message"].(map[string]any); ok {
			msg = v
		}
		role := lineType
		if msg != nil {
			if r := firstString(msg, "role"); r != "" {
				role = r
			}
			if model := firstString(msg, "model"); model != "" {
				if role == "assistant" || lineType == "assistant" {
					ps.Model = model
				}
			}
		}
		if model := firstString(m, "model"); model != "" && (role == "assistant" || lineType == "assistant") {
			ps.Model = model
		}
		if pd := firstString(m, "permissionDecision"); pd != "" {
			ps.addEvent(budget, adapter.ObservedKindApprovalSettled, "system", "", "", pd)
		}
		content := m["content"]
		if msg != nil {
			if c, ok := msg["content"]; ok {
				content = c
			}
		}
		switch {
		case role == "user":
			text, tools, results := parseContent(content)
			if text != "" {
				if firstUser == "" {
					firstUser = text
				}
				ps.addEvent(budget, adapter.ObservedKindMessageUser, "user", text, "", "")
			}
			for _, r := range results {
				ps.addEvent(budget, adapter.ObservedKindToolResult, "tool", r.text, r.name, "")
			}
			_ = tools
		case role == "assistant":
			text, tools, _ := parseContent(content)
			if text != "" {
				ps.addEvent(budget, adapter.ObservedKindMessageAssistant, "assistant", text, "", "")
			}
			for _, tc := range tools {
				ps.addEvent(budget, adapter.ObservedKindToolCall, "tool", tc.text, tc.name, "")
			}
		}
	}
	if len(ps.Events) == 0 && firstUser == "" && ps.Model == "" && ps.Cwd == "" {
		return parsedSession{}, false
	}
	ps.Summary = truncateText(firstUser, maxSummaryText)
	ps.Title = truncateText(firstUser, maxTitleText)
	return ps, true
}

type contentTool struct {
	name string
	text string
}

func parseContent(content any) (string, []contentTool, []contentTool) {
	switch x := content.(type) {
	case string:
		return x, nil, nil
	case []any:
		var sb strings.Builder
		var tools, results []contentTool
		for _, item := range x {
			blk, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ := firstString(blk, "type")
			switch typ {
			case "text":
				sb.WriteString(firstString(blk, "text"))
			case "tool_use":
				name := firstString(blk, "name")
				text := name
				if input, ok := blk["input"]; ok {
					if b, err := json.Marshal(input); err == nil {
						text = name + " " + string(b)
					}
				}
				tools = append(tools, contentTool{name: name, text: truncateText(text, maxEventText)})
			case "tool_result":
				text := firstString(blk, "content")
				if text == "" {
					if inner, ok := blk["content"].([]any); ok {
						var sb2 strings.Builder
						for _, it := range inner {
							if bm, ok := it.(map[string]any); ok && firstString(bm, "type") == "text" {
								sb2.WriteString(firstString(bm, "text"))
							}
						}
						text = sb2.String()
					}
				}
				results = append(results, contentTool{name: firstString(blk, "tool_use_id"), text: truncateText(text, maxEventText)})
			}
		}
		return sb.String(), tools, results
	default:
		return "", nil, nil
	}
}

func (ps *parsedSession) addEvent(ctx context.Context, kind, role, text, toolName, approvalStatus string) {
	if len(ps.Events) >= maxEvents || ctx.Err() != nil {
		return
	}
	seq := uint64(len(ps.Events) + 1)
	event := adapter.ObservedEvent{
		Seq: seq, Kind: kind, Role: role, Text: truncateText(text, maxEventText),
		ToolName: toolName, ApprovalStatus: approvalStatus,
		Cursor: AgentName + ":" + ps.ID + ":" + strconv.FormatUint(seq, 10),
	}
	if ps.LineTS > 0 {
		event.OccurredAt = ps.LineTS
		event.TimeSource = "source_timestamp"
	} else {
		event.OccurredAtUnknown = true
		event.TimeSource = "unknown"
	}
	ps.Events = append(ps.Events, event)
}

func (ps parsedSession) toObserved() adapter.ObservedSession {
	sess := adapter.ObservedSession{
		Adapter: AgentName, NativeSessionID: ps.ID, Title: ps.Title, Summary: ps.Summary,
		Cwd: ps.Cwd, Model: ps.Model, UpdatedAt: ps.UpdatedAt, EventCount: len(ps.Events),
		Cursor: AgentName + ":" + ps.ID + ":0", ReadOnly: true, Capabilities: []string{}, RestoreSupported: false,
	}
	if len(ps.Events) > 0 {
		sess.Cursor = ps.Events[len(ps.Events)-1].Cursor
	}
	return sess
}

func scanModels(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, scanBudget)
	defer cancel()
	dir := configDir()
	files := listSessionFiles(dir)
	seen := map[string]struct{}{}
	for i, path := range files {
		if i >= maxFiles || ctx.Err() != nil {
			break
		}
		ps, ok := parseSessionFile(path, ctx)
		if ok && ps.Model != "" {
			seen[ps.Model] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for m := range seen {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

func runAgents(ctx context.Context, bin string) ([]agentEntry, error) {
	raw, err := runBounded(ctx, bin, commandTimeout, "agents", "--json", "--all")
	if err != nil {
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	agents, perr := parseAgents(raw)
	if perr != nil {
		return nil, domain.Err(domain.CodeAgentProtocolError)
	}
	return agents, nil
}

func (a *Adapter) DiscoverObserved(ctx context.Context) ([]adapter.ObservedSession, error) {
	octx, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	agents, err := runAgents(octx, a.bin)
	if err != nil {
		return nil, err
	}
	scanCtx, scancel := context.WithTimeout(octx, scanBudget)
	defer scancel()
	byID := map[string]parsedSession{}
	order := []string{}
	for _, path := range listSessionFiles(configDir()) {
		if len(byID) >= maxSessions || scanCtx.Err() != nil {
			break
		}
		ps, ok := parseSessionFile(path, scanCtx)
		if !ok {
			continue
		}
		if _, exists := byID[ps.ID]; !exists {
			order = append(order, ps.ID)
		}
		byID[ps.ID] = ps
	}
	for _, e := range agents {
		if e.ID == "" {
			continue
		}
		if ps, ok := byID[e.ID]; ok {
			if ps.Title == "" && e.Name != "" {
				ps.Title = truncateText(e.Name, maxTitleText)
				byID[e.ID] = ps
			}
			continue
		}
		if len(byID) >= maxSessions {
			break
		}
		ps := parsedSession{ID: e.ID, Title: truncateText(e.Name, maxTitleText), Model: e.Model, Cwd: e.Cwd, UpdatedAt: e.UpdatedAt}
		byID[e.ID] = ps
		order = append(order, e.ID)
	}
	out := make([]adapter.ObservedSession, 0, len(byID))
	for _, id := range order {
		ps, ok := byID[id]
		if !ok {
			continue
		}
		out = append(out, ps.toObserved())
	}
	return out, nil
}

func (a *Adapter) ReadObserved(ctx context.Context, nativeSessionID string) (adapter.ObservedSessionDetail, error) {
	id := strings.TrimSpace(nativeSessionID)
	if id == "" {
		return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeInvalidPayload)
	}
	octx, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	scanCtx, scancel := context.WithTimeout(octx, scanBudget)
	defer scancel()
	for _, path := range listSessionFiles(configDir()) {
		if scanCtx.Err() != nil {
			break
		}
		base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if base != id {
			if ps, ok := parseSessionFile(path, scanCtx); ok && ps.ID == id && len(ps.Events) > 0 {
				return adapter.NormalizeObservedSession(ps.toObserved(), ps.Events), nil
			}
			continue
		}
		ps, ok := parseSessionFile(path, scanCtx)
		if ok {
			if ps.ID != id {
				ps.ID = id
				for i := range ps.Events {
					ps.Events[i].Cursor = AgentName + ":" + id + ":" + strconv.FormatUint(ps.Events[i].Seq, 10)
				}
			}
			if len(ps.Events) > 0 {
				return adapter.NormalizeObservedSession(ps.toObserved(), ps.Events), nil
			}
		}
	}
	agents, err := runAgents(octx, a.bin)
	if err != nil {
		return adapter.ObservedSessionDetail{}, err
	}
	var entry *agentEntry
	for i := range agents {
		if agents[i].ID == id {
			entry = &agents[i]
			break
		}
	}
	if entry == nil {
		return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeNotFound)
	}
	out, lerr := runBounded(octx, a.bin, commandTimeout, "logs", id)
	if lerr != nil || len(bytes.TrimSpace(out)) == 0 {
		return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeNotFound)
	}
	text := truncateText(string(out), maxEventText)
	ps := parsedSession{ID: id, Title: truncateText(entry.Name, maxTitleText), Model: entry.Model, Cwd: entry.Cwd, UpdatedAt: entry.UpdatedAt}
	ps.Events = []adapter.ObservedEvent{{
		Seq: 1, Kind: adapter.ObservedKindTerminalOutput, Role: "tool", Text: text,
		OccurredAt: entry.UpdatedAt, Cursor: AgentName + ":" + id + ":1",
	}}
	return adapter.NormalizeObservedSession(ps.toObserved(), ps.Events), nil
}

var _ = errors.Is
