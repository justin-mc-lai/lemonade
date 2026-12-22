package claude

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

var _ adapter.TranscriptPageSource = (*Adapter)(nil)

// ReadTranscriptPage reads a bounded window of JSONL lines. It holds only line
// offsets in memory, never the whole session content, and timestamps each
// entry from its own JSONL `timestamp` field rather than file mtime.
func (a *Adapter) ReadTranscriptPage(ctx context.Context, req adapter.TranscriptPageRequest) (adapter.TranscriptPage, error) {
	if strings.TrimSpace(req.NativeSessionID) == "" {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeInvalidPayload)
	}
	path, ok := findSessionFile(req.NativeSessionID)
	if !ok {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeNotFound)
	}
	stat, err := os.Stat(path)
	if err != nil {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeNotFound)
	}
	genInput := req.NativeSessionID + ":" + strconv.FormatInt(stat.Size(), 10) + ":" + strconv.FormatInt(stat.ModTime().UnixNano(), 10)
	sum := sha256.Sum256([]byte(genInput))
	generation := hex.EncodeToString(sum[:8])

	offsets, err := lineOffsets(path)
	if err != nil {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeAgentUnavailable)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	start := len(offsets) - limit
	if req.Cursor != "" {
		curGen, idx, ok := parseClaudeCursor(req.Cursor)
		if !ok || curGen != generation || idx < 0 || idx > len(offsets) {
			return adapter.TranscriptPage{Generation: generation, Reset: true}, nil
		}
		switch req.Direction {
		case "older", "newer", "":
			// The cursor itself is the next stable anchor; both directions
			// start from it and only the cursor producer decides which side.
			start = idx
		default:
			return adapter.TranscriptPage{}, domain.Err(domain.CodeInvalidPayload)
		}
	}
	if start < 0 {
		start = 0
	}
	if start > len(offsets) {
		start = len(offsets)
	}
	end := start + limit
	if end > len(offsets) {
		end = len(offsets)
	}
	page := adapter.TranscriptPage{
		Generation:  generation,
		Entries:     []adapter.ObservedEvent{},
		OlderCursor: claudeCursor(generation, start-limit),
		NewerCursor: claudeCursor(generation, end),
		HasOlder:    start > 0,
		HasNewer:    end < len(offsets),
	}
	f, err := os.Open(path)
	if err != nil {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeAgentUnavailable)
	}
	defer f.Close()
	for i := start; i < end && ctx.Err() == nil; i++ {
		line, err := readLineAt(f, offsets[i])
		if err != nil || len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var m map[string]any
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		events := eventsFromJSONLLine(m, req.NativeSessionID, uint64(i+1))
		page.Entries = append(page.Entries, events...)
		for _, ev := range events {
			page.PageBytes += len(ev.Text)
		}
	}
	return page, nil
}

func eventsFromJSONLLine(m map[string]any, id string, seq uint64) []adapter.ObservedEvent {
	lineTS := normalizeTimeValue(m["timestamp"])
	role := firstString(m, "type", "role")
	var msg map[string]any
	if v, ok := m["message"].(map[string]any); ok {
		msg = v
	}
	if msg != nil {
		if r := firstString(msg, "role"); r != "" {
			role = r
		}
	}
	content := m["content"]
	if msg != nil {
		if c, ok := msg["content"]; ok {
			content = c
		}
	}
	var out []adapter.ObservedEvent
	add := func(kind, r, text, toolName, approval string) {
		ev := adapter.ObservedEvent{
			Seq: seq, Kind: kind, Role: r, Text: truncateText(text, maxEventText),
			ToolName: toolName, ApprovalStatus: approval,
			Cursor: fmt.Sprintf("%s:%s:%d", AgentName, id, seq),
		}
		if lineTS > 0 {
			ev.OccurredAt = lineTS
			ev.TimeSource = "source_timestamp"
		} else {
			ev.OccurredAtUnknown = true
			ev.TimeSource = "unknown"
		}
		out = append(out, ev)
	}
	if pd := firstString(m, "permissionDecision"); pd != "" {
		add(adapter.ObservedKindApprovalSettled, "system", "", "", pd)
	}
	switch role {
	case "user":
		text, _, results := parseContent(content)
		if text != "" {
			add(adapter.ObservedKindMessageUser, "user", text, "", "")
		}
		for _, r := range results {
			add(adapter.ObservedKindToolResult, "tool", r.text, r.name, "")
		}
	case "assistant":
		text, tools, _ := parseContent(content)
		if text != "" {
			add(adapter.ObservedKindMessageAssistant, "assistant", text, "", "")
		}
		for _, tc := range tools {
			add(adapter.ObservedKindToolCall, "tool", tc.text, tc.name, "")
		}
	}
	return out
}

func findSessionFile(id string) (string, bool) {
	for _, path := range listSessionFiles(configDir()) {
		if strings.TrimSuffix(filepathBase(path), ".jsonl") == id {
			return path, true
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		found := false
		for i := 0; i < 50 && sc.Scan(); i++ {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			if firstString(m, "sessionId", "session_id") == id {
				found = true
				break
			}
		}
		_ = f.Close()
		if found {
			return path, true
		}
	}
	return "", false
}

func filepathBase(path string) string {
	if i := strings.LastIndexAny(path, `/\\`); i >= 0 {
		return path[i+1:]
	}
	return path
}

func lineOffsets(path string) ([]int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var offsets []int64
	var off int64
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		offsets = append(offsets, off)
		off += int64(len(sc.Bytes())) + 1
	}
	return offsets, sc.Err()
}

func readLineAt(f *os.File, offset int64) ([]byte, error) {
	if _, err := f.Seek(offset, 0); err != nil {
		return nil, err
	}
	r := bufio.NewReader(f)
	return r.ReadBytes('\n')
}

func claudeCursor(generation string, index int) string {
	if index < 0 {
		index = 0
	}
	return fmt.Sprintf("%s:%s:%d", AgentName, generation, index)
}

func parseClaudeCursor(cursor string) (string, int, bool) {
	parts := strings.Split(cursor, ":")
	if len(parts) != 3 || parts[0] != AgentName {
		return "", 0, false
	}
	idx, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", 0, false
	}
	return parts[1], idx, true
}
