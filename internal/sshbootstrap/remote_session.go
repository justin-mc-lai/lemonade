package sshbootstrap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// remoteSessionScript is a fixed POSIX shell program executed as the single
// remote command of one system OpenSSH session. It contains no single-quote
// characters so the ssh command can safely single-quote it, and it never
// interpolates remote output into shell code. Every operation reads base64
// arguments from stdin and writes a framed, base64-encoded response.
const remoteSessionScript = `set -eu
B64D=""
if base64 -d </dev/null >/dev/null 2>&1; then
  B64D="base64 -d"
elif base64 -D </dev/null >/dev/null 2>&1; then
  B64D="base64 -D"
else
  printf "__BEGIN__ ERROR\nno base64 decoder\n__END__ ERROR 1\n"
  exit 1
fi
TMP="$(mktemp -d "${TMPDIR:-/tmp}/lemonade-bs.XXXXXX")" || exit 1
trap "rm -rf \"$TMP\"" EXIT INT TERM
RESP="$TMP/resp"
: > "$RESP"
BASE="$HOME/.local/share/lemonade"
NODE_DATA="$BASE/node"
VERSIONS="$BASE/versions"
KEYS_DIR="$NODE_DATA/keys"
CONFIG="$NODE_DATA/bootstrap.json"
rd(){ IFS= read -r __line || return 1; printf "%s" "$__line"; }
dec(){ printf "%s" "$1" | $B64D; }
emit(){
  __op="$1"
  __rc="$2"
  printf "__BEGIN__ %s\n" "$__op"
  if [ -f "$RESP" ]; then
    base64 < "$RESP"
  fi
  printf "__END__ %s %s\n" "$__op" "$__rc"
  : > "$RESP"
}
while :; do
  if ! IFS= read -r OP; then
    exit 0
  fi
  [ -n "$OP" ] || continue
  rc=0
  case "$OP" in
  PROBE)
    osraw="$(uname -s | tr "[:upper:]" "[:lower:]")"
    arch="$(uname -m)"
    free="$(df -Pk / 2>/dev/null | awk "NR==2 {print \$4}")"
    login="$(id -un 2>/dev/null)"
    ver=""
    if [ -f "$BASE/current/version" ]; then
      ver="$(cat "$BASE/current/version" 2>/dev/null)"
    fi
    ident=""
    if [ -f "$NODE_DATA/space-id" ]; then
      ident="$(cat "$NODE_DATA/space-id" 2>/dev/null)"
    fi
    {
      printf "os=%s\n" "$osraw"
      printf "arch=%s\n" "$arch"
      printf "disk_free_kb=%s\n" "$free"
      printf "existing_version=%s\n" "$ver"
      printf "login_user=%s\n" "$login"
      runuser="$login"
      svcmode="user"
      if [ -f "$CONFIG" ]; then
        runuser="$(sed -n "s/.*\"run_user\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$CONFIG" 2>/dev/null | head -1)"
        svcmode="$(sed -n "s/.*\"service_mode\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$CONFIG" 2>/dev/null | head -1)"
      fi
      [ -n "$runuser" ] || runuser="$login"
      [ -n "$svcmode" ] || svcmode="user"
      printf "run_user=%s\n" "$runuser"
      printf "service_mode=%s\n" "$svcmode"
      printf "existing_node_identity=%s\n" "$ident"
    } > "$RESP"
    ;;
  INSTALL)
    manifest="$(rd)" || exit 0
    sig="$(rd)" || exit 0
    version="$(rd)" || exit 0
    spaceidarg="$(rd)" || exit 0
    paylen="$(rd)" || exit 0
    work="$TMP/install"
    mkdir -p "$work" || rc=1
    head -c "$paylen" | $B64D > "$work/lemonade-daemon"
    drc=$?
    if [ "$drc" -ne 0 ]; then
      rc=1
    fi
    if [ "$rc" -eq 0 ]; then
      dec "$manifest" > "$work/manifest.json" || rc=1
      dec "$sig" > "$work/signature" || rc=1
      chmod 700 "$work/lemonade-daemon" || rc=1
    fi
    if [ "$rc" -eq 0 ]; then
      "$work/lemonade-daemon" verify-manifest --manifest "$work/manifest.json" --signature-file "$work/signature" --payload "$work/lemonade-daemon" > "$TMP/verify.out" 2>&1
      vrc=$?
      if [ "$vrc" -ne 0 ]; then
        rc=$vrc
      fi
    fi
    if [ "$rc" -eq 0 ]; then
      currentver=""
      if [ -f "$BASE/current/version" ]; then
        currentver="$(cat "$BASE/current/version" 2>/dev/null)"
      fi
      currentident=""
      if [ -f "$NODE_DATA/space-id" ]; then
        currentident="$(cat "$NODE_DATA/space-id" 2>/dev/null)"
      fi
      wantident="$(dec "$spaceidarg")"
      if [ "$currentver" = "$version" ] && [ "$currentident" = "$wantident" ] && [ -x "$BASE/current/lemonade-daemon" ]; then
        printf "skip\n" > "$RESP"
        rc=2
      fi
    fi
    if [ "$rc" -eq 0 ]; then
      mkdir -p "$BASE" || rc=1
    fi
    if [ "$rc" -eq 0 ]; then
      : > "$BASE/.install-started" || rc=1
    fi
    if [ "$rc" -eq 0 ]; then
      mkdir -p "$VERSIONS" "$NODE_DATA" || rc=1
    fi
    if [ "$rc" -eq 0 ]; then
      if [ -L "$BASE/current" ]; then
        readlink "$BASE/current" > "$BASE/.previous-current" || rc=1
      else
        : > "$BASE/.previous-current" || rc=1
      fi
      if [ -d "$NODE_DATA" ] && [ -f "$NODE_DATA/space-id" ]; then
        : > "$BASE/.had-node" || rc=1
      else
        rm -f "$BASE/.had-node" || true
      fi
      stage="$VERSIONS/.stage-$version-$$"
      rm -rf "$stage"
      mkdir -p "$stage" || rc=1
      if [ "$rc" -eq 0 ]; then
        cp "$work/lemonade-daemon" "$stage/lemonade-daemon" || rc=1
        chmod 700 "$stage/lemonade-daemon" || rc=1
        printf "%s" "$version" > "$stage/version" || rc=1
      fi
      if [ "$rc" -eq 0 ]; then
        verdir="$VERSIONS/$version"
        if [ -e "$verdir" ]; then
          rm -rf "$verdir.old.$$"
          mv "$verdir" "$verdir.old.$$" || rc=1
        fi
        if [ "$rc" -eq 0 ]; then
          if [ -d "$stage" ]; then
            mv "$stage" "$verdir" || rc=1
          fi
        fi
        if [ -e "$verdir.old.$$" ]; then
          rm -rf "$verdir.old.$$" || true
        fi
      fi
      if [ "$rc" -eq 0 ]; then
        ln -sfn "versions/$version" "$BASE/current" || rc=1
      fi
      if [ "$rc" -ne 0 ]; then
        rm -rf "$stage" 2>/dev/null || true
      fi
    fi
    ;;
  NODE_PROOF)
    spaceid="$(rd)" || exit 0
    name="$(rd)" || exit 0
    ownerdev="$(rd)" || exit 0
    nodeidarg="$(rd)" || exit 0
    mkdir -p "$NODE_DATA" "$KEYS_DIR" || rc=1
    if [ "$rc" -eq 0 ]; then
      namev="$(dec "$name")"
      spacev="$(dec "$spaceid")"
      ownerv="$(dec "$ownerdev")"
      nodev="$(dec "$nodeidarg")"
      "$BASE/current/lemonade-daemon" node-proof --keys-dir "$KEYS_DIR" --space-id "$spacev" --name "$namev" --owner-device-id "$ownerv" --node-id "$nodev" > "$RESP" 2> "$TMP/np.err"
      np_rc=$?
      if [ "$np_rc" -ne 0 ]; then
        rc=$np_rc
      fi
    fi
    ;;
  PROVISION)
    cfg="$(rd)" || exit 0
    token="$(rd)" || exit 0
    nodeid="$(rd)" || exit 0
    spaceid="$(rd)" || exit 0
    mkdir -p "$NODE_DATA" "$KEYS_DIR" "$BASE" || rc=1
    if [ "$rc" -eq 0 ]; then
      tokv="$(dec "$token")"
      if [ -n "$tokv" ]; then
        printf "%s" "$tokv" > "$NODE_DATA/relay-token" || rc=1
        chmod 600 "$NODE_DATA/relay-token" || rc=1
      fi
    fi
    if [ "$rc" -eq 0 ]; then
      dec "$cfg" > "$CONFIG" || rc=1
      chmod 600 "$CONFIG" || rc=1
    fi
    if [ "$rc" -eq 0 ]; then
      printf "%s" "$(dec "$spaceid")" > "$NODE_DATA/space-id" || rc=1
      chmod 600 "$NODE_DATA/space-id" || rc=1
    fi
    if [ "$rc" -eq 0 ]; then
      cat > "$BASE/run-service.sh" <<WRAPPER
#!/bin/sh
exec "$BASE/current/lemonade-daemon" --bootstrap-config "$CONFIG"
WRAPPER
      chmod 700 "$BASE/run-service.sh" || rc=1
    fi
    if [ "$rc" -eq 0 ]; then
      osname="$(uname -s)"
      if [ "$osname" = "Darwin" ]; then
        label="com.lemonade.node.$nodeid"
        plist="$HOME/Library/LaunchAgents/$label.plist"
        mkdir -p "$HOME/Library/LaunchAgents" || rc=1
        if [ "$rc" -eq 0 ]; then
          {
            printf "%s\n" "<?xml version=\"1.0\" encoding=\"UTF-8\"?>"
            printf "%s\n" "<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">"
            printf "%s\n" "<plist version=\"1.0\"><dict>"
            printf "%s\n" "<key>Label</key><string>$label</string>"
            printf "%s\n" "<key>ProgramArguments</key><array><string>$BASE/run-service.sh</string></array>"
            printf "%s\n" "<key>RunAtLoad</key><true/>"
            printf "%s\n" "<key>KeepAlive</key><true/>"
            printf "%s\n" "<key>StandardOutPath</key><string>$NODE_DATA/service.log</string>"
            printf "%s\n" "<key>StandardErrorPath</key><string>$NODE_DATA/service.log</string>"
            printf "%s\n" "</dict></plist>"
          } > "$plist" || rc=1
        fi
        if [ "$rc" -eq 0 ]; then
          launchctl bootout "gui/$(id -u)/$label" >/dev/null 2>&1 || true
          if ! launchctl bootstrap "gui/$(id -u)" "$plist" >/dev/null 2>&1; then
            launchctl load -w "$plist" >/dev/null 2>&1 || rc=2
          fi
        fi
      elif [ "$osname" = "Linux" ]; then
        unitdir="$HOME/.config/systemd/user"
        unit="lemonade-node-$nodeid.service"
        mkdir -p "$unitdir" || rc=1
        if [ "$rc" -eq 0 ]; then
          {
            printf "%s\n" "[Unit]"
            printf "%s\n" "Description=Lemonade Node"
            printf "%s\n" "[Service]"
            printf "%s\n" "Type=simple"
            printf "%s\n" "ExecStart=$BASE/run-service.sh"
            printf "%s\n" "Restart=on-failure"
            printf "%s\n" "[Install]"
            printf "%s\n" "WantedBy=default.target"
          } > "$unitdir/$unit" || rc=1
        fi
        if [ "$rc" -eq 0 ]; then
          systemctl --user daemon-reload >/dev/null 2>&1 || rc=2
          systemctl --user enable --now "$unit" >/dev/null 2>&1 || rc=2
        fi
      else
        rc=2
      fi
    fi
    ;;
  ROLLBACK)
    version="$(rd)" || exit 0
    nodeid="$(rd)" || exit 0
    if [ ! -f "$BASE/.install-started" ]; then
      emit ROLLBACK 0
      continue
    fi
    osname="$(uname -s)"
    if [ "$osname" = "Darwin" ]; then
      label="com.lemonade.node.$nodeid"
      launchctl bootout "gui/$(id -u)/$label" >/dev/null 2>&1 || true
      rm -f "$HOME/Library/LaunchAgents/$label.plist" 2>/dev/null || true
    elif [ "$osname" = "Linux" ]; then
      systemctl --user disable --now "lemonade-node-$nodeid.service" >/dev/null 2>&1 || true
      rm -f "$HOME/.config/systemd/user/lemonade-node-$nodeid.service" 2>/dev/null || true
      systemctl --user daemon-reload >/dev/null 2>&1 || true
    fi
    if [ -n "$version" ]; then
      case "$version" in
      .*|*/*) : ;;
      *) rm -rf "$VERSIONS/$version" || true ;;
      esac
    fi
    rm -f "$BASE/run-service.sh" || true
    if [ -f "$BASE/.previous-current" ]; then
      prev="$(cat "$BASE/.previous-current" 2>/dev/null)"
      if [ -n "$prev" ]; then
        ln -sfn "$prev" "$BASE/current" || true
      else
        rm -f "$BASE/current" || true
      fi
    fi
    if [ ! -f "$BASE/.had-node" ]; then
      rm -rf "$NODE_DATA" 2>/dev/null || true
    fi
    rm -f "$BASE/.previous-current" "$BASE/.had-node" "$BASE/.install-started" || true
    ;;
  CLOSE)
    emit CLOSE 0
    exit 0
    ;;
  *)
    rc=1
    ;;
  esac
  emit "$OP" "$rc"
done
`

type noCloseWriter struct{ w io.Writer }

func (n noCloseWriter) Write(p []byte) (int, error) { return n.w.Write(p) }

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		b.max = 64 * 1024
	}
	remain := b.max - b.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type remoteResult struct {
	Body []byte
	RC   int
}

// RemoteSession is one live system OpenSSH process carrying the fixed remote
// script. It owns stdin/stdout pipes only; no credentials or secrets are
// persisted by this type.
type RemoteSession struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	lines     chan string
	stderr    *limitedBuffer
	waitCh    chan error
	done      chan struct{}
	target    Target
	resolved  ResolvedTarget
	mu        sync.Mutex
	closed    bool
	closeOnce sync.Once
	started   time.Time
}

// StartRemoteSession starts the fixed system ssh invocation. Host key
// verification remains delegated to system OpenSSH; no StrictHostKeyChecking
// or UserKnownHostsFile options are added.
func StartRemoteSession(target Target, resolved ResolvedTarget) (*RemoteSession, error) {
	command := "sh -c '" + remoteSessionScript + "'"
	args := sshArgs(target, resolved, command)
	cmd := exec.Command("ssh", args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fail(CodeSSHConnectFailed, "ssh_session")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fail(CodeSSHConnectFailed, "ssh_session")
	}
	stderr := &limitedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fail(CodeSSHConnectFailed, "ssh_session")
	}
	s := &RemoteSession{
		cmd: cmd, stdin: stdin, lines: make(chan string, 128), stderr: stderr,
		waitCh: make(chan error, 1), done: make(chan struct{}), target: target, resolved: resolved, started: time.Now(),
	}
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for sc.Scan() {
			s.lines <- sc.Text()
		}
		close(s.lines)
	}()
	go func() {
		err := cmd.Wait()
		s.waitCh <- err
		close(s.done)
	}()
	return s, nil
}

// RPC sends one framed request and reads the matching framed response.
func (s *RemoteSession) RPC(ctx context.Context, op string, args ...string) (remoteResult, error) {
	return s.rpc(ctx, op, args, nil)
}

// RPCWithBlob sends a framed request followed immediately by base64-encoded
// raw blob bytes of the length encoded in the final argument. The fixed remote
// script consumes exactly that many bytes with head before decoding, so large
// artifacts never pass through shell string handling.
func (s *RemoteSession) RPCWithBlob(ctx context.Context, op string, args []string, blob []byte) (remoteResult, error) {
	return s.rpc(ctx, op, args, blob)
}

func (s *RemoteSession) rpc(ctx context.Context, op string, args []string, blob []byte) (remoteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return remoteResult{}, errors.New("ssh session closed")
	}
	var req strings.Builder
	req.WriteString(op)
	req.WriteByte('\n')
	for _, arg := range args {
		req.WriteString(arg)
		req.WriteByte('\n')
	}
	if _, err := io.WriteString(s.stdin, req.String()); err != nil {
		return remoteResult{}, s.classifyExit()
	}
	if blob != nil {
		enc := base64.NewEncoder(base64.StdEncoding, noCloseWriter{w: s.stdin})
		if _, err := enc.Write(blob); err != nil {
			_ = enc.Close()
			return remoteResult{}, s.classifyExit()
		}
		if err := enc.Close(); err != nil {
			return remoteResult{}, s.classifyExit()
		}
	}
	var body bytes.Buffer
	seenBegin := false
	for {
		select {
		case <-ctx.Done():
			s.forceCloseLocked()
			return remoteResult{}, fail(CodeSSHConnectFailed, "ssh_session_timeout")
		case line, ok := <-s.lines:
			if !ok {
				return remoteResult{}, s.classifyExit()
			}
			line = strings.TrimSuffix(line, "\r")
			if strings.HasPrefix(line, "__BEGIN__ ") {
				if strings.TrimSpace(strings.TrimPrefix(line, "__BEGIN__ ")) != op {
					return remoteResult{}, fmt.Errorf("remote frame op mismatch")
				}
				seenBegin = true
				continue
			}
			if strings.HasPrefix(line, "__END__ ") {
				parts := strings.Fields(strings.TrimPrefix(line, "__END__ "))
				if len(parts) != 2 || parts[0] != op || !seenBegin {
					return remoteResult{}, errors.New("remote frame malformed")
				}
				rc, _ := strconv.Atoi(parts[1])
				decoded := make([]byte, base64.StdEncoding.DecodedLen(body.Len()))
				n, err := base64.StdEncoding.Decode(decoded, body.Bytes())
				if err != nil {
					return remoteResult{}, errors.New("remote frame encoding")
				}
				return remoteResult{Body: decoded[:n], RC: rc}, nil
			}
			if seenBegin {
				body.WriteString(line)
			}
		}
	}
}

func (s *RemoteSession) classifyExit() error {
	// Prefer a classified host/auth/connect error from system ssh stderr.
	var waitErr error
	select {
	case <-s.done:
		waitErr = <-s.waitCh
	case <-time.After(time.Second):
	}
	s.closePipes()
	stderr := s.stderr.String()
	if code, ok := ClassifyHostKeyError(stderr); ok {
		return fail(code, "ssh_session")
	}
	if waitErr == nil {
		waitErr = errors.New("ssh session closed")
	}
	lower := strings.ToLower(stderr)
	if strings.Contains(lower, "host key") {
		if strings.Contains(lower, "changed") || strings.Contains(lower, "offending") {
			return fail(CodeHostKeyChanged, "ssh_session")
		}
		return fail(CodeHostKeyUnknown, "ssh_session")
	}
	return fail(CodeSSHConnectFailed, "ssh_session")
}

func (s *RemoteSession) closePipes() {
	_ = s.stdin.Close()
}

func (s *RemoteSession) forceCloseLocked() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	s.closePipes()
	s.closed = true
}

// Close closes the single SSH session and waits briefly for the remote script
// to exit. It is idempotent.
func (s *RemoteSession) Close() {
	s.closeOnce.Do(func() {
		if s.cmd == nil || s.cmd.Process == nil {
			return
		}
		_ = s.stdin.Close()
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
			_ = s.cmd.Process.Kill()
			select {
			case <-s.done:
			case <-time.After(time.Second):
			}
		}
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
	})
}

// Alive reports whether the SSH process has not exited yet.
func (s *RemoteSession) Alive() bool {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return false
	}
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// Kill terminates the SSH process without protocol shutdown; used only on
// hard cleanup paths.
func (s *RemoteSession) Kill() {
	s.mu.Lock()
	s.forceCloseLocked()
	s.mu.Unlock()
	select {
	case <-s.done:
	case <-time.After(time.Second):
	}
	_ = os.Stderr
}
