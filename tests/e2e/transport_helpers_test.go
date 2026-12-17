package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/transport"
)

type relayPKI struct {
	caFile    string
	certFile  string
	keyFile   string
	caPEM     []byte
	tlsConfig *tls.Config
}

func newRelayPKI(t *testing.T, dir string) *relayPKI {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caPub, caPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "lemonade-e2e-ca"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(2 * time.Hour),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, BasicConstraintsValid: true, IsCA: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, caPub, caPriv)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	srvPub, srvPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(2 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}, DNSNames: []string{"localhost"},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, srvPub, caPriv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(srvPriv)
	if err != nil {
		t.Fatal(err)
	}
	pki := &relayPKI{
		caFile:   filepath.Join(dir, "ca.pem"),
		certFile: filepath.Join(dir, "server.crt"),
		keyFile:  filepath.Join(dir, "server.key"),
		caPEM:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
	}
	if err := os.WriteFile(pki.caFile, pki.caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pki.certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pki.keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	pki.tlsConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}
	return pki
}

func freeLocalAddr(t *testing.T, host string) string {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen on %s: %v", host, err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func pickLANHost(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
				continue
			}
			ln, lerr := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
			if lerr != nil {
				continue
			}
			_ = ln.Close()
			return ip.String()
		}
	}
	t.Logf("skip non-loopback LAN bind: no usable non-loopback IPv4 address; using 127.0.0.1")
	return "127.0.0.1"
}

func startProcDetached(t *testing.T, name, binary string, args []string, dir string) *proc {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	logBuf := &syncBuffer{}
	logPath := filepath.Join(dir, name+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(binDir, binary), args...)
	cmd.Stdout = io.MultiWriter(logBuf, logFile)
	cmd.Stderr = io.MultiWriter(logBuf, logFile)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatal(err)
	}
	p := &proc{name: name, cmd: cmd, log: logBuf, logPath: logPath, done: make(chan error, 1)}
	go func() {
		p.done <- cmd.Wait()
		_ = logFile.Close()
	}()
	t.Cleanup(func() { p.stop(true) })
	return p
}

type relayHandle struct {
	proc *proc
	url  string
	addr string
	pki  *relayPKI
	dir  string
}

func startRelayBinary(t *testing.T, tmp, name string, pki *relayPKI, token string) *relayHandle {
	t.Helper()
	dir := filepath.Join(tmp, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	addr := freeLocalAddr(t, "127.0.0.1")
	args := []string{"--listen", addr, "--tls-cert-file", pki.certFile, "--tls-key-file", pki.keyFile, "--relay-token-file", tokenFile}
	p := startProcDetached(t, name, "lemonade-relay", args, dir)
	h := &relayHandle{proc: p, url: "https://" + addr, addr: addr, pki: pki, dir: dir}
	waitFor(t, 5*time.Second, "relay healthz", func() (bool, error) {
		_, _, err := relayHealthCounts(h.url, pki.tlsConfig)
		return err == nil, err
	})
	return h
}

func relayHealthCounts(baseURL string, tlsCfg *tls.Config) (tunnels, streams int, err error) {
	cl := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg, ForceAttemptHTTP2: false}, Timeout: 2 * time.Second}
	resp, err := cl.Get(baseURL + "/healthz")
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, io.ErrUnexpectedEOF
	}
	var h struct {
		OK      bool `json:"ok"`
		Tunnels int  `json:"tunnels"`
		Streams int  `json:"streams"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return 0, 0, err
	}
	return h.Tunnels, h.Streams, nil
}

func startNodeNamed(t *testing.T, tmp, name string, o nodeOpts, extraEnv ...string) (*proc, string) {
	t.Helper()
	dir := filepath.Join(tmp, name)
	sock := filepath.Join(tmp, name+".sock")
	args := []string{
		"--data-dir", dir, "--socket", sock, "--control-socket", o.controlSock,
		"--space-id", o.spaceID, "--node-id", o.nodeID, "--authority-public-key", o.authPubHex,
	}
	args = append(args, o.extra...)
	logBuf := &syncBuffer{}
	logPath := filepath.Join(filepath.Dir(sock), name+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(binDir, "lemonade-daemon"), args...)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.Stdout = io.MultiWriter(logBuf, logFile)
	cmd.Stderr = io.MultiWriter(logBuf, logFile)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatal(err)
	}
	p := &proc{name: name, cmd: cmd, sock: sock, log: logBuf, logPath: logPath, done: make(chan error, 1)}
	go func() {
		p.done <- cmd.Wait()
		_ = logFile.Close()
	}()
	t.Cleanup(func() { p.stop(true) })
	waitSocket(t, sock, p)
	return p, sock
}

func addSpaceDevice(t *testing.T, ctrl *client.Control, owner *client.Identity, tmp, spaceID, devID, role string) *client.Identity {
	t.Helper()
	now := time.Now().UnixMilli()
	invReq, err := owner.SignedIssueInviteRequest(spaceID, domain.NewID("op"), role, domain.NodeScope{All: true}, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	invRes, err := ctrl.IssueInvite(context.Background(), invReq)
	if err != nil {
		t.Fatalf("issue invite: %v", err)
	}
	dev := newIdentity(t, filepath.Join(tmp, devID+"-keys"), devID)
	claimReq, err := dev.SignedClaimRequest(invRes.GetToken(), domain.NewID("nonce"), now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	claimRes, err := ctrl.ClaimInvite(context.Background(), claimReq)
	if err != nil {
		t.Fatalf("claim invite: %v", err)
	}
	approveReq, err := owner.SignedApproveInviteClaimRequest(spaceID, domain.NewID("op"), claimRes.GetClaimId(), now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.ApproveInviteClaim(context.Background(), approveReq); err != nil {
		t.Fatalf("approve claim: %v", err)
	}
	return dev
}

func revokeDeviceNow(t *testing.T, ctrl *client.Control, owner *client.Identity, spaceID, devID string) {
	t.Helper()
	now := time.Now().UnixMilli()
	req, err := owner.SignedRevokeDeviceRequest(spaceID, domain.NewID("op"), devID, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.RevokeDevice(context.Background(), req); err != nil {
		t.Fatalf("revoke device %s: %v", devID, err)
	}
}

func credsFor(dev *client.Identity, ttl, renewBefore time.Duration) transport.DeviceCredentials {
	return transport.DeviceCredentials{
		DeviceID: dev.ID, Ed25519Private: dev.EdPriv, X25519Private: dev.XPriv,
		CredentialTTL: ttl, RenewBefore: renewBefore,
	}
}

func newDirectoryCache(t *testing.T, dev *client.Identity, spaceID string, authPub []byte, ctrl *client.Control, cachePath string) *client.DirectoryCache {
	t.Helper()
	c, err := client.NewDirectoryCache(client.DirectoryCacheConfig{
		SpaceID: spaceID, AuthorityPublicKey: authPub, Device: dev, Control: ctrl, CachePath: cachePath,
	})
	if err != nil {
		t.Fatalf("directory cache: %v", err)
	}
	return c
}

func candidatesFromCache(t *testing.T, cache *client.DirectoryCache, nodeID string) ([]transport.DirectCandidate, []byte, string) {
	t.Helper()
	eps, source, err := cache.Endpoints(nodeID)
	if err != nil {
		t.Fatalf("cache endpoints: %v", err)
	}
	pub, err := cache.NodeX25519Public(nodeID)
	if err != nil {
		t.Fatalf("cache node key: %v", err)
	}
	cands := make([]transport.DirectCandidate, 0, len(eps))
	for _, ep := range eps {
		cands = append(cands, transport.DirectCandidate{Kind: ep.Kind, Source: source, Address: ep.Address})
	}
	return cands, pub, source
}

func nodePrivateKeys(t *testing.T, keysDir, nodeID string) (edPriv, xPriv []byte) {
	t.Helper()
	ks, err := keystore.NewFileKeyStore(keysDir)
	if err != nil {
		t.Fatal(err)
	}
	edPriv, err = ks.Get(context.Background(), nodeID, keystore.KindEd25519)
	if err != nil {
		t.Fatal(err)
	}
	xPriv, err = ks.Get(context.Background(), nodeID, keystore.KindX25519)
	if err != nil {
		t.Fatal(err)
	}
	return edPriv, xPriv
}

func installFakeTailscale(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "tailscale")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Warm up the OS first-run executable scan outside the path budget.
	_ = exec.Command(path, "status", "--json").Run()
	return path
}

func lsofBinary(t *testing.T) string {
	t.Helper()
	lsof, err := exec.LookPath("lsof")
	if err != nil {
		t.Logf("skip lsof assertion: %v", err)
		return ""
	}
	return lsof
}

func lsofFor(t *testing.T, p *proc, filters ...string) string {
	t.Helper()
	lsof := lsofBinary(t)
	if lsof == "" {
		return ""
	}
	args := append([]string{"-nP", "-a", "-p", strconv.Itoa(p.cmd.Process.Pid)}, filters...)
	out, _ := exec.Command(lsof, args...).CombinedOutput()
	return string(out)
}

func assertNoTCPListen(t *testing.T, p *proc) {
	t.Helper()
	if lsofBinary(t) == "" {
		return
	}
	out := lsofFor(t, p, "-iTCP", "-sTCP:LISTEN")
	if strings.TrimSpace(out) != "" {
		t.Fatalf("%s has TCP LISTEN sockets:\n%s", p.name, out)
	}
}

func assertTCPListenContains(t *testing.T, p *proc, addrs ...string) {
	t.Helper()
	if lsofBinary(t) == "" {
		return
	}
	out := lsofFor(t, p, "-iTCP", "-sTCP:LISTEN")
	for _, addr := range addrs {
		if !strings.Contains(out, addr) {
			t.Fatalf("%s lsof output missing listener %s:\n%s", p.name, addr, out)
		}
	}
}

func assertNoUDP(t *testing.T, p *proc) {
	t.Helper()
	if lsofBinary(t) == "" {
		return
	}
	out := lsofFor(t, p, "-iUDP")
	if strings.TrimSpace(out) != "" {
		t.Fatalf("%s has UDP sockets:\n%s", p.name, out)
	}
}

func runBinaryExpectFailure(t *testing.T, binary string, args []string, env []string) {
	t.Helper()
	cmd := exec.Command(filepath.Join(binDir, binary), args...)
	if env != nil {
		cmd.Env = env
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("%s %v unexpectedly succeeded:\n%s", binary, args, out)
	}
	if ee, ok := err.(*exec.ExitError); ok {
		t.Logf("%s exit=%d output=%q", binary, ee.ExitCode(), strings.TrimSpace(string(out)))
	}
}

func envWithoutToken() []string {
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "LEMONADE_RELAY_TOKEN=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

type tcpTap struct {
	ln     net.Listener
	target string
	mu     sync.Mutex
	buf    bytes.Buffer
	conns  map[net.Conn]struct{}
	closed bool
}

func startTCPTap(t *testing.T, target string) *tcpTap {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &tcpTap{ln: ln, target: target, conns: map[net.Conn]struct{}{}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.handle(c)
		}
	}()
	t.Cleanup(p.Close)
	return p
}

func (p *tcpTap) Addr() string { return p.ln.Addr().String() }

func (p *tcpTap) handle(c net.Conn) {
	up, err := net.Dial("tcp", p.target)
	if err != nil {
		_ = c.Close()
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = c.Close()
		_ = up.Close()
		return
	}
	p.conns[c] = struct{}{}
	p.conns[up] = struct{}{}
	p.mu.Unlock()
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			_ = c.Close()
			_ = up.Close()
		})
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); p.copy(up, c); closeBoth() }()
	go func() { defer wg.Done(); p.copy(c, up); closeBoth() }()
	wg.Wait()
	p.mu.Lock()
	delete(p.conns, c)
	delete(p.conns, up)
	p.mu.Unlock()
}

func (p *tcpTap) copy(dst, src net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			p.mu.Lock()
			_, _ = p.buf.Write(buf[:n])
			p.mu.Unlock()
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *tcpTap) CutAll() {
	p.mu.Lock()
	conns := make([]net.Conn, 0, len(p.conns))
	for c := range p.conns {
		conns = append(conns, c)
	}
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (p *tcpTap) Bytes() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte(nil), p.buf.Bytes()...)
}

func (p *tcpTap) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	conns := make([]net.Conn, 0, len(p.conns))
	for c := range p.conns {
		conns = append(conns, c)
	}
	p.mu.Unlock()
	_ = p.ln.Close()
	for _, c := range conns {
		_ = c.Close()
	}
}

type blackhole struct {
	ln     net.Listener
	active atomic.Int64
	mu     sync.Mutex
	conns  map[net.Conn]struct{}
}

func startBlackhole(t *testing.T) *blackhole {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &blackhole{ln: ln, conns: map[net.Conn]struct{}{}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b.mu.Lock()
			b.conns[c] = struct{}{}
			b.mu.Unlock()
			b.active.Add(1)
			go func(conn net.Conn) {
				defer func() {
					_ = conn.Close()
					b.mu.Lock()
					delete(b.conns, conn)
					b.mu.Unlock()
					b.active.Add(-1)
				}()
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()
	t.Cleanup(b.Close)
	return b
}

func (b *blackhole) Addr() string { return b.ln.Addr().String() }

func (b *blackhole) Active() int64 { return b.active.Load() }

func (b *blackhole) Close() {
	_ = b.ln.Close()
	b.mu.Lock()
	conns := make([]net.Conn, 0, len(b.conns))
	for c := range b.conns {
		conns = append(conns, c)
	}
	b.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func closePathResult(res *transport.PathResult) {
	if res != nil && res.Conn != nil {
		_ = res.Conn.Close()
	}
}

type inProcessRelay struct {
	server *transport.RelayServer
	http   *httptest.Server
	url    string
	tlsCfg *tls.Config
	caFile string
}

func startInProcessRelay(t *testing.T, tmp, name string, cfg transport.RelayConfig) *inProcessRelay {
	t.Helper()
	if cfg.Token == "" {
		cfg.Token = "relay-token-" + name
	}
	srv, err := transport.NewRelayServer(cfg)
	if err != nil {
		t.Fatalf("relay server: %v", err)
	}
	ts := httptest.NewUnstartedServer(srv.Handler())
	ts.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	ts.EnableHTTP2 = false
	ts.StartTLS()
	cert := ts.Certificate()
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	tlsCfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}
	caFile := filepath.Join(tmp, name+"-relay-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &inProcessRelay{server: srv, http: ts, url: ts.URL, tlsCfg: tlsCfg, caFile: caFile}
	t.Cleanup(r.Close)
	return r
}

func (r *inProcessRelay) Close() {
	_ = r.server.Close()
	r.http.Close()
}

func waitGoroutines(t *testing.T, base, tolerance int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		cur := runtime.NumGoroutine()
		if cur <= base+tolerance {
			return
		}
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			n := runtime.Stack(buf, true)
			t.Fatalf("goroutine leak: base=%d current=%d tolerance=%d\n%s", base, cur, tolerance, buf[:n])
		}
		time.Sleep(25 * time.Millisecond)
	}
}
