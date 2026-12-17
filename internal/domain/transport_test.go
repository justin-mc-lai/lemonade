package domain

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func fillBytes(v byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = v
	}
	return b
}

func testTransportAuth() TransportAuth {
	return TransportAuth{
		SchemaVersion:      1,
		SpaceID:            "space_1",
		NodeID:             "node_1",
		DeviceID:           "dev_1",
		DeviceX25519Public: fillBytes(1, 32),
		NodeX25519Public:   fillBytes(2, 32),
		ChannelBinding:     fillBytes(3, 32),
		Nonce:              "AAECAwQFBgcICQoLDA0ODw",
		IssuedAt:           1000,
		ExpiresAt:          2000,
	}
}

func TestTransportAuthFixedVector(t *testing.T) {
	a := testTransportAuth()
	signed, err := TransportAuthSignedBytes(a)
	if err != nil {
		t.Fatal(err)
	}
	want := "0000001a6c656d6f6e6164652e7472616e73706f72742d617574682e7631070000000a000102000000010002050000000773706163655f31000305000000066e6f64655f31000405000000056465765f310005040000002001010101010101010101010101010101010101010101010101010101010101010006040000002002020202020202020202020202020202020202020202020202020202020202020007040000002003030303030303030303030303030303030303030303030303030303030303030008050000001641414543417751464267634943516f4c4441304f447700090300000000000003e8000a0300000000000007d0"
	if hex.EncodeToString(signed) != want {
		t.Fatalf("signed bytes mismatch\n got %x\nwant %s", signed, want)
	}
	// The signature field (tag 11) is never part of the signed bytes.
	a.Signature = fillBytes(9, ed25519.SignatureSize)
	signed2, err := TransportAuthSignedBytes(a)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(signed, signed2) {
		t.Fatal("signature changed signed bytes")
	}
	enc, err := EncodeTransportAuth(a)
	if err != nil {
		t.Fatal(err)
	}
	tail := enc[len(enc)-71:]
	if len(enc) != len(signed)+41 || tail[0] != 0x00 || tail[1] != 0x0b || tail[2] != 0x04 || tail[3] != 0x00 || tail[4] != 0x00 || tail[5] != 0x00 || tail[6] != 0x40 {
		t.Fatalf("encoded auth missing tag 11 signature field: len=%d signed=%d tail=%x", len(enc), len(signed), tail)
	}
	if bytes.Contains(signed, fillBytes(9, ed25519.SignatureSize)) {
		t.Fatal("signed bytes leaked signature")
	}
	back, err := DecodeTransportAuth(enc)
	if err != nil {
		t.Fatal(err)
	}
	if back.SpaceID != a.SpaceID || back.NodeID != a.NodeID || !bytes.Equal(back.Signature, a.Signature) {
		t.Fatalf("decode mismatch: %+v", back)
	}
}

func TestTransportAuthSignVerifyAndTamper(t *testing.T) {
	pub, priv, err := GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	a := testTransportAuth()
	if err := SignTransportAuth(priv, &a); err != nil {
		t.Fatal(err)
	}
	if err := VerifyTransportAuth(pub, a); err != nil {
		t.Fatal(err)
	}
	enc, err := EncodeTransportAuth(a)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := VerifyTransportAuthBytes(pub, enc)
	if err != nil || parsed.DeviceID != "dev_1" {
		t.Fatalf("VerifyTransportAuthBytes: %v %+v", err, parsed)
	}

	tampers := []func(*TransportAuth){
		func(x *TransportAuth) { x.SchemaVersion = 2 },
		func(x *TransportAuth) { x.SpaceID = "space_2" },
		func(x *TransportAuth) { x.NodeID = "node_2" },
		func(x *TransportAuth) { x.DeviceID = "dev_2" },
		func(x *TransportAuth) { x.DeviceX25519Public = fillBytes(4, 32) },
		func(x *TransportAuth) { x.NodeX25519Public = fillBytes(5, 32) },
		func(x *TransportAuth) { x.ChannelBinding = fillBytes(6, 32) },
		func(x *TransportAuth) { x.Nonce = "AAECAwQFBgcICQoLDA0OEA" },
		func(x *TransportAuth) { x.IssuedAt = 1001 },
		func(x *TransportAuth) { x.ExpiresAt = 2001 },
		func(x *TransportAuth) { x.Signature[0] ^= 0x01 },
	}
	for i, fn := range tampers {
		b := a
		b.Signature = append([]byte(nil), a.Signature...)
		fn(&b)
		if err := VerifyTransportAuth(pub, b); err == nil {
			t.Fatalf("tamper %d accepted", i)
		}
	}
	// Cross-domain reuse: a SpaceOp signature must not verify as a TransportAuth.
	op := SpaceOp{SpaceID: "space_1", OpID: "op_1", OpType: "revoke_node", DeviceID: "dev_1", IssuedAt: 1000, ExpiresAt: 2000, TargetID: "node_1", Payload: EncodeRevokeNodePayload("node_1")}
	sig, err := SignSpaceOp(priv, op)
	if err != nil {
		t.Fatal(err)
	}
	cross := a
	cross.Signature = sig
	if err := VerifyTransportAuth(pub, cross); err == nil {
		t.Fatal("cross-domain signature accepted")
	}
	// Handshake hash binding: same signature with different channel binding fails.
	rebound := a
	rebound.ChannelBinding = fillBytes(0x77, 32)
	if err := VerifyTransportAuth(pub, rebound); err == nil {
		t.Fatal("channel binding change accepted")
	}
}

func TestTransportAuthTTLAndFieldValidation(t *testing.T) {
	a := testTransportAuth()
	a.IssuedAt = 0
	a.ExpiresAt = (10 * time.Minute).Milliseconds()
	if _, err := TransportAuthSignedBytes(a); err != nil {
		t.Fatalf("max TTL rejected: %v", err)
	}
	a.ExpiresAt = (10 * time.Minute).Milliseconds() + 1
	if _, err := TransportAuthSignedBytes(a); err == nil {
		t.Fatal("over max TTL accepted")
	}
	a = testTransportAuth()
	a.ExpiresAt = a.IssuedAt
	if _, err := TransportAuthSignedBytes(a); err == nil {
		t.Fatal("zero TTL accepted")
	}
	a = testTransportAuth()
	a.Nonce = "bad-nonce"
	if _, err := TransportAuthSignedBytes(a); err == nil {
		t.Fatal("bad nonce accepted")
	}
	a = testTransportAuth()
	a.ChannelBinding = fillBytes(1, 31)
	if _, err := TransportAuthSignedBytes(a); err == nil {
		t.Fatal("short channel binding accepted")
	}
	// Replay with a different handshake hash must also fail encoded verification.
	pub, priv, _ := GenerateEd25519()
	signed := testTransportAuth()
	if err := SignTransportAuth(priv, &signed); err != nil {
		t.Fatal(err)
	}
	enc, err := EncodeTransportAuth(signed)
	if err != nil {
		t.Fatal(err)
	}
	// Tamper bytes inside the encoded struct; decode or verify must fail.
	bad := append([]byte(nil), enc...)
	bad[len(bad)-80] ^= 0xff
	if _, err := VerifyTransportAuthBytes(pub, bad); err == nil {
		t.Fatal("tampered encoded auth accepted")
	}
}

func TestEndpointHintValidationAndStableSort(t *testing.T) {
	valid := []EndpointHint{
		{Kind: EndpointKindTailscale, Address: "100.64.0.1:8443"},
		{Kind: EndpointKindLAN, Address: "192.168.1.20:8443"},
		{Kind: EndpointKindLAN, Address: "[fd00::1]:8443"},
		{Kind: EndpointKindLAN, Address: "node.local:9000"},
	}
	for _, h := range valid {
		if err := ValidateEndpointHint(h); err != nil {
			t.Fatalf("valid hint %+v rejected: %v", h, err)
		}
	}
	invalid := []EndpointHint{
		{Kind: "public", Address: "1.2.3.4:443"},
		{Kind: "", Address: "1.2.3.4:443"},
		{Kind: EndpointKindLAN, Address: ":8443"},
		{Kind: EndpointKindLAN, Address: "0.0.0.0:8443"},
		{Kind: EndpointKindLAN, Address: "[::]:8443"},
		{Kind: EndpointKindLAN, Address: "*:8443"},
		{Kind: EndpointKindLAN, Address: "host:0"},
		{Kind: EndpointKindLAN, Address: "host:99999"},
		{Kind: EndpointKindLAN, Address: "host:abc"},
		{Kind: EndpointKindLAN, Address: "host"},
		{Kind: EndpointKindLAN, Address: "host:+80"},
		{Kind: EndpointKindLAN, Address: "bad host:80"},
	}
	for _, h := range invalid {
		if err := ValidateEndpointHint(h); err == nil {
			t.Fatalf("invalid hint %+v accepted", h)
		}
	}
	if err := ValidateEndpointHints([]EndpointHint{
		{Kind: EndpointKindLAN, Address: "10.0.0.1:8443"},
		{Kind: EndpointKindTailscale, Address: "10.0.0.1:8443"},
	}); err == nil {
		t.Fatal("duplicate address accepted")
	}
	many := make([]EndpointHint, 9)
	for i := range many {
		many[i] = EndpointHint{Kind: EndpointKindLAN, Address: "10.0.0." + string(rune('1'+i)) + ":8443"}
	}
	if err := ValidateEndpointHints(many); err == nil {
		t.Fatal("over-limit hints accepted")
	}
	in := []EndpointHint{
		{Kind: EndpointKindTailscale, Address: "100.64.0.9:1"},
		{Kind: EndpointKindLAN, Address: "192.168.1.2:1"},
		{Kind: EndpointKindTailscale, Address: "100.64.0.1:1"},
		{Kind: EndpointKindLAN, Address: "192.168.1.1:1"},
	}
	sorted := SortEndpointHints(in)
	want := []string{"192.168.1.2:1", "192.168.1.1:1", "100.64.0.9:1", "100.64.0.1:1"}
	for i, w := range want {
		if sorted[i].Address != w {
			t.Fatalf("stable sort[%d]=%s want %s: %+v", i, sorted[i].Address, w, sorted)
		}
	}
	if in[0].Address != "100.64.0.9:1" {
		t.Fatal("SortEndpointHints mutated input")
	}
}

func TestNodeEndpointUpdateSignVerifyAndCrossDomain(t *testing.T) {
	pub, priv, err := GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	u := NodeEndpointUpdate{
		SchemaVersion: 1, SpaceID: "space_1", NodeID: "node_1", OpID: "op_1",
		Endpoints: []EndpointHint{
			{Kind: EndpointKindTailscale, Address: "100.64.0.1:8443"},
			{Kind: EndpointKindLAN, Address: "192.168.1.2:8443"},
		},
		Nonce: "AAECAwQFBgcICQoLDA0ODw", IssuedAt: 1000, ExpiresAt: 2000,
	}
	signed, err := NodeEndpointUpdateSignedBytes(u)
	if err != nil {
		t.Fatal(err)
	}
	want := "0000001a6c656d6f6e6164652e6e6f64652d656e64706f696e74732e76310700000008" +
		"000102000000010002050000000773706163655f31000305000000066e6f64655f3100" +
		"0405000000046f705f31000506000000020700000002000105000000097461696c7363" +
		"616c650002050000000f3130302e36342e302e313a3834343307000000020001050000" +
		"00036c616e000205000000103139322e3136382e312e323a3834343300060500000016" +
		"41414543417751464267634943516f4c4441304f447700070300000000000003e80008" +
		"0300000000000007d0"
	if hex.EncodeToString(signed) != want {
		t.Fatalf("endpoint update signed bytes mismatch\n got %x\nwant %s", signed, want)
	}
	if err := SignNodeEndpointUpdate(priv, &u); err != nil {
		t.Fatal(err)
	}
	if err := VerifyNodeEndpointUpdate(pub, u); err != nil {
		t.Fatal(err)
	}
	enc, err := EncodeNodeEndpointUpdate(u)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeNodeEndpointUpdate(enc)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Endpoints) != 2 || back.Endpoints[0].Kind != EndpointKindTailscale || back.OpID != "op_1" {
		t.Fatalf("decoded update: %+v", back)
	}
	reqBytes, err := NodeEndpointUpdateRequestBytes(u)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(reqBytes, u.Signature) || len(reqBytes) != len(signed)+4+ed25519.SignatureSize {
		t.Fatal("request bytes do not carry detached signature")
	}
	tampered := u
	tampered.Endpoints = append([]EndpointHint(nil), u.Endpoints...)
	tampered.Endpoints[0].Address = "100.64.0.2:8443"
	if err := VerifyNodeEndpointUpdate(pub, tampered); err == nil {
		t.Fatal("tampered endpoint update accepted")
	}
	cross := u
	cross.Signature = make([]byte, ed25519.SignatureSize)
	ta := testTransportAuth()
	if err := SignTransportAuth(priv, &ta); err != nil {
		t.Fatal(err)
	}
	cross.Signature = ta.Signature
	if err := VerifyNodeEndpointUpdate(pub, cross); err == nil {
		t.Fatal("cross-domain signature accepted")
	}
	badKind := u
	badKind.Endpoints = []EndpointHint{{Kind: "public", Address: "1.2.3.4:443"}}
	if _, err := NodeEndpointUpdateSignedBytes(badKind); err == nil {
		t.Fatal("invalid endpoint kind accepted")
	}
}

func TestSnapshotEndpointsLegacyAndStableOrder(t *testing.T) {
	// A legacy node entry without tag 7 decodes with no endpoints.
	legacy := StructValue(
		F(1, TextValue("node_old")),
		F(2, BytesValue(fillBytes(1, 32))),
		F(3, BytesValue(fillBytes(2, 32))),
		F(4, TextValue("old")),
		F(5, TextValue(StatusActive)),
		F(6, U64Value(0)),
	)
	n, err := decodeNodeEntry(legacy)
	if err != nil || len(n.Endpoints) != 0 {
		t.Fatalf("legacy node entry: %+v err=%v", n, err)
	}

	pub, priv, err := GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	snap := DirectorySnapshot{
		SpaceID: "space_1", DirectorySeq: 1, AuthVersion: 1, IssuedAt: 1000, ValidUntil: 2000,
		AuthorityKeyID: "authority",
		Nodes: []NodeEntry{
			{NodeID: "node_b", Ed25519Public: fillBytes(1, 32), X25519Public: fillBytes(2, 32), Name: "b", Status: StatusActive,
				Endpoints: []EndpointHint{
					{Kind: EndpointKindTailscale, Address: "100.64.0.2:8443"},
					{Kind: EndpointKindLAN, Address: "192.168.1.2:8443"},
					{Kind: EndpointKindLAN, Address: "192.168.1.1:8443"},
				}},
			{NodeID: "node_a", Ed25519Public: fillBytes(3, 32), X25519Public: fillBytes(4, 32), Name: "a", Status: StatusActive},
		},
	}
	blob, sig, _, err := SignDirectorySnapshot(priv, &snap)
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyDirectorySnapshot(pub, blob, sig)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Nodes) != 2 || got.Nodes[0].NodeID != "node_a" || len(got.Nodes[0].Endpoints) != 0 {
		t.Fatalf("nodes: %+v", got.Nodes)
	}
	eps := got.Nodes[1].Endpoints
	if len(eps) != 3 || eps[0].Address != "192.168.1.2:8443" || eps[1].Address != "192.168.1.1:8443" || eps[2].Kind != EndpointKindTailscale {
		t.Fatalf("endpoint order: %+v", eps)
	}
	// Snapshot bytes stay deterministic regardless of input endpoint order.
	snap2 := snap
	snap2.Nodes = append([]NodeEntry(nil), snap.Nodes...)
	snap2.Nodes[0].Endpoints = []EndpointHint{snap.Nodes[0].Endpoints[1], snap.Nodes[0].Endpoints[0], snap.Nodes[0].Endpoints[2]}
	blob2, _, _, err := SignDirectorySnapshot(priv, &snap2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(blob, blob2) {
		t.Fatal("snapshot bytes changed with endpoint input order")
	}
	if strings.Contains(hex.EncodeToString(blob), "public") {
		t.Fatal("unexpected")
	}
}
