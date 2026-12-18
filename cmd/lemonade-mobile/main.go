// Command lemonade-mobile runs the mobile companion HTTP surface and its real
// pairing, signed-read projection, node-confirmed approval, push-boundary,
// offline-gate and append-only audit wiring.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	mobileui "github.com/lemonade-app/lemonade/frontend/mobile"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/mobile"
)

func main() {
	var (
		dataDir        = flag.String("data-dir", "", "mobile companion data directory")
		listenAddr     = flag.String("listen", envOr("LEMONADE_MOBILE_ADDR", "127.0.0.1:0"), "local HTTP listen address")
		controlSocket  = flag.String("control-socket", "", "local control Unix socket")
		keysDir        = flag.String("keys-dir", "", "device keys directory (default <data-dir>/keys)")
		deviceID       = flag.String("device-id", "", "stable mobile device id (generated when empty)")
		spaceID        = flag.String("space-id", "", "expected Space id (optional)")
		authorityKey   = flag.String("authority-public-key", "", "expected Space authority Ed25519 public key (hex, optional)")
		relayURL       = flag.String("relay-url", "", "relay base URL for fallback")
		relayCA        = flag.String("relay-ca", "", "CA PEM file for relay TLS verification")
		mdns           = flag.Bool("mdns", false, "browse local discovery candidates")
		offlineGrace   = flag.Duration("offline-grace", 72*time.Hour, "offline credential reuse grace")
		readTTL        = flag.Duration("read-ttl", 5*time.Minute, "signed read request TTL")
		confirmTimeout = flag.Duration("confirm-timeout", 3*time.Second, "node confirmation timeout")
	)
	var qrHints []client.QRHint
	flag.Func("qr-hint", "extra QR/invite candidate as node_id=kind=host:port (repeatable)", func(v string) error {
		nodePart, rest, ok := strings.Cut(v, "=")
		if !ok || nodePart == "" || rest == "" {
			return fmt.Errorf("invalid --qr-hint")
		}
		kind, addr, ok := strings.Cut(rest, "=")
		if !ok || kind == "" || addr == "" {
			return fmt.Errorf("invalid --qr-hint")
		}
		qrHints = append(qrHints, client.QRHint{NodeID: nodePart, Kind: kind, Address: addr})
		return nil
	})
	flag.Parse()

	if *dataDir == "" || *controlSocket == "" {
		log.Fatal("--data-dir and --control-socket are required")
	}
	var tlsCfg *tls.Config
	if *relayCA != "" {
		pemBytes, err := os.ReadFile(*relayCA)
		if err != nil {
			log.Fatal(err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			log.Fatal("invalid --relay-ca")
		}
		tlsCfg = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}
	}
	var authority []byte
	if *authorityKey != "" {
		decoded, err := hex.DecodeString(strings.TrimSpace(*authorityKey))
		if err != nil || len(decoded) != 32 {
			log.Fatal("invalid --authority-public-key")
		}
		authority = decoded
	}
	cfg := mobile.Config{
		DataDir: *dataDir, ControlSocket: *controlSocket, KeysDir: *keysDir,
		DeviceID: *deviceID, SpaceID: *spaceID, AuthorityPublicKey: authority,
		RelayURL: *relayURL, RelayTLSConfig: tlsCfg, QRHints: qrHints,
		OfflineGrace: *offlineGrace, ReadTTL: *readTTL, ConfirmTimeout: *confirmTimeout,
		Assets: mobileui.AssetHandler(),
	}
	if *mdns {
		cfg.Discovery = discovery.NewZeroconfTransport()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	svc, err := mobile.NewService(ctx, cfg)
	if err != nil {
		log.Fatal(stableCode(err))
	}
	defer func() { _ = svc.Close() }()

	if err := mobileui.RunLocal(ctx, *listenAddr, svc.Handler(), func(addr string) {
		log.Printf("mobile companion ready addr=%s", addr)
	}); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func stableCode(err error) string {
	if de, ok := domain.AsError(err); ok && de.Code != "" {
		return de.Code
	}
	return "startup_failed"
}
