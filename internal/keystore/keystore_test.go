package keystore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestFileKeyStorePermissionsAndRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	ks, err := NewFileKeyStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode: %v %v", info.Mode().Perm(), err)
	}
	ed1, err := ks.GetOrCreate(ctx, "dev_1", KindEd25519)
	if err != nil || len(ed1) != 64 {
		t.Fatalf("ed25519 create: %v len=%d", err, len(ed1))
	}
	ed2, err := ks.GetOrCreate(ctx, "dev_1", KindEd25519)
	if err != nil || string(ed1) != string(ed2) {
		t.Fatal("ed25519 not idempotent")
	}
	fileInfo, err := os.Stat(filepath.Join(dir, "dev_1.ed25519.key"))
	if err != nil || fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode: %v %v", fileInfo.Mode().Perm(), err)
	}
	x1, err := ks.GetOrCreate(ctx, "dev_1", KindX25519)
	if err != nil || len(x1) != 32 {
		t.Fatalf("x25519 create: %v len=%d", err, len(x1))
	}
	pub, err := ks.PublicKey(ctx, "dev_1", KindEd25519)
	if err != nil || len(pub) != 32 || string(pub) != string(ed1[32:]) {
		t.Fatalf("ed25519 public derivation: %v", err)
	}
	xpub, err := ks.PublicKey(ctx, "dev_1", KindX25519)
	if err != nil || len(xpub) != 32 {
		t.Fatalf("x25519 public derivation: %v", err)
	}
	derived, err := domain.X25519Public(x1)
	if err != nil || string(derived) != string(xpub) {
		t.Fatal("x25519 public mismatch")
	}
	if _, err := ks.Get(ctx, "missing", KindEd25519); err == nil {
		t.Fatal("missing key accepted")
	} else if e, ok := domain.AsError(err); !ok || e.Code != domain.CodeKeyNotFound {
		t.Fatalf("missing key code: %v", err)
	}
	if _, err := ks.Get(ctx, "../escape", KindEd25519); err == nil {
		t.Fatal("path traversal key id accepted")
	}
	if err := ks.Put(ctx, "dev_1", KindX25519, make([]byte, 32)); err == nil {
		t.Fatal("overwrite with different key accepted")
	}
	if err := ks.Put(ctx, "dev_1", KindEd25519, []byte("short")); err == nil {
		t.Fatal("short private key accepted")
	}
	if err := ks.Put(ctx, "dev_2", KindEd25519, make([]byte, 64)); err != nil {
		t.Fatalf("put fixed key: %v", err)
	}
	if got, err := ks.Get(ctx, "dev_2", KindEd25519); err != nil || len(got) != 64 {
		t.Fatalf("get fixed key: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
		if fi, _ := e.Info(); fi.Mode().Perm() != 0o600 {
			t.Fatalf("file %s mode %v", e.Name(), fi.Mode().Perm())
		}
	}
}
