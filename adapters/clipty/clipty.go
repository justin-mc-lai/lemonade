package clipty

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	AgentName    = "pty"
	AgentVersion = "1.0.0"

	probeTimeout = 5 * time.Second
	maxOutBytes  = 64 * 1024
)

type process struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	out   *limitedWriter
	done  chan struct{}
}

// Adapter is the explicit degraded CLI/PTY Driver. It only exposes terminal
// start/input/output/stop and never pretends to provide structured
// transcripts, approvals, tool pairing or takeover.
type Adapter struct {
	bin  string
	args []string

	mu    sync.Mutex
	procs map[string]*process
}

var (
	_ adapter.Adapter     = (*Adapter)(nil)
	_ adapter.Driver      = (*Adapter)(nil)
	_ adapter.AgentProber = (*Adapter)(nil)
)

func New(bin string, args ...string) *Adapter {
	if bin == "" {
		bin = "sh"
	}
	return &Adapter{bin: bin, args: append([]string(nil), args...), procs: map[string]*process{}}
}

func (a *Adapter) Name() string    { return AgentName }
func (a *Adapter) Version() string { return AgentVersion }

func (a *Adapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{
		SessionStart: true, Stop: true, TerminalOutput: true, TerminalInput: true, Probe: true,
	}
}

func (a *Adapter) Descriptor() adapter.DriverDescriptor {
	caps := a.Capabilities()
	return adapter.DriverDescriptor{
		DriverID: adapter.DriverIDCLIPTY, AgentName: AgentName,
		Protocol: "cli-pty", ProtocolVersions: []string{"1"},
		StaticCapabilities: caps, StaticCapabilityIDs: caps.List(),
		SupportedEntryKinds: []string{adapter.ObservedKindTerminalOutput},
		ProbeMethod:         "binary+version+terminal.executable",
		ControlMode:         adapter.ControlPTYDegraded,
		Degraded:            true,
		Restrictions: []string{
			"pty_degraded", "no_structured_transcript", "no_tool_pairing",
			"no_approval_interception", "no_takeover",
		},
		Degradation: "terminal_only",
	}
}

func (a *Adapter) Probe(ctx context.Context) (adapter.ProbeResult, error) {
	desc := a.Descriptor()
	caps := a.Capabilities()
	res := adapter.ProbeResult{
		Agent: AgentName, DriverID: desc.DriverID, ControlMode: string(desc.ControlMode),
		Degraded: true, Capabilities: caps.List(), ModelSelection: "terminal_mode",
		Restrictions:      append([]string(nil), desc.Restrictions...),
		CapabilitySources: []adapter.CapabilitySource{{Source: "manifest", Capabilities: caps.List()}},
	}
	if strings.TrimSpace(a.bin) == "" {
		res.Status = adapter.ProbeStatusNotInstalled
		res.ReasonCode = adapter.ReasonNotInstalled
		return res, nil
	}
	if _, err := exec.LookPath(a.bin); err != nil {
		res.Status = adapter.ProbeStatusNotInstalled
		res.ReasonCode = adapter.ReasonNotInstalled
		return res, nil
	}
	res.Installed = true
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, a.bin, "--version")
	var out limitedWriter
	out.limit = 1024
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err == nil {
		if line := firstLine(out.String()); line != "" {
			res.Version = line
		}
	}
	if res.Version == "" {
		res.Version = "unknown"
	}
	res.Available = true
	res.Status = adapter.ProbeStatusAvailable
	res.CapabilitySources = append(res.CapabilitySources, adapter.CapabilitySource{Source: "probe", Capabilities: caps.List()})
	return res, nil
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 128 {
				line = line[:128]
			}
			return line
		}
	}
	return ""
}

type limitedWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.limit > 0 && w.buf.Len() < w.limit {
		remain := w.limit - w.buf.Len()
		if len(p) > remain {
			w.buf.Write(p[:remain])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

func (w *limitedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (a *Adapter) StartSession(ctx context.Context, sessionID string, scenario []byte) (adapter.StartResult, error) {
	_ = scenario
	cmd := exec.Command(a.bin, a.args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return adapter.StartResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	out := &limitedWriter{limit: maxOutBytes}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return adapter.StartResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	p := &process{cmd: cmd, stdin: stdin, out: out, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	a.mu.Lock()
	if a.procs == nil {
		a.procs = map[string]*process{}
	}
	a.procs[sessionID] = p
	a.mu.Unlock()
	return adapter.StartResult{
		NativeSessionRef: "pty:" + sessionID,
		Capabilities:     a.Capabilities(),
	}, nil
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

// TerminalOutput returns bounded raw terminal output for an explicit terminal
// session. It is never structured transcript or tool-pairing data.
func (a *Adapter) TerminalOutput(sessionID string) (string, error) {
	a.mu.Lock()
	p := a.procs[sessionID]
	a.mu.Unlock()
	if p == nil {
		return "", domain.Err(domain.CodeUnsupportedCapability)
	}
	return p.out.String(), nil
}

// SendTerminalInput writes raw bytes to the terminal's stdin only. It does
// not imply structured prompt semantics or approval control.
func (a *Adapter) SendTerminalInput(sessionID, input string) error {
	a.mu.Lock()
	p := a.procs[sessionID]
	a.mu.Unlock()
	if p == nil || p.stdin == nil {
		return domain.Err(domain.CodeUnsupportedCapability)
	}
	if _, err := io.WriteString(p.stdin, input); err != nil {
		return domain.Err(domain.CodeAgentUnavailable)
	}
	return nil
}

func (a *Adapter) Stop(ctx context.Context, sessionID string) error {
	a.mu.Lock()
	p := a.procs[sessionID]
	delete(a.procs, sessionID)
	a.mu.Unlock()
	if p == nil {
		return nil
	}
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.done:
	case <-ctx.Done():
		return domain.Err(domain.CodeAgentUnavailable)
	}
	return nil
}
