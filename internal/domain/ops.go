package domain

import "crypto/ed25519"

type SpaceOp struct {
	SpaceID   string
	OpID      string
	OpType    string
	DeviceID  string
	IssuedAt  int64
	ExpiresAt int64
	TargetID  string
	Payload   []byte
}

func spaceOpValue(op SpaceOp) Value {
	return StructValue(
		F(1, TextValue(op.SpaceID)),
		F(2, TextValue(op.OpID)),
		F(3, TextValue(op.OpType)),
		F(4, TextValue(op.DeviceID)),
		F(5, U64Value(uint64(op.IssuedAt))),
		F(6, U64Value(uint64(op.ExpiresAt))),
		F(7, TextValue(op.TargetID)),
		F(8, BytesValue(op.Payload)),
	)
}

func SignSpaceOp(priv ed25519.PrivateKey, op SpaceOp) ([]byte, error) {
	return SignEd25519(priv, DomainSpaceOp, spaceOpValue(op))
}

func VerifySpaceOp(pub ed25519.PublicKey, op SpaceOp, sig []byte) error {
	return VerifyEd25519(pub, DomainSpaceOp, spaceOpValue(op), sig)
}

func SpaceOpBytes(op SpaceOp) ([]byte, error) {
	return SignedBytes(DomainSpaceOp, spaceOpValue(op))
}

// Operation payload encodings. The server re-encodes the request fields and
// compares bytes so a signed op is bound to the exact operation parameters.

func EncodeIssueInvitePayload(role string, scope NodeScope) []byte {
	scope = NormalizeScope(scope)
	ids := make([]Value, 0, len(scope.NodeIDs))
	for _, id := range scope.NodeIDs {
		ids = append(ids, TextValue(id))
	}
	b, _ := Encode(StructValue(
		F(1, TextValue(role)),
		F(2, BoolValue(scope.All)),
		F(3, ListValue(ids...)),
	))
	return b
}

func EncodeApproveClaimPayload(claimID string) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(claimID))))
	return b
}

func EncodeRevokeInvitePayload(inviteID string) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(inviteID))))
	return b
}

func EncodeUpdateAuthPayload(targetDeviceID, role string, scope NodeScope) []byte {
	scope = NormalizeScope(scope)
	ids := make([]Value, 0, len(scope.NodeIDs))
	for _, id := range scope.NodeIDs {
		ids = append(ids, TextValue(id))
	}
	b, _ := Encode(StructValue(
		F(1, TextValue(targetDeviceID)),
		F(2, TextValue(role)),
		F(3, BoolValue(scope.All)),
		F(4, ListValue(ids...)),
	))
	return b
}

func EncodeRevokeDevicePayload(targetDeviceID string) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(targetDeviceID))))
	return b
}

func EncodeRevokeNodePayload(nodeID string) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(nodeID))))
	return b
}

func EncodeIssueEnrollmentTicketPayload(bootstrapID, deviceTag, operatorTag, targetRegion, permissionCeiling string) []byte {
	b, _ := Encode(StructValue(
		F(1, TextValue(bootstrapID)),
		F(2, TextValue(deviceTag)),
		F(3, TextValue(operatorTag)),
		F(4, TextValue(targetRegion)),
		F(5, TextValue(permissionCeiling)),
	))
	return b
}

func EncodeHandoffEnrollmentTicketPayload(ticketID string) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(ticketID))))
	return b
}

func EncodeRevokeEnrollmentTicketPayload(ticketID string) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(ticketID))))
	return b
}

func nodeRegistrationValue(spaceID, nodeID string, edPub, xPub []byte, name, nonce string, issuedAt, expiresAt int64) Value {
	return StructValue(
		F(1, TextValue(spaceID)),
		F(2, TextValue(nodeID)),
		F(3, BytesValue(edPub)),
		F(4, BytesValue(xPub)),
		F(5, TextValue(name)),
		F(6, TextValue(nonce)),
		F(7, U64Value(uint64(issuedAt))),
		F(8, U64Value(uint64(expiresAt))),
	)
}

func NodeRegistrationBytes(spaceID, nodeID string, edPub, xPub []byte, name, nonce string, issuedAt, expiresAt int64) ([]byte, error) {
	return Encode(nodeRegistrationValue(spaceID, nodeID, edPub, xPub, name, nonce, issuedAt, expiresAt))
}

func SignNodeRegistration(priv ed25519.PrivateKey, spaceID, nodeID string, edPub, xPub []byte, name, nonce string, issuedAt, expiresAt int64) ([]byte, error) {
	return SignEd25519(priv, DomainNodeRegister, nodeRegistrationValue(spaceID, nodeID, edPub, xPub, name, nonce, issuedAt, expiresAt))
}

func VerifyNodeRegistration(pub ed25519.PublicKey, spaceID, nodeID string, edPub, xPub []byte, name, nonce string, issuedAt, expiresAt int64, sig []byte) error {
	return VerifyEd25519(pub, DomainNodeRegister, nodeRegistrationValue(spaceID, nodeID, edPub, xPub, name, nonce, issuedAt, expiresAt), sig)
}

func EncodeRegisterNodePayload(spaceID, nodeID string, edPub, xPub []byte, name, nonce string, issuedAt, expiresAt int64) []byte {
	b, _ := Encode(nodeRegistrationValue(spaceID, nodeID, edPub, xPub, name, nonce, issuedAt, expiresAt))
	return b
}

// Init proof
func initProofValue(spaceName, deviceID string, edPub, xPub []byte, nonce string, issuedAt, expiresAt int64, idemKey string) Value {
	return StructValue(
		F(1, TextValue(spaceName)),
		F(2, TextValue(deviceID)),
		F(3, BytesValue(edPub)),
		F(4, BytesValue(xPub)),
		F(5, TextValue(nonce)),
		F(6, U64Value(uint64(issuedAt))),
		F(7, U64Value(uint64(expiresAt))),
		F(8, TextValue(idemKey)),
	)
}

func SignInitProof(priv ed25519.PrivateKey, spaceName, deviceID string, edPub, xPub []byte, nonce string, issuedAt, expiresAt int64, idemKey string) ([]byte, error) {
	return SignEd25519(priv, DomainSpaceInit, initProofValue(spaceName, deviceID, edPub, xPub, nonce, issuedAt, expiresAt, idemKey))
}

func VerifyInitProof(pub ed25519.PublicKey, spaceName, deviceID string, edPub, xPub []byte, nonce string, issuedAt, expiresAt int64, idemKey string, sig []byte) error {
	return VerifyEd25519(pub, DomainSpaceInit, initProofValue(spaceName, deviceID, edPub, xPub, nonce, issuedAt, expiresAt, idemKey), sig)
}

// Invite claim proof
func claimProofValue(tokenDigest []byte, deviceID string, edPub, xPub []byte, nonce string, issuedAt, expiresAt int64) Value {
	return StructValue(
		F(1, BytesValue(tokenDigest)),
		F(2, TextValue(deviceID)),
		F(3, BytesValue(edPub)),
		F(4, BytesValue(xPub)),
		F(5, TextValue(nonce)),
		F(6, U64Value(uint64(issuedAt))),
		F(7, U64Value(uint64(expiresAt))),
	)
}

func SignClaimProof(priv ed25519.PrivateKey, tokenDigest []byte, deviceID string, edPub, xPub []byte, nonce string, issuedAt, expiresAt int64) ([]byte, error) {
	return SignEd25519(priv, DomainInviteClaim, claimProofValue(tokenDigest, deviceID, edPub, xPub, nonce, issuedAt, expiresAt))
}

func VerifyClaimProof(pub ed25519.PublicKey, tokenDigest []byte, deviceID string, edPub, xPub []byte, nonce string, issuedAt, expiresAt int64, sig []byte) error {
	return VerifyEd25519(pub, DomainInviteClaim, claimProofValue(tokenDigest, deviceID, edPub, xPub, nonce, issuedAt, expiresAt), sig)
}
