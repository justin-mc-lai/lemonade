package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
)

const (
	OpIssueInvite               = "issue_invite"
	OpApproveInviteClaim        = "approve_invite_claim"
	OpRevokeInvite              = "revoke_invite"
	OpUpdateDeviceAuthorization = "update_device_authorization"
	OpRevokeDevice              = "revoke_device"
	OpRegisterNode              = "register_node"
	OpRevokeNode                = "revoke_node"
)

type InitRequest struct {
	SpaceName      string
	DeviceID       string
	Ed25519Public  []byte
	X25519Public   []byte
	Nonce          string
	IssuedAt       int64
	ExpiresAt      int64
	IdempotencyKey string
	Signature      []byte
}

type InitResult struct {
	SpaceID              string
	AuthorityPublicKey   []byte
	AuthorityFingerprint string
	AuthVersion          uint64
	DirectorySeq         uint64
}

type IssueInviteRequest struct {
	SpaceID   string
	OpID      string
	DeviceID  string
	Role      string
	NodeScope domain.NodeScope
	IssuedAt  int64
	ExpiresAt int64
	Signature []byte
}

type IssueInviteResult struct {
	InviteID      string
	Token         string
	Role          string
	NodeScope     domain.NodeScope
	ExpiresAt     int64
	Status        string
	TokenReturned bool
}

type ClaimInviteRequest struct {
	Token         string
	DeviceID      string
	Ed25519Public []byte
	X25519Public  []byte
	Nonce         string
	IssuedAt      int64
	ExpiresAt     int64
	Signature     []byte
}

type ClaimInviteResult struct {
	ClaimID   string
	InviteID  string
	Status    string
	ExpiresAt int64
}

type ApproveInviteClaimRequest struct {
	SpaceID   string
	OpID      string
	DeviceID  string
	ClaimID   string
	IssuedAt  int64
	ExpiresAt int64
	Signature []byte
}

type ApproveInviteClaimResult struct {
	DeviceID     string
	Role         string
	NodeScope    domain.NodeScope
	AuthVersion  uint64
	DirectorySeq uint64
}

type RevokeInviteRequest struct {
	SpaceID   string
	OpID      string
	DeviceID  string
	InviteID  string
	IssuedAt  int64
	ExpiresAt int64
	Signature []byte
}

type RevokeInviteResult struct {
	InviteID     string
	Status       string
	AuthVersion  uint64
	DirectorySeq uint64
}

type UpdateDeviceAuthRequest struct {
	SpaceID        string
	OpID           string
	DeviceID       string
	TargetDeviceID string
	Role           string
	NodeScope      domain.NodeScope
	IssuedAt       int64
	ExpiresAt      int64
	Signature      []byte
}

type UpdateDeviceAuthResult struct {
	DeviceID     string
	Role         string
	NodeScope    domain.NodeScope
	AuthVersion  uint64
	DirectorySeq uint64
}

type RevokeDeviceRequest struct {
	SpaceID        string
	OpID           string
	DeviceID       string
	TargetDeviceID string
	IssuedAt       int64
	ExpiresAt      int64
	Signature      []byte
}

type RevokeDeviceResult struct {
	TargetDeviceID string
	Status         string
	AuthVersion    uint64
	DirectorySeq   uint64
}

type RegisterNodeRequest struct {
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

	TicketID                string
	TicketBody              string
	TicketBootstrapID       string
	TicketDeviceTag         string
	TicketOperatorTag       string
	TicketTargetRegion      string
	TicketPermissionCeiling string
	TicketRequestedRole     string
}

type RegisterNodeResult struct {
	NodeID               string
	SpaceID              string
	AuthorityPublicKey   []byte
	AuthorityFingerprint string
	AuthVersion          uint64
	DirectorySeq         uint64
	Snapshot             *domain.SignedSnapshot
	Replayed             bool
	TicketState          string
}

type RevokeNodeRequest struct {
	SpaceID   string
	OpID      string
	DeviceID  string
	NodeID    string
	IssuedAt  int64
	ExpiresAt int64
	Signature []byte
}

type RevokeNodeResult struct {
	NodeID       string
	Status       string
	AuthVersion  uint64
	DirectorySeq uint64
}

type initMeta struct {
	SpaceID              string
	AuthorityPublicKey   []byte
	AuthorityFingerprint string
	AuthVersion          uint64
	DirectorySeq         uint64
}

type issueInviteMeta struct {
	InviteID  string
	Role      string
	NodeScope domain.NodeScope
	ExpiresAt int64
	Status    string
}

type approveClaimMeta struct {
	DeviceID     string
	Role         string
	NodeScope    domain.NodeScope
	AuthVersion  uint64
	DirectorySeq uint64
}

type revokeInviteMeta struct {
	InviteID     string
	Status       string
	AuthVersion  uint64
	DirectorySeq uint64
}

type updateAuthMeta struct {
	DeviceID     string
	Role         string
	NodeScope    domain.NodeScope
	AuthVersion  uint64
	DirectorySeq uint64
}

type revokeDeviceMeta struct {
	TargetDeviceID string
	Status         string
	AuthVersion    uint64
	DirectorySeq   uint64
}

type registerNodeMeta struct {
	NodeID       string
	SpaceID      string
	AuthVersion  uint64
	DirectorySeq uint64
	Replayed     bool
	TicketState  string
}

type revokeNodeMeta struct {
	NodeID       string
	Status       string
	AuthVersion  uint64
	DirectorySeq uint64
}

func initRequestDigest(req InitRequest) ([]byte, error) {
	b, err := domain.Encode(domain.StructValue(
		domain.F(1, domain.TextValue(req.SpaceName)),
		domain.F(2, domain.TextValue(req.DeviceID)),
		domain.F(3, domain.BytesValue(req.Ed25519Public)),
		domain.F(4, domain.BytesValue(req.X25519Public)),
		domain.F(5, domain.TextValue(req.Nonce)),
		domain.F(6, domain.U64Value(uint64(req.IssuedAt))),
		domain.F(7, domain.U64Value(uint64(req.ExpiresAt))),
		domain.F(8, domain.TextValue(req.IdempotencyKey)),
	))
	if err != nil {
		return nil, err
	}
	return domain.SHA256(b), nil
}

func spaceOpKey(spaceID, opID string) string {
	return spaceID + "|" + opID
}

func effectiveInviteStatus(inv *inviteRow, now int64) string {
	if inv.Status == domain.InviteIssued || inv.Status == domain.InviteClaimed {
		if now > inv.ExpiresAt {
			return domain.InviteExpired
		}
	}
	return inv.Status
}

type spaceOpCall struct {
	Action     string
	SpaceID    string
	OpID       string
	DeviceID   string
	IssuedAt   int64
	ExpiresAt  int64
	TargetKind string
	TargetID   string
	Op         domain.SpaceOp
	Signature  []byte
	// AllowCollaborator permits a collaborator actor for ticket-bound node
	// registration. The ticket ceiling still limits the resulting node role.
	AllowCollaborator bool
}

func (s *Service) authorizeSpaceOp(ctx context.Context, tx *sql.Tx, c spaceOpCall, now int64) (*spaceRow, *deviceRow, []byte, *idemRow, *domain.Error, error) {
	base := auditRecord{
		At: now, SpaceID: c.SpaceID, ActorKind: "device", ActorID: c.DeviceID,
		Action: c.Action, TargetKind: c.TargetKind, TargetID: c.TargetID, CorrelationID: c.OpID,
	}
	space, err := loadSpace(ctx, tx)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if c.OpID == "" || c.DeviceID == "" {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeInvalidPayload)
		return nil, nil, nil, nil, derr, aerr
	}
	if space == nil {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeSpaceNotInitialized)
		return nil, nil, nil, nil, derr, aerr
	}
	base.SpaceID = space.SpaceID
	base.AuthVersion = space.AuthVersion
	base.DirectorySeq = space.DirectorySeq
	if c.SpaceID != space.SpaceID {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeNotFound)
		return nil, nil, nil, nil, derr, aerr
	}
	actor, err := loadDeviceByID(ctx, tx, c.DeviceID)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if actor == nil {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeMembershipNotActive)
		return nil, nil, nil, nil, derr, aerr
	}
	if err := domain.VerifySpaceOp(ed25519.PublicKey(actor.Ed25519Public), c.Op, c.Signature); err != nil {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeInvalidSignature)
		return nil, nil, nil, nil, derr, aerr
	}
	if actor.Status == domain.StatusRevoked {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeMembershipRevoked)
		return nil, nil, nil, nil, derr, aerr
	}
	if actor.Status != domain.StatusActive {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeMembershipNotActive)
		return nil, nil, nil, nil, derr, aerr
	}
	if actor.Role != string(domain.RoleOwner) && !(c.AllowCollaborator && actor.Role == string(domain.RoleCollaborator)) {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeRoleDenied)
		return nil, nil, nil, nil, derr, aerr
	}
	raw, err := domain.SpaceOpBytes(c.Op)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	digest := domain.SHA256(raw)
	idem, err := loadIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, c.OpID))
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if idem != nil {
		if !bytes.Equal(idem.RequestDigest, digest) {
			_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeIdempotencyConflict)
			return nil, nil, nil, nil, derr, aerr
		}
		return space, actor, digest, idem, nil, nil
	}
	if derr := validWindow(now, c.IssuedAt, c.ExpiresAt); derr != nil {
		_, derr2, aerr := s.failAudit(ctx, tx, base, derr.Code)
		return nil, nil, nil, nil, derr2, aerr
	}
	return space, actor, digest, nil, nil, nil
}

func (s *Service) opDeny(ctx context.Context, tx *sql.Tx, now int64, space *spaceRow, action, actorID, targetKind, targetID, corrID, code string) (bool, *domain.Error, error) {
	rec := auditRecord{
		At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: actorID,
		Action: action, TargetKind: targetKind, TargetID: targetID,
		AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: corrID,
	}
	return s.failAudit(ctx, tx, rec, code)
}

func (s *Service) InitializeSpace(ctx context.Context, req InitRequest) (*InitResult, error) {
	const action = "initialize_space"
	var result *InitResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		deny := func(code string) (bool, *domain.Error, error) {
			rec := auditRecord{
				At: now, SpaceID: "", ActorKind: "device", ActorID: req.DeviceID,
				Action: action, TargetKind: "space", TargetID: "", CorrelationID: req.IdempotencyKey,
			}
			return s.failAudit(ctx, tx, rec, code)
		}
		if req.SpaceName == "" || req.DeviceID == "" || req.Nonce == "" || req.IdempotencyKey == "" {
			return deny(domain.CodeInvalidPayload)
		}
		if err := domain.ValidatePublicKeys(req.Ed25519Public, req.X25519Public); err != nil {
			code := domain.CodeInvalidKey
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			return deny(code)
		}
		if err := domain.VerifyInitProof(ed25519.PublicKey(req.Ed25519Public), req.SpaceName, req.DeviceID,
			req.Ed25519Public, req.X25519Public, req.Nonce, req.IssuedAt, req.ExpiresAt, req.IdempotencyKey, req.Signature); err != nil {
			code := domain.CodeInvalidSignature
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			return deny(code)
		}
		digest, err := initRequestDigest(req)
		if err != nil {
			return deny(domain.CodeInvalidPayload)
		}
		idem, err := loadIdem(ctx, tx, initOpScope, req.IdempotencyKey)
		if err != nil {
			return false, nil, err
		}
		if idem != nil {
			if !bytes.Equal(idem.RequestDigest, digest) {
				return deny(domain.CodeIdempotencyConflict)
			}
			var meta initMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &InitResult{
				SpaceID:              meta.SpaceID,
				AuthorityPublicKey:   cloneBytes(meta.AuthorityPublicKey),
				AuthorityFingerprint: meta.AuthorityFingerprint,
				AuthVersion:          meta.AuthVersion,
				DirectorySeq:         meta.DirectorySeq,
			}
			return false, nil, nil
		}
		if derr := validWindow(now, req.IssuedAt, req.ExpiresAt); derr != nil {
			return deny(derr.Code)
		}
		existing, err := loadSpace(ctx, tx)
		if err != nil {
			return false, nil, err
		}
		if existing != nil {
			return deny(domain.CodeSpaceAlreadyInitialized)
		}
		priv, err := authorityKey(ctx, s.keys)
		if err != nil {
			return false, nil, err
		}
		pub := cloneBytes(priv[32:])
		fp := domain.Fingerprint(pub)
		keyID := keystore.FingerprintID(pub)
		spaceID := domain.NewID("space")
		if _, err := tx.ExecContext(ctx, `INSERT INTO spaces(id, space_id, name, authority_key_id, authority_public, authority_fingerprint, auth_version, directory_seq, created_at, updated_at)
			VALUES(1,?,?,?,?,?,?,?,?,?)`, spaceID, req.SpaceName, keyID, pub, fp, 1, 1, now, now); err != nil {
			return false, nil, err
		}
		scopeAll, scopeIDs := encodeScope(domain.NodeScope{All: true})
		if _, err := tx.ExecContext(ctx, `INSERT INTO devices(device_id, ed25519_public, x25519_public, role, scope_all, scope_node_ids, status, revoked_at_version, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, req.DeviceID, req.Ed25519Public, req.X25519Public, string(domain.RoleOwner), scopeAll, scopeIDs, domain.StatusActive, 0, now, now); err != nil {
			return false, nil, err
		}
		space := &spaceRow{
			SpaceID: spaceID, Name: req.SpaceName, AuthorityKeyID: keyID,
			AuthorityPublic: pub, AuthorityFingerprint: fp, AuthVersion: 1, DirectorySeq: 1,
			CreatedAt: now, UpdatedAt: now,
		}
		if _, err := s.signSnapshot(ctx, tx, space, 1, 1, now, "init", req.IdempotencyKey); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: spaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "space", TargetID: spaceID,
			AuthVersion: 1, DirectorySeq: 1, CorrelationID: req.IdempotencyKey,
			Detail: detailJSON(map[string]any{"role": string(domain.RoleOwner)}),
		}); err != nil {
			return false, nil, err
		}
		meta := initMeta{
			SpaceID: spaceID, AuthorityPublicKey: pub, AuthorityFingerprint: fp,
			AuthVersion: 1, DirectorySeq: 1,
		}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, initOpScope, req.IdempotencyKey, digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &InitResult{
			SpaceID: spaceID, AuthorityPublicKey: cloneBytes(pub), AuthorityFingerprint: fp,
			AuthVersion: 1, DirectorySeq: 1,
		}
		return false, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) IssueInvite(ctx context.Context, req IssueInviteRequest) (*IssueInviteResult, error) {
	const action = "issue_invite"
	var result *IssueInviteResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpIssueInvite, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetID: "",
			Payload: domain.EncodeIssueInvitePayload(req.Role, req.NodeScope),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetKind: "invite", TargetID: "",
			Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			var meta issueInviteMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &IssueInviteResult{
				InviteID: meta.InviteID, Token: "", Role: meta.Role, NodeScope: meta.NodeScope,
				ExpiresAt: meta.ExpiresAt, Status: meta.Status, TokenReturned: false,
			}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "invite", "", req.OpID, code)
		}
		if !domain.ValidRole(req.Role) {
			return deny(domain.CodeInvalidRole)
		}
		scope := domain.NormalizeScope(req.NodeScope)
		if req.Role == string(domain.RoleOwner) {
			scope = domain.NodeScope{All: true}
		}
		inviteID := domain.NewID("inv")
		token, _, tokenDigest, err := domain.GenerateInviteToken()
		if err != nil {
			return false, nil, err
		}
		expiresAt := now + s.cfg.InviteTTL.Milliseconds()
		scopeAll, scopeIDs := encodeScope(scope)
		if _, err := tx.ExecContext(ctx, `INSERT INTO invites(invite_id, token_digest, role, scope_all, scope_node_ids, status, issued_by_device_id, issued_at, expires_at, created_at, updated_at, revoked_at_version)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, inviteID, tokenDigest, req.Role, scopeAll, scopeIDs, domain.InviteIssued,
			req.DeviceID, now, expiresAt, now, now, 0); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "invite", TargetID: inviteID,
			AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"role": req.Role, "scope_all": scope.All, "scope_node_ids": scope.NodeIDs}),
		}); err != nil {
			return false, nil, err
		}
		meta := issueInviteMeta{
			InviteID: inviteID, Role: req.Role, NodeScope: scope, ExpiresAt: expiresAt, Status: domain.InviteIssued,
		}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &IssueInviteResult{
			InviteID: inviteID, Token: token, Role: req.Role, NodeScope: scope,
			ExpiresAt: expiresAt, Status: domain.InviteIssued, TokenReturned: true,
		}
		return false, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) ClaimInvite(ctx context.Context, req ClaimInviteRequest) (*ClaimInviteResult, error) {
	const action = "claim_invite"
	var result *ClaimInviteResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		space, err := loadSpace(ctx, tx)
		if err != nil {
			return false, nil, err
		}
		if space == nil {
			rec := auditRecord{
				At: now, SpaceID: "", ActorKind: "device", ActorID: req.DeviceID,
				Action: action, TargetKind: "invite", TargetID: "",
			}
			return s.failAudit(ctx, tx, rec, domain.CodeSpaceNotInitialized)
		}
		base := func(targetID string) auditRecord {
			return auditRecord{
				At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
				Action: action, TargetKind: "invite", TargetID: targetID,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
		}
		if req.DeviceID == "" || req.Nonce == "" {
			return s.failAudit(ctx, tx, base(""), domain.CodeInvalidPayload)
		}
		if err := domain.ValidatePublicKeys(req.Ed25519Public, req.X25519Public); err != nil {
			code := domain.CodeInvalidKey
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			return s.failAudit(ctx, tx, base(""), code)
		}
		tokenDigest, err := domain.InviteTokenDigest(req.Token)
		if err != nil {
			return s.failAudit(ctx, tx, base(""), domain.CodeInviteUnavailable)
		}
		if err := domain.VerifyClaimProof(ed25519.PublicKey(req.Ed25519Public), tokenDigest, req.DeviceID,
			req.Ed25519Public, req.X25519Public, req.Nonce, req.IssuedAt, req.ExpiresAt, req.Signature); err != nil {
			code := domain.CodeInvalidSignature
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			return s.failAudit(ctx, tx, base(""), code)
		}
		if derr := validWindow(now, req.IssuedAt, req.ExpiresAt); derr != nil {
			return s.failAudit(ctx, tx, base(""), derr.Code)
		}
		inv, err := loadInviteByDigest(ctx, tx, tokenDigest)
		if err != nil {
			return false, nil, err
		}
		if inv == nil {
			return s.failAudit(ctx, tx, base(""), domain.CodeInviteUnavailable)
		}
		rec := base(inv.InviteID)
		switch effectiveInviteStatus(inv, now) {
		case domain.InviteExpired:
			if inv.Status == domain.InviteIssued || inv.Status == domain.InviteClaimed {
				if _, err := tx.ExecContext(ctx, `UPDATE invites SET status=?, updated_at=? WHERE invite_id=?`,
					domain.InviteExpired, now, inv.InviteID); err != nil {
					return false, nil, err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE invite_claims SET status=?, decided_at=? WHERE invite_id=? AND status=?`,
					domain.ClaimExpired, now, inv.InviteID, domain.ClaimPending); err != nil {
					return false, nil, err
				}
			}
			return s.failAudit(ctx, tx, rec, domain.CodeInviteExpired)
		case domain.InviteRevoked:
			return s.failAudit(ctx, tx, rec, domain.CodeInviteUnavailable)
		case domain.InviteAccepted:
			return s.failAudit(ctx, tx, rec, domain.CodeInviteConsumed)
		}
		existing, err := loadClaimByInvite(ctx, tx, inv.InviteID)
		if err != nil {
			return false, nil, err
		}
		if existing != nil {
			same := existing.DeviceID == req.DeviceID &&
				bytes.Equal(existing.Ed25519Public, req.Ed25519Public) &&
				bytes.Equal(existing.X25519Public, req.X25519Public) &&
				existing.Nonce == req.Nonce
			if !same {
				return s.failAudit(ctx, tx, rec, domain.CodeInviteConsumed)
			}
			if existing.Status == domain.ClaimPending {
				if err := s.okAudit(ctx, tx, auditRecord{
					At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
					Action: action, TargetKind: "invite", TargetID: inv.InviteID,
					AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: existing.ClaimID,
					Detail: detailJSON(map[string]any{"claim_id": existing.ClaimID, "status": existing.Status}),
				}); err != nil {
					return false, nil, err
				}
				result = &ClaimInviteResult{ClaimID: existing.ClaimID, InviteID: inv.InviteID, Status: existing.Status, ExpiresAt: existing.ExpiresAt}
				return false, nil, nil
			}
			if existing.Status == domain.ClaimExpired {
				return s.failAudit(ctx, tx, rec, domain.CodeInviteExpired)
			}
			return s.failAudit(ctx, tx, rec, domain.CodeInviteConsumed)
		}
		matches, err := findDevicesByAny(ctx, tx, req.DeviceID, req.Ed25519Public, req.X25519Public)
		if err != nil {
			return false, nil, err
		}
		for _, m := range matches {
			if m.Status == domain.StatusRevoked {
				return s.failAudit(ctx, tx, rec, domain.CodeMembershipRevoked)
			}
		}
		if len(matches) > 0 {
			return s.failAudit(ctx, tx, rec, domain.CodeConflict)
		}
		claimID := domain.NewID("claim")
		if _, err := tx.ExecContext(ctx, `INSERT INTO invite_claims(claim_id, invite_id, device_id, ed25519_public, x25519_public, nonce, status, created_at, expires_at)
			VALUES(?,?,?,?,?,?,?,?,?)`, claimID, inv.InviteID, req.DeviceID, req.Ed25519Public, req.X25519Public,
			req.Nonce, domain.ClaimPending, now, inv.ExpiresAt); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invites SET status=?, updated_at=? WHERE invite_id=?`,
			domain.InviteClaimed, now, inv.InviteID); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "invite", TargetID: inv.InviteID,
			AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: claimID,
			Detail: detailJSON(map[string]any{"claim_id": claimID, "status": domain.ClaimPending}),
		}); err != nil {
			return false, nil, err
		}
		result = &ClaimInviteResult{ClaimID: claimID, InviteID: inv.InviteID, Status: domain.ClaimPending, ExpiresAt: inv.ExpiresAt}
		return false, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) ApproveInviteClaim(ctx context.Context, req ApproveInviteClaimRequest) (*ApproveInviteClaimResult, error) {
	const action = "approve_invite_claim"
	var result *ApproveInviteClaimResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpApproveInviteClaim, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetID: req.ClaimID,
			Payload: domain.EncodeApproveClaimPayload(req.ClaimID),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetKind: "claim", TargetID: req.ClaimID,
			Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			var meta approveClaimMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &ApproveInviteClaimResult{
				DeviceID: meta.DeviceID, Role: meta.Role, NodeScope: meta.NodeScope,
				AuthVersion: meta.AuthVersion, DirectorySeq: meta.DirectorySeq,
			}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "claim", req.ClaimID, req.OpID, code)
		}
		claim, err := loadClaimByID(ctx, tx, req.ClaimID)
		if err != nil {
			return false, nil, err
		}
		if claim == nil {
			return deny(domain.CodeNotFound)
		}
		inv, err := loadInviteByID(ctx, tx, claim.InviteID)
		if err != nil {
			return false, nil, err
		}
		if inv == nil {
			return deny(domain.CodeNotFound)
		}
		switch effectiveInviteStatus(inv, now) {
		case domain.InviteExpired:
			if inv.Status == domain.InviteIssued || inv.Status == domain.InviteClaimed {
				if _, err := tx.ExecContext(ctx, `UPDATE invites SET status=?, updated_at=? WHERE invite_id=?`,
					domain.InviteExpired, now, inv.InviteID); err != nil {
					return false, nil, err
				}
			}
			if claim.Status == domain.ClaimPending {
				if _, err := tx.ExecContext(ctx, `UPDATE invite_claims SET status=?, decided_at=? WHERE claim_id=? AND status=?`,
					domain.ClaimExpired, now, claim.ClaimID, domain.ClaimPending); err != nil {
					return false, nil, err
				}
			}
			return deny(domain.CodeInviteExpired)
		case domain.InviteRevoked:
			return deny(domain.CodeInviteUnavailable)
		case domain.InviteAccepted:
			return deny(domain.CodeInviteConsumed)
		}
		if claim.Status != domain.ClaimPending {
			return deny(domain.CodeInvalidState)
		}
		matches, err := findDevicesByAny(ctx, tx, claim.DeviceID, claim.Ed25519Public, claim.X25519Public)
		if err != nil {
			return false, nil, err
		}
		for _, m := range matches {
			if m.Status == domain.StatusRevoked {
				return deny(domain.CodeMembershipRevoked)
			}
		}
		if len(matches) > 0 {
			return deny(domain.CodeConflict)
		}
		newAuth := space.AuthVersion + 1
		newSeq := space.DirectorySeq + 1
		scope := inv.NodeScope
		if inv.Role == string(domain.RoleOwner) {
			scope = domain.NodeScope{All: true}
		}
		scopeAll, scopeIDs := encodeScope(scope)
		if _, err := tx.ExecContext(ctx, `INSERT INTO devices(device_id, ed25519_public, x25519_public, role, scope_all, scope_node_ids, status, revoked_at_version, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, claim.DeviceID, claim.Ed25519Public, claim.X25519Public, inv.Role,
			scopeAll, scopeIDs, domain.StatusActive, 0, now, now); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invite_claims SET status=?, decided_at=?, decided_by_device_id=? WHERE claim_id=?`,
			domain.ClaimApproved, now, req.DeviceID, claim.ClaimID); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invites SET status=?, updated_at=? WHERE invite_id=?`,
			domain.InviteAccepted, now, inv.InviteID); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spaces SET auth_version=?, directory_seq=?, updated_at=? WHERE id=1`,
			int64(newAuth), int64(newSeq), now); err != nil {
			return false, nil, err
		}
		space.AuthVersion = newAuth
		space.DirectorySeq = newSeq
		if _, err := s.signSnapshot(ctx, tx, space, newSeq, newAuth, now, "auth_change", req.OpID); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "device", TargetID: claim.DeviceID,
			AuthVersion: newAuth, DirectorySeq: newSeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{
				"invite_id": inv.InviteID, "claim_id": claim.ClaimID, "role": inv.Role,
				"scope_all": scope.All, "scope_node_ids": scope.NodeIDs,
			}),
		}); err != nil {
			return false, nil, err
		}
		meta := approveClaimMeta{
			DeviceID: claim.DeviceID, Role: inv.Role, NodeScope: scope,
			AuthVersion: newAuth, DirectorySeq: newSeq,
		}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &ApproveInviteClaimResult{
			DeviceID: claim.DeviceID, Role: inv.Role, NodeScope: scope,
			AuthVersion: newAuth, DirectorySeq: newSeq,
		}
		return true, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) RevokeInvite(ctx context.Context, req RevokeInviteRequest) (*RevokeInviteResult, error) {
	const action = "revoke_invite"
	var result *RevokeInviteResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpRevokeInvite, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetID: req.InviteID,
			Payload: domain.EncodeRevokeInvitePayload(req.InviteID),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetKind: "invite", TargetID: req.InviteID,
			Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			var meta revokeInviteMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &RevokeInviteResult{
				InviteID: meta.InviteID, Status: meta.Status,
				AuthVersion: meta.AuthVersion, DirectorySeq: meta.DirectorySeq,
			}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "invite", req.InviteID, req.OpID, code)
		}
		inv, err := loadInviteByID(ctx, tx, req.InviteID)
		if err != nil {
			return false, nil, err
		}
		if inv == nil {
			return deny(domain.CodeNotFound)
		}
		status := effectiveInviteStatus(inv, now)
		if domain.IsTerminalInvite(status) {
			meta := revokeInviteMeta{
				InviteID: inv.InviteID, Status: status,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
			resJSON, resDigest, err := encodeMeta(meta)
			if err != nil {
				return false, nil, err
			}
			if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
				return false, nil, err
			}
			result = &RevokeInviteResult{
				InviteID: inv.InviteID, Status: status,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
			return false, nil, nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invites SET status=?, revoked_at_version=?, updated_at=? WHERE invite_id=?`,
			domain.InviteRevoked, int64(space.AuthVersion), now, inv.InviteID); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invite_claims SET status=?, decided_at=?, decided_by_device_id=? WHERE invite_id=? AND status=?`,
			domain.ClaimRejected, now, req.DeviceID, inv.InviteID, domain.ClaimPending); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "invite", TargetID: inv.InviteID,
			AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"status": domain.InviteRevoked}),
		}); err != nil {
			return false, nil, err
		}
		meta := revokeInviteMeta{
			InviteID: inv.InviteID, Status: domain.InviteRevoked,
			AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
		}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &RevokeInviteResult{
			InviteID: inv.InviteID, Status: domain.InviteRevoked,
			AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
		}
		return false, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) UpdateDeviceAuthorization(ctx context.Context, req UpdateDeviceAuthRequest) (*UpdateDeviceAuthResult, error) {
	const action = "update_device_authorization"
	var result *UpdateDeviceAuthResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpUpdateDeviceAuthorization, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetID: req.TargetDeviceID,
			Payload: domain.EncodeUpdateAuthPayload(req.TargetDeviceID, req.Role, req.NodeScope),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetKind: "device", TargetID: req.TargetDeviceID,
			Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			var meta updateAuthMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &UpdateDeviceAuthResult{
				DeviceID: meta.DeviceID, Role: meta.Role, NodeScope: meta.NodeScope,
				AuthVersion: meta.AuthVersion, DirectorySeq: meta.DirectorySeq,
			}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "device", req.TargetDeviceID, req.OpID, code)
		}
		if !domain.ValidRole(req.Role) {
			return deny(domain.CodeInvalidRole)
		}
		scope := domain.NormalizeScope(req.NodeScope)
		if req.Role == string(domain.RoleOwner) {
			scope = domain.NodeScope{All: true}
		}
		target, err := loadDeviceByID(ctx, tx, req.TargetDeviceID)
		if err != nil {
			return false, nil, err
		}
		if target == nil {
			return deny(domain.CodeNotFound)
		}
		if target.Status == domain.StatusRevoked {
			return deny(domain.CodeMembershipRevoked)
		}
		if target.Status != domain.StatusActive {
			return deny(domain.CodeMembershipNotActive)
		}
		if target.Role == string(domain.RoleOwner) && req.Role != string(domain.RoleOwner) {
			owners, err := countActiveOwners(ctx, tx)
			if err != nil {
				return false, nil, err
			}
			if owners <= 1 {
				return deny(domain.CodeLastOwnerRequired)
			}
		}
		if target.Role == req.Role && scopeEqual(target.NodeScope, scope) {
			if err := s.okAudit(ctx, tx, auditRecord{
				At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
				Action: action, TargetKind: "device", TargetID: target.DeviceID,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: req.OpID,
				Detail: detailJSON(map[string]any{"role": req.Role, "scope_all": scope.All, "scope_node_ids": scope.NodeIDs, "noop": true}),
			}); err != nil {
				return false, nil, err
			}
			meta := updateAuthMeta{
				DeviceID: target.DeviceID, Role: req.Role, NodeScope: scope,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
			resJSON, resDigest, err := encodeMeta(meta)
			if err != nil {
				return false, nil, err
			}
			if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
				return false, nil, err
			}
			result = &UpdateDeviceAuthResult{
				DeviceID: target.DeviceID, Role: req.Role, NodeScope: scope,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
			return false, nil, nil
		}
		newAuth := space.AuthVersion + 1
		newSeq := space.DirectorySeq + 1
		scopeAll, scopeIDs := encodeScope(scope)
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET role=?, scope_all=?, scope_node_ids=?, updated_at=? WHERE device_id=?`,
			req.Role, scopeAll, scopeIDs, now, target.DeviceID); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spaces SET auth_version=?, directory_seq=?, updated_at=? WHERE id=1`,
			int64(newAuth), int64(newSeq), now); err != nil {
			return false, nil, err
		}
		space.AuthVersion = newAuth
		space.DirectorySeq = newSeq
		if _, err := s.signSnapshot(ctx, tx, space, newSeq, newAuth, now, "auth_change", req.OpID); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "device", TargetID: target.DeviceID,
			AuthVersion: newAuth, DirectorySeq: newSeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"role": req.Role, "scope_all": scope.All, "scope_node_ids": scope.NodeIDs}),
		}); err != nil {
			return false, nil, err
		}
		meta := updateAuthMeta{
			DeviceID: target.DeviceID, Role: req.Role, NodeScope: scope,
			AuthVersion: newAuth, DirectorySeq: newSeq,
		}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &UpdateDeviceAuthResult{
			DeviceID: target.DeviceID, Role: req.Role, NodeScope: scope,
			AuthVersion: newAuth, DirectorySeq: newSeq,
		}
		return true, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) RevokeDevice(ctx context.Context, req RevokeDeviceRequest) (*RevokeDeviceResult, error) {
	const action = "revoke_device"
	var result *RevokeDeviceResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpRevokeDevice, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetID: req.TargetDeviceID,
			Payload: domain.EncodeRevokeDevicePayload(req.TargetDeviceID),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetKind: "device", TargetID: req.TargetDeviceID,
			Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			var meta revokeDeviceMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &RevokeDeviceResult{
				TargetDeviceID: meta.TargetDeviceID, Status: meta.Status,
				AuthVersion: meta.AuthVersion, DirectorySeq: meta.DirectorySeq,
			}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "device", req.TargetDeviceID, req.OpID, code)
		}
		target, err := loadDeviceByID(ctx, tx, req.TargetDeviceID)
		if err != nil {
			return false, nil, err
		}
		if target == nil {
			return deny(domain.CodeNotFound)
		}
		if target.Status == domain.StatusRevoked {
			meta := revokeDeviceMeta{
				TargetDeviceID: target.DeviceID, Status: domain.StatusRevoked,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
			resJSON, resDigest, err := encodeMeta(meta)
			if err != nil {
				return false, nil, err
			}
			if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
				return false, nil, err
			}
			result = &RevokeDeviceResult{
				TargetDeviceID: target.DeviceID, Status: domain.StatusRevoked,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
			return false, nil, nil
		}
		if target.Status != domain.StatusActive {
			return deny(domain.CodeMembershipNotActive)
		}
		if target.Role == string(domain.RoleOwner) {
			owners, err := countActiveOwners(ctx, tx)
			if err != nil {
				return false, nil, err
			}
			if owners <= 1 {
				return deny(domain.CodeLastOwnerRequired)
			}
		}
		newAuth := space.AuthVersion + 1
		newSeq := space.DirectorySeq + 1
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET status=?, revoked_at_version=?, updated_at=? WHERE device_id=?`,
			domain.StatusRevoked, int64(newAuth), now, target.DeviceID); err != nil {
			return false, nil, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT invite_id FROM invites WHERE issued_by_device_id=? AND status IN (?,?) ORDER BY invite_id`,
			target.DeviceID, domain.InviteIssued, domain.InviteClaimed)
		if err != nil {
			return false, nil, err
		}
		var cascade []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return false, nil, err
			}
			cascade = append(cascade, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return false, nil, err
		}
		_ = rows.Close()
		for _, inviteID := range cascade {
			if _, err := tx.ExecContext(ctx, `UPDATE invites SET status=?, revoked_at_version=?, updated_at=? WHERE invite_id=? AND status IN (?,?)`,
				domain.InviteRevoked, int64(newAuth), now, inviteID, domain.InviteIssued, domain.InviteClaimed); err != nil {
				return false, nil, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE invite_claims SET status=?, decided_at=?, decided_by_device_id=? WHERE invite_id=? AND status=?`,
				domain.ClaimRejected, now, req.DeviceID, inviteID, domain.ClaimPending); err != nil {
				return false, nil, err
			}
			if err := s.okAudit(ctx, tx, auditRecord{
				At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
				Action: "revoke_invite", TargetKind: "invite", TargetID: inviteID,
				ReasonCode: "issuer_revoked", AuthVersion: newAuth, DirectorySeq: newSeq,
				CorrelationID: req.OpID,
				Detail:        detailJSON(map[string]any{"status": domain.InviteRevoked, "reason": "issuer_revoked"}),
			}); err != nil {
				return false, nil, err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spaces SET auth_version=?, directory_seq=?, updated_at=? WHERE id=1`,
			int64(newAuth), int64(newSeq), now); err != nil {
			return false, nil, err
		}
		space.AuthVersion = newAuth
		space.DirectorySeq = newSeq
		if _, err := s.signSnapshot(ctx, tx, space, newSeq, newAuth, now, "auth_change", req.OpID); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "device", TargetID: target.DeviceID,
			AuthVersion: newAuth, DirectorySeq: newSeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"status": domain.StatusRevoked}),
		}); err != nil {
			return false, nil, err
		}
		meta := revokeDeviceMeta{
			TargetDeviceID: target.DeviceID, Status: domain.StatusRevoked,
			AuthVersion: newAuth, DirectorySeq: newSeq,
		}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &RevokeDeviceResult{
			TargetDeviceID: target.DeviceID, Status: domain.StatusRevoked,
			AuthVersion: newAuth, DirectorySeq: newSeq,
		}
		return true, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) RegisterNode(ctx context.Context, req RegisterNodeRequest) (*RegisterNodeResult, error) {
	const action = "register_node"
	var result *RegisterNodeResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		payload := domain.EncodeRegisterNodePayload(req.SpaceID, req.NodeID, req.Ed25519Public, req.X25519Public,
			req.Name, req.Nonce, req.NodeIssuedAt, req.NodeExpiresAt)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OwnerOpID, OpType: OpRegisterNode, DeviceID: req.OwnerDeviceID,
			IssuedAt: req.OwnerIssuedAt, ExpiresAt: req.OwnerExpiresAt, TargetID: req.NodeID, Payload: payload,
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OwnerOpID, DeviceID: req.OwnerDeviceID,
			IssuedAt: req.OwnerIssuedAt, ExpiresAt: req.OwnerExpiresAt, TargetKind: "node", TargetID: req.NodeID,
			Op: op, Signature: req.OwnerSignature,
			AllowCollaborator: req.TicketID != "",
		}
		space, actor, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			if req.TicketID != "" && derr.Code == domain.CodeRoleDenied {
				return false, domain.Err(domain.CodeInsufficientRole), nil
			}
			return false, derr, nil
		}
		if idem != nil {
			var meta registerNodeMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			snapRow, err := loadSnapshotBySeq(ctx, tx, meta.DirectorySeq)
			if err != nil {
				return false, nil, err
			}
			if snapRow == nil {
				return false, nil, domain.Err(domain.CodeInternal)
			}
			result = &RegisterNodeResult{
				NodeID: meta.NodeID, SpaceID: meta.SpaceID,
				AuthorityPublicKey: cloneBytes(space.AuthorityPublic), AuthorityFingerprint: space.AuthorityFingerprint,
				AuthVersion: meta.AuthVersion, DirectorySeq: meta.DirectorySeq, Snapshot: snapshotFromRow(snapRow),
				Replayed: meta.Replayed, TicketState: meta.TicketState,
			}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.OwnerDeviceID, "node", req.NodeID, req.OwnerOpID, code)
		}
		if req.NodeID == "" {
			return deny(domain.CodeInvalidPayload)
		}
		if err := domain.ValidatePublicKeys(req.Ed25519Public, req.X25519Public); err != nil {
			code := domain.CodeInvalidKey
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			return deny(code)
		}
		if err := domain.VerifyNodeRegistration(ed25519.PublicKey(req.Ed25519Public), req.SpaceID, req.NodeID,
			req.Ed25519Public, req.X25519Public, req.Name, req.Nonce, req.NodeIssuedAt, req.NodeExpiresAt, req.NodeSignature); err != nil {
			code := domain.CodeInvalidSignature
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			return deny(code)
		}
		if derr := validWindow(now, req.NodeIssuedAt, req.NodeExpiresAt); derr != nil {
			return deny(derr.Code)
		}

		// Enrollment ticket path: binding checks and atomic consumption happen
		// in this same writer transaction as node creation/registration.
		var tr *ticketRow
		var ticketNode *ticketBootstrapNode
		ticketMode := req.TicketID != ""
		if ticketMode {
			var code string
			tr, ticketNode, code, txerr = s.validateTicketForRegistration(ctx, tx, now, req, space, actor)
			if txerr != nil {
				return false, nil, txerr
			}
			if code != "" {
				return deny(code)
			}
		}
		conflictCode := domain.CodeNodeKeyConflict
		if ticketMode {
			conflictCode = domain.CodeNodeKeyMismatch
		}
		regDigest := domain.SHA256(payload)

		// Replay before desktop handoff: same ticket/bootstrap returns the same
		// node and snapshot with replayed=true; it never creates a second node.
		if ticketMode && tr.State == "CONSUMED" {
			if ticketNode == nil {
				return deny(domain.CodeTicketReused)
			}
			fp := nodeKeyFingerprint(req.Ed25519Public, req.X25519Public)
			if req.NodeID != ticketNode.NodeID || fp != ticketNode.NodeKeyFingerprint {
				return deny(domain.CodeNodeKeyMismatch)
			}
			existing, err := loadNodeByID(ctx, tx, ticketNode.NodeID)
			if err != nil {
				return false, nil, err
			}
			if existing == nil {
				return deny(domain.CodeTicketReused)
			}
			if existing.Status == domain.StatusRevoked {
				return deny(domain.CodeNodeRevoked)
			}
			if !bytes.Equal(existing.Ed25519Public, req.Ed25519Public) || !bytes.Equal(existing.X25519Public, req.X25519Public) {
				return deny(domain.CodeNodeKeyMismatch)
			}
			snapRow, err := loadSnapshotBySeq(ctx, tx, existing.RegisteredDirectorySeq)
			if err != nil {
				return false, nil, err
			}
			if snapRow == nil {
				return false, nil, domain.Err(domain.CodeInternal)
			}
			if err := s.okAudit(ctx, tx, auditRecord{
				At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.OwnerDeviceID,
				Action: action, TargetKind: "node", TargetID: existing.NodeID,
				AuthVersion: existing.RegisteredAuthVersion, DirectorySeq: existing.RegisteredDirectorySeq,
				CorrelationID: req.OwnerOpID,
				Detail:        detailJSON(map[string]any{"status": domain.StatusActive, "replayed": true}),
			}); err != nil {
				return false, nil, err
			}
			meta := registerNodeMeta{
				NodeID: existing.NodeID, SpaceID: space.SpaceID,
				AuthVersion: existing.RegisteredAuthVersion, DirectorySeq: existing.RegisteredDirectorySeq,
				Replayed: true, TicketState: "CONSUMED",
			}
			resJSON, resDigest, err := encodeMeta(meta)
			if err != nil {
				return false, nil, err
			}
			if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OwnerOpID), digest, resDigest, resJSON, now); err != nil {
				return false, nil, err
			}
			result = &RegisterNodeResult{
				NodeID: existing.NodeID, SpaceID: space.SpaceID,
				AuthorityPublicKey: cloneBytes(space.AuthorityPublic), AuthorityFingerprint: space.AuthorityFingerprint,
				AuthVersion: existing.RegisteredAuthVersion, DirectorySeq: existing.RegisteredDirectorySeq,
				Snapshot: snapshotFromRow(snapRow), Replayed: true, TicketState: "CONSUMED",
			}
			return false, nil, nil
		}

		existing, err := loadNodeByID(ctx, tx, req.NodeID)
		if err != nil {
			return false, nil, err
		}
		if existing != nil {
			if existing.Status == domain.StatusRevoked {
				return deny(domain.CodeNodeRevoked)
			}
			if !bytes.Equal(existing.Ed25519Public, req.Ed25519Public) || !bytes.Equal(existing.X25519Public, req.X25519Public) {
				return deny(conflictCode)
			}
			if !bytes.Equal(existing.RegistrationDigest, regDigest) {
				return deny(domain.CodeConflict)
			}
			snapRow, err := loadSnapshotBySeq(ctx, tx, existing.RegisteredDirectorySeq)
			if err != nil {
				return false, nil, err
			}
			if snapRow == nil {
				return false, nil, domain.Err(domain.CodeInternal)
			}
			ticketState := ""
			if ticketMode {
				ticketState = "CONSUMED"
				if _, err := tx.ExecContext(ctx, `UPDATE enrollment_tickets SET state=?, used_at=?, updated_at=? WHERE ticket_id=? AND state=?`,
					"CONSUMED", now, now, tr.TicketID, "ISSUED"); err != nil {
					return false, nil, err
				}
				b := &ticketBootstrapNode{
					BootstrapID: tr.BootstrapID, SpaceID: space.SpaceID, TicketID: tr.TicketID,
					NodeID: existing.NodeID, NodeKeyFingerprint: nodeKeyFingerprint(req.Ed25519Public, req.X25519Public), CreatedAt: now,
				}
				if err := insertBootstrapNode(ctx, tx, b); err != nil {
					return false, nil, err
				}
			}
			if err := s.okAudit(ctx, tx, auditRecord{
				At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.OwnerDeviceID,
				Action: action, TargetKind: "node", TargetID: existing.NodeID,
				AuthVersion: existing.RegisteredAuthVersion, DirectorySeq: existing.RegisteredDirectorySeq,
				CorrelationID: req.OwnerOpID,
				Detail:        detailJSON(map[string]any{"status": domain.StatusActive, "duplicate": true}),
			}); err != nil {
				return false, nil, err
			}
			meta := registerNodeMeta{
				NodeID: existing.NodeID, SpaceID: space.SpaceID,
				AuthVersion: existing.RegisteredAuthVersion, DirectorySeq: existing.RegisteredDirectorySeq,
				TicketState: ticketState,
			}
			resJSON, resDigest, err := encodeMeta(meta)
			if err != nil {
				return false, nil, err
			}
			if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OwnerOpID), digest, resDigest, resJSON, now); err != nil {
				return false, nil, err
			}
			result = &RegisterNodeResult{
				NodeID: existing.NodeID, SpaceID: space.SpaceID,
				AuthorityPublicKey: cloneBytes(space.AuthorityPublic), AuthorityFingerprint: space.AuthorityFingerprint,
				AuthVersion: existing.RegisteredAuthVersion, DirectorySeq: existing.RegisteredDirectorySeq,
				Snapshot: snapshotFromRow(snapRow), TicketState: ticketState,
			}
			return false, nil, nil
		}
		keyMatches, err := findNodesByKeys(ctx, tx, req.Ed25519Public, req.X25519Public)
		if err != nil {
			return false, nil, err
		}
		for _, m := range keyMatches {
			if m.Status == domain.StatusRevoked {
				return deny(domain.CodeNodeRevoked)
			}
			return deny(conflictCode)
		}
		devMatches, err := findDevicesByAny(ctx, tx, req.NodeID, req.Ed25519Public, req.X25519Public)
		if err != nil {
			return false, nil, err
		}
		for _, m := range devMatches {
			if m.Status == domain.StatusRevoked {
				return deny(domain.CodeMembershipRevoked)
			}
			return deny(conflictCode)
		}
		newAuth := space.AuthVersion + 1
		newSeq := space.DirectorySeq + 1
		if _, err := tx.ExecContext(ctx, `INSERT INTO nodes(node_id, ed25519_public, x25519_public, name, status, revoked_at_version,
			registered_by_device_id, registration_digest, registered_auth_version, registered_directory_seq, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, req.NodeID, req.Ed25519Public, req.X25519Public, req.Name,
			domain.StatusActive, 0, req.OwnerDeviceID, regDigest, int64(newAuth), int64(newSeq), now, now); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spaces SET auth_version=?, directory_seq=?, updated_at=? WHERE id=1`,
			int64(newAuth), int64(newSeq), now); err != nil {
			return false, nil, err
		}
		space.AuthVersion = newAuth
		space.DirectorySeq = newSeq
		signed, err := s.signSnapshot(ctx, tx, space, newSeq, newAuth, now, "auth_change", req.OwnerOpID)
		if err != nil {
			return false, nil, err
		}
		ticketState := ""
		if ticketMode {
			res, err := tx.ExecContext(ctx, `UPDATE enrollment_tickets SET state=?, used_at=?, updated_at=? WHERE ticket_id=? AND state=?`,
				"CONSUMED", now, now, tr.TicketID, "ISSUED")
			if err != nil {
				return false, nil, err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return false, nil, domain.Err(domain.CodeTicketReused)
			}
			b := &ticketBootstrapNode{
				BootstrapID: tr.BootstrapID, SpaceID: space.SpaceID, TicketID: tr.TicketID,
				NodeID: req.NodeID, NodeKeyFingerprint: nodeKeyFingerprint(req.Ed25519Public, req.X25519Public), CreatedAt: now,
			}
			if err := insertBootstrapNode(ctx, tx, b); err != nil {
				return false, nil, err
			}
			ticketState = "CONSUMED"
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.OwnerDeviceID,
			Action: action, TargetKind: "node", TargetID: req.NodeID,
			AuthVersion: newAuth, DirectorySeq: newSeq, CorrelationID: req.OwnerOpID,
			Detail: detailJSON(map[string]any{"status": domain.StatusActive, "ticket_state": ticketState}),
		}); err != nil {
			return false, nil, err
		}
		meta := registerNodeMeta{NodeID: req.NodeID, SpaceID: space.SpaceID, AuthVersion: newAuth, DirectorySeq: newSeq, TicketState: ticketState}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OwnerOpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &RegisterNodeResult{
			NodeID: req.NodeID, SpaceID: space.SpaceID,
			AuthorityPublicKey: cloneBytes(space.AuthorityPublic), AuthorityFingerprint: space.AuthorityFingerprint,
			AuthVersion: newAuth, DirectorySeq: newSeq, Snapshot: signed, TicketState: ticketState,
		}
		return true, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) RevokeNode(ctx context.Context, req RevokeNodeRequest) (*RevokeNodeResult, error) {
	const action = "revoke_node"
	var result *RevokeNodeResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpRevokeNode, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetID: req.NodeID,
			Payload: domain.EncodeRevokeNodePayload(req.NodeID),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt, TargetKind: "node", TargetID: req.NodeID,
			Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			var meta revokeNodeMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &RevokeNodeResult{
				NodeID: meta.NodeID, Status: meta.Status,
				AuthVersion: meta.AuthVersion, DirectorySeq: meta.DirectorySeq,
			}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "node", req.NodeID, req.OpID, code)
		}
		node, err := loadNodeByID(ctx, tx, req.NodeID)
		if err != nil {
			return false, nil, err
		}
		if node == nil {
			return deny(domain.CodeNotFound)
		}
		if node.Status == domain.StatusRevoked {
			meta := revokeNodeMeta{
				NodeID: node.NodeID, Status: domain.StatusRevoked,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
			resJSON, resDigest, err := encodeMeta(meta)
			if err != nil {
				return false, nil, err
			}
			if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
				return false, nil, err
			}
			result = &RevokeNodeResult{
				NodeID: node.NodeID, Status: domain.StatusRevoked,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq,
			}
			return false, nil, nil
		}
		if node.Status != domain.StatusActive {
			return deny(domain.CodeMembershipNotActive)
		}
		newAuth := space.AuthVersion + 1
		newSeq := space.DirectorySeq + 1
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET status=?, revoked_at_version=?, updated_at=? WHERE node_id=?`,
			domain.StatusRevoked, int64(newAuth), now, node.NodeID); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spaces SET auth_version=?, directory_seq=?, updated_at=? WHERE id=1`,
			int64(newAuth), int64(newSeq), now); err != nil {
			return false, nil, err
		}
		space.AuthVersion = newAuth
		space.DirectorySeq = newSeq
		if _, err := s.signSnapshot(ctx, tx, space, newSeq, newAuth, now, "auth_change", req.OpID); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "node", TargetID: node.NodeID,
			AuthVersion: newAuth, DirectorySeq: newSeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"status": domain.StatusRevoked}),
		}); err != nil {
			return false, nil, err
		}
		meta := revokeNodeMeta{
			NodeID: node.NodeID, Status: domain.StatusRevoked,
			AuthVersion: newAuth, DirectorySeq: newSeq,
		}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &RevokeNodeResult{
			NodeID: node.NodeID, Status: domain.StatusRevoked,
			AuthVersion: newAuth, DirectorySeq: newSeq,
		}
		return true, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func insertBootstrapNode(ctx context.Context, q queryer, b *ticketBootstrapNode) error {
	_, err := q.ExecContext(ctx, `INSERT INTO enrollment_bootstrap_nodes(bootstrap_id, space_id, ticket_id, node_id, node_key_fingerprint, created_at)
		VALUES(?,?,?,?,?,?)`, b.BootstrapID, b.SpaceID, b.TicketID, b.NodeID, b.NodeKeyFingerprint, b.CreatedAt)
	return err
}
