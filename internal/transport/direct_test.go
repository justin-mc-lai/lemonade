package transport

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestValidateDirectListenAddress(t *testing.T) {
	for _, bad := range []string{"", ":8080", "0.0.0.0:8080", "[::]:8080", "*:8080", "127.0.0.1:0x10", "127.0.0.1", "127.0.0.1:0"} {
		if err := ValidateDirectListenAddress(bad); err == nil {
			t.Fatalf("expected reject %q", bad)
		}
	}
	for _, good := range []string{"127.0.0.1:8080", "[::1]:8443", "localhost:9000"} {
		if err := ValidateDirectListenAddress(good); err != nil {
			t.Fatalf("expected accept %q: %v", good, err)
		}
	}
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestDirectTLSNoiseHTTP2(t *testing.T) {
	dev, _, _ := makeDevice(t)
	serverPriv, serverPub := makeNodeKey(t)
	authz := &fakeAuthorizer{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Echo", r.Header.Get("X-Test"))
		_, _ = w.Write([]byte("echo:" + string(b)))
	})
	srv, err := StartDirectServer(context.Background(), DirectServerConfig{
		ListenAddr: freeTCPAddr(t), StaticPrivate: serverPriv, Handler: handler, Authorizer: authz,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := DialDirect(ctx, DirectDialConfig{
		Address: srv.Addr().String(), SpaceID: "space_1", NodeID: "node_1",
		NodeX25519Public: serverPub, Device: dev,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if err := conn.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/echo", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Test", "v")
	resp, err := conn.HTTPClient().Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "echo:hello" || resp.Header.Get("X-Echo") != "v" {
		t.Fatalf("unexpected response %q %q", body, resp.Header.Get("X-Echo"))
	}
}

func TestDirectWrongNodeKeyRejected(t *testing.T) {
	dev, _, _ := makeDevice(t)
	serverPriv, _ := makeNodeKey(t)
	_, wrongPub := makeNodeKey(t)
	srv, err := StartDirectServer(context.Background(), DirectServerConfig{
		ListenAddr: freeTCPAddr(t), StaticPrivate: serverPriv,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}), Authorizer: &fakeAuthorizer{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = DialDirect(ctx, DirectDialConfig{
		Address: srv.Addr().String(), SpaceID: "space_1", NodeID: "node_1",
		NodeX25519Public: wrongPub, Device: dev,
	})
	if err == nil {
		t.Fatal("expected wrong node key failure")
	}
}

func TestDirectAuthFailureRejected(t *testing.T) {
	dev, _, _ := makeDevice(t)
	serverPriv, serverPub := makeNodeKey(t)
	srv, err := StartDirectServer(context.Background(), DirectServerConfig{
		ListenAddr: freeTCPAddr(t), StaticPrivate: serverPriv,
		Handler:    http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}),
		Authorizer: &fakeAuthorizer{err: domain.Err(domain.CodeMembershipRevoked)},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = DialDirect(ctx, DirectDialConfig{
		Address: srv.Addr().String(), SpaceID: "space_1", NodeID: "node_1",
		NodeX25519Public: serverPub, Device: dev,
	})
	if err == nil {
		t.Fatal("expected auth failure")
	}
	if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeMembershipRevoked {
		t.Fatalf("error: %v", err)
	}
}

func TestGenerateSelfSignedCertificateEd25519(t *testing.T) {
	cert, err := GenerateSelfSignedCertificate()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cert.PrivateKey.(ed25519.PrivateKey); !ok {
		t.Fatalf("expected ed25519 private key, got %T", cert.PrivateKey)
	}
	_ = rand.Reader
}
