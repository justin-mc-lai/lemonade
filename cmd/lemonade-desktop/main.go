// Command lemonade-desktop starts the local workbench UI and JSON API.
// Wails 3.1 is unavailable offline in this environment; the launcher serves
// the bounded local HTML fallback through the same view models and API that a
// Wails/WebView shell would bind.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	backend "github.com/lemonade-app/lemonade/frontend/desktop/backend"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
)

type configFile struct {
	SpaceID            string `json:"space_id"`
	DeviceID           string `json:"device_id"`
	AuthorityPublicKey string `json:"authority_public_key"`
	DataDir            string `json:"data_dir"`
	ControlSocket      string `json:"control_socket"`
	NodeSocket         string `json:"node_socket"`
}

func main() {
	configPath := flag.String("config", "", "desktop config JSON")
	flag.Parse()
	if *configPath == "" {
		log.Fatal("missing -config")
	}
	configData, err := os.ReadFile(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	var cfg configFile
	if err := json.Unmarshal(configData, &cfg); err != nil {
		log.Fatal(err)
	}
	if err := validateConfig(&cfg, *configPath); err != nil {
		log.Fatal(err)
	}
	ks, err := keystore.NewFileKeyStore(filepath.Join(cfg.DataDir, "keys"))
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	identity, err := client.LoadOrCreateIdentity(ctx, ks, cfg.DeviceID)
	if err != nil {
		log.Fatal(err)
	}
	signer := &backend.Signer{ID: identity.ID, EdPriv: identity.EdPriv}
	adapter := &backend.ClientAdapter{Identity: identity, Nodes: map[string]*client.Node{}}
	if cfg.ControlSocket != "" {
		adapter.Control = client.DialControl(cfg.ControlSocket)
	}
	if cfg.NodeSocket != "" {
		adapter.Nodes[cfg.DeviceID] = client.DialNode(cfg.NodeSocket)
	}
	adapter.AuthorityPublicKey = mustPub(cfg.AuthorityPublicKey)
	cache := backend.NewCache(filepath.Join(cfg.DataDir, "workbench-view.json"))
	builder := backend.NewBuilder(backend.Config{Clock: domain.RealClock{}, Sources: adapter.Sources()})
	commander := backend.NewCommandService(domain.RealClock{}, 5*time.Minute, signer, adapter)
	app := backend.NewApp(builder, commander, cache, cfg.SpaceID, signer, backend.AssetHandler())
	log.Printf("desktop workbench ready")
	if err := backend.RunLocal(ctx, "127.0.0.1:0", app.Handler()); err != nil {
		log.Fatal(err)
	}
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
