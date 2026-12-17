package domain

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

func GenerateEd25519() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, Err(CodeInternal)
	}
	return pub, priv, nil
}

func GenerateX25519() (priv, pub []byte, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, Err(CodeInternal)
	}
	return k.Bytes(), k.PublicKey().Bytes(), nil
}

func X25519Public(priv []byte) ([]byte, error) {
	if len(priv) != 32 {
		return nil, Err(CodeInvalidKey)
	}
	k, err := ecdh.X25519().NewPrivateKey(priv)
	if err != nil {
		return nil, Err(CodeInvalidKey)
	}
	return k.PublicKey().Bytes(), nil
}

func ValidatePublicKeys(ed, x []byte) error {
	if len(ed) != ed25519.PublicKeySize || len(x) != 32 {
		return Err(CodeInvalidKey)
	}
	allZero := true
	for _, b := range x {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return Err(CodeInvalidKey)
	}
	return nil
}

func SignEd25519(priv ed25519.PrivateKey, domain string, v Value) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, Err(CodeInvalidKey)
	}
	data, err := SignedBytes(domain, v)
	if err != nil {
		return nil, err
	}
	return ed25519.Sign(priv, data), nil
}

func VerifyEd25519(pub ed25519.PublicKey, domain string, v Value, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return Err(CodeInvalidSignature)
	}
	data, err := SignedBytes(domain, v)
	if err != nil {
		return Err(CodeInvalidSignature)
	}
	if !ed25519.Verify(pub, data, sig) {
		return Err(CodeInvalidSignature)
	}
	return nil
}

func SHA256(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

func Fingerprint(pub []byte) string {
	return hex.EncodeToString(SHA256(pub))
}
