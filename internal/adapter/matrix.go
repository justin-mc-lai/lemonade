package adapter

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed capability_matrix.json
var capabilityMatrixJSON []byte

// CapabilityMatrixCapability is one declared capability row in the
// machine-readable Driver capability matrix.
type CapabilityMatrixCapability struct {
	ID               string   `json:"id"`
	Status           string   `json:"status"`
	Source           string   `json:"source"`
	ProbeSources     []string `json:"probe_sources"`
	ConsistencyTests []string `json:"consistency_tests"`
	Versions         string   `json:"versions"`
	Degradation      string   `json:"degradation"`
	Conditional      bool     `json:"conditional"`
}

// CapabilityMatrixUnverified records a protocol capability that is known but
// not yet verified end-to-end by this Driver.
type CapabilityMatrixUnverified struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// CapabilityMatrixDriver is one Driver row in the capability matrix.
type CapabilityMatrixDriver struct {
	DriverID             string                       `json:"driver_id"`
	AgentName            string                       `json:"agent_name"`
	Protocol             string                       `json:"protocol"`
	ProtocolVersions     []string                     `json:"protocol_versions"`
	ControlMode          string                       `json:"control_mode"`
	Degraded             bool                         `json:"degraded"`
	TestOnly             bool                         `json:"test_only"`
	ProbeMethod          string                       `json:"probe_method"`
	Degradation          string                       `json:"degradation"`
	Capabilities         []CapabilityMatrixCapability `json:"capabilities"`
	UnverifiedCapability []CapabilityMatrixUnverified `json:"unverified_capabilities"`
}

// CapabilityMatrix is the parsed machine-readable matrix.
type CapabilityMatrix struct {
	SchemaVersion int                      `json:"schema_version"`
	Drivers       []CapabilityMatrixDriver `json:"drivers"`
}

// ParseCapabilityMatrix parses the embedded matrix.
func ParseCapabilityMatrix() (CapabilityMatrix, error) {
	var m CapabilityMatrix
	if err := json.Unmarshal(capabilityMatrixJSON, &m); err != nil {
		return CapabilityMatrix{}, fmt.Errorf("parse capability matrix: %w", err)
	}
	return m, nil
}

// DriverByID returns the matrix row for a Driver ID.
func (m CapabilityMatrix) DriverByID(driverID string) (CapabilityMatrixDriver, bool) {
	for _, d := range m.Drivers {
		if d.DriverID == driverID {
			return d, true
		}
	}
	return CapabilityMatrixDriver{}, false
}
