package sshbootstrap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// CommandRunner runs a system command with explicit argv. Implementations
// must never use a shell: remote or config-derived output is data, not code.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// sshConfigHostLine matches a literal, unindented Host declaration. It does
// not interpret the config: it only enumerates alias names for the picker.
// All effective resolution is delegated to system `ssh -G`.
var sshConfigHostLine = regexp.MustCompile(`^Host[ \t]+(.+)$`)

var aliasTokenInvalid = regexp.MustCompile(`[*?\[\]]`)

// ListHostAliases reads only the literal Host aliases from the current user's
// ~/.ssh/config. It does not read keys and does not interpret Include/Match.
// A missing config is not an error: manual input remains available.
func ListHostAliases(home string) ([]string, error) {
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return nil, fail(CodeConfigParseFailed, "list_aliases")
		}
	}
	path := filepath.Join(home, ".ssh", "config")
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fail(CodeConfigParseFailed, "list_aliases")
	}
	defer f.Close()

	seen := map[string]bool{}
	var aliases []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := sshConfigHostLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		for _, token := range strings.Fields(m[1]) {
			if aliasTokenInvalid.MatchString(token) {
				continue // patterns are not literal aliases
			}
			if !seen[token] {
				seen[token] = true
				aliases = append(aliases, token)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fail(CodeConfigParseFailed, "list_aliases")
	}
	return aliases, nil
}

// ParseManualTarget parses user@host[:port]. It accepts hostnames and IP
// addresses and never treats input as a command.
func ParseManualTarget(s string) (Target, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Target{}, fail(CodeConfigParseFailed, "parse_target")
	}
	at := strings.LastIndex(s, "@")
	if at <= 0 || at == len(s)-1 {
		return Target{}, fail(CodeConfigParseFailed, "parse_target")
	}
	user := s[:at]
	rest := s[at+1:]
	host, portStr, err := net.SplitHostPort(rest)
	if err != nil {
		// net.SplitHostPort rejects bare host:port ambiguity; only a colon form
		// is treated as a port attempt, and IPv6 literals must be bracketed.
		if strings.Count(rest, ":") == 1 && !strings.HasPrefix(rest, "[") {
			parts := strings.SplitN(rest, ":", 2)
			host, portStr = parts[0], parts[1]
		} else {
			host, portStr = rest, ""
		}
	}
	port := 22
	if portStr != "" {
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 1 || p > 65535 {
			return Target{}, fail(CodeConfigParseFailed, "parse_target")
		}
		port = p
	}
	if strings.ContainsAny(user+host, " \t\r\n\"'\\$`;&|<>") {
		return Target{}, fail(CodeConfigParseFailed, "parse_target")
	}
	return Target{User: user, Host: host, Port: port}, nil
}

// ResolveTarget delegates all effective configuration to system `ssh -G`.
// The returned ResolvedTarget intentionally omits identity and command
// settings: the system ssh client uses them directly from the config.
func ResolveTarget(ctx context.Context, runner CommandRunner, target Target) (ResolvedTarget, error) {
	args := []string{"-G"}
	query := target.Host
	if target.Alias != "" {
		query = target.Alias
	} else if target.User != "" {
		query = target.User + "@" + target.Host
		if target.Port != 0 {
			args = append(args, "-p", strconv.Itoa(target.Port))
		}
	}
	args = append(args, query)
	out, err := runner.Run(ctx, "ssh", args...)
	if err != nil {
		return ResolvedTarget{}, fail(CodeConfigParseFailed, "resolve_target")
	}
	vals := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(parts[0]))
		vals[key] = strings.TrimSpace(parts[1])
	}
	port := 22
	if raw := vals["port"]; raw != "" {
		if p, err := strconv.Atoi(raw); err == nil {
			port = p
		}
	}
	user := vals["user"]
	if user == "" {
		user = target.User
	}
	hostname := vals["hostname"]
	if hostname == "" {
		hostname = target.Host
	}
	if user == "" || hostname == "" {
		return ResolvedTarget{}, fail(CodeConfigParseFailed, "resolve_target")
	}
	probe := "~/.ssh/config"
	if raw := vals["userknownhostsfile"]; raw != "" {
		probe = raw
	}
	_ = probe // presence check only; never read or written by this package
	return ResolvedTarget{
		User: user, Hostname: hostname, Port: port,
		HostKeyAlgorithms:  vals["hostkeyalgorithms"],
		ProxyJump:          vals["proxyjump"],
		HasProxyCommand:    vals["proxycommand"] != "",
		UsesHardwareKey:    hardwareKeyIdentity(vals["identityfile"]),
		StrictHostKeyCheck: vals["stricthostkeychecking"],
	}, nil
}

// ClassifyHostKeyError maps raw OpenSSH stderr (data, never executed) to a
// stable code. The application must not override or skip host verification.
func ClassifyHostKeyError(stderr string) (string, bool) {
	lower := strings.ToLower(stderr)
	switch {
	case strings.Contains(lower, "remote host identification has changed"),
		strings.Contains(lower, "offending key"),
		strings.Contains(lower, "host key has changed"):
		return CodeHostKeyChanged, true
	case strings.Contains(lower, "authenticity of host"),
		strings.Contains(lower, "host key verification failed"),
		strings.Contains(lower, "no hostkey alg"):
		return CodeHostKeyUnknown, true
	case strings.Contains(lower, "permission denied"):
		return CodeAuthFailed, true
	case strings.Contains(lower, "connection refused"), strings.Contains(lower, "no route to host"), strings.Contains(lower, "could not resolve hostname"), strings.Contains(lower, "connection timed out"):
		return CodeSSHConnectFailed, true
	}
	return "", false
}

// VerifyHostKey interprets the system ssh exit result. It never writes
// known_hosts and never sets StrictHostKeyChecking=no.
func VerifyHostKey(resolved ResolvedTarget, stderr string, exitErr error) (HostVerification, error) {
	if exitErr == nil {
		return HostVerification{State: HostKeyVerified, Confirmed: true}, nil
	}
	if code, ok := ClassifyHostKeyError(stderr); ok {
		switch code {
		case CodeHostKeyChanged:
			return HostVerification{State: HostKeyChanged, Changed: true}, fail(code, "host_verification")
		case CodeHostKeyUnknown:
			return HostVerification{State: HostKeyUnknown}, fail(code, "host_verification")
		default:
			return HostVerification{State: HostKeyUnknown}, fail(code, "host_verification")
		}
	}
	return HostVerification{State: HostKeyUnknown}, fail(CodeSSHConnectFailed, "host_verification")
}

// SessionGuard enforces the single-session rule for a bootstrap_id.
type SessionGuard struct {
	opened bool
	closed bool
}

func (g *SessionGuard) Open() error {
	if g.opened {
		return errors.New("ssh session already opened for this bootstrap")
	}
	g.opened = true
	return nil
}

func (g *SessionGuard) Close(now string) error {
	if !g.opened {
		return errors.New("no ssh session to close")
	}
	if g.closed {
		return nil
	}
	g.closed = true
	return nil
}

func (g *SessionGuard) Count() int {
	if g.opened {
		return 1
	}
	return 0
}

// ErrConfigForbidden is used by runners that refuse to read a config.
var ErrConfigForbidden = fmt.Errorf("system ssh config access denied")

// ParseProbeOutput parses the fixed read-only probe script output as data. It
// never interprets the output as commands and never returns credentials.
func ParseProbeOutput(out string) ProbeResult {
	vals := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			vals[parts[0]] = strings.TrimSpace(strings.Trim(parts[1], "\r"))
		}
	}
	login := vals["login_user"]
	version := strings.TrimSpace(vals["existing_version"])
	runUser := login
	if parsed := vals["run_user"]; parsed != "" {
		runUser = parsed
	}
	serviceMode := "user"
	if parsed := vals["service_mode"]; parsed != "" {
		serviceMode = parsed
	}
	pr := ProbeResult{
		OS: vals["os"], Arch: vals["arch"],
		DiskOK:                vals["disk_free_kb"] != "" && vals["disk_free_kb"] != "0",
		NetworkPaths:          []string{"direct", "relay"},
		ExistingDaemonVersion: version,
		ExistingNodeIdentity:  vals["existing_node_identity"],
		InstallDir:            "~/.local/share/lemonade",
		ServiceMode:           serviceMode,
		RunUser:               runUser, SSHLoginUser: login,
		SUDORequired: runUser != login || serviceMode == "system",		AvailableRunPaths: []string{"direct", "relay"},
		Writes:            []string{"~/.local/share/lemonade"},
		ServiceChanges:    []string{"user service"},
		EnrollmentAction:  "register with Space",
		Rollback:          "keep previous version",
		Uninstall:         "remove versioned directory and user service",
	}
	return pr
}

// ProbeOverSSH runs the fixed read-only probe through the system ssh client.
// Host-key classification is preserved so callers can map stable error codes.
func ProbeOverSSH(ctx context.Context, runner CommandRunner, target Target, resolved ResolvedTarget) (ProbeResult, error) {
	out, err := runner.Run(ctx, "ssh", sshArgs(target, resolved, probeScript)...)
	if err != nil {
		if code, ok := ClassifyHostKeyError(err.Error()); ok {
			return ProbeResult{}, fail(code, "probe")
		}
		return ProbeResult{}, fail(CodeSSHConnectFailed, "probe")
	}
	return ParseProbeOutput(string(out)), nil
}

// ExecRunner runs the system binary with an explicit argv and no shell. Output
// is returned as data only.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return buf.Bytes(), fmt.Errorf("%s", strings.TrimSpace(buf.String()))
	}
	return buf.Bytes(), nil
}

func hardwareKeyIdentity(identity string) bool {
	l := strings.ToLower(identity)
	return strings.Contains(l, "_sk") || strings.Contains(l, "sk-") ||
		strings.Contains(l, "fido") || strings.Contains(l, "piv") || strings.Contains(l, "yubikey")
}
