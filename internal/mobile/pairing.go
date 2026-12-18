package mobile

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func decodeQRPayload(raw string) (QRPayload, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 8192 {
		return QRPayload{}, domain.Err(domain.CodeInvalidPayload)
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var q QRPayload
	if err := dec.Decode(&q); err != nil {
		return QRPayload{}, domain.Err(domain.CodeInvalidPayload)
	}
	if q.Version != 1 || q.SpaceID == "" || len(q.SpaceID) > 128 || q.InviteToken == "" ||
		len(q.InviteToken) > 512 || len(q.SpaceLabel) > 128 {
		return QRPayload{}, domain.Err(domain.CodeInvalidPayload)
	}
	if _, ok := parseHex32(q.AuthorityPublicKey); !ok {
		return QRPayload{}, domain.Err(domain.CodeInvalidPayload)
	}
	if _, err := domain.InviteTokenDigest(q.InviteToken); err != nil {
		return QRPayload{}, domain.Err(domain.CodeInviteUnavailable)
	}
	if len(q.QRHints) > 8 {
		return QRPayload{}, domain.Err(domain.CodeInvalidPayload)
	}
	for _, h := range q.QRHints {
		if h.NodeID == "" || len(h.NodeID) > 128 {
			return QRPayload{}, domain.Err(domain.CodeInvalidPayload)
		}
		if domain.ValidateEndpointHint(domain.EndpointHint{Kind: h.Kind, Address: h.Address}) != nil {
			return QRPayload{}, domain.Err(domain.CodeInvalidPayload)
		}
	}
	return q, nil
}

func claimOpKeyFor(token, deviceID string) (string, error) {
	digest, err := domain.InviteTokenDigest(token)
	if err != nil {
		return "", domain.Err(domain.CodeInviteUnavailable)
	}
	return "claim:" + hex.EncodeToString(digest[:8]) + ":" + deviceID, nil
}

func claimNonce(token, deviceID string) (string, error) {
	digest, err := domain.InviteTokenDigest(token)
	if err != nil {
		return "", domain.Err(domain.CodeInviteUnavailable)
	}
	h := append([]byte("lemonade.mobile.claim.v1\x00"), digest...)
	h = append(h, []byte(deviceID)...)
	return hex.EncodeToString(domain.SHA256(h)), nil
}

// Pairing returns the derived read-only pairing view.
func (s *Service) Pairing() MobilePairingView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pairingViewLocked()
}

// ScanPairing parses a one-time QR/invite payload and submits the signed claim.
// The invite token is kept only in memory while an offline write is paused.
func (s *Service) ScanPairing(ctx context.Context, raw string) (MobilePairingView, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, err := decodeQRPayload(raw)
	if err != nil {
		code := codeOf(err, domain.CodeInvalidPayload)
		s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "local_input", "denied", code, "")
		return s.pairingViewLocked(), errorViewFor(code, "")
	}
	if s.meta.SpaceID != "" && s.meta.SpaceID != q.SpaceID {
		s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "local_input", "denied", domain.CodeSpaceMismatch, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeSpaceMismatch, "")
	}
	if s.cfg.SpaceID != "" && s.cfg.SpaceID != q.SpaceID {
		s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "local_input", "denied", domain.CodeSpaceMismatch, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeSpaceMismatch, "")
	}
	if s.meta.AuthorityPublicKey != "" && !strings.EqualFold(s.meta.AuthorityPublicKey, q.AuthorityPublicKey) {
		s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "local_input", "denied", domain.CodeKeyMismatch, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeKeyMismatch, "")
	}
	if len(s.cfg.AuthorityPublicKey) == 32 {
		expected := hex.EncodeToString(s.cfg.AuthorityPublicKey)
		if !strings.EqualFold(expected, q.AuthorityPublicKey) {
			s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "local_input", "denied", domain.CodeKeyMismatch, "")
			return s.pairingViewLocked(), errorViewFor(domain.CodeKeyMismatch, "")
		}
	}
	if s.meta.SpaceID != "" && s.proj.Member != nil && s.proj.Member.MemberState == domain.StatusActive {
		if s.gate != nil && !s.gate.AllowGlobalWrite() {
			s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "offline_gate", "paused", domain.CodeOfflineWritePaused, "")
			return s.pairingViewLocked(), errorViewFor(domain.CodeOfflineWritePaused, "")
		}
		s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "local_input", "denied", domain.CodeInvalidState, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeInvalidState, "")
	}
	auth, _ := parseHex32(q.AuthorityPublicKey)
	if s.gate == nil {
		gate, gerr := client.NewControlGate(s.control, s.identity, q.SpaceID, auth, s.cfg.OfflineGrace, localspace.VersionState{})
		if gerr != nil {
			return s.pairingViewLocked(), errorViewFor(domain.CodeInvalidPayload, "")
		}
		s.gate = gate
		s.control.SetGate(gate)
	} else if s.meta.SpaceID == "" {
		// Replace a transient gate left by a previous failed scan only when no
		// offline claim is waiting.
		if len(s.pending) == 0 {
			gate, gerr := client.NewControlGate(s.control, s.identity, q.SpaceID, auth, s.cfg.OfflineGrace, localspace.VersionState{})
			if gerr != nil {
				return s.pairingViewLocked(), errorViewFor(domain.CodeInvalidPayload, "")
			}
			s.gate = gate
			s.control.SetGate(gate)
		}
	}
	opKey, err := claimOpKeyFor(q.InviteToken, s.identity.ID)
	if err != nil {
		return s.pairingViewLocked(), errorViewFor(domain.CodeInviteUnavailable, "")
	}
	nonce, err := claimNonce(q.InviteToken, s.identity.ID)
	if err != nil {
		return s.pairingViewLocked(), errorViewFor(domain.CodeInviteUnavailable, "")
	}
	now := s.nowMillis()
	req, err := s.identity.SignedClaimRequest(q.InviteToken, nonce, now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return s.pairingViewLocked(), errorViewFor(domain.CodeInvalidPayload, "")
	}
	pc := pendingClaim{
		OpKey: opKey, Token: q.InviteToken, SpaceID: q.SpaceID, SpaceLabel: q.SpaceLabel,
		AuthorityPublicKey: q.AuthorityPublicKey, RelayURL: q.RelayURL,
	}
	for _, h := range q.QRHints {
		pc.QRHints = append(pc.QRHints, client.QRHint{NodeID: h.NodeID, Kind: h.Kind, Address: h.Address})
	}
	if s.gate != nil && !s.gate.AllowGlobalWrite() {
		s.pending[opKey] = pc
		if err := s.db.savePendingClaims(ctx, s.pending); err != nil {
			delete(s.pending, opKey)
			s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "local_store", "denied", domain.CodeInternal, "")
			return s.pairingViewLocked(), errorViewFor(domain.CodeInternal, "")
		}
		_, _, _ = s.gate.Submit(localspace.PendingOp{OpKey: opKey, Operation: localspace.OpPairDevice})
		s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "offline_gate", "paused", domain.CodeOfflineWritePaused, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeOfflineWritePaused, "")
	}
	s.pending[opKey] = pc
	if err := s.db.savePendingClaims(ctx, s.pending); err != nil {
		delete(s.pending, opKey)
		s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "local_store", "denied", domain.CodeInternal, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeInternal, "")
	}
	resp, err := s.control.ClaimInvite(ctx, req)
	if err != nil {
		code := codeOf(err, domain.CodeInvalidPayload)
		if code == domain.CodeControlPlaneOffline || isControlUnreachableErr(err) {
			if s.gate != nil {
				_ = s.gate.Offline(localspace.PendingOp{OpKey: opKey, Operation: localspace.OpPairDevice})
			}
			s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "offline_gate", "paused", domain.CodeOfflineWritePaused, "")
			return s.pairingViewLocked(), errorViewFor(domain.CodeOfflineWritePaused, "")
		}
		delete(s.pending, opKey)
		_ = s.db.savePendingClaims(ctx, s.pending)
		if s.meta.SpaceID == "" {
			s.control.SetGate(nil)
			s.gate = nil
		}
		s.audit(ctx, s.identity.ID, "pairing_scan", "invite", "", "control_claim", "denied", code, "")
		return s.pairingViewLocked(), errorViewFor(code, "")
	}
	delete(s.pending, opKey)
	_ = s.db.savePendingClaims(ctx, s.pending)
	if err := s.applyClaimSuccessLocked(ctx, pc, resp, "control_claim"); err != nil {
		return s.pairingViewLocked(), errorViewFor(domain.CodeInternal, "")
	}
	return s.pairingViewLocked(), nil
}

func (s *Service) applyClaimSuccessLocked(ctx context.Context, pc pendingClaim, resp *lemonadev1.ClaimInviteResponse, basis string) error {
	updated := s.meta
	updated.SpaceID = pc.SpaceID
	updated.AuthorityPublicKey = strings.ToLower(pc.AuthorityPublicKey)
	if pc.SpaceLabel != "" {
		updated.SpaceLabel = pc.SpaceLabel
	}
	if pc.RelayURL != "" {
		updated.RelayURL = pc.RelayURL
	}
	if len(pc.QRHints) > 0 {
		updated.QRHints = append([]client.QRHint(nil), pc.QRHints...)
	}
	updated.InviteID = resp.GetInviteId()
	updated.ClaimID = resp.GetClaimId()
	updated.PendingDeviceID = s.identity.ID
	updated.InviteState = domain.InviteClaimed
	updated.ClaimState = resp.GetStatus()
	updated.ExpiresAt = resp.GetExpiresAt()
	updated.MemberState = "pending"
	metaData, err := json.Marshal(updated)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	err = s.db.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if err := setMetaTx(ctx, tx, metaPairingKey, metaData); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, s.identity.ID, "pairing_claimed", "invite", updated.InviteID, basis, "success", "", updated.ClaimID)
	})
	if err != nil {
		return err
	}
	wasPaired := s.meta.SpaceID != ""
	s.meta = updated
	if !wasPaired || s.conn == nil {
		if err := s.setupRuntimeLocked(); err != nil {
			return err
		}
	}
	return nil
}

// ConfirmPairing confirms a pending claim as the active owner of the same Space.
func (s *Service) ConfirmPairing(ctx context.Context, claimID string) (MobilePairingView, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	claimID = strings.TrimSpace(claimID)
	if claimID == "" || len(claimID) > 128 {
		return s.pairingViewLocked(), errorViewFor(domain.CodeInvalidPayload, "")
	}
	if s.meta.SpaceID == "" || s.gate == nil {
		s.audit(ctx, s.identity.ID, "pairing_confirm", "claim", claimID, "local_owner_check", "denied", domain.CodeMembershipNotActive, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeMembershipNotActive, "")
	}
	if !s.gate.AllowGlobalWrite() {
		s.audit(ctx, s.identity.ID, "pairing_confirm", "claim", claimID, "offline_gate", "paused", domain.CodeOfflineWritePaused, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeOfflineWritePaused, "")
	}
	if s.proj.Member == nil || s.proj.Member.SpaceID != s.meta.SpaceID || s.proj.Member.MemberState != domain.StatusActive {
		s.audit(ctx, s.identity.ID, "pairing_confirm", "claim", claimID, "local_owner_check", "denied", domain.CodeMembershipNotActive, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeMembershipNotActive, "")
	}
	if s.proj.Member.Role != string(domain.RoleOwner) {
		s.audit(ctx, s.identity.ID, "pairing_confirm", "claim", claimID, "local_owner_check", "denied", domain.CodeRoleDenied, "")
		return s.pairingViewLocked(), errorViewFor(domain.CodeRoleDenied, "")
	}
	opID := "mob_approve_" + shortHash(s.meta.SpaceID+"|"+claimID+"|"+s.identity.ID)
	now := s.nowMillis()
	req, err := s.identity.SignedApproveInviteClaimRequest(s.meta.SpaceID, opID, claimID, now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return s.pairingViewLocked(), errorViewFor(domain.CodeInvalidPayload, "")
	}
	_, err = s.control.ApproveInviteClaim(ctx, req)
	if err != nil {
		code := codeOf(err, domain.CodeInvalidPayload)
		if code == domain.CodeControlPlaneOffline || isControlUnreachableErr(err) {
			code = domain.CodeOfflineWritePaused
		}
		s.audit(ctx, s.identity.ID, "pairing_confirm", "claim", claimID, "control_approve_claim", "denied", code, "")
		return s.pairingViewLocked(), errorViewFor(code, "")
	}
	s.audit(ctx, s.identity.ID, "pairing_confirm", "claim", claimID, "control_approve_claim", "success", "", "")
	return s.pairingViewLocked(), nil
}

func (s *Service) replayClaimLocked(ctx context.Context, pc pendingClaim, basis string) (*lemonadev1.ClaimInviteResponse, error) {
	nonce, err := claimNonce(pc.Token, s.identity.ID)
	if err != nil {
		return nil, err
	}
	now := s.nowMillis()
	req, err := s.identity.SignedClaimRequest(pc.Token, nonce, now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		return nil, err
	}
	var resp *lemonadev1.ClaimInviteResponse
	if s.gate != nil && s.gate.AllowGlobalWrite() {
		resp, err = s.control.ClaimInvite(ctx, req)
	} else {
		rawRes, rerr := s.control.Raw().ClaimInvite(ctx, connect.NewRequest(req))
		if rerr != nil {
			err = rerr
		} else {
			resp = rawRes.Msg
		}
	}
	if err != nil {
		code := codeOf(err, domain.CodeInternal)
		s.audit(ctx, s.identity.ID, "pairing_replayed", "invite", pc.SpaceID, basis, "denied", code, pc.OpKey)
		return nil, err
	}
	if err := s.applyClaimSuccessLocked(ctx, pc, resp, basis); err != nil {
		return nil, err
	}
	s.audit(ctx, s.identity.ID, "pairing_replayed", "invite", s.meta.InviteID, basis, "success", "", pc.OpKey)
	delete(s.pending, pc.OpKey)
	_ = s.db.savePendingClaims(ctx, s.pending)
	return resp, nil
}

func (s *Service) applyPendingMetaLocked(pc pendingClaim) {
	updated := s.meta
	if updated.SpaceID == "" {
		updated.SpaceID = pc.SpaceID
	}
	if updated.AuthorityPublicKey == "" {
		updated.AuthorityPublicKey = strings.ToLower(pc.AuthorityPublicKey)
	}
	if updated.SpaceLabel == "" && pc.SpaceLabel != "" {
		updated.SpaceLabel = pc.SpaceLabel
	}
	if updated.RelayURL == "" && pc.RelayURL != "" {
		updated.RelayURL = pc.RelayURL
	}
	if len(updated.QRHints) == 0 && len(pc.QRHints) > 0 {
		updated.QRHints = append([]client.QRHint(nil), pc.QRHints...)
	}
	s.meta = updated
	if data, err := json.Marshal(updated); err == nil {
		_ = s.db.setMeta(context.Background(), metaPairingKey, data)
	}
}

func (s *Service) seedPendingMetaLocked() {
	if s.meta.SpaceID != "" || len(s.pending) == 0 {
		return
	}
	keys := make([]string, 0, len(s.pending))
	for key := range s.pending {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	s.applyPendingMetaLocked(s.pending[keys[0]])
}

func (s *Service) replayAllPendingLocked(ctx context.Context) int {
	replayed := 0
	s.seedPendingMetaLocked()
	keys := make([]string, 0, len(s.pending))
	for key := range s.pending {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	changed := false
	for _, key := range keys {
		pc, ok := s.pending[key]
		if !ok {
			continue
		}
		_, err := s.replayClaimLocked(ctx, pc, "idempotent_replay")
		if err == nil {
			replayed++
			delete(s.pending, key)
			changed = true
			continue
		}
		code := codeOf(err, domain.CodeInternal)
		if code == domain.CodeControlPlaneOffline || isControlUnreachableErr(err) || code == domain.CodeInternal {
			// Control dropped again mid-replay. Keep the pending claim and its
			// idempotency key for the next reconnect.
			continue
		}
		delete(s.pending, key)
		changed = true
	}
	if changed {
		_ = s.db.savePendingClaims(ctx, s.pending)
	}
	return replayed
}

func pendingReconnectResult(replayed int) map[string]any {
	return map[string]any{
		"state": "confirming_owner", "replayed": replayed, "directory_verified": false,
		"pending_claim": true, "next_action": guidanceFor(domain.CodeMembershipNotActive).NextAction,
	}
}

func (s *Service) markConfirmingOwnerLocked(ctx context.Context) {
	s.proj.SpaceID = s.meta.SpaceID
	s.proj.SpaceLabel = s.meta.SpaceLabel
	s.proj.Member = nil
	s.proj.Nodes = []MobileNodeSummary{}
	s.proj.Tickets = []MobileTicketSummary{}
	s.proj.PairingState = "confirming_owner"
	s.proj.ErrorCode = ""
	s.proj.ControlPlaneStatus = s.controlStatusLocked()
	s.proj.NextAction = ptrAction(guidanceFor(domain.CodeMembershipNotActive).NextAction)
	s.saveProjectionLocked(ctx, s.proj)
}

// Reconnect verifies the signed directory and monotone versions, then replays
// paused operations by idempotency key. An unpaired pending claim cannot read
// the directory yet, so it is replayed idempotently and remains waiting for
// the active owner's confirmation. Verification also runs when the gate is
// already online so a stale or regressed directory cannot pass silently.
func (s *Service) Reconnect(ctx context.Context) (map[string]any, *ErrorView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gate == nil {
		return map[string]any{"state": "unpaired", "replayed": 0}, nil
	}
	if s.gate.State().State == localspace.ControlOnline {
		s.seedPendingMetaLocked()
		replayed := s.replayAllPendingLocked(ctx)
		if s.conn == nil && s.meta.SpaceID != "" {
			if err := s.setupRuntimeLocked(); err != nil {
				return nil, errorViewFor(codeOf(err, domain.CodeAuthorizationUnavailable), "")
			}
		}
		if s.meta.SpaceID == "" || s.conn == nil {
			if len(s.pending) > 0 {
				return nil, errorViewFor(domain.CodeOfflineWritePaused, "")
			}
			return map[string]any{"state": "unpaired", "replayed": replayed}, nil
		}
		if _, ev := s.refreshProjectionLocked(ctx); ev != nil {
			return nil, ev
		}
		if s.gate.State().State != localspace.ControlOnline {
			if len(s.pending) > 0 {
				return nil, errorViewFor(domain.CodeOfflineWritePaused, "")
			}
			if s.proj.PairingState == "confirming_owner" {
				return pendingReconnectResult(replayed), nil
			}
			return nil, errorViewFor(domain.CodeOfflineWritePaused, "")
		}
		switch s.proj.PairingState {
		case "confirming_owner":
			return pendingReconnectResult(replayed), nil
		case "revoked":
			code := s.proj.ErrorCode
			if code == "" {
				code = domain.CodeMembershipRevoked
			}
			return nil, errorViewFor(code, "")
		case "active":
			if s.proj.ControlPlaneStatus != string(localspace.ControlOnline) {
				return nil, errorViewFor(domain.CodeOfflineWritePaused, "")
			}
			s.audit(ctx, s.identity.ID, "reconnect", "space", s.meta.SpaceID, "signed_directory", "success", "", "")
			return map[string]any{
				"state": "online", "directory_seq": s.proj.DirectorySeq,
				"auth_version": s.proj.AuthVersion, "replayed": replayed,
			}, nil
		default:
			if len(s.pending) > 0 {
				return nil, errorViewFor(domain.CodeOfflineWritePaused, "")
			}
			return map[string]any{"state": "unpaired", "replayed": replayed}, nil
		}
	}
	res, err := s.gate.Reconnect(ctx)
	if err == nil {
		// A pending claim may have been accepted before the mobile learned its
		// Space metadata (offline scan replay). Seed metadata from the pending
		// claim so runtime setup can construct the directory cache.
		s.seedPendingMetaLocked()
		replayed := s.replayAllPendingLocked(ctx)
		if s.conn == nil && s.meta.SpaceID != "" {
			if serr := s.setupRuntimeLocked(); serr != nil {
				return nil, errorViewFor(codeOf(serr, domain.CodeAuthorizationUnavailable), "")
			}
		}
		if s.meta.SpaceID != "" && s.conn != nil {
			if _, ev := s.refreshProjectionLocked(ctx); ev != nil {
				return nil, ev
			}
		} else if res.DirectorySeq > s.proj.DirectorySeq || res.AuthVersion > s.proj.AuthVersion {
			s.proj.DirectorySeq = res.DirectorySeq
			s.proj.AuthVersion = res.AuthVersion
		}
		s.audit(ctx, s.identity.ID, "reconnect", "space", s.meta.SpaceID, "signed_directory", "success", "", "")
		if s.proj.PairingState == "confirming_owner" {
			out := pendingReconnectResult(replayed)
			out["directory_seq"] = res.DirectorySeq
			out["auth_version"] = res.AuthVersion
			out["applied"] = len(res.Applied)
			out["replayed_keys"] = res.Replayed
			out["directory_verified"] = true
			return out, nil
		}
		return map[string]any{
			"state": "online", "directory_seq": res.DirectorySeq, "auth_version": res.AuthVersion,
			"replayed": replayed, "applied": len(res.Applied), "replayed_keys": res.Replayed,
		}, nil
	}
	code := codeOf(err, domain.CodeInternal)
	if code == domain.CodeMembershipNotActive || code == domain.CodeMembershipRevoked || code == domain.CodeRoleDenied {
		// Unpaired/pending device: replay paused claims directly; the gate stays
		// offline until a verified directory snapshot is available.
		if len(s.pending) > 0 {
			replayed := s.replayAllPendingLocked(ctx)
			if replayed > 0 || len(s.pending) > 0 {
				s.audit(ctx, s.identity.ID, "reconnect", "space", s.meta.SpaceID, "pending_claim_replay", "partial", "", "")
				return pendingReconnectResult(replayed), nil
			}
		}
		if s.hasPendingClaimLocked() {
			s.markConfirmingOwnerLocked(ctx)
			s.audit(ctx, s.identity.ID, "reconnect", "space", s.meta.SpaceID, "pending_claim_replay", "partial", "", "")
			return pendingReconnectResult(0), nil
		}
		s.audit(ctx, s.identity.ID, "reconnect", "space", s.meta.SpaceID, "signed_directory", "denied", code, "")
		return nil, errorViewFor(code, "")
	}
	if code == domain.CodeStaleEpoch || code == domain.CodeCredentialExpired || code == domain.CodeInvalidSignature || code == domain.CodeSpaceMismatch || code == domain.CodeKeyMismatch {
		s.audit(ctx, s.identity.ID, "reconnect", "space", s.meta.SpaceID, "signed_directory", "denied", code, "")
		return nil, errorViewFor(code, "")
	}
	s.audit(ctx, s.identity.ID, "reconnect", "space", s.meta.SpaceID, "signed_directory", "denied", code, "")
	return nil, errorViewFor(code, "")
}
