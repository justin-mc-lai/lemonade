package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/lemonade-app/lemonade/internal/transport"
)

func main() {
	listen := flag.String("listen", "", "TLS listen address host:port")
	certFile := flag.String("tls-cert-file", "", "TLS certificate file")
	keyFile := flag.String("tls-key-file", "", "TLS private key file")
	tokenFile := flag.String("relay-token-file", "", "file containing the tunnel bearer token")
	flag.Parse()
	if *listen == "" || *certFile == "" || *keyFile == "" {
		os.Exit(2)
	}
	token := ""
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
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
	cert, err := tls.LoadX509KeyPair(*certFile, *keyFile)
	if err != nil {
		os.Exit(2)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	relay, err := transport.NewRelayServer(transport.RelayConfig{Token: token, Logger: logger})
	if err != nil {
		os.Exit(2)
	}
	defer relay.Close()
	ln, err := transport.ListenTCP(*listen)
	if err != nil {
		os.Exit(1)
	}
	tlsLn := tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13})
	srv := &http.Server{Handler: relay.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(tlsLn) }()
	logger.Info("relay_listening", "listen", *listen)
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		_ = relay.Close()
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			os.Exit(1)
		}
	}
}
