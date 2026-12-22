package clipty

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

func isCode(err error, code string) bool {
	de, ok := domain.AsError(err)
	return ok && de.Code == code
}

func waitContains(t *testing.T, ad *Adapter, sessionID, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		out, err := ad.TerminalOutput(sessionID)
		if err == nil && strings.Contains(out, want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	out, _ := ad.TerminalOutput(sessionID)
	t.Fatalf("terminal output never contained %q, got %q", want, out)
}

func TestDegradedCapabilityBoundaryAndLifecycle(t *testing.T) {
	ad := New("/bin/sh", "-c", "printf 'ready\\n'; cat")
	desc := ad.Descriptor()
	if desc.DriverID != adapter.DriverIDCLIPTY || desc.ControlMode != adapter.ControlPTYDegraded || !desc.Degraded {
		t.Fatalf("descriptor=%+v", desc)
	}
	joined := strings.Join(desc.Restrictions, ",")
	for _, want := range []string{"pty_degraded", "no_structured_transcript", "no_approval_interception", "no_takeover"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing restriction %q in %v", want, desc.Restrictions)
		}
	}
	caps := ad.Capabilities()
	if !caps.SessionStart || !caps.Stop || !caps.TerminalOutput || !caps.TerminalInput || !caps.Probe {
		t.Fatalf("required terminal caps missing: %+v", caps)
	}
	for name, on := range map[string]bool{
		"session.send_prompt": caps.SendPrompt, "session.pause": caps.Pause,
		"session.resume": caps.Resume, "session.interrupt": caps.Interrupt,
		"approval.intercept": caps.ApprovalInterception, "history.discover": caps.HistoryDiscovery,
		"transcript.read": caps.TranscriptRead, "stream.live": caps.LiveStream,
		"session.takeover": caps.Takeover, "fork": caps.Fork, "checkpoint": caps.Checkpoint,
		"session.model.select": caps.ModelSelect, "session.permission.select": caps.PermissionSelect,
	} {
		if on {
			t.Fatalf("degraded PTY driver must not declare %s", name)
		}
	}

	if _, err := ad.SendPrompt(context.Background(), adapter.PromptRequest{SessionID: "s"}); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("send err=%v", err)
	}
	if err := ad.Pause(context.Background(), "s"); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("pause err=%v", err)
	}
	if err := ad.Resume(context.Background(), "s", false); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("resume err=%v", err)
	}
	if _, err := ad.TerminalOutput("missing"); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("missing output err=%v", err)
	}
	if err := ad.SendTerminalInput("missing", "x"); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("missing input err=%v", err)
	}

	res, err := ad.StartSession(context.Background(), "pty-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.NativeSessionRef != "pty:pty-1" || !res.Capabilities.TerminalOutput || res.Capabilities.TranscriptRead {
		t.Fatalf("start=%+v", res)
	}
	waitContains(t, ad, "pty-1", "ready")
	if err := ad.SendTerminalInput("pty-1", "ping\n"); err != nil {
		t.Fatal(err)
	}
	waitContains(t, ad, "pty-1", "ping")
	if err := ad.Stop(context.Background(), "pty-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ad.TerminalOutput("pty-1"); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("stopped session should be gone, err=%v", err)
	}
	// Stop is idempotent for an already-stopped session.
	if err := ad.Stop(context.Background(), "pty-1"); err != nil {
		t.Fatalf("second stop err=%v", err)
	}
}

func TestProbeAvailability(t *testing.T) {
	ad := New("/bin/sh")
	res, err := ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != adapter.ProbeStatusAvailable || !res.Installed || !res.Degraded {
		t.Fatalf("probe=%+v", res)
	}
	missing := New(filepath.Join(t.TempDir(), "missing-pty"))
	res, err = missing.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNotInstalled || res.ReasonCode != adapter.ReasonNotInstalled {
		t.Fatalf("missing=%+v err=%v", res, err)
	}
}
