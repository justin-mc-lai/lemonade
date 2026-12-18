package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lemonade-app/lemonade/adapters/claude"
	"github.com/lemonade-app/lemonade/adapters/codex"
	"github.com/lemonade-app/lemonade/adapters/opencode"
	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/localapi"
	"github.com/lemonade-app/lemonade/internal/localspace"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
	"github.com/lemonade-app/lemonade/internal/runtime"
	"github.com/lemonade-app/lemonade/internal/sshbootstrap"
	"github.com/lemonade-app/lemonade/internal/transport"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	if v == "" {
		return os.ErrInvalid
	}
	*s = append(*s, v)
	return nil
}

type directListener struct {
	kind string
	addr string
	srv  *transport.DirectServer
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "verify-manifest":
			os.Exit(runVerifyManifest(os.Args[2:]))
		case "node-proof":
			os.Exit(runNodeProof(os.Args[2:]))
		}
	}
	dataDir := flag.String("data-dir", "", "node data directory (created 0700)")
	bootstrapConfig := flag.String("bootstrap-config", "", "optional bootstrap config JSON written by desktop provisioning")
	socket := flag.String("socket", "", "local Unix socket path (default <data-dir>/node.sock)")
	keysDir := flag.String("keys-dir", "", "node keys directory (default <data-dir>/keys)")
	controlSocket := flag.String("control-socket", "", "control plane Unix socket path")
	spaceID := flag.String("space-id", "", "Space ID")
	nodeID := flag.String("node-id", "", "node ID")
	authorityKey := flag.String("authority-public-key", "", "Space authority Ed25519 public key (hex)")
	approvalTTL := flag.Duration("approval-ttl", 10*time.Minute, "approval request lifetime")
	readTTL := flag.Duration("read-request-ttl", 5*time.Minute, "signed read request lifetime")
	offlineGrace := flag.Duration("offline-grace", 72*time.Hour, "offline snapshot validity")
	retentionCount := flag.Int("retention-count", 10000, "events retained per stream")
	retentionDuration := flag.Duration("retention-duration", 7*24*time.Hour, "events retained by age")
	var directList, tailscaleList stringList
	flag.Var(&directList, "direct-listen", "explicit LAN direct listen address host:port (repeatable)")
	flag.Var(&tailscaleList, "tailscale-listen", "explicit Tailscale direct listen address host:port (repeatable)")
	relayURL := flag.String("relay-url", "", "relay base URL (https://host:port)")
	relayCA := flag.String("relay-ca", "", "CA PEM file for relay TLS verification")
	relayTokenFile := flag.String("relay-token-file", "", "file containing the relay tunnel token")
	mdnsEnabled := flag.Bool("mdns", false, "enable mDNS announcement when a LAN listener is configured")
	codexBin := flag.String("codex-bin", "codex", "Codex CLI executable (PATH name or path)")
	claudeBin := flag.String("claude-bin", "claude", "Claude Code CLI executable (PATH name or path)")
	opencodeBin := flag.String("opencode-bin", "opencode", "OpenCode CLI executable (PATH name or path)")
	workspaceRoot := flag.String("workspace-root", "", "managed workspace root (default <data-dir>/workspaces/<node-id>)")
	gitBin := flag.String("git-bin", "git", "git executable (PATH name or path)")
	workspaceConfig := flag.String("workspace-config", "", "optional JSON file with repo_sources/user_checkout_paths")
	var repoSourceList, userCheckoutList stringList
	flag.Var(&repoSourceList, "repo-source", "managed repo source as repo_id=/absolute/path (repeatable)")
	flag.Var(&userCheckoutList, "user-checkout", "user main checkout path to reject (absolute, repeatable)")
	flag.Parse()
	if *bootstrapConfig != "" {
		bc, err := loadBootstrapConfig(*bootstrapConfig)
		if err != nil {
			os.Exit(2)
		}
		if *dataDir == "" {
			*dataDir = bc.DataDir
		}
		if *socket == "" {
			*socket = bc.Socket
		}
		if *keysDir == "" {
			*keysDir = bc.KeysDir
		}
		if *controlSocket == "" {
			*controlSocket = bc.ControlSocket
		}
		if *spaceID == "" {
			*spaceID = bc.SpaceID
		}
		if *nodeID == "" {
			*nodeID = bc.NodeID
		}
		if *authorityKey == "" {
			*authorityKey = bc.AuthorityPublicKey
		}
		if len(directList) == 0 {
			directList = append(directList, bc.DirectListen...)
		}
		if len(tailscaleList) == 0 {
			tailscaleList = append(tailscaleList, bc.TailscaleListen...)
		}
		if *relayURL == "" {
			*relayURL = bc.RelayURL
		}
		if *relayCA == "" {
			*relayCA = bc.RelayCA
		}
		if *relayTokenFile == "" {
			*relayTokenFile = bc.RelayTokenFile
		}
		if *workspaceRoot == "" {
			*workspaceRoot = bc.WorkspaceRoot
		}
	}
	if *dataDir == "" || *controlSocket == "" || *spaceID == "" || *nodeID == "" || *authorityKey == "" {
		os.Exit(2)
	}
	if len(directList)+len(tailscaleList) > domain.MaxEndpointHints {
		os.Exit(2)
	}
	var err error
	directList, err = resolveListenList(directList)
	if err != nil {
		os.Exit(2)
	}
	tailscaleList, err = resolveListenList(tailscaleList)
	if err != nil {
		os.Exit(2)
	}
	for _, addr := range append(append([]string(nil), directList...), tailscaleList...) {
		if err := transport.ValidateDirectListenAddress(addr); err != nil {
			os.Exit(2)
		}
	}
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		os.Exit(1)
	}
	if *socket == "" {
		*socket = filepath.Join(*dataDir, "node.sock")
	}
	if *keysDir == "" {
		*keysDir = filepath.Join(*dataDir, "keys")
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	workspaceAssembly, err := buildWorkspaceAssembly(*workspaceRoot, *gitBin, *workspaceConfig, repoSourceList, userCheckoutList, *dataDir, *nodeID)
	if err != nil {
		logger.Error("workspace_config_invalid", "code", errorCode(err))
		os.Exit(2)
	}
	if err := os.MkdirAll(workspaceAssembly.WorkspaceRoot, 0o700); err != nil {
		logger.Error("workspace_root_failed", "code", errorCode(err))
		os.Exit(1)
	}
	authPub, err := hex.DecodeString(*authorityKey)
	if err != nil || len(authPub) != 32 {
		os.Exit(2)
	}
	ks, err := keystore.NewFileKeyStore(*keysDir)
	if err != nil {
		logger.Error("keystore_failed")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctrl := client.DialControl(*controlSocket)
	nodeIdentity, err := client.LoadOrCreateIdentity(ctx, ks, *nodeID)
	if err != nil {
		logger.Error("node_identity_failed", "code", errorCode(err))
		os.Exit(1)
	}
	gate, err := client.NewControlGate(ctrl, nodeIdentity, *spaceID, authPub, *offlineGrace, localspace.VersionState{})
	if err != nil {
		logger.Error("control_gate_failed", "code", errorCode(err))
		os.Exit(1)
	}
	gate.SetSignerKind(domain.SignerKindNode)
	ctrl.SetGate(gate)
	dirReader := &client.DirectoryReader{Control: ctrl, Node: nodeIdentity, SpaceID: *spaceID, Clock: domain.RealClock{}}
	node, err := runtime.Open(ctx, runtime.Config{
		DataDir: *dataDir, NodeID: *nodeID, SpaceID: *spaceID, AuthorityPublicKey: authPub,
		Keys: ks, Clock: domain.RealClock{}, DirectoryClient: dirReader,
		ApprovalTTL: *approvalTTL, ReadRequestTTL: *readTTL, OfflineGrace: *offlineGrace,
		RetentionCount: *retentionCount, RetentionDuration: *retentionDuration,
		Logger:            logger,
		WorkspaceRoot:     workspaceAssembly.WorkspaceRoot,
		GitPath:           workspaceAssembly.GitPath,
		RepoSources:       workspaceAssembly.RepoSources,
		UserCheckoutPaths: workspaceAssembly.UserCheckoutPaths,
		Adapters: map[string]adapter.Adapter{
			"codex":    codex.New(*codexBin),
			"claude":   claude.New(*claudeBin),
			"opencode": opencode.New(*opencodeBin),
		},
	})
	if err != nil {
		logger.Error("node_open_failed", "code", errorCode(err))
		os.Exit(1)
	}
	defer node.Close()
	node.SetEvidenceIngest(func(ctx context.Context, bundle domain.EvidenceBundleShape) error {
		_, err := ctrl.SubmitEvidenceBundle(ctx, nodeIdentity, *spaceID, bundle)
		return err
	})
	mux := http.NewServeMux()
	mux.Handle(lemonadev1connect.NewNodeServiceHandler(localapi.NewNodeHandler(node)))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	var listeners []directListener
	var endpoints []domain.EndpointHint
	startListener := func(kind, addr string) {
		srv, err := transport.StartDirectServer(ctx, transport.DirectServerConfig{
			ListenAddr: addr, StaticPrivate: node.NodeX25519Private(), Handler: mux, Authorizer: node, Clock: domain.RealClock{},
			OnError: func(err error) { logger.Info("direct_connection_closed", "code", errorCode(err)) },
		})
		if err != nil {
			logger.Error("direct_listen_failed", "kind", kind, "code", errorCode(err))
			cleanupListeners(listeners)
			node.Close()
			os.Exit(1)
		}
		bound := srv.Addr().String()
		listeners = append(listeners, directListener{kind: kind, addr: bound, srv: srv})
		endpoints = append(endpoints, domain.EndpointHint{Kind: kind, Address: bound})
		logger.Info("direct_listening", "kind", kind, "address", bound)
	}
	for _, addr := range directList {
		startListener(domain.EndpointKindLAN, addr)
	}
	for _, addr := range tailscaleList {
		startListener(domain.EndpointKindTailscale, addr)
	}
	for i := range listeners {
		srv := listeners[i].srv
		defer srv.Close()
	}
	endpointOpID := ""
	publishEndpoints := func(pctx context.Context) {
		if len(endpoints) == 0 {
			return
		}
		if endpointOpID == "" {
			endpointOpID = domain.NewID("op")
		}
		now := domain.NowMillis(domain.RealClock{})
		req, err := nodeIdentity.SignedUpdateNodeEndpointsRequest(*spaceID, *nodeID, endpointOpID, endpoints, now, now+int64(5*time.Minute/time.Millisecond))
		if err != nil {
			logger.Info("endpoint_publish_degraded", "code", errorCode(err))
			return
		}
		res, err := ctrl.UpdateNodeEndpoints(pctx, req)
		if err != nil {
			code := errorCode(err)
			logger.Info("endpoint_publish_degraded", "code", code)
			if shouldPauseGlobal(err) {
				_ = gate.Offline(localspace.PendingOp{OpKey: endpointOpID, Operation: localspace.OpRelayAuthorize})
			}
			return
		}
		logger.Info("endpoint_published", "replayed", res.GetReplayed())
	}
	if len(endpoints) > 0 {
		publishEndpoints(ctx)
	}

	if *mdnsEnabled {
		lanAddrs := make([]string, 0, len(listeners))
		for _, l := range listeners {
			if l.kind == domain.EndpointKindLAN {
				lanAddrs = append(lanAddrs, l.addr)
			}
		}
		if discovery.ShouldAnnounce(*mdnsEnabled, lanAddrs) {
			host, portStr, err := net.SplitHostPort(lanAddrs[0])
			port, _ := strconv.Atoi(portStr)
			if err == nil && port > 0 {
				authFP := sha256.Sum256(authPub)
				xFP := sha256.Sum256(node.NodeX25519Public())
				info := discovery.ServiceInfo{
					Instance: *nodeID, Space: hex.EncodeToString(authFP[:6]), NodeID: *nodeID,
					Caps: "node,commands,events", PK: hex.EncodeToString(xFP[:]),
					Host: host, Port: port,
				}
				if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
					info.IPs = []string{ip.String()}
				}
				mctx, mcancel := context.WithCancel(ctx)
				defer mcancel()
				go func() {
					if err := discovery.NewZeroconfTransport().Announce(mctx, info); err != nil {
						logger.Info("mdns_announce_degraded", "code", errorCode(err))
					}
				}()
			}
		}
	}

	if *relayURL != "" {
		token := ""
		if *relayTokenFile != "" {
			b, err := os.ReadFile(*relayTokenFile)
			if err != nil {
				os.Exit(2)
			}
			token = strings.TrimSpace(string(b))
		} else {
			token = strings.TrimSpace(os.Getenv("LEMONADE_RELAY_TOKEN"))
		}
		if token == "" {
			os.Exit(2)
		}
		var tlsCfg *tls.Config
		if *relayCA != "" {
			pemBytes, err := os.ReadFile(*relayCA)
			if err != nil {
				os.Exit(2)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pemBytes) {
				os.Exit(2)
			}
			tlsCfg = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}
		}
		tunnel, err := transport.StartTunnelNode(ctx, transport.TunnelNodeConfig{
			RelayURL: *relayURL, NodeID: *nodeID, Token: token, TLSConfig: tlsCfg, Logger: logger,
			OnDisconnect: func(error) {
				ops := []localspace.PendingOp{}
				if endpointOpID != "" {
					ops = append(ops, localspace.PendingOp{OpKey: endpointOpID, Operation: localspace.OpRelayAuthorize})
				}
				if err := gate.Offline(ops...); err != nil {
					logger.Info("control_gate_offline_skipped", "code", errorCode(err))
				}
			},
			OnConnect: func() {
				if !gate.NeedsReconnect() {
					return
				}
				go func() {
					res, err := gate.Reconnect(ctx)
					if err != nil {
						logger.Info("control_gate_reconnect_failed", "code", errorCode(err))
						return
					}
					logger.Info("control_gate_reconnected", "applied", len(res.Applied), "replayed", len(res.Replayed))
					publishEndpoints(ctx)
				}()
			},
		})
		if err != nil {
			logger.Error("relay_tunnel_config_failed", "code", errorCode(err))
			os.Exit(2)
		}
		defer tunnel.Close()
		go func() {
			for {
				conn, err := tunnel.Accept(ctx)
				if err != nil {
					return
				}
				go func(c net.Conn) {
					if err := transport.ServeTunnelStream(ctx, c, transport.TunnelStreamConfig{
						StaticPrivate: node.NodeX25519Private(), Handler: mux, Authorizer: node, Clock: domain.RealClock{},
						OnError: func(err error) { logger.Info("tunnel_stream_closed", "code", errorCode(err)) },
					}); err != nil {
						logger.Info("tunnel_stream_closed", "code", errorCode(err))
					}
				}(conn)
			}
		}()
	}

	logger.Info("node_listening", "socket", *socket)
	if err := localapi.ServeUnix(ctx, *socket, mux); err != nil {
		logger.Error("serve_failed", "code", errorCode(err))
		os.Exit(1)
	}
	logger.Info("node_stopped")
}

func cleanupListeners(listeners []directListener) {
	for _, l := range listeners {
		_ = l.srv.Close()
	}
}

func errorCode(err error) string {
	if e, ok := domain.AsError(err); ok {
		return e.Code
	}
	return "internal"
}

// shouldPauseGlobal reports whether a failed global write means the control
// plane is unreachable rather than rejecting the request itself.
func shouldPauseGlobal(err error) bool {
	if err == nil {
		return false
	}
	de, ok := domain.AsError(err)
	if !ok {
		return true
	}
	switch de.Code {
	case domain.CodeInvalidPayload, domain.CodeInvalidSignature, domain.CodeUnauthenticated,
		domain.CodeForbidden, domain.CodeRoleDenied, domain.CodeNodeRevoked,
		domain.CodeStaleEpoch, domain.CodePreconditionFailed, domain.CodeConflict,
		domain.CodeNotFound, domain.CodeIdempotencyConflict:
		return false
	}
	return true
}

type bootstrapFileConfig struct {
	DataDir            string   `json:"data_dir"`
	Socket             string   `json:"socket"`
	KeysDir            string   `json:"keys_dir"`
	ControlSocket      string   `json:"control_socket"`
	SpaceID            string   `json:"space_id"`
	NodeID             string   `json:"node_id"`
	AuthorityPublicKey string   `json:"authority_public_key"`
	DirectListen       []string `json:"direct_listen"`
	TailscaleListen    []string `json:"tailscale_listen"`
	RelayURL           string   `json:"relay_url"`
	RelayCA            string   `json:"relay_ca"`
	RelayTokenFile     string   `json:"relay_token_file"`
	WorkspaceRoot      string   `json:"workspace_root"`
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func loadBootstrapConfig(path string) (bootstrapFileConfig, error) {
	var cfg bootstrapFileConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	cfg.DataDir = expandHomePath(cfg.DataDir)
	cfg.Socket = expandHomePath(cfg.Socket)
	cfg.KeysDir = expandHomePath(cfg.KeysDir)
	cfg.ControlSocket = expandHomePath(cfg.ControlSocket)
	cfg.RelayTokenFile = expandHomePath(cfg.RelayTokenFile)
	cfg.RelayCA = expandHomePath(cfg.RelayCA)
	cfg.WorkspaceRoot = expandHomePath(cfg.WorkspaceRoot)
	return cfg, nil
}

// resolveListenList resolves port 0 on an explicit host to a concrete port so
// the existing transport validation (which rejects port 0) remains intact.
func resolveListenList(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, addr := range list {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if port == "0" {
			ln, err := transport.ListenTCP(net.JoinHostPort(host, "0"))
			if err != nil {
				return nil, err
			}
			resolvedPort := ln.Addr().(*net.TCPAddr).Port
			_ = ln.Close()
			addr = net.JoinHostPort(host, strconv.Itoa(resolvedPort))
		}
		out = append(out, addr)
	}
	return out, nil
}

func runVerifyManifest(args []string) int {
	fs := flag.NewFlagSet("verify-manifest", flag.ContinueOnError)
	manifest := fs.String("manifest", "", "manifest JSON file")
	signature := fs.String("signature-file", "", "raw Ed25519 signature file")
	payload := fs.String("payload", "", "artifact payload file")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *manifest == "" || *signature == "" || *payload == "" {
		return 1
	}
	if err := sshbootstrap.VerifySignedManifestFiles(*manifest, *signature, *payload); err != nil {
		if ce, ok := err.(*sshbootstrap.CanonicalError); ok {
			switch ce.Code {
			case sshbootstrap.CodeArtifactChecksumMismatch:
				fmt.Println(sshbootstrap.CodeArtifactChecksumMismatch)
				return 11
			default:
				fmt.Println(sshbootstrap.CodeArtifactSignatureInvalid)
				return 10
			}
		}
		return 10
	}
	return 0
}

type nodeProofOutput struct {
	NodeID        string `json:"node_id"`
	Name          string `json:"name"`
	Ed25519Public string `json:"ed25519_public"`
	X25519Public  string `json:"x25519_public"`
	Nonce         string `json:"nonce"`
	IssuedAt      int64  `json:"issued_at"`
	ExpiresAt     int64  `json:"expires_at"`
	NodeSignature string `json:"node_signature"`
}

func existingNodeID(keysDir string) string {
	entries, err := os.ReadDir(keysDir)
	if err != nil {
		return ""
	}
	found := ""
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".ed25519.key") {
			continue
		}
		id := strings.TrimSuffix(name, ".ed25519.key")
		if _, err := os.Stat(filepath.Join(keysDir, id+".x25519.key")); err != nil {
			continue
		}
		if found != "" && found != id {
			return ""
		}
		found = id
	}
	return found
}

func runNodeProof(args []string) int {
	fs := flag.NewFlagSet("node-proof", flag.ContinueOnError)
	keysDir := fs.String("keys-dir", "", "node keys directory")
	spaceID := fs.String("space-id", "", "Space ID")
	name := fs.String("name", "lemonade-node", "node display name")
	ownerDeviceID := fs.String("owner-device-id", "", "owner device ID")
	nodeID := fs.String("node-id", "", "existing node ID (optional)")
	issuedAt := fs.Int64("issued-at", 0, "proof issued at unix ms (optional)")
	expiresAt := fs.Int64("expires-at", 0, "proof expires at unix ms (optional)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *keysDir == "" || *spaceID == "" || *ownerDeviceID == "" {
		return 1
	}
	id := *nodeID
	if id == "" {
		id = existingNodeID(*keysDir)
	}
	if id == "" {
		b := make([]byte, 12)
		if _, err := rand.Read(b); err != nil {
			return 1
		}
		id = "node_" + hex.EncodeToString(b)
	}
	ctx := context.Background()
	ks, err := keystore.NewFileKeyStore(*keysDir)
	if err != nil {
		return 1
	}
	ident, err := client.LoadOrCreateIdentity(ctx, ks, id)
	if err != nil {
		return 1
	}
	now := time.Now()
	issued := now.UnixMilli()
	if *issuedAt > 0 {
		issued = *issuedAt
	}
	expires := now.Add(10 * time.Minute).UnixMilli()
	if *expiresAt > issued {
		expires = *expiresAt
	}
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return 1
	}
	nonce := hex.EncodeToString(nonceBytes)
	sig, err := ident.SignNodeRegistration(*spaceID, id, ident.EdPub, ident.XPub, *name, nonce, issued, expires)
	if err != nil {
		return 1
	}
	out := nodeProofOutput{
		NodeID: id, Name: *name,
		Ed25519Public: base64.StdEncoding.EncodeToString(ident.EdPub),
		X25519Public:  base64.StdEncoding.EncodeToString(ident.XPub),
		Nonce:         nonce, IssuedAt: issued, ExpiresAt: expires,
		NodeSignature: base64.StdEncoding.EncodeToString(sig),
	}
	enc, err := json.Marshal(out)
	if err != nil {
		return 1
	}
	fmt.Println(string(enc))
	return 0
}
