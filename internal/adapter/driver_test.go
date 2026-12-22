package adapter_test

import (
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/adapter"
)

func TestCapabilitiesIntersectNarrowsOnly(t *testing.T) {
	full := adapter.Capabilities{
		SessionStart: true, SendPrompt: true, Pause: true, Resume: true, Stop: true,
		Interrupt: true, ApprovalInterception: true, HistoryDiscovery: true,
		TranscriptRead: true, LiveStream: true, Takeover: true, ModelSelect: true,
		PermissionSelect: true, TerminalOutput: true, TerminalInput: true,
		Fork: true, Checkpoint: true, Probe: true,
	}
	probe := adapter.Capabilities{
		SessionStart: true, SendPrompt: true, HistoryDiscovery: true, TranscriptRead: true, Probe: true,
	}
	negotiated := adapter.Capabilities{
		SessionStart: true, SendPrompt: true, HistoryDiscovery: true, Probe: true,
	}
	got := full.Intersect(probe).Intersect(negotiated)
	want := []string{
		adapter.CapSessionStart, adapter.CapSessionSendPrompt,
		adapter.CapHistoryDiscovery, adapter.CapProbe,
	}
	if strings.Join(got.List(), ",") != strings.Join(want, ",") {
		t.Fatalf("narrowed caps=%v want=%v", got.List(), want)
	}
	empty := got.Intersect(adapter.Capabilities{})
	if !empty.IsZero() {
		t.Fatalf("empty intersection must be zero, got %v", empty.List())
	}
}

func TestResolveCapabilitiesProvenance(t *testing.T) {
	desc := adapter.DriverDescriptor{
		DriverID: "driver-x", AgentName: "agent-x", ControlMode: adapter.ControlBridge,
		StaticCapabilities: adapter.Capabilities{SessionStart: true, SendPrompt: true, Probe: true},
		Restrictions:       []string{"r1"},
	}
	probe := adapter.Capabilities{SessionStart: true, Probe: true}
	negotiated := adapter.Capabilities{SessionStart: true, SendPrompt: true, Probe: true}
	resolved := adapter.ResolveCapabilities(desc, &probe, &negotiated)
	if strings.Join(resolved.Effective.List(), ",") != adapter.CapSessionStart+","+adapter.CapProbe {
		t.Fatalf("effective=%v", resolved.Effective.List())
	}
	if len(resolved.Sources) != 3 || resolved.Sources[0].Source != "manifest" ||
		resolved.Sources[1].Source != "probe" || resolved.Sources[2].Source != "session_negotiation" {
		t.Fatalf("sources=%+v", resolved.Sources)
	}
	empty := adapter.Capabilities{}
	failedProbe := adapter.ResolveCapabilities(desc, &empty, nil)
	if !failedProbe.Effective.IsZero() {
		t.Fatalf("failed probe must narrow to zero, got %v", failedProbe.Effective.List())
	}
	noProbe := adapter.ResolveCapabilities(desc, nil, nil)
	if strings.Join(noProbe.Effective.List(), ",") != strings.Join(desc.StaticCapabilities.List(), ",") {
		t.Fatalf("nil probe should preserve manifest: %v", noProbe.Effective.List())
	}
}

func TestSupportsNewCommandMappings(t *testing.T) {
	caps := adapter.Capabilities{
		SessionStart: true, SendPrompt: true, Pause: true, Resume: true, Stop: true,
		Interrupt: true, ApprovalInterception: true, TranscriptRead: true,
		Takeover: true, ModelSelect: true, PermissionSelect: true,
		TerminalOutput: true, TerminalInput: true,
	}
	for _, cmd := range []string{
		"session.start", "session.send_prompt", "session.pause", "session.resume", "session.stop",
		"session.interrupt", "approval.resolve", "transcript.read", "session.takeover",
		"session.set_model", "session.model.select", "session.set_permission_mode",
		"session.permission.select", "terminal.output", "terminal.input",
	} {
		if !caps.Supports(cmd) {
			t.Fatalf("expected support for %s", cmd)
		}
	}
	if caps.Supports("fork") || caps.Supports("checkpoint") || caps.Supports("session.restore") || caps.Supports("unknown") {
		t.Fatalf("unexpected capability support: %+v", caps)
	}
}

func TestProductionDriversExcludeFakeAndAreDeduplicated(t *testing.T) {
	ids := adapter.ProductionDrivers()
	seen := map[string]bool{}
	for _, id := range ids {
		if id == adapter.DriverIDFake || id == adapter.NameFake {
			t.Fatalf("fake must never be a production driver: %v", ids)
		}
		if seen[id] {
			t.Fatalf("duplicate production driver %q", id)
		}
		seen[id] = true
	}
	for _, want := range []string{
		adapter.DriverIDCodex, adapter.DriverIDClaude, adapter.DriverIDOpenCode,
		adapter.DriverIDACP, adapter.DriverIDCLIPTY,
	} {
		if !seen[want] {
			t.Fatalf("missing production driver %q in %v", want, ids)
		}
	}
	fake := adapter.NewFake()
	if desc := fake.Descriptor(); !desc.TestOnly || desc.DriverID != adapter.DriverIDFake {
		t.Fatalf("fake descriptor=%+v", desc)
	}
}
