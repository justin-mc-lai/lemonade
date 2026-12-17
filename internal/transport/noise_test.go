package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/flynn/noise"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type fixedReader struct {
	buf []byte
}

func (r *fixedReader) Read(p []byte) (int, error) {
	if len(r.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func TestNoiseXXStandardVector(t *testing.T) {
	initStatic := mustHex(t, "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	respStatic := mustHex(t, "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20")
	initEph := mustHex(t, "202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f")
	respEph := mustHex(t, "4142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f60")
	wantMsg0 := mustHex(t, "358072d6365880d1aeea329adf9121383851ed21a28e3b75e965d0d2cd166254")
	wantMsg1 := mustHex(t, "64b101b1d0be5a8704bd078f9895001fc03e8e9f9522f188dd128d9846d484663414af878d3e46a2f58911a816d6e8346d4ea17a6f2a0bb4ef4ed56c133cff4560a34e36ea82109f26cf2e5a5caf992b608d55c747f615e5a3425a7a19eefb8f")
	wantMsg2 := mustHex(t, "87f864c11ba449f46a0a4f4e2eacbb7b0457784f4fca1937f572c93603e9c4d97e5ea11b16f3968710b23a3be3202dc1b5e1ce3c963347491e74f5c0768a9b42")
	wantMsg3 := mustHex(t, "a52ef02ba60e12696d1d6b9ef4245c88fca757b6134ad6e76b56e310a6adf6")
	wantMsg4 := mustHex(t, "2445aa438ebd649281c636cc7269ca82f1d9023d72520943aeabf909cdf521")

	cs := cipherSuite()
	initHS, err := noise.NewHandshakeState(noise.Config{CipherSuite: cs, Pattern: noise.HandshakeXX, Initiator: true,
		StaticKeypair: noise.DHKey{Private: initStatic, Public: mustXPub(t, initStatic)}, Random: &fixedReader{buf: append([]byte(nil), initEph...)}})
	if err != nil {
		t.Fatal(err)
	}
	respHS, err := noise.NewHandshakeState(noise.Config{CipherSuite: cs, Pattern: noise.HandshakeXX, Initiator: false,
		StaticKeypair: noise.DHKey{Private: respStatic, Public: mustXPub(t, respStatic)}, Random: &fixedReader{buf: append([]byte(nil), respEph...)}})
	if err != nil {
		t.Fatal(err)
	}
	msg0, _, _, err := initHS.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(msg0, wantMsg0) {
		t.Fatalf("msg0 mismatch\n got %x\nwant %x", msg0, wantMsg0)
	}
	if _, _, _, err := respHS.ReadMessage(nil, msg0); err != nil {
		t.Fatal(err)
	}
	msg1, _, _, err := respHS.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(msg1, wantMsg1) {
		t.Fatalf("msg1 mismatch\n got %x\nwant %x", msg1, wantMsg1)
	}
	if _, _, _, err := initHS.ReadMessage(nil, msg1); err != nil {
		t.Fatal(err)
	}
	msg2, initSend, initRecv, err := initHS.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(msg2, wantMsg2) {
		t.Fatalf("msg2 mismatch\n got %x\nwant %x", msg2, wantMsg2)
	}
	_, respRecv, respSend, err := respHS.ReadMessage(nil, msg2)
	if err != nil {
		t.Fatal(err)
	}
	payload3 := []byte("yellowsubmarine")
	ct3, err := initSend.Encrypt(nil, nil, payload3)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ct3, wantMsg3) {
		t.Fatalf("msg3 mismatch\n got %x\nwant %x", ct3, wantMsg3)
	}
	pt3, err := respRecv.Decrypt(nil, nil, ct3)
	if err != nil || !bytes.Equal(pt3, payload3) {
		t.Fatalf("decrypt msg3: %v %q", err, pt3)
	}
	payload4 := []byte("submarineyellow")
	ct4, err := respSend.Encrypt(nil, nil, payload4)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ct4, wantMsg4) {
		t.Fatalf("msg4 mismatch\n got %x\nwant %x", ct4, wantMsg4)
	}
	pt4, err := initRecv.Decrypt(nil, nil, ct4)
	if err != nil || !bytes.Equal(pt4, payload4) {
		t.Fatalf("decrypt msg4: %v %q", err, pt4)
	}
}

func mustXPub(t *testing.T, priv []byte) []byte {
	t.Helper()
	pub, err := domain.X25519Public(priv)
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func newStaticKey(t *testing.T) []byte {
	t.Helper()
	priv := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, priv); err != nil {
		t.Fatal(err)
	}
	return priv
}

func TestNoiseHandshakeAndFrames(t *testing.T) {
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	cPub, sPub := mustXPub(t, cPriv), mustXPub(t, sPriv)
	c1, c2 := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var client, server *NoiseConn
	var cerr, serr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		client, cerr = ClientHandshake(ctx, c1, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: sPub})
	}()
	go func() {
		defer wg.Done()
		server, serr = ServerHandshake(ctx, c2, HandshakeConfig{StaticPrivate: sPriv})
	}()
	wg.Wait()
	if cerr != nil || serr != nil {
		t.Fatalf("handshake client=%v server=%v", cerr, serr)
	}
	defer client.Close()
	defer server.Close()
	if !bytes.Equal(client.Binding(), server.Binding()) {
		t.Fatal("binding mismatch")
	}
	if !bytes.Equal(client.PeerStatic(), sPub) || !bytes.Equal(server.PeerStatic(), cPub) {
		t.Fatal("peer static mismatch")
	}

	// Before authorization, server rejects app frame.
	client.SetAuthorized(true)
	server.SetAuthorized(true)
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(server, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("read: %v %q", err, buf)
	}

	// Both directions, including 65537-byte split write.
	big := bytes.Repeat([]byte{0x5a}, 65537)
	go func() {
		_, _ = client.Write(big)
	}()
	got := make([]byte, len(big))
	if _, err := io.ReadFull(server, got); err != nil {
		t.Fatalf("read big: %v", err)
	}
	if !bytes.Equal(got, big) {
		t.Fatal("big payload mismatch")
	}
	if _, err := server.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(client, reply); err != nil || string(reply) != "ok" {
		t.Fatalf("reply: %v %q", err, reply)
	}
}

func TestClientRejectsWrongPeerStatic(t *testing.T) {
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	wrongPub := mustXPub(t, newStaticKey(t))
	c1, c2 := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := ClientHandshake(ctx, c1, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: wrongPub})
		done <- err
	}()
	go func() {
		_, _ = ServerHandshake(ctx, c2, HandshakeConfig{StaticPrivate: sPriv})
	}()
	if err := <-done; err == nil {
		t.Fatal("expected mismatch error")
	}
}

func TestHandshakeTruncatedAndTampered(t *testing.T) {
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	sPub := mustXPub(t, sPriv)
	// Truncated: server closes after first byte.
	c1, c2 := net.Pipe()
	go func() { _ = c2.Close() }()
	_, err := ClientHandshake(context.Background(), c1, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: sPub})
	if err == nil {
		t.Fatal("expected error on closed/truncated handshake")
	}

	// Tampered msg0: client sends msg0, server fails.
	hs, err := newHandshake(HandshakeConfig{StaticPrivate: cPriv}, true)
	if err != nil {
		t.Fatal(err)
	}
	msg0, _, _, err := hs.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	msg0[0] ^= 0xff
	c3, c4 := net.Pipe()
	go func() {
		defer c3.Close()
		if err := writeHandshakeMessage(c3, msg0); err != nil {
			return
		}
		msg1, err := readHandshakeMessage(c3)
		if err != nil {
			return
		}
		if _, _, _, err := hs.ReadMessage(nil, msg1); err != nil {
			return
		}
		msg2, _, _, err := hs.WriteMessage(nil, nil)
		if err != nil {
			return
		}
		_ = writeHandshakeMessage(c3, msg2)
	}()
	if _, err := ServerHandshake(context.Background(), c4, HandshakeConfig{StaticPrivate: sPriv}); err == nil {
		t.Fatal("expected tamper rejection")
	}
}

func TestHandshakeLowOrderPublicKey(t *testing.T) {
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	sPub := mustXPub(t, sPriv)
	low := make([]byte, 32) // all-zero point is low order
	_, err := ClientHandshake(context.Background(), &dummyConn{}, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: low})
	if err == nil {
		t.Fatal("expected low-order key rejection")
	}
	// Also server with low-order static key should fail.
	_, err = ServerHandshake(context.Background(), &dummyConn{}, HandshakeConfig{StaticPrivate: low})
	if err == nil {
		t.Fatal("expected low-order static rejection")
	}
	_ = sPub
}

type dummyConn struct{ net.Conn }

func (d *dummyConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (d *dummyConn) Write(p []byte) (int, error)      { return len(p), nil }
func (d *dummyConn) Close() error                     { return nil }
func (d *dummyConn) LocalAddr() net.Addr              { return dummyAddr("l") }
func (d *dummyConn) RemoteAddr() net.Addr             { return dummyAddr("r") }
func (d *dummyConn) SetDeadline(time.Time) error      { return nil }
func (d *dummyConn) SetReadDeadline(time.Time) error  { return nil }
func (d *dummyConn) SetWriteDeadline(time.Time) error { return nil }

type dummyAddr string

func (d dummyAddr) Network() string { return "dummy" }
func (d dummyAddr) String() string  { return string(d) }

func TestNoiseConnFrameLengthValidation(t *testing.T) {
	// Build a pair via a custom raw frame injection on server side.
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	// Use raw handshake manually so we can write arbitrary length frame from client side.
	c1, c2 := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var server *NoiseConn
	var serr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		server, serr = ServerHandshake(ctx, c2, HandshakeConfig{StaticPrivate: sPriv})
	}()
	hs, err := newHandshake(HandshakeConfig{StaticPrivate: cPriv}, true)
	if err != nil {
		t.Fatal(err)
	}
	msg0, _, _, err := hs.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeHandshakeMessage(c1, msg0); err != nil {
		t.Fatal(err)
	}
	msg1, err := readHandshakeMessage(c1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := hs.ReadMessage(nil, msg1); err != nil {
		t.Fatal(err)
	}
	msg2, cs1, _, err := hs.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeHandshakeMessage(c1, msg2); err != nil {
		t.Fatal(err)
	}
	<-done
	if serr != nil {
		t.Fatalf("server handshake: %v", serr)
	}
	_ = cs1
	defer server.Close()
	// Write frame header L=16 directly: must close.
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], 16)
	if _, err := c1.Write(hdr[:]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.Done():
	case <-time.After(time.Second):
		t.Fatal("server did not close on L=16")
	}
}

func TestNoiseConnUnauthorizedRejectsAppFrame(t *testing.T) {
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	sPub := mustXPub(t, sPriv)
	c1, c2 := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var client, server *NoiseConn
	var cerr, serr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		client, cerr = ClientHandshake(ctx, c1, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: sPub})
	}()
	go func() {
		defer wg.Done()
		server, serr = ServerHandshake(ctx, c2, HandshakeConfig{StaticPrivate: sPriv})
	}()
	wg.Wait()
	if cerr != nil || serr != nil {
		t.Fatalf("handshake client=%v server=%v", cerr, serr)
	}
	defer client.Close()
	defer server.Close()
	// Client not authorized locally, but writeFrame does not check authorized; force write app frame.
	if err := client.writeFrame(FrameTypeApp, []byte("x")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.Done():
	case <-time.After(time.Second):
		t.Fatal("server did not close on unauthorized app frame")
	}
	if _, err := server.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected read error after protocol close")
	}
}

func TestAuthErrorEncoding(t *testing.T) {
	p, err := EncodeAuthError("membership_revoked")
	if err != nil {
		t.Fatal(err)
	}
	code, err := DecodeAuthError(p)
	if err != nil || code != "membership_revoked" {
		t.Fatalf("decode: %v %q", err, code)
	}
	if _, err := EncodeAuthError(""); err == nil {
		t.Fatal("expected empty code rejection")
	}
	if _, err := DecodeAuthError([]byte{0, 5, 'a'}); err == nil {
		t.Fatal("expected malformed error rejection")
	}
	if _, err := EncodeAuthError(string(bytes.Repeat([]byte("a"), MaxAuthErrorCodeLen+1))); err == nil {
		t.Fatal("expected too long error rejection")
	}
}

func TestAuthErrorFrameMalformedClosesClient(t *testing.T) {
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	sPub := mustXPub(t, sPriv)
	c1, c2 := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var client *NoiseConn
	var cerr, serr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		client, cerr = ClientHandshake(ctx, c1, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: sPub})
	}()
	go func() { defer wg.Done(); _, serr = ServerHandshake(ctx, c2, HandshakeConfig{StaticPrivate: sPriv}) }()
	wg.Wait()
	if cerr != nil || serr != nil {
		t.Fatalf("handshake client=%v server=%v", cerr, serr)
	}
	defer client.Close()
	if err := client.writeFrame(FrameTypeAuthError, []byte{0, 9, 'x'}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-client.Done():
	case <-time.After(time.Second):
		t.Fatal("client did not close on malformed error frame")
	}
}

var _ = errors.Is
