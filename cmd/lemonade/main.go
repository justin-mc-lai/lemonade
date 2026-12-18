package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "init":
		err = cmdInit(ctx, os.Args[2:])
	case "invite":
		err = cmdInvite(ctx, os.Args[2:])
	case "device":
		err = cmdDevice(ctx, os.Args[2:])
	case "node":
		err = cmdNode(ctx, os.Args[2:])
	case "snapshot":
		err = cmdSnapshot(ctx, os.Args[2:])
	case "connect":
		err = cmdConnect(ctx, os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", errorText(err))
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: lemonade <init|invite|device|node|snapshot|connect> [flags]")
	fmt.Fprintln(os.Stderr, "  init      initialize the local Space with a new owner device key")
	fmt.Fprintln(os.Stderr, "  invite    create|claim|approve|revoke a one-time invite")
	fmt.Fprintln(os.Stderr, "  device    update|revoke a device")
	fmt.Fprintln(os.Stderr, "  node      register|revoke|snapshot a node")
	fmt.Fprintln(os.Stderr, "  snapshot  fetch the signed directory snapshot as a node")
	fmt.Fprintln(os.Stderr, "  connect   connect to a node through bounded direct/relay path selection")
}

func now() int64 { return time.Now().UnixMilli() }

func openIdentity(ctx context.Context, keysDir, id string) (*client.Identity, error) {
	ks, err := keystore.NewFileKeyStore(keysDir)
	if err != nil {
		return nil, err
	}
	return client.LoadOrCreateIdentity(ctx, ks, id)
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

func errorText(err error) string {
	if e, ok := domain.AsError(err); ok {
		return e.Code
	}
	s := err.Error()
	if i := strings.Index(s, ": "); i >= 0 {
		return s[:i] + ": " + s[i+2:]
	}
	return s
}

func cmdInit(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	controlSocket := fs.String("control-socket", "", "control socket")
	keysDir := fs.String("keys-dir", "", "device keys directory")
	deviceID := fs.String("device-id", "", "owner device id")
	spaceName := fs.String("space-name", "My Space", "Space name")
	idem := fs.String("idempotency-key", "", "idempotency key (default random)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *controlSocket == "" || *keysDir == "" || *deviceID == "" {
		return fmt.Errorf("--control-socket, --keys-dir and --device-id are required")
	}
	id, err := openIdentity(ctx, *keysDir, *deviceID)
	if err != nil {
		return err
	}
	key := *idem
	if key == "" {
		key = domain.NewID("init")
	}
	issued := now()
	req, err := id.SignedInitRequest(*spaceName, domain.NewID("nonce"), key, issued, issued+5*60*1000)
	if err != nil {
		return err
	}
	res, err := client.DialControl(*controlSocket).InitializeSpace(ctx, req)
	if err != nil {
		return err
	}
	return printJSON(map[string]any{
		"space_id": res.GetSpaceId(), "authority_public_key": hex.EncodeToString(res.GetAuthorityPublicKey()),
		"authority_fingerprint": res.GetAuthorityFingerprint(),
		"auth_version":          res.GetAuthVersion(), "directory_seq": res.GetDirectorySeq(),
	})
}

func cmdInvite(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("invite subcommand required: create|claim|approve|revoke")
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("invite create", flag.ContinueOnError)
		socket := fs.String("control-socket", "", "")
		keysDir := fs.String("keys-dir", "", "")
		deviceID := fs.String("device-id", "", "")
		spaceID := fs.String("space-id", "", "")
		role := fs.String("role", "collaborator", "")
		scopeAll := fs.Bool("scope-all", true, "")
		scopeNodes := fs.String("scope-nodes", "", "comma-separated node ids when --scope-all=false")
		ttl := fs.Duration("ttl", 10*time.Minute, "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		id, err := openIdentity(ctx, *keysDir, *deviceID)
		if err != nil {
			return err
		}
		scope := domain.NodeScope{All: *scopeAll, NodeIDs: splitList(*scopeNodes)}
		issued := now()
		req, err := id.SignedIssueInviteRequest(*spaceID, domain.NewID("op"), *role, scope, issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		res, err := client.DialControl(*socket).IssueInvite(ctx, req)
		if err != nil {
			return err
		}
		_ = ttl
		return printJSON(map[string]any{
			"invite_id": res.GetInviteId(), "token": res.GetToken(), "token_returned": res.GetTokenReturned(),
			"role": res.GetRole(), "status": res.GetStatus(), "expires_at": res.GetExpiresAt(),
		})
	case "claim":
		fs := flag.NewFlagSet("invite claim", flag.ContinueOnError)
		socket := fs.String("control-socket", "", "")
		keysDir := fs.String("keys-dir", "", "")
		deviceID := fs.String("device-id", "", "")
		token := fs.String("token", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		id, err := openIdentity(ctx, *keysDir, *deviceID)
		if err != nil {
			return err
		}
		issued := now()
		req, err := id.SignedClaimRequest(*token, domain.NewID("nonce"), issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		res, err := client.DialControl(*socket).ClaimInvite(ctx, req)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"claim_id": res.GetClaimId(), "invite_id": res.GetInviteId(), "status": res.GetStatus(), "expires_at": res.GetExpiresAt()})
	case "approve":
		fs := flag.NewFlagSet("invite approve", flag.ContinueOnError)
		socket := fs.String("control-socket", "", "")
		keysDir := fs.String("keys-dir", "", "")
		deviceID := fs.String("device-id", "", "")
		spaceID := fs.String("space-id", "", "")
		claimID := fs.String("claim-id", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		id, err := openIdentity(ctx, *keysDir, *deviceID)
		if err != nil {
			return err
		}
		issued := now()
		req, err := id.SignedApproveInviteClaimRequest(*spaceID, domain.NewID("op"), *claimID, issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		res, err := client.DialControl(*socket).ApproveInviteClaim(ctx, req)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"device_id": res.GetDeviceId(), "role": res.GetRole(), "auth_version": res.GetAuthVersion(), "directory_seq": res.GetDirectorySeq()})
	case "revoke":
		fs := flag.NewFlagSet("invite revoke", flag.ContinueOnError)
		socket := fs.String("control-socket", "", "")
		keysDir := fs.String("keys-dir", "", "")
		deviceID := fs.String("device-id", "", "")
		spaceID := fs.String("space-id", "", "")
		inviteID := fs.String("invite-id", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		id, err := openIdentity(ctx, *keysDir, *deviceID)
		if err != nil {
			return err
		}
		issued := now()
		req, err := id.SignedRevokeInviteRequest(*spaceID, domain.NewID("op"), *inviteID, issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		res, err := client.DialControl(*socket).RevokeInvite(ctx, req)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"invite_id": res.GetInviteId(), "status": res.GetStatus(), "auth_version": res.GetAuthVersion(), "directory_seq": res.GetDirectorySeq()})
	default:
		return fmt.Errorf("unknown invite subcommand %q", args[0])
	}
}

func cmdDevice(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("device subcommand required: update|revoke")
	}
	fs := flag.NewFlagSet("device "+args[0], flag.ContinueOnError)
	socket := fs.String("control-socket", "", "")
	keysDir := fs.String("keys-dir", "", "")
	deviceID := fs.String("device-id", "", "")
	spaceID := fs.String("space-id", "", "")
	target := fs.String("target", "", "")
	role := fs.String("role", "collaborator", "")
	scopeAll := fs.Bool("scope-all", true, "")
	scopeNodes := fs.String("scope-nodes", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	id, err := openIdentity(ctx, *keysDir, *deviceID)
	if err != nil {
		return err
	}
	issued := now()
	switch args[0] {
	case "update":
		scope := domain.NodeScope{All: *scopeAll, NodeIDs: splitList(*scopeNodes)}
		req, err := id.SignedUpdateDeviceAuthorizationRequest(*spaceID, domain.NewID("op"), *target, *role, scope, issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		res, err := client.DialControl(*socket).UpdateDeviceAuthorization(ctx, req)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"device_id": res.GetDeviceId(), "role": res.GetRole(), "auth_version": res.GetAuthVersion(), "directory_seq": res.GetDirectorySeq()})
	case "revoke":
		req, err := id.SignedRevokeDeviceRequest(*spaceID, domain.NewID("op"), *target, issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		res, err := client.DialControl(*socket).RevokeDevice(ctx, req)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"target_device_id": res.GetTargetDeviceId(), "status": res.GetStatus(), "auth_version": res.GetAuthVersion(), "directory_seq": res.GetDirectorySeq()})
	default:
		return fmt.Errorf("unknown device subcommand %q", args[0])
	}
}

func cmdNode(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("node subcommand required: register|revoke|snapshot")
	}
	switch args[0] {
	case "register":
		fs := flag.NewFlagSet("node register", flag.ContinueOnError)
		socket := fs.String("control-socket", "", "")
		ownerKeysDir := fs.String("keys-dir", "", "")
		ownerDeviceID := fs.String("device-id", "", "")
		nodeKeysDir := fs.String("node-keys-dir", "", "")
		spaceID := fs.String("space-id", "", "")
		nodeID := fs.String("node-id", "", "")
		name := fs.String("name", "node", "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		owner, err := openIdentity(ctx, *ownerKeysDir, *ownerDeviceID)
		if err != nil {
			return err
		}
		node, err := openIdentity(ctx, *nodeKeysDir, *nodeID)
		if err != nil {
			return err
		}
		issued := now()
		nonce := domain.NewID("nonce")
		nodeSig, err := node.SignNodeRegistration(*spaceID, *nodeID, node.EdPub, node.XPub, *name, nonce, issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		req, err := owner.SignedRegisterNodeRequest(*spaceID, *nodeID, node.EdPub, node.XPub, *name, nonce, issued, issued+5*60*1000, nodeSig, domain.NewID("op"), issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		res, err := client.DialControl(*socket).RegisterNode(ctx, req)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{
			"node_id": res.GetNodeId(), "space_id": res.GetSpaceId(),
			"authority_public_key":  hex.EncodeToString(res.GetAuthorityPublicKey()),
			"authority_fingerprint": res.GetAuthorityFingerprint(),
			"auth_version":          res.GetAuthVersion(), "directory_seq": res.GetDirectorySeq(),
		})
	case "revoke":
		fs := flag.NewFlagSet("node revoke", flag.ContinueOnError)
		socket := fs.String("control-socket", "", "")
		keysDir := fs.String("keys-dir", "", "")
		deviceID := fs.String("device-id", "", "")
		spaceID := fs.String("space-id", "", "")
		nodeID := fs.String("node-id", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		id, err := openIdentity(ctx, *keysDir, *deviceID)
		if err != nil {
			return err
		}
		issued := now()
		req, err := id.SignedRevokeNodeRequest(*spaceID, domain.NewID("op"), *nodeID, issued, issued+5*60*1000)
		if err != nil {
			return err
		}
		res, err := client.DialControl(*socket).RevokeNode(ctx, req)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"node_id": res.GetNodeId(), "status": res.GetStatus(), "auth_version": res.GetAuthVersion(), "directory_seq": res.GetDirectorySeq()})
	case "snapshot":
		return cmdSnapshot(ctx, args[1:])
	default:
		return fmt.Errorf("unknown node subcommand %q", args[0])
	}
}

func cmdSnapshot(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	socket := fs.String("control-socket", "", "")
	nodeKeysDir := fs.String("node-keys-dir", "", "")
	nodeID := fs.String("node-id", "", "")
	spaceID := fs.String("space-id", "", "")
	authorityKey := fs.String("authority-public-key", "", "optional authority key to verify the snapshot")
	if err := fs.Parse(args); err != nil {
		return err
	}
	node, err := openIdentity(ctx, *nodeKeysDir, *nodeID)
	if err != nil {
		return err
	}
	issued := now()
	rr, err := node.SignedReadRequest(domain.SignerKindNode, *spaceID, domain.TargetServiceControl, domain.RequestKindDirectorySnapshot, "", nil, issued, issued+5*60*1000)
	if err != nil {
		return err
	}
	snap, err := client.DialControl(*socket).GetDirectorySnapshot(ctx, rr)
	if err != nil {
		return err
	}
	if *authorityKey != "" {
		pub, err := hex.DecodeString(*authorityKey)
		if err != nil || len(pub) != 32 {
			return fmt.Errorf("invalid --authority-public-key")
		}
		if _, err := domain.VerifyDirectorySnapshot(pub, snap.Blob, snap.Signature); err != nil {
			return fmt.Errorf("snapshot verification failed: %v", err)
		}
	}
	return printJSON(map[string]any{
		"directory_seq": snap.DirectorySeq, "auth_version": snap.AuthVersion,
		"issued_at": snap.IssuedAt, "valid_until": snap.ValidUntil,
		"digest": hex.EncodeToString(snap.Digest),
	})
}

func cmdConnect(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	socket := fs.String("control-socket", "", "control socket")
	keysDir := fs.String("keys-dir", "", "device keys directory")
	deviceID := fs.String("device-id", "", "device id")
	spaceID := fs.String("space-id", "", "Space ID")
	authorityKey := fs.String("authority-public-key", "", "Space authority Ed25519 public key (hex)")
	nodeID := fs.String("node-id", "", "target node ID")
	cacheFile := fs.String("cache-file", "", "directory cache file path")
	relayURL := fs.String("relay-url", "", "relay base URL for fallback")
	relayCA := fs.String("relay-ca", "", "CA PEM file for relay TLS verification")
	mdns := fs.Bool("mdns", false, "browse local mDNS candidates")
	var parsedQR []struct{ kind, address string }
	fs.Func("qr-hint", "extra QR/invite candidate as kind=host:port (repeatable)", func(v string) error {
		kind, addr, ok := strings.Cut(v, "=")
		if !ok || kind == "" || addr == "" {
			return fmt.Errorf("invalid --qr-hint")
		}
		parsedQR = append(parsedQR, struct{ kind, address string }{kind, addr})
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	var qrHints []client.QRHint
	for _, h := range parsedQR {
		qrHints = append(qrHints, client.QRHint{NodeID: *nodeID, Kind: h.kind, Address: h.address})
	}
	if *socket == "" || *keysDir == "" || *deviceID == "" || *spaceID == "" || *authorityKey == "" || *nodeID == "" {
		return fmt.Errorf("--control-socket, --keys-dir, --device-id, --space-id, --authority-public-key and --node-id are required")
	}
	authPub, err := hex.DecodeString(*authorityKey)
	if err != nil || len(authPub) != 32 {
		return fmt.Errorf("invalid --authority-public-key")
	}
	id, err := openIdentity(ctx, *keysDir, *deviceID)
	if err != nil {
		return err
	}
	var tlsCfg *tls.Config
	if *relayCA != "" {
		pemBytes, err := os.ReadFile(*relayCA)
		if err != nil {
			return err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return fmt.Errorf("invalid --relay-ca")
		}
		tlsCfg = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}
	}
	cfg := client.ConnectorConfig{
		SpaceID: *spaceID, AuthorityPublicKey: authPub, Device: id,
		Control: client.DialControl(*socket), CachePath: *cacheFile,
		QRHints: qrHints, RelayURL: *relayURL, RelayTLSConfig: tlsCfg,
	}
	if *mdns {
		cfg.Discovery = discovery.NewZeroconfTransport()
	}
	connector, err := client.NewConnector(cfg)
	if err != nil {
		return err
	}
	view, node, err := connector.Connect(ctx, *nodeID)
	if view.Conn != nil {
		defer func() { _ = view.Conn.Close() }()
	}
	if err != nil {
		_ = printJSON(view)
		return err
	}
	_ = node
	return printJSON(view)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var _ = lemonadev1.ErrorDetail{}
