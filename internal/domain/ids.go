package domain

import (
	"crypto/rand"
	"encoding/binary"
	"math/big"
	"strings"
	"time"
)

const crockford = "0123456789abcdefghjkmnpqrstvwxyz"

// NewULID returns a 26-character lowercase Crockford base32 ULID-like value
// (48-bit millisecond timestamp + 80-bit CSPRNG).
func NewULID() string {
	var raw [16]byte
	ms := uint64(time.Now().UnixMilli()) & 0xffffffffffff
	var msBuf [8]byte
	binary.BigEndian.PutUint64(msBuf[:], ms)
	copy(raw[:6], msBuf[2:])
	_, _ = rand.Read(raw[6:16])
	n := new(big.Int).SetBytes(raw[:])
	var out [26]byte
	for i := 25; i >= 0; i-- {
		out[i] = crockford[n.Uint64()&31]
		n.Rsh(n, 5)
	}
	return string(out[:])
}

func NewID(prefix string) string {
	if prefix == "" {
		return NewULID()
	}
	return prefix + "_" + NewULID()
}

func ValidID(id, prefix string) bool {
	if prefix == "" {
		return len(id) > 0
	}
	return strings.HasPrefix(id, prefix+"_") && len(id) > len(prefix)+1
}
