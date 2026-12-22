package adapter

// ControlMode describes how lemonade is allowed to talk to a Driver.
type ControlMode string

const (
	ControlManaged     ControlMode = "managed"
	ControlBridge      ControlMode = "bridge"
	ControlReadOnly    ControlMode = "read_only"
	ControlPTYDegraded ControlMode = "pty_degraded"
)

const (
	DriverIDClaude   = "claude-stream-json"
	DriverIDOpenCode = "opencode-acp"
	DriverIDCodex    = "codex-app-server"
	DriverIDACP      = "acp"
	DriverIDCLIPTY   = "cli-pty"
	DriverIDFake     = "fake"
)

// DriverDescriptor is the static manifest of a Driver. It never contains
// credentials, paths or account state.
type DriverDescriptor struct {
	DriverID            string       `json:"driver_id"`
	AgentName           string       `json:"agent_name"`
	Protocol            string       `json:"protocol"`
	ProtocolVersions    []string     `json:"protocol_versions,omitempty"`
	StaticCapabilities  Capabilities `json:"-"`
	StaticCapabilityIDs []string     `json:"static_capabilities"`
	SupportedEntryKinds []string     `json:"supported_entry_kinds,omitempty"`
	ProbeMethod         string       `json:"probe_method,omitempty"`
	ControlMode         ControlMode  `json:"control_mode"`
	Degraded            bool         `json:"degraded"`
	Restrictions        []string     `json:"restrictions,omitempty"`
	Degradation         string       `json:"degradation,omitempty"`
	TestOnly            bool         `json:"test_only,omitempty"`
}

// Driver is the unified port implemented by every production adapter. The
// runtime routes commands by effective Capabilities, never by AgentName.
type Driver interface {
	Adapter
	Descriptor() DriverDescriptor
}

// SessionNegotiator is implemented when a Driver can narrow its capability set
// through an official protocol handshake with the running Agent process.
type SessionNegotiator interface {
	NegotiateCapabilities() (Capabilities, error)
}

// CapabilitySource keeps the provenance of each capability layer so callers
// and diagnostics can explain why a capability is absent.
type CapabilitySource struct {
	Source       string   `json:"source"`
	Capabilities []string `json:"capabilities"`
}

// ResolvedCapabilities is the immutable effective capability view of a Driver
// session. Effective = static manifest ∩ probe ∩ session negotiation.
type ResolvedCapabilities struct {
	DriverID     string
	ControlMode  ControlMode
	Degraded     bool
	Restrictions []string
	Effective    Capabilities
	Sources      []CapabilitySource
}

// ResolveCapabilities intersects the manifest with the probe and session
// negotiation layers. A nil layer is treated as "no claim beyond the
// manifest" only when the Driver does not offer that layer; callers pass an
// explicit empty set to represent a failed or unavailable layer.
func ResolveCapabilities(desc DriverDescriptor, probe *Capabilities, negotiated *Capabilities) ResolvedCapabilities {
	effective := desc.StaticCapabilities
	sources := []CapabilitySource{{Source: "manifest", Capabilities: effective.List()}}
	if probe != nil {
		effective = effective.Intersect(*probe)
		sources = append(sources, CapabilitySource{Source: "probe", Capabilities: probe.List()})
	}
	if negotiated != nil {
		effective = effective.Intersect(*negotiated)
		sources = append(sources, CapabilitySource{Source: "session_negotiation", Capabilities: negotiated.List()})
	}
	return ResolvedCapabilities{
		DriverID:     desc.DriverID,
		ControlMode:  desc.ControlMode,
		Degraded:     desc.Degraded,
		Restrictions: append([]string(nil), desc.Restrictions...),
		Effective:    effective,
		Sources:      sources,
	}
}

// ProductionDrivers returns the driver IDs that may appear in production
// discovery. Test-only drivers such as fake are excluded by construction.
func ProductionDrivers() []string {
	return []string{DriverIDCodex, DriverIDClaude, DriverIDOpenCode, DriverIDACP, DriverIDCLIPTY}
}
