package client

import (
	"context"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
)

func testIdentity(t *testing.T, dir, id string) *Identity {
	t.Helper()
	ks, err := keystore.NewFileKeyStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ident, err := LoadOrCreateIdentity(context.Background(), ks, id)
	if err != nil {
		t.Fatal(err)
	}
	return ident
}

func TestSignedRequestsVerify(t *testing.T) {
	dir := t.TempDir()
	owner := testIdentity(t, dir+"/owner", "dev_owner")
	other := testIdentity(t, dir+"/other", "dev_other")

	initReq, err := owner.SignedInitRequest("home", "n", "idem", 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if err := domain.VerifyInitProof(owner.EdPub, "home", owner.ID, owner.EdPub, owner.XPub, "n", 1000, 2000, "idem", initReq.GetSignature()); err != nil {
		t.Fatal(err)
	}
	if err := domain.VerifyInitProof(owner.EdPub, "home", owner.ID, owner.EdPub, owner.XPub, "n", 1000, 2000, "idem2", initReq.GetSignature()); err == nil {
		t.Fatal("init proof accepted under changed idempotency key")
	}

	token := "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	claimReq, err := other.SignedClaimRequest(token, "n", 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := domain.InviteTokenDigest(token)
	if err := domain.VerifyClaimProof(other.EdPub, digest, other.ID, other.EdPub, other.XPub, "n", 1000, 2000, claimReq.GetSignature()); err != nil {
		t.Fatal(err)
	}

	inviteReq, err := owner.SignedIssueInviteRequest("space", "op", "collaborator", domain.NodeScope{NodeIDs: []string{"n1"}}, 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	op := domain.SpaceOp{SpaceID: "space", OpID: "op", OpType: "issue_invite", DeviceID: owner.ID, IssuedAt: 1000, ExpiresAt: 2000, TargetID: "", Payload: domain.EncodeIssueInvitePayload("collaborator", domain.NodeScope{NodeIDs: []string{"n1"}})}
	if err := domain.VerifySpaceOp(owner.EdPub, op, inviteReq.GetSignature()); err != nil {
		t.Fatal(err)
	}

	cmd, err := owner.SignedCommand("space", "cmd_1", domain.CommandTypeSessionStart, domain.CommandTarget{NodeID: "node_1"}, domain.CommandPreconditions{}, domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: []byte(`{"mode":"tool"}`)}), 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if err := domain.VerifyCommandEnvelope(owner.EdPub, cmd); err != nil {
		t.Fatal(err)
	}
	rr, err := owner.SignedReadRequest(domain.SignerKindDevice, "space", domain.TargetServiceNode, domain.RequestKindSnapshot, "stream_1", nil, 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if err := domain.VerifyReadRequest(owner.EdPub, rr); err != nil {
		t.Fatal(err)
	}

	node := testIdentity(t, dir+"/node", "node_1")
	nodeSig, err := node.SignNodeRegistration("space", "node_1", node.EdPub, node.XPub, "node", "n", 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	regReq, err := owner.SignedRegisterNodeRequest("space", "node_1", node.EdPub, node.XPub, "node", "n", 1000, 2000, nodeSig, "op_reg", 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if err := domain.VerifyNodeRegistration(node.EdPub, "space", "node_1", node.EdPub, node.XPub, "node", "n", 1000, 2000, regReq.GetNodeSignature()); err != nil {
		t.Fatal(err)
	}
	regOp := domain.SpaceOp{SpaceID: "space", OpID: "op_reg", OpType: "register_node", DeviceID: owner.ID, IssuedAt: 1000, ExpiresAt: 2000, TargetID: "node_1", Payload: domain.EncodeRegisterNodePayload("space", "node_1", node.EdPub, node.XPub, "node", "n", 1000, 2000)}
	if err := domain.VerifySpaceOp(owner.EdPub, regOp, regReq.GetOwnerSignature()); err != nil {
		t.Fatal(err)
	}
}
