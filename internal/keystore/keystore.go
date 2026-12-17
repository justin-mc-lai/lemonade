package keystore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type KeyKind string

const (
	KindEd25519 KeyKind = "ed25519"
	KindX25519  KeyKind = "x25519"
)

// KeyStore hides platform key storage. Implementations never expose private
// keys through logs, errors, or the database.
type KeyStore interface {
	GetOrCreate(ctx context.Context, keyID string, kind KeyKind) ([]byte, error)
	Get(ctx context.Context, keyID string, kind KeyKind) ([]byte, error)
	Put(ctx context.Context, keyID string, kind KeyKind, private []byte) error
	PublicKey(ctx context.Context, keyID string, kind KeyKind) ([]byte, error)
}

type FileKeyStore struct {
	dir string
}

func NewFileKeyStore(dir string) (*FileKeyStore, error) {
	if dir == "" {
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return &FileKeyStore{dir: dir}, nil
}

func validKeyID(keyID string) bool {
	if keyID == "" || len(keyID) > 128 || strings.ContainsAny(keyID, "/\\") || strings.Contains(keyID, "..") {
		return false
	}
	for _, r := range keyID {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func (s *FileKeyStore) path(keyID string, kind KeyKind) (string, error) {
	if !validKeyID(keyID) || (kind != KindEd25519 && kind != KindX25519) {
		return "", domain.Err(domain.CodeInvalidKey)
	}
	return filepath.Join(s.dir, keyID+"."+string(kind)+".key"), nil
}

func (s *FileKeyStore) GetOrCreate(ctx context.Context, keyID string, kind KeyKind) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if existing, err := s.Get(ctx, keyID, kind); err == nil {
		return existing, nil
	} else if e, ok := domain.AsError(err); !ok || e.Code != domain.CodeKeyNotFound {
		return nil, err
	}
	var priv []byte
	var err error
	switch kind {
	case KindEd25519:
		_, priv, err = ed25519.GenerateKey(rand.Reader)
	case KindX25519:
		priv, _, err = domain.GenerateX25519()
	default:
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if err := s.Put(ctx, keyID, kind, priv); err != nil {
		// A concurrent creator may have won the race; reuse the existing key.
		if existing, gerr := s.Get(ctx, keyID, kind); gerr == nil {
			return existing, nil
		}
		return nil, err
	}
	return priv, nil
}

func (s *FileKeyStore) Get(ctx context.Context, keyID string, kind KeyKind) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	p, err := s.path(keyID, kind)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, domain.Err(domain.CodeKeyNotFound)
		}
		return nil, domain.Err(domain.CodeInternal)
	}
	if !validPrivate(kind, data) {
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	return data, nil
}

func (s *FileKeyStore) Put(ctx context.Context, keyID string, kind KeyKind, private []byte) error {
	if err := ctx.Err(); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	p, err := s.path(keyID, kind)
	if err != nil {
		return err
	}
	if !validPrivate(kind, private) {
		return domain.Err(domain.CodeInvalidKey)
	}
	if existing, err := os.ReadFile(p); err == nil {
		if string(existing) == string(private) {
			return nil
		}
		return domain.Err(domain.CodeConflict)
	}
	tmp, err := os.CreateTemp(s.dir, ".tmp-key-*")
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return domain.Err(domain.CodeInternal)
	}
	if _, err := tmp.Write(private); err != nil {
		cleanup()
		return domain.Err(domain.CodeInternal)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return domain.Err(domain.CodeInternal)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return domain.Err(domain.CodeInternal)
	}
	if err := os.Rename(tmpName, p); err != nil {
		_ = os.Remove(tmpName)
		return domain.Err(domain.CodeInternal)
	}
	if d, err := os.Open(s.dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func (s *FileKeyStore) PublicKey(ctx context.Context, keyID string, kind KeyKind) ([]byte, error) {
	priv, err := s.Get(ctx, keyID, kind)
	if err != nil {
		return nil, err
	}
	switch kind {
	case KindEd25519:
		return append([]byte(nil), priv[32:]...), nil
	case KindX25519:
		return domain.X25519Public(priv)
	default:
		return nil, domain.Err(domain.CodeInvalidKey)
	}
}

func validPrivate(kind KeyKind, priv []byte) bool {
	switch kind {
	case KindEd25519:
		return len(priv) == ed25519.PrivateKeySize
	case KindX25519:
		return len(priv) == 32
	default:
		return false
	}
}

// FingerprintID derives a stable, non-secret key identifier from a public key.
func FingerprintID(pub []byte) string {
	return "key_" + hex.EncodeToString(domain.SHA256(pub))[:16]
}
