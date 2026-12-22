package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	AgentName    = "acp"
	AgentVersion = "1.0.0"

	probeTimeout = 8 * time.Second
	maxLineBytes = 4 * 1024 * 1024
)

// Adapter is the generic ACP stdio Driver. It never reads or writes the
// Agent's private storage; every capability comes from the official ACP
// initialize negotiation intersected with lemonade's verified whitelist.
type Adapter struct {
	bin  string
	args []string
}

var (
	_ adapter.Adapter           = (*Adapter)(nil)
	_ adapter.Driver            = (*Adapter)(nil)
	_ adapter.AgentProber       = (*Adapter)(nil)
	_ adapter.SessionNegotiator = (*Adapter)(nil)
)

func New(bin string, args ...string) *Adapter {
	if bin == "" {
		bin = "acp-agent"
	}
	return &Adapter{bin: bin, args: append([]string(nil), args...)}
}

func (a *Adapter) Name() string    { return AgentName }
func (a *Adapter) Version() string { return AgentVersion }

// whitelistCapabilities is the set of ACP capabilities lemonade knows how to
// interpret and may expose once both negotiated and consistency-tested. The
// current P1 implementation only verifies discovery/negotiation, so the static
// manifest stays at the read-only subset.
func (a *Adapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{HistoryDiscovery: true, Probe: true}
}

func (a *Adapter) Descriptor() adapter.DriverDescriptor {
	caps := a.Capabilities()
	return adapter.DriverDescriptor{
		DriverID: adapter.DriverIDACP, AgentName: AgentName,
		Protocol: "acp", ProtocolVersions: []string{"1"},
		StaticCapabilities: caps, StaticCapabilityIDs: caps.List(),
		SupportedEntryKinds: []string{
			adapter.ObservedKindMessageUser, adapter.ObservedKindMessageAssistant,
			adapter.ObservedKindToolCall, adapter.ObservedKindToolResult,
			adapter.ObservedKindApprovalSettled,
		},
		ProbeMethod:  "acp.initialize+acp.session/list",
		ControlMode:  adapter.ControlBridge,
		Restrictions: []string{"negotiated_whitelist", "generic_acp_read_only_until_verified"},
		Degradation:  "unavailable_when_protocol_unsupported",
	}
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

type initResult struct {
	ProtocolVersion   int      `json:"protocolVersion"`
	LoadSession       bool     `json:"loadSession"`
	ListSessions      bool     `json:"list"`
	Resume            bool     `json:"resume"`
	Fork              bool     `json:"fork"`
	Close             bool     `json:"close"`
	PromptAvailable   bool     `json:"promptAvailable"`
	AgentName         string   `json:"agentName"`
	AgentVersion      string   `json:"agentVersion"`
	RawCapabilityKeys []string `json:"-"`
}

type initializeEnvelope struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession         *bool                      `json:"loadSession"`
		PromptCapabilities  map[string]json.RawMessage `json:"promptCapabilities"`
		SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
	} `json:"agentCapabilities"`
	AgentInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
}

func parseInitialize(raw []byte) (initResult, error) {
	var env initializeEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return initResult{}, domain.Err(domain.CodeAgentProtocolError)
	}
	out := initResult{
		ProtocolVersion: env.ProtocolVersion,
		LoadSession:     env.AgentCapabilities.LoadSession != nil && *env.AgentCapabilities.LoadSession,
		ListSessions:    hasRaw(env.AgentCapabilities.SessionCapabilities, "list"),
		Resume:          hasRaw(env.AgentCapabilities.SessionCapabilities, "resume"),
		Fork:            hasRaw(env.AgentCapabilities.SessionCapabilities, "fork"),
		Close:           hasRaw(env.AgentCapabilities.SessionCapabilities, "close"),
		PromptAvailable: env.AgentCapabilities.PromptCapabilities != nil,
		AgentName:       env.AgentInfo.Name,
		AgentVersion:    env.AgentInfo.Version,
	}
	return out, nil
}

func hasRaw(m map[string]json.RawMessage, key string) bool {
	if m == nil {
		return false
	}
	_, ok := m[key]
	return ok
}

// negotiatedCapabilities computes the intersection of the verified whitelist
// and what the Agent actually advertised in initialize. Unknown extension keys
// are ignored and never inferred as capabilities.
func negotiatedCapabilities(init initResult) adapter.Capabilities {
	caps := adapter.Capabilities{Probe: true}
	if init.ListSessions {
		caps.HistoryDiscovery = true
	}
	return caps
}

type handshake struct {
	init   initResult
	models []adapter.ModelLabel
}

func runHandshake(ctx context.Context, bin string, args []string) (handshake, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return handshake{}, domain.Err(domain.CodeAgentUnavailable)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return handshake{}, domain.Err(domain.CodeAgentUnavailable)
	}
	errBuf := &limitedWriter{limit: 4096}
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return handshake{}, domain.Err(domain.CodeAgentUnavailable)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = io.Copy(io.Discard, stdout)
		_ = cmd.Wait()
	}()
	initReq := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": 1, "clientCapabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "lemonade", "version": AgentVersion},
		},
	}
	if err := writeJSONLine(stdin, initReq); err != nil {
		return handshake{}, domain.Err(domain.CodeAgentUnavailable)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), maxLineBytes)
	var initRaw []byte
	for sc.Scan() {
		var msg struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		if msg.ID != nil && *msg.ID == 1 {
			if msg.Error != nil {
				if isAuthMessage(msg.Error.Message) {
					return handshake{}, domain.Err(domain.CodeUnauthenticated)
				}
				return handshake{}, domain.Err(domain.CodeAgentProtocolError)
			}
			initRaw = append([]byte(nil), msg.Result...)
			break
		}
	}
	if len(initRaw) == 0 {
		if isAuthMessage(errBuf.String()) {
			return handshake{}, domain.Err(domain.CodeUnauthenticated)
		}
		return handshake{}, domain.Err(domain.CodeAgentProtocolError)
	}
	initRes, err := parseInitialize(initRaw)
	if err != nil {
		return handshake{}, err
	}
	if err := writeJSONLine(stdin, map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}}); err != nil {
		return handshake{init: initRes}, nil
	}
	return handshake{init: initRes}, nil
}

func writeJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

func isAuthMessage(msg string) bool {
	l := strings.ToLower(msg)
	return strings.Contains(l, "auth") || strings.Contains(l, "login") || strings.Contains(l, "credential") || strings.Contains(l, "password")
}

type limitedWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf.Len() < w.limit {
		remain := w.limit - w.buf.Len()
		if len(p) > remain {
			w.buf.Write(p[:remain])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// String takes a locked snapshot. os/exec copies stderr on a background
// goroutine, so reading the raw buffer races with Write unless both are
// guarded by the same mutex.
func (w *limitedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (a *Adapter) NegotiateCapabilities() (adapter.Capabilities, error) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	hs, err := runHandshake(ctx, a.bin, a.args)
	if err != nil {
		return adapter.Capabilities{}, err
	}
	return negotiatedCapabilities(hs.init), nil
}

func (a *Adapter) Probe(ctx context.Context) (adapter.ProbeResult, error) {
	desc := a.Descriptor()
	caps := a.Capabilities()
	res := adapter.ProbeResult{
		Agent: AgentName, DriverID: desc.DriverID, ControlMode: string(desc.ControlMode),
		Degraded: desc.Degraded, Capabilities: caps.List(),
		ModelSelection: "agent_managed", Restrictions: append([]string(nil), desc.Restrictions...),
		CapabilitySources: []adapter.CapabilitySource{{Source: "manifest", Capabilities: caps.List()}},
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	hs, err := runHandshake(pctx, a.bin, a.args)
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			switch de.Code {
			case domain.CodeUnauthenticated:
				res.Status = adapter.ProbeStatusNeedsAuth
				res.ReasonCode = adapter.ReasonNotLoggedIn
				return res, nil
			case domain.CodeAgentUnavailable:
				res.Status = adapter.ProbeStatusNotInstalled
				res.ReasonCode = adapter.ReasonNotInstalled
				return res, nil
			}
		}
		res.Status = adapter.ProbeStatusUnavailable
		res.ReasonCode = adapter.ReasonProbeFailed
		return res, nil
	}
	res.Version = hs.init.AgentVersion
	if res.Version == "" {
		res.Version = "unknown"
	}
	res.Installed = true
	negotiated := negotiatedCapabilities(hs.init)
	res.Capabilities = caps.Intersect(negotiated).List()
	res.CapabilitySources = append(res.CapabilitySources, adapter.CapabilitySource{Source: "session_negotiation", Capabilities: negotiated.List()})
	res.Available = true
	res.Status = adapter.ProbeStatusAvailable
	return res, nil
}
