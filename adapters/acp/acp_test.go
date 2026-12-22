package acp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

var (
	buildOnce sync.Once
	fakeBin   string
	buildErr  error
)

func testBin(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "lemonade-fake-acp-")
		if err != nil {
			buildErr = err
			return
		}
		fakeBin = filepath.Join(dir, "fake-acp")
		cmd := exec.Command("go", "build", "-o", fakeBin, "./tests/fakecli/acp")
		cmd.Dir = filepath.Join("..", "..")
		if _, err := cmd.CombinedOutput(); err != nil {
			buildErr = err
		}
	})
	if buildErr != nil {
		t.Fatalf("build fake acp: %v", buildErr)
	}
	return fakeBin
}

func hasCap(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func isCode(err error, code string) bool {
	de, ok := domain.AsError(err)
	return ok && de.Code == code
}

func TestProbeNegotiationAndUnnegotiatedExtensions(t *testing.T) {
	bin := testBin(t)
	ad := New(bin)
	res, err := ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != adapter.ProbeStatusAvailable || !res.Available || !res.Installed {
		t.Fatalf("probe=%+v", res)
	}
	if res.Version != "1.0.0-fake" || res.ControlMode != string(adapter.ControlBridge) || res.Degraded {
		t.Fatalf("meta=%+v", res)
	}
	if !hasCap(res.Capabilities, adapter.CapHistoryDiscovery) || !hasCap(res.Capabilities, adapter.CapProbe) {
		t.Fatalf("caps=%v", res.Capabilities)
	}
	for _, forbidden := range []string{adapter.CapFork, adapter.CapTakeover, adapter.CapSessionStart, adapter.CapTranscriptRead} {
		if hasCap(res.Capabilities, forbidden) {
			t.Fatalf("unnegotiated capability %s declared: %v", forbidden, res.Capabilities)
		}
	}
	if len(res.CapabilitySources) < 2 || res.CapabilitySources[0].Source != "manifest" {
		t.Fatalf("sources=%+v", res.CapabilitySources)
	}

	// Agent advertises fork outside lemonade's verified whitelist. It must be
	// ignored, not inferred as a capability.
	t.Setenv("FAKE_ACP_ADVERTISE_FORK", "1")
	res, err = ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if hasCap(res.Capabilities, adapter.CapFork) {
		t.Fatalf("fork must not be inferred from unverified extension: %v", res.Capabilities)
	}

	// No session/list negotiation narrows history discovery away.
	t.Setenv("FAKE_ACP_ADVERTISE_FORK", "")
	t.Setenv("FAKE_ACP_NO_LIST", "1")
	res, err = ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if hasCap(res.Capabilities, adapter.CapHistoryDiscovery) {
		t.Fatalf("history.discover must be omitted without list negotiation: %v", res.Capabilities)
	}
	if len(res.Capabilities) != 1 || res.Capabilities[0] != adapter.CapProbe {
		t.Fatalf("caps=%v", res.Capabilities)
	}

	t.Setenv("FAKE_ACP_NO_LIST", "")
	negotiated, err := ad.NegotiateCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	if !negotiated.HistoryDiscovery || !negotiated.Probe || negotiated.Fork || negotiated.Takeover {
		t.Fatalf("negotiated=%v", negotiated.List())
	}
}

func TestProbeFailureStatesAndSecretBoundary(t *testing.T) {
	bin := testBin(t)
	secret := "acp-secret-sentinel-789"
	t.Setenv("FAKE_ACP_SECRET", secret)
	ad := New(bin)

	t.Setenv("FAKE_ACP_AUTH_FAIL", "1")
	res, err := ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNeedsAuth || res.ReasonCode != adapter.ReasonNotLoggedIn {
		t.Fatalf("auth=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_ACP_AUTH_FAIL", "")

	t.Setenv("FAKE_ACP_HANDSHAKE_FAIL", "boom")
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusUnavailable || res.ReasonCode != adapter.ReasonProbeFailed {
		t.Fatalf("fail=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_ACP_HANDSHAKE_FAIL", "")

	missing := New(filepath.Join(t.TempDir(), "missing-acp"))
	res, err = missing.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNotInstalled || res.ReasonCode != adapter.ReasonNotInstalled || res.Installed {
		t.Fatalf("missing=%+v err=%v", res, err)
	}

	res, err = ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("probe leaked secret: %s", raw)
	}
}

func TestStructuredControlRefused(t *testing.T) {
	ad := New("acp-agent")
	if _, err := ad.StartSession(context.Background(), "s", nil); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("start err=%v", err)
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
	if err := ad.Stop(context.Background(), "s"); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("stop err=%v", err)
	}
}
