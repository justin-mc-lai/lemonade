package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type testEnv struct {
	t      *testing.T
	dir    string
	clock  *domain.FakeClock
	svc    *Service
	logBuf *safeBuffer
	cfg    Config
}

func newEnv(t *testing.T, mutate func(*Config)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	clock := domain.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	logBuf := &safeBuffer{}
	cfg := Config{
		DataDir: dir,
		Clock:   clock,
		Logger:  slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	svc, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return &testEnv{t: t, dir: dir, clock: clock, svc: svc, logBuf: logBuf, cfg: cfg}
}

func (e *testEnv) now() int64 { return e.clock.Now().UnixMilli() }

func (e *testEnv) window(d time.Duration) (int64, int64) {
	n := e.now()
	return n, n + d.Milliseconds()
}

func (e *testEnv) spaceVersions() (uint64, uint64) {
	e.t.Helper()
	var av, ds int64
	if err := e.svc.DB().ReadDB().QueryRow(`SELECT auth_version, directory_seq FROM spaces WHERE id = 1`).Scan(&av, &ds); err != nil {
		e.t.Fatalf("spaceVersions: %v", err)
	}
	return uint64(av), uint64(ds)
}

type testDevice struct {
	id     string
	edPub  ed25519.PublicKey
	edPriv ed25519.PrivateKey
	xPub   []byte
	xPriv  []byte
}

func newTestDevice(t *testing.T, prefix string) *testDevice {
	t.Helper()
	edPub, edPriv, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatalf("GenerateEd25519: %v", err)
	}
	xPriv, xPub, err := domain.GenerateX25519()
	if err != nil {
		t.Fatalf("GenerateX25519: %v", err)
	}
	return &testDevice{id: domain.NewID(prefix), edPub: edPub, edPriv: edPriv, xPub: xPub, xPriv: xPriv}
}

func (d *testDevice) signSpaceOp(t *testing.T, op domain.SpaceOp) []byte {
	t.Helper()
	sig, err := domain.SignSpaceOp(d.edPriv, op)
	if err != nil {
		t.Fatalf("SignSpaceOp: %v", err)
	}
	return sig
}

func (d *testDevice) initRequest(t *testing.T, spaceName, nonce, idem string, issuedAt, expiresAt int64) InitRequest {
	t.Helper()
	sig, err := domain.SignInitProof(d.edPriv, spaceName, d.id, d.edPub, d.xPub, nonce, issuedAt, expiresAt, idem)
	if err != nil {
		t.Fatalf("SignInitProof: %v", err)
	}
	return InitRequest{
		SpaceName: spaceName, DeviceID: d.id, Ed25519Public: d.edPub, X25519Public: d.xPub,
		Nonce: nonce, IssuedAt: issuedAt, ExpiresAt: expiresAt, IdempotencyKey: idem, Signature: sig,
	}
}

func (e *testEnv) initOwner() (*testDevice, *InitResult) {
	e.t.Helper()
	owner := newTestDevice(e.t, "dev")
	issued, exp := e.window(10 * time.Minute)
	res, err := e.svc.InitializeSpace(context.Background(), owner.initRequest(e.t, "Home", "init-nonce", "init-idem", issued, exp))
	if err != nil {
		e.t.Fatalf("InitializeSpace: %v", err)
	}
	return owner, res
}

func (e *testEnv) issueInviteReq(actor *testDevice, spaceID, opID, role string, scope domain.NodeScope) IssueInviteRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpIssueInvite, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: "",
		Payload: domain.EncodeIssueInvitePayload(role, scope),
	}
	return IssueInviteRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, Role: role, NodeScope: scope,
		IssuedAt: issued, ExpiresAt: exp, Signature: actor.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) issueInvite(actor *testDevice, spaceID, role string, scope domain.NodeScope) *IssueInviteResult {
	e.t.Helper()
	res, err := e.svc.IssueInvite(context.Background(), e.issueInviteReq(actor, spaceID, domain.NewID("op"), role, scope))
	if err != nil {
		e.t.Fatalf("IssueInvite: %v", err)
	}
	return res
}

func (e *testEnv) claimReqWithTimes(dev *testDevice, token, nonce string, issued, exp int64) ClaimInviteRequest {
	e.t.Helper()
	digest, err := domain.InviteTokenDigest(token)
	if err != nil {
		e.t.Fatalf("InviteTokenDigest: %v", err)
	}
	sig, err := domain.SignClaimProof(dev.edPriv, digest, dev.id, dev.edPub, dev.xPub, nonce, issued, exp)
	if err != nil {
		e.t.Fatalf("SignClaimProof: %v", err)
	}
	return ClaimInviteRequest{
		Token: token, DeviceID: dev.id, Ed25519Public: dev.edPub, X25519Public: dev.xPub,
		Nonce: nonce, IssuedAt: issued, ExpiresAt: exp, Signature: sig,
	}
}

func (e *testEnv) claimReq(dev *testDevice, token, nonce string) ClaimInviteRequest {
	issued, exp := e.window(10 * time.Minute)
	return e.claimReqWithTimes(dev, token, nonce, issued, exp)
}

func (e *testEnv) claim(dev *testDevice, token, nonce string) *ClaimInviteResult {
	e.t.Helper()
	res, err := e.svc.ClaimInvite(context.Background(), e.claimReq(dev, token, nonce))
	if err != nil {
		e.t.Fatalf("ClaimInvite: %v", err)
	}
	return res
}

func (e *testEnv) approveReq(actor *testDevice, spaceID, opID, claimID string) ApproveInviteClaimRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpApproveInviteClaim, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: claimID,
		Payload: domain.EncodeApproveClaimPayload(claimID),
	}
	return ApproveInviteClaimRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, ClaimID: claimID,
		IssuedAt: issued, ExpiresAt: exp, Signature: actor.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) addMember(owner *testDevice, spaceID, role string, scope domain.NodeScope) (*testDevice, *ApproveInviteClaimResult) {
	e.t.Helper()
	inv := e.issueInvite(owner, spaceID, role, scope)
	dev := newTestDevice(e.t, "dev")
	claim := e.claim(dev, inv.Token, "nonce-"+dev.id)
	app, err := e.svc.ApproveInviteClaim(context.Background(), e.approveReq(owner, spaceID, domain.NewID("op"), claim.ClaimID))
	if err != nil {
		e.t.Fatalf("ApproveInviteClaim: %v", err)
	}
	return dev, app
}

func (e *testEnv) revokeInviteReq(actor *testDevice, spaceID, opID, inviteID string) RevokeInviteRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpRevokeInvite, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: inviteID,
		Payload: domain.EncodeRevokeInvitePayload(inviteID),
	}
	return RevokeInviteRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, InviteID: inviteID,
		IssuedAt: issued, ExpiresAt: exp, Signature: actor.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) updateAuthReq(actor *testDevice, spaceID, opID, targetID, role string, scope domain.NodeScope) UpdateDeviceAuthRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpUpdateDeviceAuthorization, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: targetID,
		Payload: domain.EncodeUpdateAuthPayload(targetID, role, scope),
	}
	return UpdateDeviceAuthRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, TargetDeviceID: targetID,
		Role: role, NodeScope: scope, IssuedAt: issued, ExpiresAt: exp, Signature: actor.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) revokeDeviceReq(actor *testDevice, spaceID, opID, targetID string) RevokeDeviceRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpRevokeDevice, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: targetID,
		Payload: domain.EncodeRevokeDevicePayload(targetID),
	}
	return RevokeDeviceRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, TargetDeviceID: targetID,
		IssuedAt: issued, ExpiresAt: exp, Signature: actor.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) registerNodeReq(owner *testDevice, spaceID string, node *testDevice, name, opID string) RegisterNodeRequest {
	e.t.Helper()
	now := e.now()
	nodeIssued := now
	nodeExp := now + (10 * time.Minute).Milliseconds()
	nonce := "nonce-" + node.id
	nodeSig, err := domain.SignNodeRegistration(node.edPriv, spaceID, node.id, node.edPub, node.xPub, name, nonce, nodeIssued, nodeExp)
	if err != nil {
		e.t.Fatalf("SignNodeRegistration: %v", err)
	}
	payload := domain.EncodeRegisterNodePayload(spaceID, node.id, node.edPub, node.xPub, name, nonce, nodeIssued, nodeExp)
	ownerIssued, ownerExp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpRegisterNode, DeviceID: owner.id,
		IssuedAt: ownerIssued, ExpiresAt: ownerExp, TargetID: node.id, Payload: payload,
	}
	return RegisterNodeRequest{
		SpaceID: spaceID, NodeID: node.id, Ed25519Public: node.edPub, X25519Public: node.xPub,
		Name: name, Nonce: nonce, NodeIssuedAt: nodeIssued, NodeExpiresAt: nodeExp, NodeSignature: nodeSig,
		OwnerOpID: opID, OwnerDeviceID: owner.id, OwnerIssuedAt: ownerIssued, OwnerExpiresAt: ownerExp,
		OwnerSignature: owner.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) registerNode(owner *testDevice, spaceID string, node *testDevice, name string) *RegisterNodeResult {
	e.t.Helper()
	res, err := e.svc.RegisterNode(context.Background(), e.registerNodeReq(owner, spaceID, node, name, domain.NewID("op")))
	if err != nil {
		e.t.Fatalf("RegisterNode: %v", err)
	}
	return res
}

func (e *testEnv) revokeNodeReq(actor *testDevice, spaceID, opID, nodeID string) RevokeNodeRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpRevokeNode, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: nodeID,
		Payload: domain.EncodeRevokeNodePayload(nodeID),
	}
	return RevokeNodeRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, NodeID: nodeID,
		IssuedAt: issued, ExpiresAt: exp, Signature: actor.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) readReqWithTimes(spaceID string, node *testDevice, kind string, issued, exp int64) domain.ReadRequest {
	e.t.Helper()
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: spaceID, RequestID: domain.NewID("req"),
		SignerKind: domain.SignerKindNode, SignerID: node.id,
		TargetService: domain.TargetServiceControl, RequestKind: kind,
		IssuedAt: issued, ExpiresAt: exp,
	}
	if err := domain.SignReadRequest(node.edPriv, &rr); err != nil {
		e.t.Fatalf("SignReadRequest: %v", err)
	}
	return rr
}

func (e *testEnv) readReq(spaceID string, node *testDevice, kind string, ttl time.Duration) domain.ReadRequest {
	issued, exp := e.window(ttl)
	return e.readReqWithTimes(spaceID, node, kind, issued, exp)
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %q, got nil", code)
	}
	de, ok := domain.AsError(err)
	if !ok {
		t.Fatalf("expected domain error %q, got %T: %v", code, err, err)
	}
	if de.Code != code {
		t.Fatalf("expected code %q, got %q", code, de.Code)
	}
}

type auditRow struct {
	At           int64
	SpaceID      string
	ActorKind    string
	ActorID      string
	Action       string
	TargetKind   string
	TargetID     string
	Result       string
	ReasonCode   string
	AuthVersion  int64
	DirectorySeq int64
	Correlation  string
	Detail       string
}

func (e *testEnv) auditRows() []auditRow {
	e.t.Helper()
	rows, err := e.svc.DB().ReadDB().Query(`SELECT at, space_id, actor_kind, actor_id, action, target_kind, target_id,
		result, reason_code, auth_version, directory_seq, correlation_id, detail FROM audit_log ORDER BY audit_id`)
	if err != nil {
		e.t.Fatalf("auditRows: %v", err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.At, &r.SpaceID, &r.ActorKind, &r.ActorID, &r.Action, &r.TargetKind, &r.TargetID,
			&r.Result, &r.ReasonCode, &r.AuthVersion, &r.DirectorySeq, &r.Correlation, &r.Detail); err != nil {
			e.t.Fatalf("scan audit: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatalf("auditRows err: %v", err)
	}
	return out
}

func (e *testEnv) countAudit(action, result, reason string) int {
	e.t.Helper()
	q := `SELECT COUNT(*) FROM audit_log WHERE action = ?`
	args := []any{action}
	if result != "" {
		q += ` AND result = ?`
		args = append(args, result)
	}
	if reason != "" {
		q += ` AND reason_code = ?`
		args = append(args, reason)
	}
	var n int
	if err := e.svc.DB().ReadDB().QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatalf("countAudit: %v", err)
	}
	return n
}

func (e *testEnv) countRows(table string) int {
	e.t.Helper()
	var n int
	if err := e.svc.DB().ReadDB().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		e.t.Fatalf("countRows %s: %v", table, err)
	}
	return n
}

func verifySnapshot(t *testing.T, authorityPub []byte, snap *domain.SignedSnapshot) *domain.DirectorySnapshot {
	t.Helper()
	if snap == nil {
		t.Fatalf("nil snapshot")
	}
	if !bytes.Equal(snap.Digest, domain.SHA256(snap.Blob)) {
		t.Fatalf("snapshot digest mismatch")
	}
	decoded, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(authorityPub), snap.Blob, snap.Signature)
	if err != nil {
		t.Fatalf("VerifyDirectorySnapshot: %v", err)
	}
	if decoded.SpaceID != snap.SpaceID || decoded.DirectorySeq != snap.DirectorySeq || decoded.AuthVersion != snap.AuthVersion {
		t.Fatalf("snapshot header mismatch")
	}
	return decoded
}

func findDevice(snap *domain.DirectorySnapshot, id string) *domain.DeviceEntry {
	for i := range snap.Devices {
		if snap.Devices[i].DeviceID == id {
			return &snap.Devices[i]
		}
	}
	return nil
}

func findNode(snap *domain.DirectorySnapshot, id string) *domain.NodeEntry {
	for i := range snap.Nodes {
		if snap.Nodes[i].NodeID == id {
			return &snap.Nodes[i]
		}
	}
	return nil
}

func countActiveOwnersDB(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM devices WHERE role = ? AND status = ?`, string(domain.RoleOwner), domain.StatusActive).Scan(&n); err != nil {
		t.Fatalf("countActiveOwnersDB: %v", err)
	}
	return n
}
