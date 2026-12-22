package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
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
	AgentName    = "opencode"
	AgentVersion = "1.0.0"

	probeTimeout   = 8 * time.Second
	observeTimeout = 10 * time.Second
	commandTimeout = 20 * time.Second
	maxOutputBytes = 4 * 1024 * 1024
	maxSessions    = 100
	maxEvents      = 500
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
		bin = "opencode"
	}
	return &Adapter{bin: bin}
}

func (a *Adapter) Name() string    { return AgentName }
func (a *Adapter) Version() string { return AgentVersion }

func opencodeCapabilities() adapter.Capabilities {
	return adapter.Capabilities{HistoryDiscovery: true, Probe: true}
}

func (a *Adapter) Capabilities() adapter.Capabilities { return opencodeCapabilities() }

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

// Bytes takes a locked snapshot. os/exec may still be copying stderr on a
// background goroutine while the caller inspects it before Wait returns.
func (b *limitedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type cmdError struct {
	msg string
}

func (e *cmdError) Error() string { return e.msg }

func runBounded(ctx context.Context, bin string, timeout time.Duration, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	var out, errBuf limitedBuffer
	out.limit = maxOutputBytes
	errBuf.limit = 4096
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		return nil, &cmdError{msg: errBuf.String()}
	}
	return out.Bytes(), nil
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

func firstPresent(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch x := v.(type) {
			case string:
				if x != "" {
					return true
				}
			default:
				return true
			}
		}
	}
	return false
}

func isAuthMessage(msg string) bool {
	l := strings.ToLower(msg)
	return strings.Contains(l, "login") || strings.Contains(l, "not logged in") || strings.Contains(l, "auth")
}

func isNotFoundMessage(msg string) bool {
	l := strings.ToLower(msg)
	return strings.Contains(l, "not found") || strings.Contains(l, "no such") || strings.Contains(l, "does not exist")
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

func (a *Adapter) Probe(ctx context.Context) (adapter.ProbeResult, error) {
	desc := a.Descriptor()
	caps := opencodeCapabilities()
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
	if _, err := acpProbe(pctx, a.bin); err != nil {
		if de, ok := domain.AsError(err); ok && de.Code == domain.CodeUnauthenticated {
			res.Status = adapter.ProbeStatusNeedsAuth
			res.ReasonCode = adapter.ReasonNotLoggedIn
		} else {
			res.Status = adapter.ProbeStatusUnavailable
			res.ReasonCode = adapter.ReasonProbeFailed
		}
		return res, nil
	}
	out, err := runBounded(pctx, a.bin, commandTimeout, "models")
	if err != nil {
		msg := ""
		if ce, ok := err.(*cmdError); ok {
			msg = ce.msg
		}
		if isAuthMessage(msg) {
			res.Status = adapter.ProbeStatusNeedsAuth
			res.ReasonCode = adapter.ReasonNotLoggedIn
		} else {
			res.Status = adapter.ProbeStatusUnavailable
			res.ReasonCode = adapter.ReasonProbeFailed
		}
		return res, nil
	}
	seen := map[string]struct{}{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if idx := strings.IndexByte(line, ' '); idx > 0 {
			line = strings.TrimSpace(line[:idx])
		}
		seen[line] = struct{}{}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		res.Models = append(res.Models, adapter.ModelLabel{ID: id, DisplayName: id})
	}
	res.Available = true
	res.Status = adapter.ProbeStatusAvailable
	res.CapabilitySources = append(res.CapabilitySources, adapter.CapabilitySource{Source: "probe", Capabilities: caps.List()})
	return res, nil
}

type sessionItem struct {
	ID        string
	Title     string
	Summary   string
	Cwd       string
	Model     string
	UpdatedAt int64
	Child     bool
	Messages  []any
}

func parseModelValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		if id := firstString(x, "id", "name", "modelID", "modelId", "model"); id != "" {
			return id
		}
	}
	return ""
}

func parseSessionItem(m map[string]any) (sessionItem, bool) {
	item := sessionItem{
		ID:      firstString(m, "id", "sessionID", "sessionId", "session_id"),
		Title:   firstString(m, "title", "name"),
		Summary: firstString(m, "summary", "preview"),
		Cwd:     firstString(m, "directory", "cwd", "path"),
		Child:   firstPresent(m, "parentID", "parentId", "parent_id"),
	}
	if item.ID == "" {
		return sessionItem{}, false
	}
	if mv, ok := m["model"]; ok {
		item.Model = parseModelValue(mv)
	}
	if item.Model == "" {
		if v, ok := m["modelID"]; ok {
			item.Model = parseModelValue(v)
		}
	}
	if t, ok := m["time"].(map[string]any); ok {
		for _, k := range []string{"updated", "created"} {
			if v, ok := t[k]; ok {
				if ms := normalizeTimeValue(v); ms > 0 {
					item.UpdatedAt = ms
					break
				}
			}
		}
	}
	if item.UpdatedAt == 0 {
		for _, k := range []string{"updatedAt", "updated_at", "updated", "time"} {
			if v, ok := m[k]; ok {
				if ms := normalizeTimeValue(v); ms > 0 {
					item.UpdatedAt = ms
					break
				}
			}
		}
	}
	for _, k := range []string{"messages", "items", "events"} {
		if arr, ok := m[k].([]any); ok {
			item.Messages = arr
			break
		}
	}
	return item, true
}

func extractArray(raw []byte, keys ...string) ([]map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var arr []map[string]any
	if json.Unmarshal(trimmed, &arr) == nil {
		return arr, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	for _, k := range keys {
		v, ok := obj[k]
		if !ok {
			continue
		}
		if arr, ok := v.([]any); ok {
			out := make([]map[string]any, 0, len(arr))
			for _, it := range arr {
				if m, ok := it.(map[string]any); ok {
					out = append(out, m)
				}
			}
			return out, nil
		}
		if inner, ok := v.(map[string]any); ok {
			for _, k2 := range []string{"messages", "items", "events", "data"} {
				if arr2, ok := inner[k2].([]any); ok {
					out := make([]map[string]any, 0, len(arr2))
					for _, it := range arr2 {
						if m, ok := it.(map[string]any); ok {
							out = append(out, m)
						}
					}
					return out, nil
				}
			}
		}
	}
	if arr, ok := obj["data"].([]any); ok {
		out := make([]map[string]any, 0, len(arr))
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out, nil
	}
	return nil, nil
}

func normalizeEvents(sessionID string, rawMessages []any, fallbackTime int64) []adapter.ObservedEvent {
	var events []adapter.ObservedEvent
	add := func(kind, role, text, toolName, approvalStatus string, ts int64) {
		if len(events) >= maxEvents {
			return
		}
		seq := uint64(len(events) + 1)
		event := adapter.ObservedEvent{
			Seq: seq, Kind: kind, Role: role, Text: truncateText(text, maxEventText),
			ToolName: toolName, ApprovalStatus: approvalStatus,
			Cursor: AgentName + ":" + sessionID + ":" + strconv.FormatUint(seq, 10),
		}
		if ts > 0 {
			event.OccurredAt = ts
			event.TimeSource = "source_timestamp"
		} else {
			event.OccurredAtUnknown = true
			event.TimeSource = "unknown"
		}
		events = append(events, event)
	}
	for _, raw := range rawMessages {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role := firstString(m, "role", "type")
		var ts int64
		if t, ok := m["time"].(map[string]any); ok {
			ts = normalizeTimeValue(t["created"])
		}
		if ts == 0 {
			ts = normalizeTimeValue(m["timestamp"])
		}
		if ts == 0 {
			ts = normalizeTimeValue(m["createdAt"])
		}
		partsRaw, hasParts := m["parts"]
		var parts []any
		if hasParts {
			if arr, ok := partsRaw.([]any); ok {
				parts = arr
			}
		}
		if len(parts) > 0 {
			var textBuf strings.Builder
			flushText := func() {
				if textBuf.Len() == 0 {
					return
				}
				if role == "user" {
					add(adapter.ObservedKindMessageUser, "user", textBuf.String(), "", "", ts)
				} else {
					add(adapter.ObservedKindMessageAssistant, "assistant", textBuf.String(), "", "", ts)
				}
				textBuf.Reset()
			}
			for _, pr := range parts {
				pm, ok := pr.(map[string]any)
				if !ok {
					continue
				}
				ptype := firstString(pm, "type")
				switch ptype {
				case "text":
					t := firstString(pm, "text", "content")
					if t != "" {
						if textBuf.Len() > 0 {
							textBuf.WriteString("\n")
						}
						textBuf.WriteString(t)
					}
				case "reasoning":
					flushText()
					t := firstString(pm, "text", "content")
					if t != "" {
						add(adapter.ObservedKindMessageAssistant, "assistant", t, "", "", ts)
					}
				case "tool", "tool-invocation", "tool_use", "tool-call":
					flushText()
					name := firstString(pm, "tool", "name", "toolName")
					state := firstString(pm, "state", "status")
					status := ""
					if st, ok := pm["state"].(map[string]any); ok {
						status = firstString(st, "status")
						if name == "" {
							name = firstString(st, "title")
						}
					}
					if status == "" {
						status = state
					}
					text := name
					if out, ok := pm["output"].(string); ok && out != "" {
						text = name + ": " + out
					}
					if isToolResult(status) {
						add(adapter.ObservedKindToolResult, "tool", text, name, "", ts)
					} else {
						add(adapter.ObservedKindToolCall, "tool", text, name, "", ts)
					}
				case "tool_result", "tool-result":
					flushText()
					add(adapter.ObservedKindToolResult, "tool", firstString(pm, "text", "content"), firstString(pm, "tool", "name", "toolName"), "", ts)
				case "approval":
					flushText()
					add(adapter.ObservedKindApprovalSettled, "system", firstString(pm, "text", "decision"), "", firstString(pm, "decision", "status"), ts)
				}
			}
			flushText()
			continue
		}
		text := ""
		if s, ok := m["text"].(string); ok {
			text = s
		} else if s, ok := m["content"].(string); ok {
			text = s
		}
		if text == "" {
			continue
		}
		if role == "user" {
			add(adapter.ObservedKindMessageUser, "user", text, "", "", ts)
		} else {
			add(adapter.ObservedKindMessageAssistant, "assistant", text, "", "", ts)
		}
	}
	return events
}

func isToolResult(status string) bool {
	switch strings.ToLower(status) {
	case "completed", "complete", "done", "success", "error", "failed", "result":
		return true
	}
	return false
}

func parseExport(raw []byte, sessionID string) (sessionItem, []adapter.ObservedEvent, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return sessionItem{}, nil, domain.Err(domain.CodeAgentProtocolError)
	}
	var obj map[string]any
	var arr []map[string]any
	if json.Unmarshal(trimmed, &arr) == nil {
		msgs := make([]any, 0, len(arr))
		for _, m := range arr {
			msgs = append(msgs, m)
		}
		item := sessionItem{ID: sessionID}
		return item, normalizeEvents(sessionID, msgs, 0), nil
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return sessionItem{}, nil, domain.Err(domain.CodeAgentProtocolError)
	}
	item := sessionItem{ID: sessionID}
	if inner, ok := obj["session"].(map[string]any); ok {
		if parsed, ok := parseSessionItem(inner); ok {
			item = parsed
			if item.ID == "" {
				item.ID = sessionID
			}
		}
	} else if parsed, ok := parseSessionItem(obj); ok {
		item = parsed
		if item.ID == "" {
			item.ID = sessionID
		}
	}
	var rawMsgs []any
	for _, k := range []string{"messages", "items", "events"} {
		if a, ok := obj[k].([]any); ok {
			rawMsgs = a
			break
		}
	}
	if rawMsgs == nil {
		if data, ok := obj["data"].(map[string]any); ok {
			for _, k := range []string{"messages", "items", "events"} {
				if a, ok := data[k].([]any); ok {
					rawMsgs = a
					break
				}
			}
		} else if data, ok := obj["data"].([]any); ok {
			rawMsgs = data
		}
	}
	events := normalizeEvents(item.ID, rawMsgs, item.UpdatedAt)
	return item, events, nil
}

func (a *Adapter) DiscoverObserved(ctx context.Context) ([]adapter.ObservedSession, error) {
	octx, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	raw, err := runBounded(octx, a.bin, commandTimeout, "--standalone", "session", "list", "--format", "json", "--max-count", strconv.Itoa(maxSessions))
	if err != nil {
		msg := ""
		if ce, ok := err.(*cmdError); ok {
			msg = ce.msg
		}
		if isAuthMessage(msg) {
			return nil, domain.Err(domain.CodeAgentUnavailable)
		}
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	arr, perr := extractArray(raw, "sessions", "data", "items")
	if perr != nil {
		return nil, domain.Err(domain.CodeAgentProtocolError)
	}
	out := make([]adapter.ObservedSession, 0, len(arr))
	exportBudget := time.Now().Add(3 * time.Second)
	for _, m := range arr {
		if len(out) >= maxSessions {
			break
		}
		item, ok := parseSessionItem(m)
		if !ok || item.Child {
			continue
		}
		events := normalizeEvents(item.ID, item.Messages, item.UpdatedAt)
		if len(events) == 0 && time.Now().Before(exportBudget) && octx.Err() == nil {
			if expRaw, eerr := runBounded(octx, a.bin, commandTimeout, "--standalone", "session", "export", item.ID); eerr == nil {
				if _, expEvents, perr := parseExport(expRaw, item.ID); perr == nil {
					events = expEvents
				}
			}
		}
		title := item.Title
		summary := item.Summary
		if summary == "" {
			summary = title
		}
		if title == "" {
			title = truncateText(summary, maxTitleText)
		}
		sess := adapter.ObservedSession{
			Adapter: AgentName, NativeSessionID: item.ID, Title: truncateText(title, maxTitleText),
			Summary: truncateText(summary, maxSummaryText), Cwd: item.Cwd, Model: item.Model,
			UpdatedAt: item.UpdatedAt, EventCount: len(events), Cursor: AgentName + ":" + item.ID + ":0",
			ReadOnly: true, Capabilities: []string{}, RestoreSupported: false,
		}
		if len(events) > 0 {
			sess.Cursor = events[len(events)-1].Cursor
		}
		out = append(out, sess)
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
	raw, err := runBounded(octx, a.bin, commandTimeout, "--standalone", "session", "export", id)
	if err != nil {
		msg := ""
		if ce, ok := err.(*cmdError); ok {
			msg = ce.msg
		}
		if isNotFoundMessage(msg) {
			return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeNotFound)
		}
		return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeAgentUnavailable)
	}
	item, events, perr := parseExport(raw, id)
	if perr != nil {
		return adapter.ObservedSessionDetail{}, perr
	}
	if item.ID == "" {
		item.ID = id
	}
	title := item.Title
	if title == "" {
		for _, ev := range events {
			if ev.Kind == adapter.ObservedKindMessageUser && ev.Text != "" {
				title = ev.Text
				break
			}
		}
	}
	summary := item.Summary
	if summary == "" {
		summary = title
	}
	sess := adapter.ObservedSession{
		Adapter: AgentName, NativeSessionID: id, Title: truncateText(title, maxTitleText),
		Summary: truncateText(summary, maxSummaryText), Cwd: item.Cwd, Model: item.Model,
		UpdatedAt: item.UpdatedAt, EventCount: len(events), Cursor: AgentName + ":" + id + ":0",
		ReadOnly: true, Capabilities: []string{}, RestoreSupported: false,
	}
	return adapter.NormalizeObservedSession(sess, events), nil
}

var _ = io.EOF
