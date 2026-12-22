package opencode

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strings"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

type acpHandshake struct {
	protocolVersion  int
	loadSession      bool
	listSessions     bool
	resume           bool
	fork             bool
	close            bool
	promptCapability bool
	authMethods      []string
	agentVersion     string
	sessionListOK    bool
}

type acpInitResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession         *bool                      `json:"loadSession"`
		PromptCapabilities  map[string]any             `json:"promptCapabilities"`
		SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
	} `json:"agentCapabilities"`
	AuthMethods []struct {
		ID string `json:"id"`
	} `json:"authMethods"`
	AgentInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
}

// acpProbe performs the official ACP initialize and session/list handshake.
// It never opens the CLI's SQLite store and never reads credentials.
func acpProbe(ctx context.Context, bin string) (acpHandshake, error) {
	cmd := exec.CommandContext(ctx, bin, "acp")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return acpHandshake{}, domain.Err(domain.CodeAgentUnavailable)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return acpHandshake{}, domain.Err(domain.CodeAgentUnavailable)
	}
	errBuf := &limitedBuffer{limit: 4096}
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return acpHandshake{}, domain.Err(domain.CodeAgentUnavailable)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = io.Copy(io.Discard, stdout)
		_ = cmd.Wait()
	}()
	write := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = stdin.Write(append(b, '\n'))
		return err
	}
	if err := write(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": 1, "clientCapabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "lemonade", "version": AgentVersion},
		},
	}); err != nil {
		return acpHandshake{}, domain.Err(domain.CodeAgentUnavailable)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var hs acpHandshake
	gotInit := false
	for sc.Scan() {
		line := sc.Bytes()
		var msg struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		if msg.ID != nil && *msg.ID == 1 {
			if msg.Error != nil {
				if isAuthMessage(msg.Error.Message) {
					return acpHandshake{}, domain.Err(domain.CodeUnauthenticated)
				}
				return acpHandshake{}, domain.Err(domain.CodeAgentProtocolError)
			}
			var res acpInitResult
			if json.Unmarshal(msg.Result, &res) != nil {
				return acpHandshake{}, domain.Err(domain.CodeAgentProtocolError)
			}
			hs.protocolVersion = res.ProtocolVersion
			hs.loadSession = boolPtr(res.AgentCapabilities.LoadSession)
			hs.listSessions = hasRaw(res.AgentCapabilities.SessionCapabilities, "list")
			hs.resume = hasRaw(res.AgentCapabilities.SessionCapabilities, "resume")
			hs.fork = hasRaw(res.AgentCapabilities.SessionCapabilities, "fork")
			hs.close = hasRaw(res.AgentCapabilities.SessionCapabilities, "close")
			hs.promptCapability = res.AgentCapabilities.PromptCapabilities != nil
			for _, m := range res.AuthMethods {
				if m.ID != "" {
					hs.authMethods = append(hs.authMethods, m.ID)
				}
			}
			hs.agentVersion = res.AgentInfo.Version
			gotInit = true
			break
		}
	}
	if !gotInit {
		if isAuthMessage(errBuf.String()) {
			return acpHandshake{}, domain.Err(domain.CodeUnauthenticated)
		}
		return acpHandshake{}, domain.Err(domain.CodeAgentProtocolError)
	}
	if err := write(map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}}); err != nil {
		return hs, nil
	}
	if err := write(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "session/list",
		"params": map[string]any{"cwd": "/", "limit": 1},
	}); err != nil {
		return hs, nil
	}
	for sc.Scan() {
		line := sc.Bytes()
		var msg struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(line, &msg) != nil || msg.ID == nil || *msg.ID != 2 {
			continue
		}
		if msg.Error == nil {
			var res struct {
				Sessions   []json.RawMessage `json:"sessions"`
				NextCursor string            `json:"nextCursor"`
			}
			if json.Unmarshal(msg.Result, &res) == nil {
				hs.sessionListOK = true
			}
		}
		break
	}
	return hs, nil
}

func boolPtr(v *bool) bool { return v != nil && *v }

func hasRaw(m map[string]json.RawMessage, key string) bool {
	if m == nil {
		return false
	}
	_, ok := m[key]
	return ok
}

func (a *Adapter) Descriptor() adapter.DriverDescriptor {
	caps := opencodeCapabilities()
	return adapter.DriverDescriptor{
		DriverID: adapter.DriverIDOpenCode, AgentName: AgentName,
		Protocol: "opencode-acp", ProtocolVersions: []string{"1"},
		StaticCapabilities: caps, StaticCapabilityIDs: caps.List(),
		SupportedEntryKinds: []string{
			adapter.ObservedKindMessageUser, adapter.ObservedKindMessageAssistant,
			adapter.ObservedKindToolCall, adapter.ObservedKindToolResult,
			adapter.ObservedKindApprovalSettled,
		},
		ProbeMethod:  "version+acp.initialize+acp.session/list+models",
		ControlMode:  adapter.ControlReadOnly,
		Restrictions: []string{"read_only_observation", "acp_when_available"},
		Degradation:  "read_only_cli_export",
	}
}

func (a *Adapter) NegotiateCapabilities() (adapter.Capabilities, error) {
	cctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	hs, err := acpProbe(cctx, a.bin)
	if err != nil {
		return adapter.Capabilities{}, err
	}
	caps := opencodeCapabilities()
	// The current read-only manifest is always valid; negotiated protocol
	// details are recorded by the capability matrix, and future control
	// capabilities are added here only after consistency verification.
	_ = hs
	return caps, nil
}

var _ = strings.TrimSpace
