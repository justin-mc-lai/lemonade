// Command lemonade-desktop starts the local workbench UI and JSON API.
// The default launch opens a native Wails 3.1 window backed by the system
// WebView. Passing -web (or setting LEMONADE_DESKTOP_ADDR /
// LEMONADE_DESKTOP_WEB=1) runs the same handler as a bounded local HTTP
// fallback for headless development and automated tests.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lemonade-app/lemonade/adapters/claude"
	"github.com/lemonade-app/lemonade/adapters/codex"
	"github.com/lemonade-app/lemonade/adapters/opencode"
	backend "github.com/lemonade-app/lemonade/frontend/desktop/backend"
	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/control"
	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/localapi"
	"github.com/lemonade-app/lemonade/internal/localspace"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
	"github.com/lemonade-app/lemonade/internal/runtime"
	"github.com/lemonade-app/lemonade/internal/sshbootstrap"
	"github.com/lemonade-app/lemonade/internal/workspace"
	"net/http"
)

type configFile struct {
	SpaceID            string   `json:"space_id"`
	DeviceID           string   `json:"device_id"`
	NodeID             string   `json:"node_id,omitempty"`
	DeviceKeysDir      string   `json:"device_keys_dir,omitempty"`
	AuthorityPublicKey string   `json:"authority_public_key"`
	DataDir            string   `json:"data_dir"`
	ControlSocket      string   `json:"control_socket"`
	NodeSocket         string   `json:"node_socket"`
	RemoteNodeIDs      []string `json:"remote_node_ids,omitempty"`
	RelayURL           string   `json:"relay_url,omitempty"`
	RelayCAFile        string   `json:"relay_ca_file,omitempty"`
	MDNS               bool     `json:"mdns,omitempty"`

	ReleaseManifest   string   `json:"release_manifest,omitempty"`
	RelayTokenFile    string   `json:"relay_token_file,omitempty"`
	DirectListen      []string `json:"direct_listen,omitempty"`
	NodeControlSocket string   `json:"node_control_socket,omitempty"`
	TargetRegion      string   `json:"target_region,omitempty"`
	OperatorTag       string   `json:"operator_tag,omitempty"`
	PermissionCeiling string   `json:"permission_ceiling,omitempty"`
	RequestedRole     string   `json:"requested_role,omitempty"`
	NodeName          string   `json:"node_name,omitempty"`

	WorkspaceRoot     string             `json:"workspace_root,omitempty"`
	GitBin            string             `json:"git_bin,omitempty"`
	RepoSources       []repoSourceConfig `json:"repo_sources,omitempty"`
	UserCheckoutPaths []string           `json:"user_checkout_paths,omitempty"`
	CodexBin          string             `json:"codex_bin,omitempty"`
	ClaudeBin         string             `json:"claude_bin,omitempty"`
	OpenCodeBin       string             `json:"opencode_bin,omitempty"`
}

type repoSourceConfig struct {
	RepoID string `json:"repo_id"`
	Path   string `json:"path"`
}

func main() {
	configPath := flag.String("config", "", "desktop config JSON (optional on first launch)")
	webMode := flag.Bool("web", false, "serve the local HTTP fallback instead of opening the Wails WebView window")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var cfg configFile
	var embeddedControl *control.Service
	if *configPath != "" {
		configData, err := os.ReadFile(*configPath)
		if err != nil {
			log.Fatal(err)
		}
		if err := json.Unmarshal(configData, &cfg); err != nil {
			log.Fatal(err)
		}
		if err := validateConfig(&cfg, *configPath); err != nil {
			log.Fatal(err)
		}
	} else {
		// No -config: either reuse the config from a previous zero-account
		// launch, or bootstrap a local Space/identity through change-1 flows.
		var err error
		cfg, embeddedControl, err = bootstrapLocal(ctx)
		if err != nil {
			log.Fatal(err)
		}
		defer func() { _ = embeddedControl.Close() }()
	}

	runWorkbench(ctx, cfg, embeddedControl, *webMode)
}

func runWorkbench(ctx context.Context, cfg configFile, embeddedControl *control.Service, forceWeb bool) {
	keysDir := cfg.DeviceKeysDir
	if keysDir == "" {
		keysDir = filepath.Join(cfg.DataDir, "keys")
	}
	ks, err := keystore.NewFileKeyStore(keysDir)
	if err != nil {
		log.Fatal(err)
	}
	identity, err := client.LoadOrCreateIdentity(ctx, ks, cfg.DeviceID)
	if err != nil {
		log.Fatal(err)
	}
	signer := &backend.Signer{ID: identity.ID, EdPriv: identity.EdPriv}
	adapter := &backend.ClientAdapter{Identity: identity, Nodes: map[string]*client.Node{}, Clock: domain.RealClock{}}
	if cfg.ControlSocket != "" {
		adapter.Control = client.DialControl(cfg.ControlSocket)
	}
	if cfg.NodeSocket != "" {
		nodeID := cfg.NodeID
		if nodeID == "" {
			nodeID = cfg.DeviceID
		}
		adapter.Nodes[nodeID] = client.DialNode(cfg.NodeSocket)
	}
	adapter.AuthorityPublicKey = mustPub(cfg.AuthorityPublicKey)
	if adapter.Control != nil && len(cfg.RemoteNodeIDs) > 0 {
		if connector, err := buildRemoteConnector(cfg, identity, adapter.Control); err == nil {
			for _, nodeID := range cfg.RemoteNodeIDs {
				if _, local := adapter.Nodes[nodeID]; local || nodeID == "" {
					continue
				}
				view, node, err := connector.Connect(ctx, nodeID)
				if err != nil {
					log.Printf("remote node unavailable kind=%s reason=%s", view.Kind, view.Diagnostics.ReasonCode)
					continue
				}
				adapter.Nodes[nodeID] = node
			}
		} else {
			log.Printf("remote connector unavailable")
		}
	}
	if embeddedControl != nil {
		// The embedded control plane uses the production executor bound to this
		// device identity and every connected node (local socket + remote
		// connectors). The standalone lemonade-control command intentionally has
		// no executor and stays paused with superbot_executor_unavailable.
		embeddedControl.SetSuperBotExecutor(client.NewSuperBotExecutor(identity, cfg.SpaceID, adapter.Nodes))
	}
	cache := backend.NewCache(filepath.Join(cfg.DataDir, "workbench-view.json"))
	builder := backend.NewBuilder(backend.Config{Clock: domain.RealClock{}, Sources: adapter.Sources(), Detail: adapter.Detail(), Resolver: adapter})
	commander := backend.NewCommandService(domain.RealClock{}, 5*time.Minute, signer, adapter)
	commander.SetResultReader(&backend.CommandResultReaderAdapter{
		Detail: adapter, Builder: builder, Signer: signer, NodeOf: commander.NodeForCommand,
	})
	app := backend.NewApp(builder, commander, cache, cfg.SpaceID, signer, backend.AssetHandler())
	if adapter.Control != nil {
		app.SetTicketControl(adapter.Control, identity, cfg.SpaceID)
		app.SetSuperBotControl(adapter.Control, identity, cfg.SpaceID)
	}
	production, configErr := buildProductionFlow(cfg, identity, adapter.Control)
	if production != nil {
		defer production.Close()
	}
	app.SetSSHFlow(&backend.SystemSSHFlow{
		Runner: sshbootstrap.ExecRunner{}, Production: production, ConfigErrCode: configErr,
	})
	webMode := forceWeb || os.Getenv("LEMONADE_DESKTOP_WEB") == "1" || os.Getenv("LEMONADE_DESKTOP_ADDR") != ""
	if webMode {
		addr := os.Getenv("LEMONADE_DESKTOP_ADDR")
		if addr == "" {
			addr = "127.0.0.1:0"
		}
		log.Printf("desktop workbench ready (web fallback)")
		if err := backend.RunLocal(ctx, addr, app.Handler()); err != nil && ctx.Err() == nil {
			log.Fatal(err)
		}
		return
	}
	log.Printf("desktop workbench ready (wails webview)")
	if err := runWailsShell(app.Handler()); err != nil {
		log.Fatal(err)
	}
}

func buildProductionFlow(cfg configFile, identity *client.Identity, ctrl *client.Control) (*sshbootstrap.ProductionFlow, string) {
	if ctrl == nil || identity == nil {
		return nil, sshbootstrap.CodeServiceNotStarted
	}
	releaseChannel := strings.TrimSpace(cfg.ReleaseManifest)
	if releaseChannel == "" {
		// Zero-config first launch still runs the real flow with the compiled-in
		// trust anchor. The release channel is content, not a trust anchor.
		releaseChannel = filepath.Join(cfg.DataDir, "release-channel.json")
	}
	authority := mustPub(cfg.AuthorityPublicKey)
	if len(authority) != ed25519.PublicKeySize {
		return nil, sshbootstrap.CodeNodeKeyMismatch
	}
	token := ""
	if cfg.RelayTokenFile != "" {
		raw, err := os.ReadFile(cfg.RelayTokenFile)
		if err != nil {
			return nil, sshbootstrap.CodeRuntimePathUnreachable
		}
		token = strings.TrimSpace(string(raw))
	}
	nodeControlSocket := cfg.NodeControlSocket
	if nodeControlSocket == "" {
		nodeControlSocket = cfg.ControlSocket
	}
	control := &sshbootstrap.ClientProductionControl{
		Control: ctrl, Identity: identity, SpaceID: cfg.SpaceID, Clock: domain.RealClock{},
	}
	flow, err := sshbootstrap.NewProductionFlow(sshbootstrap.ProductionFlowConfig{
		DataDir:            cfg.DataDir,
		SpaceID:            cfg.SpaceID,
		DeviceID:           cfg.DeviceID,
		OperatorTag:        cfg.OperatorTag,
		TargetRegion:       cfg.TargetRegion,
		PermissionCeiling:  cfg.PermissionCeiling,
		RequestedRole:      cfg.RequestedRole,
		AuthorityPublicKey: authority,
		DeviceIdentity:     identity,
		Control:            control,
		ReleaseSource:      &sshbootstrap.ChannelReleaseSource{ManifestPath: releaseChannel},
		SSHConfigRunner:    sshbootstrap.ExecRunner{},
		RelayURL:           cfg.RelayURL,
		RelayToken:         token,
		DirectListen:       cfg.DirectListen,
		NodeControlSocket:  nodeControlSocket,
		NodeName:           cfg.NodeName,
		Clock:              domain.RealClock{},
	})
	if err != nil {
		return nil, domain.CodeInvalidPayload
	}
	return flow, ""
}

func validateConfig(cfg *configFile, path string) error {
	if cfg.SpaceID == "" || cfg.DeviceID == "" || cfg.AuthorityPublicKey == "" {
		return os.ErrInvalid
	}
	if cfg.DataDir == "" {
		cfg.DataDir = filepath.Dir(path)
	}
	return nil
}

func mustPub(s string) []byte {
	pub, err := hex.DecodeString(s)
	if err != nil || len(pub) != 32 {
		return nil
	}
	return pub
}

func buildRemoteConnector(cfg configFile, identity *client.Identity, ctrl *client.Control) (*client.Connector, error) {
	pub := mustPub(cfg.AuthorityPublicKey)
	if len(pub) != 32 {
		return nil, os.ErrInvalid
	}
	ccfg := client.ConnectorConfig{
		SpaceID: cfg.SpaceID, AuthorityPublicKey: pub, Device: identity,
		Control: ctrl, CachePath: filepath.Join(cfg.DataDir, "directory-cache.json"),
		RelayURL: cfg.RelayURL,
	}
	if cfg.RelayCAFile != "" {
		pemBytes, err := os.ReadFile(cfg.RelayCAFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, os.ErrInvalid
		}
		ccfg.RelayTLSConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}
	}
	if cfg.MDNS {
		ccfg.Discovery = discovery.NewZeroconfTransport()
	}
	return client.NewConnector(ccfg)
}

// bootstrapLocal performs the change-1 local Space and device identity flows
// in-process. It needs no account, login page, network form, provider, or API
// key. The resulting config is written 0600 so subsequent launches reuse the
// same local Space. Explicit -config still takes precedence.
func bootstrapLocal(ctx context.Context) (configFile, *control.Service, error) {
	var cfg configFile
	dataDir, err := defaultDataDir()
	if err != nil {
		return cfg, nil, err
	}
	cfg.DataDir = dataDir
	cfg.ControlSocket = filepath.Join(dataDir, "control.sock")
	cfg.NodeSocket = filepath.Join(dataDir, "node.sock")

	configPath := filepath.Join(dataDir, "desktop-config.json")

	// The setup below is idempotent: the control store keeps the Space, the
	// key stores keep device/node identities, and stale sockets are replaced.
	// Always run it so a saved config never points at dead Unix sockets.
	controlKeys, err := keystore.NewFileKeyStore(filepath.Join(dataDir, "control-keys"))
	if err != nil {
		return cfg, nil, err
	}
	controlCfg := control.Config{DataDir: filepath.Join(dataDir, "control"), Keys: controlKeys}
	controlCfg.SuperBotCommandTimeout = desktopDurationEnv("LEMONADE_DESKTOP_SUPERBOT_COMMAND_TIMEOUT")
	controlCfg.SuperBotPromptTimeout = desktopDurationEnv("LEMONADE_DESKTOP_SUPERBOT_PROMPT_TIMEOUT")
	controlCfg.SuperBotPollInterval = desktopDurationEnv("LEMONADE_DESKTOP_SUPERBOT_POLL_INTERVAL")
	controlSvc, err := control.Open(controlCfg)
	if err != nil {
		return cfg, nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = controlSvc.Close()
		}
	}()
	ctrlMux := http.NewServeMux()
	ctrlMux.Handle(lemonadev1connect.NewControlServiceHandler(localapi.NewControlHandler(controlSvc)))
	go func() {
		_ = localapi.ServeUnix(ctx, cfg.ControlSocket, ctrlMux)
	}()
	if err := waitForSocket(ctx, cfg.ControlSocket); err != nil {
		return cfg, nil, err
	}

	deviceID := localDeviceID()
	deviceKeys, err := keystore.NewFileKeyStore(filepath.Join(dataDir, "device-keys"))
	if err != nil {
		return cfg, nil, err
	}
	deviceIdentity, err := client.LoadOrCreateIdentity(ctx, deviceKeys, deviceID)
	if err != nil {
		return cfg, nil, err
	}

	ctrl := client.DialControl(cfg.ControlSocket)
	spaceID, authorityPub, err := ensureLocalSpace(ctx, controlSvc, ctrl, deviceIdentity)
	if err != nil {
		return cfg, nil, err
	}
	controlGate, err := client.NewControlGate(ctrl, deviceIdentity, spaceID, authorityPub, 72*time.Hour, localspace.VersionState{})
	if err != nil {
		return cfg, nil, err
	}
	ctrl.SetGate(controlGate)
	controlSvc.SetOfflineGate(func() bool { return !controlGate.AllowGlobalWrite() })

	nodeID := deviceID + "-node"
	nodeKeys, err := keystore.NewFileKeyStore(filepath.Join(dataDir, "node-keys"))
	if err != nil {
		return cfg, nil, err
	}
	nodeIdentity, err := client.LoadOrCreateIdentity(ctx, nodeKeys, nodeID)
	if err != nil {
		return cfg, nil, err
	}
	if err := ensureLocalNode(ctx, controlSvc, ctrl, deviceIdentity, nodeIdentity, spaceID); err != nil {
		return cfg, nil, err
	}

	dirReader := &client.DirectoryReader{Control: ctrl, Node: nodeIdentity, SpaceID: spaceID, Clock: domain.RealClock{}}
	nodeCfg, err := desktopNodeRuntimeConfig(cfg, dataDir, nodeID)
	if err != nil {
		return cfg, nil, err
	}
	nodeCfg.DataDir = filepath.Join(dataDir, "node")
	nodeCfg.NodeID = nodeID
	nodeCfg.SpaceID = spaceID
	nodeCfg.AuthorityPublicKey = authorityPub
	nodeCfg.Keys = nodeKeys
	nodeCfg.Clock = domain.RealClock{}
	nodeCfg.DirectoryClient = dirReader
	node, err := runtime.Open(ctx, nodeCfg)
	if err != nil {
		return cfg, nil, err
	}
	node.SetEvidenceIngest(func(ctx context.Context, bundle domain.EvidenceBundleShape) error {
		return backend.ForwardEvidenceBundle(ctx, ctrl, nodeIdentity, deviceIdentity, spaceID, bundle)
	})
	nodeMux := http.NewServeMux()
	nodeMux.Handle(lemonadev1connect.NewNodeServiceHandler(localapi.NewNodeHandler(node)))
	go func() {
		_ = localapi.ServeUnix(ctx, cfg.NodeSocket, nodeMux)
	}()
	if err := waitForSocket(ctx, cfg.NodeSocket); err != nil {
		return cfg, nil, err
	}

	cfg.SpaceID = spaceID
	cfg.DeviceID = deviceID
	cfg.NodeID = nodeID
	cfg.DeviceKeysDir = filepath.Join(dataDir, "device-keys")
	cfg.AuthorityPublicKey = hex.EncodeToString(authorityPub)
	if err := writeConfig(configPath, cfg); err != nil {
		return cfg, nil, err
	}
	ok = true
	return cfg, controlSvc, nil
}

// desktopNodeRuntimeConfig builds the embedded local node's adapters and
// managed workspace configuration from environment or desktop config. The
// defaults use the user's already-installed Agent CLIs and a private workspace
// root under the desktop data directory; no provider credentials are read.
func desktopNodeRuntimeConfig(cfg configFile, dataDir, nodeID string) (runtime.Config, error) {
	root := firstNonEmptyEnv("LEMONADE_DESKTOP_WORKSPACE_ROOT", cfg.WorkspaceRoot)
	if root == "" {
		root = filepath.Join(dataDir, "workspaces", nodeID)
	}
	if !filepath.IsAbs(root) {
		return runtime.Config{}, os.ErrInvalid
	}
	root = filepath.Clean(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return runtime.Config{}, err
	}
	sources, err := desktopRepoSources(cfg, root)
	if err != nil {
		return runtime.Config{}, err
	}
	checkouts, err := desktopUserCheckouts(cfg)
	if err != nil {
		return runtime.Config{}, err
	}
	return runtime.Config{
		WorkspaceRoot:     root,
		GitPath:           firstNonEmptyEnv("LEMONADE_DESKTOP_GIT_BIN", cfg.GitBin, "git"),
		RepoSources:       sources,
		UserCheckoutPaths: checkouts,
		Adapters: map[string]adapter.Adapter{
			"codex":    codex.New(firstNonEmptyEnv("LEMONADE_DESKTOP_CODEX_BIN", cfg.CodexBin, "codex")),
			"claude":   claude.New(firstNonEmptyEnv("LEMONADE_DESKTOP_CLAUDE_BIN", cfg.ClaudeBin, "claude")),
			"opencode": opencode.New(firstNonEmptyEnv("LEMONADE_DESKTOP_OPENCODE_BIN", cfg.OpenCodeBin, "opencode")),
		},
	}, nil
}

func desktopRepoSources(cfg configFile, root string) (map[string]workspace.RepoSource, error) {
	out := map[string]workspace.RepoSource{}
	entries := cfg.RepoSources
	if raw := strings.TrimSpace(os.Getenv("LEMONADE_DESKTOP_REPO_SOURCES")); raw != "" {
		entries = nil
		for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
			repoID, path, ok := strings.Cut(strings.TrimSpace(item), "=")
			if !ok || repoID == "" || path == "" {
				return nil, os.ErrInvalid
			}
			entries = append(entries, repoSourceConfig{RepoID: repoID, Path: path})
		}
	}
	for _, e := range entries {
		if e.RepoID == "" || e.Path == "" || !filepath.IsAbs(e.Path) {
			return nil, os.ErrInvalid
		}
		clean := filepath.Clean(e.Path)
		rel, err := filepath.Rel(root, clean)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, os.ErrInvalid
		}
		out[e.RepoID] = workspace.RepoSource{RepoID: e.RepoID, Path: clean}
	}
	return out, nil
}

func desktopUserCheckouts(cfg configFile) ([]string, error) {
	paths := cfg.UserCheckoutPaths
	if raw := strings.TrimSpace(os.Getenv("LEMONADE_DESKTOP_USER_CHECKOUTS")); raw != "" {
		paths = nil
		for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
			paths = append(paths, strings.TrimSpace(item))
		}
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return nil, os.ErrInvalid
		}
		out = append(out, filepath.Clean(p))
	}
	return out, nil
}

func firstNonEmptyEnv(envKey string, values ...string) string {
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v
	}
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func desktopDurationEnv(envKey string) time.Duration {
	raw := strings.TrimSpace(os.Getenv(envKey))
	if raw == "" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

func defaultDataDir() (string, error) {
	if dir := os.Getenv("LEMONADE_DESKTOP_HOME"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".lemonade", "desktop"), nil
}

func localDeviceID() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return "dev_" + sanitizeID(h)
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		return "dev_" + sanitizeID(u.Username)
	}
	return "dev_local"
}

func sanitizeID(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return "local"
	}
	return string(out)
}

func ensureLocalSpace(ctx context.Context, svc *control.Service, ctrl *client.Control, id *client.Identity) (string, []byte, error) {
	if spaceID, pub := readSpaceFromControl(svc); spaceID != "" {
		return spaceID, pub, nil
	}
	issued := domain.NowMillis(domain.RealClock{})
	req, err := id.SignedInitRequest("本机空间", domain.NewID("nonce"), domain.NewID("init"), issued, issued+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return "", nil, err
	}
	res, err := ctrl.InitializeSpace(ctx, req)
	if err != nil {
		return "", nil, err
	}
	return res.GetSpaceId(), res.GetAuthorityPublicKey(), nil
}

// readSpaceFromControl reads the already-initialized local Space directly
// from the control store. It handles a partial prior bootstrap where the
// Space exists but the desktop config was not yet written. Only the space id
// and public authority key are read; no private key material leaves the store.
func readSpaceFromControl(svc *control.Service) (string, []byte) {
	var spaceID string
	err := svc.DB().ReadDB().QueryRow(`SELECT space_id FROM spaces WHERE id = 1`).Scan(&spaceID)
	if err != nil || spaceID == "" {
		return "", nil
	}
	pub := svc.AuthorityPublicKey()
	if len(pub) != ed25519.PublicKeySize {
		return "", nil
	}
	return spaceID, pub
}

func ensureLocalNode(ctx context.Context, svc *control.Service, ctrl *client.Control, owner, node *client.Identity, spaceID string) error {
	var count int
	if err := svc.DB().ReadDB().QueryRow(`SELECT COUNT(*) FROM nodes WHERE node_id = ?`, node.ID).Scan(&count); err == nil && count > 0 {
		return nil
	}
	issued := domain.NowMillis(domain.RealClock{})
	nonce := domain.NewID("nonce")
	nodeSig, err := node.SignNodeRegistration(spaceID, node.ID, node.EdPub, node.XPub, "本机", nonce, issued, issued+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return err
	}
	req, err := owner.SignedRegisterNodeRequest(spaceID, node.ID, node.EdPub, node.XPub, "本机", nonce,
		issued, issued+int64(5*time.Minute/time.Millisecond), nodeSig, domain.NewID("op"),
		issued, issued+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return err
	}
	_, err = ctrl.RegisterNode(ctx, req)
	return err
}

func waitForSocket(ctx context.Context, path string) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		if info, err := os.Stat(path); err == nil {
			if info.IsDir() {
				return fmt.Errorf("socket path is a directory: %s", path)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return fmt.Errorf("socket did not appear: %s", path)
		case <-ticker.C:
		}
	}
}

func writeConfig(path string, cfg configFile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
