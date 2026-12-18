package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"flag"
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
	dataDir := flag.String("data-dir", "", "node data directory (created 0700)")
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
	if *dataDir == "" || *controlSocket == "" || *spaceID == "" || *nodeID == "" || *authorityKey == "" {
		os.Exit(2)
	}
	if len(directList)+len(tailscaleList) > domain.MaxEndpointHints {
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
	mux := http.NewServeMux()
	mux.Handle(lemonadev1connect.NewNodeServiceHandler(localapi.NewNodeHandler(node)))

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
