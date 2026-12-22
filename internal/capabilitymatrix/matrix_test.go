package capabilitymatrix_test

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/adapters/acp"
	"github.com/lemonade-app/lemonade/adapters/claude"
	"github.com/lemonade-app/lemonade/adapters/clipty"
	"github.com/lemonade-app/lemonade/adapters/codex"
	"github.com/lemonade-app/lemonade/adapters/opencode"
	"github.com/lemonade-app/lemonade/internal/adapter"
)

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	as, bs := sortedCopy(a), sortedCopy(b)
	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}

// validateDriverAgainstMatrix is the structural consistency check. Any
// capability declared by a Driver that is absent from the matrix (or vice
// versa) is a drift failure.
func validateDriverAgainstMatrix(row adapter.CapabilityMatrixDriver, desc adapter.DriverDescriptor) error {
	if row.DriverID != desc.DriverID {
		return fmt.Errorf("driver_id mismatch: matrix=%q descriptor=%q", row.DriverID, desc.DriverID)
	}
	if row.AgentName != desc.AgentName {
		return fmt.Errorf("agent_name mismatch for %s", desc.DriverID)
	}
	if row.ControlMode != string(desc.ControlMode) {
		return fmt.Errorf("control_mode mismatch for %s", desc.DriverID)
	}
	if row.Degraded != desc.Degraded || row.TestOnly != desc.TestOnly {
		return fmt.Errorf("degraded/test_only mismatch for %s", desc.DriverID)
	}
	declared := make([]string, 0, len(row.Capabilities))
	seen := map[string]bool{}
	for _, c := range row.Capabilities {
		if c.ID == "" {
			return fmt.Errorf("empty capability id in %s", desc.DriverID)
		}
		if seen[c.ID] {
			return fmt.Errorf("duplicate capability %q in %s", c.ID, desc.DriverID)
		}
		seen[c.ID] = true
		if c.Status != "verified" && c.Status != "declared" {
			return fmt.Errorf("invalid capability status %q for %s/%s", c.Status, desc.DriverID, c.ID)
		}
		if c.Source == "" || len(c.ProbeSources) == 0 || len(c.ConsistencyTests) == 0 || c.Versions == "" || c.Degradation == "" {
			return fmt.Errorf("incomplete matrix row for %s/%s", desc.DriverID, c.ID)
		}
		declared = append(declared, c.ID)
	}
	for _, u := range row.UnverifiedCapability {
		if seen[u.ID] {
			return fmt.Errorf("capability %q is both declared and unverified in %s", u.ID, desc.DriverID)
		}
		if u.Reason == "" {
			return fmt.Errorf("unverified capability %q in %s missing reason", u.ID, desc.DriverID)
		}
	}
	if !equalStringSets(declared, desc.StaticCapabilityIDs) {
		return fmt.Errorf("matrix/descriptor capability drift for %s: matrix=%v descriptor=%v", desc.DriverID, sortedCopy(declared), sortedCopy(desc.StaticCapabilityIDs))
	}
	if !equalStringSets(desc.StaticCapabilityIDs, desc.StaticCapabilities.List()) {
		return fmt.Errorf("descriptor ids/capabilities drift for %s", desc.DriverID)
	}
	return nil
}

func buildDrivers() map[string]adapter.Driver {
	fk := adapter.NewFake()
	return map[string]adapter.Driver{
		adapter.DriverIDCodex:    codex.New("codex"),
		adapter.DriverIDClaude:   claude.New("claude"),
		adapter.DriverIDOpenCode: opencode.New("opencode"),
		adapter.DriverIDACP:      acp.New("acp-agent"),
		adapter.DriverIDCLIPTY:   clipty.New("sh"),
		adapter.DriverIDFake:     fk,
	}
}

func TestCapabilityMatrixConsistencyAndDrift(t *testing.T) {
	matrix, err := adapter.ParseCapabilityMatrix()
	if err != nil {
		t.Fatalf("parse matrix: %v", err)
	}
	if matrix.SchemaVersion != 1 {
		t.Fatalf("schema_version=%d", matrix.SchemaVersion)
	}
	drivers := buildDrivers()
	if len(matrix.Drivers) != len(drivers) {
		t.Fatalf("matrix drivers=%d adapters=%d", len(matrix.Drivers), len(drivers))
	}
	for _, row := range matrix.Drivers {
		drv, ok := drivers[row.DriverID]
		if !ok {
			t.Fatalf("matrix driver %q has no adapter", row.DriverID)
		}
		if err := validateDriverAgainstMatrix(row, drv.Descriptor()); err != nil {
			t.Fatalf("driver %s: %v", row.DriverID, err)
		}
	}
	prod := adapter.ProductionDrivers()
	for _, id := range prod {
		if id == adapter.DriverIDFake {
			t.Fatalf("fake must not be a production driver")
		}
		row, ok := matrix.DriverByID(id)
		if !ok {
			t.Fatalf("production driver %q missing from matrix", id)
		}
		if row.TestOnly || (row.Degraded && id != adapter.DriverIDCLIPTY) {
			t.Fatalf("production driver %q has invalid flags: %+v", id, row)
		}
	}
	fakeRow, ok := matrix.DriverByID(adapter.DriverIDFake)
	if !ok || !fakeRow.TestOnly {
		t.Fatalf("fake matrix row must be test_only")
	}
	// Injected capability outside the matrix must fail validation.
	row, _ := matrix.DriverByID(adapter.DriverIDCodex)
	injected := row
	injected.Capabilities = append(append([]adapter.CapabilityMatrixCapability(nil), row.Capabilities...), adapter.CapabilityMatrixCapability{
		ID: "stream.live", Status: "verified", Source: "injected", ProbeSources: []string{"x"},
		ConsistencyTests: []string{"x"}, Versions: "test", Degradation: "none",
	})
	if err := validateDriverAgainstMatrix(injected, drivers[adapter.DriverIDCodex].Descriptor()); err == nil {
		t.Fatalf("injected capability outside manifest must be rejected")
	}
}

func TestProductionDriversKeepReadOnlyHonesty(t *testing.T) {
	matrix, err := adapter.ParseCapabilityMatrix()
	if err != nil {
		t.Fatalf("parse matrix: %v", err)
	}
	for _, row := range matrix.Drivers {
		if !row.TestOnly && row.Protocol == "" {
			t.Fatalf("driver %s missing protocol", row.DriverID)
		}
	}
	// A Driver only advertises takeover after an official path is verified.
	for _, row := range matrix.Drivers {
		for _, c := range row.Capabilities {
			if c.ID != adapter.CapTakeover {
				continue
			}
			if row.DriverID != adapter.DriverIDCodex ||
				!strings.Contains(c.Source, "thread/resume") ||
				!strings.Contains(strings.Join(c.ConsistencyTests, ","), "TestSessionTakeoverLifecycle") {
				t.Fatalf("driver %s declares unverified session.takeover: %+v", row.DriverID, c)
			}
		}
	}
}

func TestDesignDocMatrixTableMatchesEmbeddedMatrix(t *testing.T) {
	matrix, err := adapter.ParseCapabilityMatrix()
	if err != nil {
		t.Fatalf("parse matrix: %v", err)
	}
	raw, err := os.ReadFile("../../openspec/changes/ade-agent-hosting/design.md")
	if err != nil {
		t.Fatalf("read design.md: %v", err)
	}
	text := string(raw)
	const begin, end = "<!-- capability-matrix:begin -->", "<!-- capability-matrix:end -->"
	start := strings.Index(text, begin)
	stop := strings.Index(text, end)
	if start < 0 || stop < 0 || stop < start {
		t.Fatalf("design.md missing capability matrix markers")
	}
	got := strings.TrimSpace(text[start+len(begin) : stop])
	var wantLines []string
	wantLines = append(wantLines,
		"| driver_id | control_mode | degraded | static capabilities |",
		"| --- | --- | --- | --- |",
	)
	for _, d := range matrix.Drivers {
		caps := make([]string, 0, len(d.Capabilities))
		for _, c := range d.Capabilities {
			caps = append(caps, c.ID)
		}
		sort.Strings(caps)
		wantLines = append(wantLines, fmt.Sprintf("| %s | %s | %t | %s |",
			d.DriverID, d.ControlMode, d.Degraded, strings.Join(caps, ", ")))
	}
	want := strings.Join(wantLines, "\n")
	if strings.TrimSpace(got) != want {
		t.Fatalf("design.md capability table drift:\n--- design.md ---\n%s\n--- matrix ---\n%s", got, want)
	}
}
