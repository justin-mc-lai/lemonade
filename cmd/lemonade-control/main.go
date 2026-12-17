package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/lemonade-app/lemonade/internal/control"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/localapi"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
)

func main() {
	dataDir := flag.String("data-dir", "", "control data directory (created 0700)")
	socket := flag.String("socket", "", "local Unix socket path (default <data-dir>/control.sock)")
	inviteTTL := flag.Duration("invite-ttl", 10*time.Minute, "invite lifetime")
	offlineGrace := flag.Duration("offline-grace", 72*time.Hour, "signed directory snapshot validity")
	renewalLead := flag.Duration("renewal-lead", 12*time.Hour, "snapshot renewal lead time")
	readTTL := flag.Duration("read-request-ttl", 5*time.Minute, "signed read request lifetime")
	flag.Parse()
	if *dataDir == "" {
		os.Exit(2)
	}
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		os.Exit(1)
	}
	if *socket == "" {
		*socket = filepath.Join(*dataDir, "control.sock")
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ks, err := keystore.NewFileKeyStore(filepath.Join(*dataDir, "keys"))
	if err != nil {
		logger.Error("keystore_failed")
		os.Exit(1)
	}
	svc, err := control.Open(control.Config{
		DataDir: *dataDir, Clock: domain.RealClock{}, Keys: ks,
		InviteTTL: *inviteTTL, OfflineGrace: *offlineGrace, RenewalLead: *renewalLead,
		ReadRequestTTL: *readTTL, Logger: logger,
	})
	if err != nil {
		logger.Error("control_open_failed", "code", errorCode(err))
		os.Exit(1)
	}
	defer svc.Close()
	mux := http.NewServeMux()
	mux.Handle(lemonadev1connect.NewControlServiceHandler(localapi.NewControlHandler(svc)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("control_listening", "socket", *socket)
	if err := localapi.ServeUnix(ctx, *socket, mux); err != nil {
		logger.Error("serve_failed", "code", errorCode(err))
		os.Exit(1)
	}
	logger.Info("control_stopped")
}

func errorCode(err error) string {
	if e, ok := domain.AsError(err); ok {
		return e.Code
	}
	return "internal"
}
