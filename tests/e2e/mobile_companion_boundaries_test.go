package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

func mobileControlDBPath(b *mobileBase) string {
	return filepath.Join(b.tmp, "control", "control.db")
}

func runMobileExpectFailureOutput(t *testing.T, args []string, env []string) string {
	t.Helper()
	cmd := exec.Command(filepath.Join(binDir, "lemonade-mobile"), args...)
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("lemonade-mobile %v unexpectedly succeeded:\n%s", args, out)
	}
	return string(out)
}

func withExtraArgs(args ...string) func(*mobileNode) {
	return func(n *mobileNode) { n.extra = append(n.extra, args...) }
}

func TestMobileCompanionPairingScopeRevocationAndBoundaries(t *testing.T) {
	b := newMobileBase(t, "Mobile Home")
	alpha := b.startNode("alpha", withDirect)
	beta := b.startNode("beta", withDirect)
	alphaTicket := b.createTicketWithEvidence(alpha, "Alpha ticket", "alpha milestone", "alpha risk")
	betaTicket := b.createTicketWithEvidence(beta, "Beta ticket", "beta milestone", "beta risk")

	// Invalid QR payload is rejected locally and leaves no visibility.
	bad := b.startMobile("badscan")
	bad.expectErrorCode("/api/pairing/scan", map[string]any{"payload": "not-json"}, domain.CodeInvalidPayload)
	if view := bad.mustGet("/api/pairing"); str(view, "state") != "unpaired" {
		t.Fatalf("invalid scan pairing=%v", view)
	}
	if ov := bad.mustGet("/api/overview"); len(listField(ov, "nodes")) != 0 || len(listField(ov, "tickets")) != 0 {
		t.Fatalf("invalid scan leaked content: %v", ov)
	}

	// Revoked invite fails with invite_unavailable.
	revokedToken, revokedInviteID, _ := b.issueInvite("owner", domain.NodeScope{All: true}, 10*time.Minute)
	b.revokeInvite(revokedInviteID)
	qr := mobileQRPayload(b.spaceID, b.authHex, revokedToken, "Mobile Home", "", nil)
	bad.expectErrorCode("/api/pairing/scan", map[string]any{"payload": qr}, domain.CodeInviteUnavailable)

	// Valid scan stays pending until the active owner confirms. No nodes or
	// tickets are visible before confirmation.
	token, _, _ := b.issueInvite("owner", domain.NodeScope{All: true}, 10*time.Minute)
	qr = mobileQRPayload(b.spaceID, b.authHex, token, "Mobile Home", "", nil)
	m1 := b.startMobile("m1")
	scan := m1.mustPost("/api/pairing/scan", map[string]any{"payload": qr})
	claimID := str(scan, "claim_id")
	if str(scan, "state") != "confirming_owner" || claimID == "" || str(scan, "claim_id") != claimID {
		t.Fatalf("pending scan=%v", scan)
	}
	if v := m1.mustGet("/api/pairing"); str(v, "state") != "confirming_owner" || str(v, "claim_id") != claimID || boolean(v, "can_confirm") {
		t.Fatalf("pending pairing view=%v", v)
	}
	pendingProj := m1.mustPost("/api/refresh", nil)
	if str(pendingProj, "pairing_state") != "confirming_owner" || len(listField(pendingProj, "nodes")) != 0 || len(listField(pendingProj, "tickets")) != 0 {
		t.Fatalf("pending projection=%v", pendingProj)
	}

	// Replaying the same invite on another device fails with invite_consumed.
	m2 := b.startMobile("m2")
	m2.expectErrorCode("/api/pairing/scan", map[string]any{"payload": qr}, domain.CodeInviteConsumed)
	if v := m2.mustGet("/api/pairing"); str(v, "state") != "unpaired" {
		t.Fatalf("consumed replay pairing=%v", v)
	}
	if ov := m2.mustPost("/api/refresh", nil); len(listField(ov, "nodes")) != 0 || len(listField(ov, "tickets")) != 0 {
		t.Fatalf("consumed replay leaked content=%v", ov)
	}

	// A collaborator/non-owner cannot confirm the pending claim.
	mc := b.startMobile("collab")
	b.pairMobile(mc, "collaborator", domain.NodeScope{All: true})
	mc.expectErrorCode("/api/pairing/confirm", map[string]any{"claim_id": claimID}, domain.CodeRoleDenied)
	ctrlDB := openReadOnly(t, mobileControlDBPath(b))
	if got := queryString(t, ctrlDB, `SELECT status FROM invite_claims WHERE claim_id=?`, claimID); got != domain.ClaimPending {
		t.Fatalf("claim status after non-owner confirm=%q", got)
	}
	// A mobile that is not active owner cannot confirm either.
	bad.expectErrorCode("/api/pairing/confirm", map[string]any{"claim_id": claimID}, domain.CodeMembershipNotActive)
	if v := m1.mustGet("/api/pairing"); str(v, "state") != "confirming_owner" || str(v, "claim_id") != claimID {
		t.Fatalf("claim changed after non-owner confirm: %v", v)
	}

	// Owner confirmation activates the member; all authorized nodes/tickets are
	// then visible without per-node pairing.
	b.approveClaim(claimID)
	proj := m1.mustPost("/api/refresh", nil)
	if str(proj, "pairing_state") != "active" {
		t.Fatalf("active projection=%v", proj)
	}
	if len(listField(proj, "nodes")) != 2 ||
		findMap(listField(proj, "nodes"), "node_id", alpha.nodeID) == nil ||
		findMap(listField(proj, "nodes"), "node_id", beta.nodeID) == nil {
		t.Fatalf("authorized nodes missing: %v", proj)
	}
	tickets := listField(proj, "tickets")
	if len(tickets) != 2 || findMap(tickets, "ticket_id", alphaTicket) == nil || findMap(tickets, "ticket_id", betaTicket) == nil {
		t.Fatalf("authorized tickets missing: %v", tickets)
	}

	// Restricted node scope: collaborator sees only authorized node/tickets and
	// cannot connect to an out-of-scope node even when a hint points at it.
	restricted := b.startMobile("restricted")
	if _, claim := b.pairMobileWithQR(restricted, "collaborator", domain.NodeScope{NodeIDs: []string{alpha.nodeID}},
		[]map[string]string{{"node_id": beta.nodeID, "kind": domain.EndpointKindLAN, "address": beta.directAddr}}, ""); claim == "" {
		t.Fatal("restricted pairing claim missing")
	}
	rproj := waitNodeOnline(t, restricted, alpha.nodeID)
	if len(listField(rproj, "nodes")) != 1 || str(listField(rproj, "nodes")[0].(map[string]any), "node_id") != alpha.nodeID {
		t.Fatalf("restricted nodes=%v", rproj["nodes"])
	}
	if len(listField(rproj, "tickets")) != 1 || str(listField(rproj, "tickets")[0].(map[string]any), "ticket_id") != alphaTicket {
		t.Fatalf("restricted tickets=%v", rproj["tickets"])
	}
	restricted.expectErrorCode("/api/connect", map[string]any{"node_id": beta.nodeID}, domain.CodeNodeOutOfScope)
	ok := restricted.mustPost("/api/connect", map[string]any{"node_id": alpha.nodeID})
	if str(ok, "kind") != string(localspace.ConnectionDirectLAN) {
		t.Fatalf("restricted connect alpha=%v", ok)
	}

	// Revoked member loses all visibility and commands fail closed.
	revDevice := str(objField(proj, "member"), "device_id")
	if revDevice == "" {
		t.Fatalf("member device missing: %v", proj)
	}
	revokeDeviceNow(t, b.ctrl, b.owner, b.spaceID, revDevice)
	revErr := m1.expectErrorCode("/api/refresh", nil, domain.CodeMembershipRevoked)
	if objField(revErr, "next_action") == nil {
		t.Fatalf("revoked error missing next action: %v", revErr)
	}
	rov := m1.mustGet("/api/overview")
	if str(rov, "pairing_state") != "revoked" || len(listField(rov, "nodes")) != 0 || len(listField(rov, "tickets")) != 0 {
		t.Fatalf("revoked projection=%v", rov)
	}
	if m := objField(rov, "member"); m == nil || str(m, "member_state") != domain.StatusRevoked {
		t.Fatalf("revoked member=%v", rov["member"])
	}
	m1.expectErrorCode("/api/connect", map[string]any{"node_id": alpha.nodeID}, domain.CodeMembershipRevoked)
	m1.expectErrorCode("/api/approvals", map[string]any{"approval_id": "apr_none", "decision": "approve"}, domain.CodeMembershipRevoked)
	audit := m1.mustGet("/api/audit")
	foundRevoked := false
	for _, e := range listField(audit, "entries") {
		m := e.(map[string]any)
		if str(m, "action") == "member_revoked" && str(m, "reason_code") == domain.CodeMembershipRevoked {
			foundRevoked = true
		}
	}
	if !foundRevoked {
		t.Fatalf("member_revoked audit missing: %v", audit)
	}
}

func TestMobileCompanionExpiredInviteFailsClosed(t *testing.T) {
	b := newMobileBase(t, "Expired Home", "--invite-ttl", "120ms")
	token, _, _ := b.issueInvite("owner", domain.NodeScope{All: true}, 10*time.Minute)
	time.Sleep(250 * time.Millisecond)
	h := b.startMobile("expired")
	qr := mobileQRPayload(b.spaceID, b.authHex, token, "Expired Home", "", nil)
	obj := h.expectErrorCode("/api/pairing/scan", map[string]any{"payload": qr}, domain.CodeInviteExpired)
	if str(obj, "description") == "" || objField(obj, "next_action") == nil {
		t.Fatalf("expired error=%v", obj)
	}
	if view := h.mustGet("/api/pairing"); str(view, "state") != "unpaired" {
		t.Fatalf("expired scan pairing=%v", view)
	}
	if ov := h.mustPost("/api/refresh", nil); len(listField(ov, "nodes")) != 0 || len(listField(ov, "tickets")) != 0 {
		t.Fatalf("expired invite leaked content: %v", ov)
	}
	ctrlDB := openReadOnly(t, mobileControlDBPath(b))
	if got := queryInt(t, ctrlDB, `SELECT COUNT(*) FROM devices`); got != 1 {
		t.Fatalf("expired invite created devices: %d", got)
	}
}

func TestMobileCompanionCrossSpaceKeyAndCacheTamper(t *testing.T) {
	b := newMobileBase(t, "Pinned Home")
	alpha := b.startNode("alpha", withDirect)

	// Configured Space mismatch and configured authority key mismatch are
	// rejected at the scan boundary with no nodes or tickets.
	wrongSpace := b.startMobile("wrongspace", "--space-id", "space_other", "--authority-public-key", b.authHex)
	token, _, _ := b.issueInvite("owner", domain.NodeScope{All: true}, 10*time.Minute)
	qr := mobileQRPayload(b.spaceID, b.authHex, token, "Pinned Home", "", nil)
	wrongSpace.expectErrorCode("/api/pairing/scan", map[string]any{"payload": qr}, domain.CodeSpaceMismatch)

	otherAuth := strings.Repeat("ab", 32)
	wrongKey := b.startMobile("wrongkey", "--space-id", b.spaceID, "--authority-public-key", otherAuth)
	wrongKey.expectErrorCode("/api/pairing/scan", map[string]any{"payload": qr}, domain.CodeKeyMismatch)

	// Valid pairing, then tamper the signed directory cache and restart.
	h := b.startMobile("tamper")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, h, alpha.nodeID)
	h.proc.stop(true)
	cachePath := mobileCachePath(h.dataDir, b.spaceID)
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("read mobile cache: %v", err)
	}
	var cacheFile struct {
		SchemaVersion uint32 `json:"schema_version"`
		SnapshotBytes []byte `json:"snapshot_bytes"`
		Signature     []byte `json:"signature"`
	}
	if err := json.Unmarshal(raw, &cacheFile); err != nil || len(cacheFile.Signature) == 0 {
		t.Fatalf("parse mobile cache: %v %s", err, raw)
	}
	cacheFile.Signature[0] ^= 0xff
	mutated, _ := json.Marshal(cacheFile)
	if err := os.WriteFile(cachePath, mutated, 0o600); err != nil {
		t.Fatal(err)
	}
	out := runMobileExpectFailureOutput(t, []string{
		"--data-dir", h.dataDir, "--control-socket", b.ctrlSock, "--listen", "127.0.0.1:0",
	}, nil)
	if !strings.Contains(out, domain.CodeInvalidSignature) {
		t.Fatalf("tampered cache startup output=%q", out)
	}
	if strings.Contains(out, "mobile companion ready") {
		t.Fatalf("tampered cache still started: %q", out)
	}

	// Forged QR hint pointing a registered node at another node's reachable
	// endpoint fails pinned key verification without returning that node's
	// session content.
	b2 := newMobileBase(t, "Forged Home")
	ghostID := "node_ghost"
	ghostKeys := filepath.Join(b2.tmp, "ghost-keys")
	mustRegisterNode(t, b2.ctrl, b2.owner, b2.spaceID, ghostID, ghostKeys, "Ghost Node")
	realNode := b2.startNode("real", withDirect)
	sid, _ := realNode.startCodexSession("fake-file", "")
	const sentinel = "FORGED_CONTENT_SENTINEL_5c9e"
	realNode.promptAndWaitApproval(sid, sentinel)
	forged := b2.startMobile("forged")
	hints := []map[string]string{{"node_id": ghostID, "kind": domain.EndpointKindLAN, "address": realNode.directAddr}}
	b2.pairMobileWithQR(forged, "owner", domain.NodeScope{All: true}, hints, "")
	ferr := forged.expectErrorCode("/api/connect", map[string]any{"node_id": ghostID}, domain.CodePathUnavailable)
	rawErr, _ := json.Marshal(ferr)
	if strings.Contains(string(rawErr), sentinel) || strings.Contains(string(rawErr), realNode.directAddr) {
		t.Fatalf("forged hint response leaked content/address: %s", rawErr)
	}
	diag := objField(ferr, "diagnostics")
	if diag == nil || !boolean(diag, "redacted") {
		t.Fatalf("forged hint diagnostics not redacted: %v", ferr)
	}
	attempts, _ := json.Marshal(diag["attempts"])
	if !strings.Contains(string(attempts), domain.CodeKeyMismatch) {
		t.Fatalf("forged hint diagnostics missing handshake key_mismatch: %s", attempts)
	}
	assertNoNeedles(t, "forged mobile files", []byte(mobileLog(forged)), []byte(sentinel), []byte(realNode.directAddr), []byte(b2.authHex))
}
