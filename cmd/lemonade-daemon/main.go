package main

import (
	"context"
	"encoding/hex"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/localapi"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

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
	flag.Parse()
	if *dataDir == "" || *controlSocket == "" || *spaceID == "" || *nodeID == "" || *authorityKey == "" {
		os.Exit(2)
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
	authPub, err := hex.DecodeString(*authorityKey)
	if err != nil || len(authPub) != 32 {
		os.Exit(2)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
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
	dirReader := &client.DirectoryReader{Control: ctrl, Node: nodeIdentity, SpaceID: *spaceID, Clock: domain.RealClock{}}
	node, err := runtime.Open(ctx, runtime.Config{
		DataDir: *dataDir, NodeID: *nodeID, SpaceID: *spaceID, AuthorityPublicKey: authPub,
		Keys: ks, Clock: domain.RealClock{}, DirectoryClient: dirReader,
		ApprovalTTL: *approvalTTL, ReadRequestTTL: *readTTL, OfflineGrace: *offlineGrace,
		RetentionCount: *retentionCount, RetentionDuration: *retentionDuration,
		Logger: logger,
	})
	if err != nil {
		logger.Error("node_open_failed", "code", errorCode(err))
		os.Exit(1)
	}
	defer node.Close()
	mux := http.NewServeMux()
	mux.Handle(lemonadev1connect.NewNodeServiceHandler(localapi.NewNodeHandler(node)))
	logger.Info("node_listening", "socket", *socket)
	if err := localapi.ServeUnix(ctx, *socket, mux); err != nil {
		logger.Error("serve_failed", "code", errorCode(err))
		os.Exit(1)
	}
	logger.Info("node_stopped")
}

func errorCode(err error) string {
	if e, ok := domain.AsError(err); ok {
		return e.Code
	}
	return "internal"
}
