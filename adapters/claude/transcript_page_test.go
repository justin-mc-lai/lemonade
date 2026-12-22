package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
)

func TestTranscriptPageLongSessionLatestAndLineTimestamp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	projects := filepath.Join(dir, "projects", "demo")
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(projects, "long.jsonl")
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var b strings.Builder
	for i := 1; i <= 5000; i++ {
		ts := base.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
		fmt.Fprintf(&b, `{"type":"user","sessionId":"long","timestamp":%q,"message":{"role":"user","content":[{"type":"text","text":"message-%d"}]}}`+"\n", ts, i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	mtime := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}

	ad := New("claude")
	first, err := ad.ReadTranscriptPage(context.Background(), adapter.TranscriptPageRequest{
		NativeSessionID: "long", Limit: 50, Direction: "newer",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Entries) != 50 {
		t.Fatalf("first page entries=%d", len(first.Entries))
	}
	last := first.Entries[len(first.Entries)-1]
	if last.Text != "message-5000" {
		t.Fatalf("latest message=%q", last.Text)
	}
	wantTS := base.Add(5000 * time.Second).UnixMilli()
	if last.OccurredAt != wantTS || last.TimeSource != "source_timestamp" || last.OccurredAtUnknown {
		t.Fatalf("timestamp=%d source=%q unknown=%v want=%d", last.OccurredAt, last.TimeSource, last.OccurredAtUnknown, wantTS)
	}
	if last.OccurredAt == mtime.UnixMilli() {
		t.Fatal("event timestamp must not come from file mtime")
	}
	if !first.HasOlder || first.HasNewer {
		t.Fatalf("first page flags older=%v newer=%v", first.HasOlder, first.HasNewer)
	}

	seen := map[string]bool{}
	for _, e := range first.Entries {
		seen[e.Text] = true
	}
	older, err := ad.ReadTranscriptPage(context.Background(), adapter.TranscriptPageRequest{
		NativeSessionID: "long", Limit: 50, Direction: "older", Cursor: first.OlderCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(older.Entries) != 50 || older.Entries[len(older.Entries)-1].Text != "message-4950" {
		t.Fatalf("older page last=%q len=%d", older.Entries[len(older.Entries)-1].Text, len(older.Entries))
	}
	for _, e := range older.Entries {
		if seen[e.Text] {
			t.Fatalf("duplicate entry across pages: %s", e.Text)
		}
	}

	// The read-only discovery window must also show the newest line, not the
	// first 2000 lines of the file.
	detail, err := ad.ReadObserved(context.Background(), "long")
	if err != nil {
		t.Fatal(err)
	}
	latest := detail.Events[len(detail.Events)-1]
	if latest.Text != "message-5000" || latest.OccurredAt != wantTS {
		t.Fatalf("observed latest=%+v", latest)
	}
}

func TestTranscriptPageCursorReset(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	projects := filepath.Join(dir, "projects", "demo")
	_ = os.MkdirAll(projects, 0o700)
	path := filepath.Join(projects, "s.jsonl")
	content := `{"type":"user","sessionId":"s","timestamp":"2026-02-02T10:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	ad := New("claude")
	first, err := ad.ReadTranscriptPage(context.Background(), adapter.TranscriptPageRequest{NativeSessionID: "s", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	// A different generation must reset instead of silently mixing pages.
	if err := os.WriteFile(path, []byte(content+content), 0o600); err != nil {
		t.Fatal(err)
	}
	next, err := ad.ReadTranscriptPage(context.Background(), adapter.TranscriptPageRequest{
		NativeSessionID: "s", Limit: 10, Direction: "older", Cursor: first.OlderCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !next.Reset || len(next.Entries) != 0 {
		t.Fatalf("generation change should reset: %+v", next)
	}
}
