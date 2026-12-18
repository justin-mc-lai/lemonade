package sshbootstrap

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// OpRegisterNode is the owner space-op type promised by change 1.
const OpRegisterNode = "register_node"

// RegistrationInput is the complete change 1 dual-signature package. All
// private keys stay local; the control plane receives only public keys and
// the two signatures.
type RegistrationInput struct {
	Node        NodeIdentity
	EdPrivate   ed25519.PrivateKey
	XPrivate    []byte
	NodeDomain  string
	OwnerOpType string
	SpaceID     string
}

// RegistrationContract is the change 1 control-plane registration surface.
// The real control.Service.RegisterNode has the same shape; this narrow
// interface keeps the bootstrap flow testable without a database.
type RegistrationContract interface {
	RegisterNode(ctx context.Context, req RegistrationRequest) (RegistrationResult, error)
}

// RegistrationRequest mirrors control.RegisterNodeRequest using only the
// fields the bootstrap flow needs.
type RegistrationRequest struct {
	SpaceID        string
	NodeID         string
	Ed25519Public  []byte
	X25519Public   []byte
	Name           string
	Nonce          string
	NodeIssuedAt   int64
	NodeExpiresAt  int64
	NodeSignature  []byte
	OwnerOpID      string
	OwnerDeviceID  string
	OwnerIssuedAt  int64
	OwnerExpiresAt int64
	OwnerSignature []byte
}

// RegistrationResult is the observable output of a successful registration.
type RegistrationResult struct {
	NodeID               string
	AuthorityPublicKey   []byte
	AuthorityFingerprint string
	DirectorySeq         uint64
	AuthVersion          uint64
	SnapshotValid        bool
	Replayed             bool
	NodeX25519Public     []byte
	TicketState          string
}

// GenerateNodeIdentity creates the local Ed25519 and X25519 device keys and
// the node self-signature under lemonade.node-register.v1. No private key is
// returned or serialized.
func GenerateNodeIdentity(spaceID, name, ownerDeviceID string, now time.Time) (*RegistrationInput, error) {
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}
	xPub, xPriv, err := domain.GenerateX25519()
	if err != nil {
		return nil, fmt.Errorf("generate x25519 key: %w", err)
	}
	nonce, err := randomNonce()
	if err != nil {
		return nil, err
	}
	nodeID := "node_" + hex.EncodeToString(edPub[:8])
	issued := now.UnixMilli()
	expires := now.Add(10 * time.Minute).UnixMilli()
	sig, err := domain.SignNodeRegistration(edPriv, spaceID, nodeID, edPub, xPub, name, nonce, issued, expires)
	if err != nil {
		return nil, fmt.Errorf("sign node registration: %w", err)
	}
	return &RegistrationInput{
		Node: NodeIdentity{
			NodeID: nodeID, Ed25519Public: edPub, X25519Public: xPub,
			OwnerDeviceID: ownerDeviceID, Name: name, Nonce: nonce,
			IssuedAt: issued, ExpiresAt: expires, NodeSignature: sig,
		},
		EdPrivate: edPriv, XPrivate: xPriv,
		NodeDomain: domain.DomainNodeRegister, OwnerOpType: OpRegisterNode,
		SpaceID: spaceID,
	}, nil
}

func randomNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// OwnerAuthorizeWithSpace signs the register_node space operation with the
// owner's Ed25519 key under lemonade.space-op.v1. The payload is exactly the
// node registration fields, so the authorization cannot be replayed for a
// different node, key pair, or space.
func OwnerAuthorizeWithSpace(in *RegistrationInput, ownerPrivate ed25519.PrivateKey, opID string, now time.Time) error {
	if in == nil || len(ownerPrivate) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid owner key")
	}
	payload := domain.EncodeRegisterNodePayload(
		in.SpaceID, in.Node.NodeID, in.Node.Ed25519Public, in.Node.X25519Public,
		in.Node.Name, in.Node.Nonce, in.Node.IssuedAt, in.Node.ExpiresAt,
	)
	op := domain.SpaceOp{
		SpaceID: in.SpaceID, OpID: opID, OpType: OpRegisterNode,
		DeviceID: in.Node.OwnerDeviceID, IssuedAt: now.UnixMilli(),
		ExpiresAt: now.Add(10 * time.Minute).UnixMilli(),
		TargetID:  in.Node.NodeID, Payload: payload,
	}
	sig, err := domain.SignSpaceOp(ownerPrivate, op)
	if err != nil {
		return fmt.Errorf("sign owner op: %w", err)
	}
	in.Node.OwnerOpID = opID
	in.Node.OwnerIssuedAt = op.IssuedAt
	in.Node.OwnerExpiresAt = op.ExpiresAt
	in.Node.OwnerSignature = sig
	return nil
}

// BuildRegistrationRequest produces the exact request sent to the control
// plane. Both signatures are valid domain-signed values at this point.
func BuildRegistrationRequest(in *RegistrationInput) (RegistrationRequest, error) {
	if in == nil {
		return RegistrationRequest{}, fmt.Errorf("missing registration input")
	}
	if err := domain.VerifyNodeRegistration(
		ed25519.PublicKey(in.Node.Ed25519Public), in.SpaceID, in.Node.NodeID,
		in.Node.Ed25519Public, in.Node.X25519Public, in.Node.Name, in.Node.Nonce,
		in.Node.IssuedAt, in.Node.ExpiresAt, in.Node.NodeSignature,
	); err != nil {
		return RegistrationRequest{}, fmt.Errorf("invalid node registration proof: %w", err)
	}
	return RegistrationRequest{
		SpaceID: in.SpaceID, NodeID: in.Node.NodeID,
		Ed25519Public: in.Node.Ed25519Public, X25519Public: in.Node.X25519Public,
		Name: in.Node.Name, Nonce: in.Node.Nonce,
		NodeIssuedAt: in.Node.IssuedAt, NodeExpiresAt: in.Node.ExpiresAt,
		NodeSignature: in.Node.NodeSignature,
		OwnerOpID:     in.Node.OwnerOpID, OwnerDeviceID: in.Node.OwnerDeviceID,
		OwnerIssuedAt: in.Node.OwnerIssuedAt, OwnerExpiresAt: in.Node.OwnerExpiresAt,
		OwnerSignature: in.Node.OwnerSignature,
	}, nil
}

// OwnerSpaceOp reconstructs the owner space operation for verification.
func OwnerSpaceOp(in *RegistrationInput) domain.SpaceOp {
	payload := domain.EncodeRegisterNodePayload(
		in.SpaceID, in.Node.NodeID, in.Node.Ed25519Public, in.Node.X25519Public,
		in.Node.Name, in.Node.Nonce, in.Node.IssuedAt, in.Node.ExpiresAt,
	)
	return domain.SpaceOp{
		SpaceID: in.SpaceID, OpID: in.Node.OwnerOpID, OpType: OpRegisterNode,
		DeviceID: in.Node.OwnerDeviceID, IssuedAt: in.Node.OwnerIssuedAt,
		ExpiresAt: in.Node.OwnerExpiresAt, TargetID: in.Node.NodeID, Payload: payload,
	}
}

// NodeKeyFingerprint returns the stable fingerprint used for
// node_key_mismatch checks.
func NodeKeyFingerprint(edPub, xPub []byte) string {
	sum := sha256.Sum256(append(append([]byte(nil), edPub...), xPub...))
	return hex.EncodeToString(sum[:])
}
