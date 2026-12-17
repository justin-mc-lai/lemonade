package domain

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"math"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	EndpointKindTailscale = "tailscale"
	EndpointKindLAN       = "lan"
	MaxEndpointHints      = 8
	TransportAuthTTLMax   = 10 * time.Minute
)

type EndpointHint struct {
	Kind    string
	Address string
}

type TransportAuth struct {
	SchemaVersion      uint32
	SpaceID            string
	NodeID             string
	DeviceID           string
	DeviceX25519Public []byte
	NodeX25519Public   []byte
	ChannelBinding     []byte
	Nonce              string
	IssuedAt           int64
	ExpiresAt          int64
	Signature          []byte
}

type NodeEndpointUpdate struct {
	SchemaVersion uint32
	SpaceID       string
	NodeID        string
	OpID          string
	Endpoints     []EndpointHint
	Nonce         string
	IssuedAt      int64
	ExpiresAt     int64
	Signature     []byte
}

func validEndpointKind(kind string) bool {
	return kind == EndpointKindTailscale || kind == EndpointKindLAN
}

// ValidateEndpointHint validates a single node endpoint hint. Wildcard and
// unspecified hosts are rejected because hints are published to peers.
func ValidateEndpointHint(h EndpointHint) error {
	if !validEndpointKind(h.Kind) {
		return Err(CodeInvalidPayload)
	}
	host, port, err := net.SplitHostPort(h.Address)
	if err != nil || host == "" || port == "" {
		return Err(CodeInvalidPayload)
	}
	if host == "*" || strings.ContainsAny(host, " \t\r\n") {
		return Err(CodeInvalidPayload)
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return Err(CodeInvalidPayload)
	}
	if strings.HasPrefix(port, "+") || strings.HasPrefix(port, "-") {
		return Err(CodeInvalidPayload)
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return Err(CodeInvalidPayload)
	}
	return nil
}

func ValidateEndpointHints(hints []EndpointHint) error {
	if len(hints) > MaxEndpointHints {
		return Err(CodeInvalidPayload)
	}
	seen := make(map[string]struct{}, len(hints))
	for _, h := range hints {
		if err := ValidateEndpointHint(h); err != nil {
			return err
		}
		if _, ok := seen[h.Address]; ok {
			return Err(CodeInvalidPayload)
		}
		seen[h.Address] = struct{}{}
	}
	return nil
}

// SortEndpointHints returns a stable copy ordered by endpoint kind. Inputs with
// the same kind keep their relative order.
func SortEndpointHints(hints []EndpointHint) []EndpointHint {
	out := make([]EndpointHint, len(hints))
	copy(out, hints)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

func validNonce(nonce string) bool {
	if nonce == "" {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil || len(raw) != 16 {
		return false
	}
	return base64.RawURLEncoding.EncodeToString(raw) == nonce
}

func transportAuthValue(a TransportAuth, withSig bool) Value {
	fields := []Field{
		F(1, U32Value(a.SchemaVersion)),
		F(2, TextValue(a.SpaceID)),
		F(3, TextValue(a.NodeID)),
		F(4, TextValue(a.DeviceID)),
		F(5, BytesValue(a.DeviceX25519Public)),
		F(6, BytesValue(a.NodeX25519Public)),
		F(7, BytesValue(a.ChannelBinding)),
		F(8, TextValue(a.Nonce)),
		F(9, U64Value(uint64(a.IssuedAt))),
		F(10, U64Value(uint64(a.ExpiresAt))),
	}
	if withSig {
		fields = append(fields, F(11, BytesValue(a.Signature)))
	}
	return StructValue(fields...)
}

var transportAuthSpec = StructSpec{
	1:  {Kind: KindU32, Required: true},
	2:  {Kind: KindText, Required: true},
	3:  {Kind: KindText, Required: true},
	4:  {Kind: KindText, Required: true},
	5:  {Kind: KindBytes, Required: true, MaxLen: 32},
	6:  {Kind: KindBytes, Required: true, MaxLen: 32},
	7:  {Kind: KindBytes, Required: true, MaxLen: 32},
	8:  {Kind: KindText, Required: true, MaxLen: 128},
	9:  {Kind: KindU64, Required: true},
	10: {Kind: KindU64, Required: true},
	11: {Kind: KindBytes, Required: true, MaxLen: 64},
}

func validateTransportAuthFields(a TransportAuth, withSig bool) error {
	if a.SchemaVersion != 1 || a.SpaceID == "" || a.NodeID == "" || a.DeviceID == "" {
		return Err(CodeInvalidPayload)
	}
	if len(a.DeviceX25519Public) != 32 || len(a.NodeX25519Public) != 32 || len(a.ChannelBinding) != 32 {
		return Err(CodeInvalidPayload)
	}
	if allZero(a.DeviceX25519Public) || allZero(a.NodeX25519Public) {
		return Err(CodeInvalidPayload)
	}
	if !validNonce(a.Nonce) {
		return Err(CodeInvalidPayload)
	}
	if a.IssuedAt < 0 || a.ExpiresAt <= a.IssuedAt {
		return Err(CodeInvalidPayload)
	}
	if a.ExpiresAt-a.IssuedAt > TransportAuthTTLMax.Milliseconds() {
		return Err(CodeInvalidPayload)
	}
	if withSig && len(a.Signature) != ed25519.SignatureSize {
		return Err(CodeInvalidPayload)
	}
	return nil
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// TransportAuthSignedBytes returns the domain-separated canonical bytes covered
// by the Ed25519 signature (tags 1..10, never tag 11).
func TransportAuthSignedBytes(a TransportAuth) ([]byte, error) {
	if err := validateTransportAuthFields(a, false); err != nil {
		return nil, err
	}
	return SignedBytes(DomainTransportAuth, transportAuthValue(a, false))
}

// EncodeTransportAuth returns canonical struct bytes for tags 1..11.
func EncodeTransportAuth(a TransportAuth) ([]byte, error) {
	if err := validateTransportAuthFields(a, true); err != nil {
		return nil, err
	}
	return Encode(transportAuthValue(a, true))
}

func DecodeTransportAuth(data []byte) (*TransportAuth, error) {
	v, err := Decode(data)
	if err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if err := ValidateStruct(v, transportAuthSpec); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	a := &TransportAuth{}
	var u uint64
	if f, ok := StructField(v, 1); !ok || f.Kind != KindU32 {
		return nil, Err(CodeInvalidPayload)
	} else {
		a.SchemaVersion = f.U32
	}
	if a.SpaceID, err = FieldText(v, 2); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if a.NodeID, err = FieldText(v, 3); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if a.DeviceID, err = FieldText(v, 4); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if a.DeviceX25519Public, err = fieldBytes(v, 5); err != nil {
		return nil, err
	}
	if a.NodeX25519Public, err = fieldBytes(v, 6); err != nil {
		return nil, err
	}
	if a.ChannelBinding, err = fieldBytes(v, 7); err != nil {
		return nil, err
	}
	if a.Nonce, err = FieldText(v, 8); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if u, err = fieldU64(v, 9); err != nil || u > math.MaxInt64 {
		return nil, Err(CodeInvalidPayload)
	}
	a.IssuedAt = int64(u)
	if u, err = fieldU64(v, 10); err != nil || u > math.MaxInt64 {
		return nil, Err(CodeInvalidPayload)
	}
	a.ExpiresAt = int64(u)
	if a.Signature, err = fieldBytes(v, 11); err != nil {
		return nil, err
	}
	if err := validateTransportAuthFields(*a, true); err != nil {
		return nil, err
	}
	return a, nil
}

// SignTransportAuth signs tags 1..10 and stores the signature in a.Signature.
func SignTransportAuth(priv ed25519.PrivateKey, a *TransportAuth) error {
	if a == nil || len(priv) != ed25519.PrivateKeySize {
		return Err(CodeInvalidKey)
	}
	signed, err := TransportAuthSignedBytes(*a)
	if err != nil {
		return err
	}
	a.Signature = ed25519.Sign(priv, signed)
	return nil
}

func VerifyTransportAuth(pub ed25519.PublicKey, a TransportAuth) error {
	if len(pub) != ed25519.PublicKeySize || len(a.Signature) != ed25519.SignatureSize {
		return Err(CodeInvalidSignature)
	}
	if err := validateTransportAuthFields(a, true); err != nil {
		return Err(CodeInvalidSignature)
	}
	signed, err := TransportAuthSignedBytes(a)
	if err != nil {
		return Err(CodeInvalidSignature)
	}
	if !ed25519.Verify(pub, signed, a.Signature) {
		return Err(CodeInvalidSignature)
	}
	return nil
}

func VerifyTransportAuthBytes(pub ed25519.PublicKey, data []byte) (*TransportAuth, error) {
	a, err := DecodeTransportAuth(data)
	if err != nil {
		return nil, err
	}
	if err := VerifyTransportAuth(pub, *a); err != nil {
		return nil, err
	}
	return a, nil
}

func endpointValue(h EndpointHint) Value {
	return StructValue(F(1, TextValue(h.Kind)), F(2, TextValue(h.Address)))
}

var endpointSpec = StructSpec{
	1: {Kind: KindText, Required: true, MaxLen: 64},
	2: {Kind: KindText, Required: true, MaxLen: 512},
}

func nodeEndpointUpdateValue(u NodeEndpointUpdate) Value {
	eps := make([]Value, 0, len(u.Endpoints))
	for _, h := range u.Endpoints {
		eps = append(eps, endpointValue(h))
	}
	return StructValue(
		F(1, U32Value(u.SchemaVersion)),
		F(2, TextValue(u.SpaceID)),
		F(3, TextValue(u.NodeID)),
		F(4, TextValue(u.OpID)),
		F(5, ListValue(eps...)),
		F(6, TextValue(u.Nonce)),
		F(7, U64Value(uint64(u.IssuedAt))),
		F(8, U64Value(uint64(u.ExpiresAt))),
	)
}

var nodeEndpointUpdateSpec = StructSpec{
	1: {Kind: KindU32, Required: true},
	2: {Kind: KindText, Required: true},
	3: {Kind: KindText, Required: true},
	4: {Kind: KindText, Required: true},
	5: {Kind: KindList, Required: true, MaxCount: MaxEndpointHints, ElemKind: KindStruct},
	6: {Kind: KindText, Required: true, MaxLen: 128},
	7: {Kind: KindU64, Required: true},
	8: {Kind: KindU64, Required: true},
}

func validateNodeEndpointUpdateFields(u NodeEndpointUpdate) error {
	if u.SchemaVersion != 1 || u.SpaceID == "" || u.NodeID == "" || u.OpID == "" || !validNonce(u.Nonce) {
		return Err(CodeInvalidPayload)
	}
	if u.IssuedAt < 0 || u.ExpiresAt < 0 {
		return Err(CodeInvalidPayload)
	}
	if err := ValidateEndpointHints(u.Endpoints); err != nil {
		return err
	}
	return nil
}

// NodeEndpointUpdateSignedBytes returns the domain-separated canonical bytes
// covered by the node signature (tags 1..8). The signature is a separate field.
func NodeEndpointUpdateSignedBytes(u NodeEndpointUpdate) ([]byte, error) {
	if err := validateNodeEndpointUpdateFields(u); err != nil {
		return nil, err
	}
	return SignedBytes(DomainNodeEndpoints, nodeEndpointUpdateValue(u))
}

// EncodeNodeEndpointUpdate returns canonical struct bytes for tags 1..8.
func EncodeNodeEndpointUpdate(u NodeEndpointUpdate) ([]byte, error) {
	if err := validateNodeEndpointUpdateFields(u); err != nil {
		return nil, err
	}
	return Encode(nodeEndpointUpdateValue(u))
}

func DecodeNodeEndpointUpdate(data []byte) (*NodeEndpointUpdate, error) {
	v, err := Decode(data)
	if err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if err := ValidateStruct(v, nodeEndpointUpdateSpec); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	u := &NodeEndpointUpdate{}
	f, ok := StructField(v, 1)
	if !ok || f.Kind != KindU32 {
		return nil, Err(CodeInvalidPayload)
	}
	u.SchemaVersion = f.U32
	if u.SpaceID, err = FieldText(v, 2); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if u.NodeID, err = FieldText(v, 3); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if u.OpID, err = FieldText(v, 4); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	epVal, ok := StructField(v, 5)
	if !ok || epVal.Kind != KindList {
		return nil, Err(CodeInvalidPayload)
	}
	for _, item := range epVal.List {
		if err := ValidateStruct(item, endpointSpec); err != nil {
			return nil, Err(CodeInvalidPayload)
		}
		kind, err := FieldText(item, 1)
		if err != nil {
			return nil, Err(CodeInvalidPayload)
		}
		addr, err := FieldText(item, 2)
		if err != nil {
			return nil, Err(CodeInvalidPayload)
		}
		u.Endpoints = append(u.Endpoints, EndpointHint{Kind: kind, Address: addr})
	}
	if u.Nonce, err = FieldText(v, 6); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	var n uint64
	if n, err = fieldU64(v, 7); err != nil || n > math.MaxInt64 {
		return nil, Err(CodeInvalidPayload)
	}
	u.IssuedAt = int64(n)
	if n, err = fieldU64(v, 8); err != nil || n > math.MaxInt64 {
		return nil, Err(CodeInvalidPayload)
	}
	u.ExpiresAt = int64(n)
	if err := validateNodeEndpointUpdateFields(*u); err != nil {
		return nil, err
	}
	return u, nil
}

func SignNodeEndpointUpdate(priv ed25519.PrivateKey, u *NodeEndpointUpdate) error {
	if u == nil || len(priv) != ed25519.PrivateKeySize {
		return Err(CodeInvalidKey)
	}
	signed, err := NodeEndpointUpdateSignedBytes(*u)
	if err != nil {
		return err
	}
	u.Signature = ed25519.Sign(priv, signed)
	return nil
}

func VerifyNodeEndpointUpdate(pub ed25519.PublicKey, u NodeEndpointUpdate) error {
	if len(pub) != ed25519.PublicKeySize || len(u.Signature) != ed25519.SignatureSize {
		return Err(CodeInvalidSignature)
	}
	if err := validateNodeEndpointUpdateFields(u); err != nil {
		return Err(CodeInvalidSignature)
	}
	signed, err := NodeEndpointUpdateSignedBytes(u)
	if err != nil {
		return Err(CodeInvalidSignature)
	}
	if !ed25519.Verify(pub, signed, u.Signature) {
		return Err(CodeInvalidSignature)
	}
	return nil
}

// NodeEndpointUpdateRequestBytes covers the complete signed request bytes: the
// domain-separated canonical struct followed by the detached signature.
func NodeEndpointUpdateRequestBytes(u NodeEndpointUpdate) ([]byte, error) {
	if len(u.Signature) != ed25519.SignatureSize {
		return nil, Err(CodeInvalidPayload)
	}
	signed, err := NodeEndpointUpdateSignedBytes(u)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(signed)+4+len(u.Signature))
	out = append(out, signed...)
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(len(u.Signature)))
	out = append(out, b[:]...)
	out = append(out, u.Signature...)
	return out, nil
}

func NodeEndpointUpdateDigest(u NodeEndpointUpdate) ([]byte, error) {
	b, err := NodeEndpointUpdateRequestBytes(u)
	if err != nil {
		return nil, err
	}
	return SHA256(b), nil
}

func EndpointHintBytes(h EndpointHint) ([]byte, error) {
	if err := ValidateEndpointHint(h); err != nil {
		return nil, err
	}
	return Encode(endpointValue(h))
}

func ParseEndpointHint(data []byte) (EndpointHint, error) {
	v, err := Decode(data)
	if err != nil {
		return EndpointHint{}, Err(CodeInvalidPayload)
	}
	if err := ValidateStruct(v, endpointSpec); err != nil {
		return EndpointHint{}, Err(CodeInvalidPayload)
	}
	kind, err := FieldText(v, 1)
	if err != nil || !utf8.ValidString(kind) {
		return EndpointHint{}, Err(CodeInvalidPayload)
	}
	addr, err := FieldText(v, 2)
	if err != nil || !utf8.ValidString(addr) {
		return EndpointHint{}, Err(CodeInvalidPayload)
	}
	h := EndpointHint{Kind: kind, Address: addr}
	if err := ValidateEndpointHint(h); err != nil {
		return EndpointHint{}, err
	}
	return h, nil
}
