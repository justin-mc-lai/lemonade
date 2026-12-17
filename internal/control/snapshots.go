package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func snapshotFromRow(r *snapshotRow) *domain.SignedSnapshot {
	return &domain.SignedSnapshot{
		Blob:         cloneBytes(r.Blob),
		Signature:    cloneBytes(r.Signature),
		Digest:       cloneBytes(r.Digest),
		DirectorySeq: r.DirectorySeq,
		AuthVersion:  r.AuthVersion,
		IssuedAt:     r.IssuedAt,
		ValidUntil:   r.ValidUntil,
		SpaceID:      r.SpaceID,
	}
}

func versionFromSnapshot(r *snapshotRow) domain.DirectoryVersion {
	return domain.DirectoryVersion{
		SpaceID:      r.SpaceID,
		DirectorySeq: r.DirectorySeq,
		AuthVersion:  r.AuthVersion,
		Digest:       cloneBytes(r.Digest),
		IssuedAt:     r.IssuedAt,
		ValidUntil:   r.ValidUntil,
	}
}

// signSnapshot builds the full directory from current tables, signs it with
// the Space authority key, persists it and writes its audit row. Callers must
// invoke it inside the same write transaction as the state change.
func (s *Service) signSnapshot(ctx context.Context, tx *sql.Tx, space *spaceRow, directorySeq, authVersion uint64, now int64, reason, correlationID string) (*domain.SignedSnapshot, error) {
	priv, err := authorityKey(ctx, s.keys)
	if err != nil {
		return nil, err
	}
	devices, err := listDevices(ctx, tx)
	if err != nil {
		return nil, err
	}
	nodes, err := listNodes(ctx, tx)
	if err != nil {
		return nil, err
	}
	validUntil := now + s.cfg.OfflineGrace.Milliseconds()
	snap := &domain.DirectorySnapshot{
		SpaceID:        space.SpaceID,
		DirectorySeq:   directorySeq,
		AuthVersion:    authVersion,
		IssuedAt:       now,
		ValidUntil:     validUntil,
		AuthorityKeyID: space.AuthorityKeyID,
		Devices:        make([]domain.DeviceEntry, 0, len(devices)),
		Nodes:          make([]domain.NodeEntry, 0, len(nodes)),
	}
	for _, d := range devices {
		snap.Devices = append(snap.Devices, domain.DeviceEntry{
			DeviceID:         d.DeviceID,
			Ed25519Public:    cloneBytes(d.Ed25519Public),
			X25519Public:     cloneBytes(d.X25519Public),
			Role:             d.Role,
			Status:           d.Status,
			NodeScope:        d.NodeScope,
			RevokedAtVersion: d.RevokedAtVersion,
		})
	}
	for _, n := range nodes {
		snap.Nodes = append(snap.Nodes, domain.NodeEntry{
			NodeID:           n.NodeID,
			Ed25519Public:    cloneBytes(n.Ed25519Public),
			X25519Public:     cloneBytes(n.X25519Public),
			Name:             n.Name,
			Status:           n.Status,
			RevokedAtVersion: n.RevokedAtVersion,
			Endpoints:        append([]domain.EndpointHint(nil), n.Endpoints...),
		})
	}
	blob, sig, digest, err := domain.SignDirectorySnapshot(priv, snap)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO directory_snapshots(directory_seq, space_id, auth_version, issued_at, valid_until, blob, signature, digest)
		VALUES(?,?,?,?,?,?,?,?)`, int64(directorySeq), space.SpaceID, int64(authVersion), now, validUntil, blob, sig, digest); err != nil {
		return nil, err
	}
	rec := auditRecord{
		At:            now,
		SpaceID:       space.SpaceID,
		ActorKind:     "authority",
		ActorID:       authorityKeyID,
		Action:        "directory_snapshot.issued",
		TargetKind:    "directory",
		TargetID:      space.SpaceID,
		Result:        "ok",
		AuthVersion:   authVersion,
		DirectorySeq:  directorySeq,
		CorrelationID: correlationID,
		Detail: detailJSON(map[string]any{
			"directory_seq": directorySeq,
			"auth_version":  authVersion,
			"issued_at":     now,
			"valid_until":   validUntil,
			"reason":        reason,
		}),
	}
	if err := insertAudit(ctx, tx, rec); err != nil {
		return nil, err
	}
	return &domain.SignedSnapshot{
		Blob:         blob,
		Signature:    sig,
		Digest:       digest,
		DirectorySeq: directorySeq,
		AuthVersion:  authVersion,
		IssuedAt:     now,
		ValidUntil:   validUntil,
		SpaceID:      space.SpaceID,
	}, nil
}

func readActorKind(req domain.ReadRequest) string {
	if req.SignerKind == domain.SignerKindDevice {
		return "device"
	}
	return "node"
}

// validateDirectoryRead checks a node- or device-signed directory read request
// against the current space, signer record and trusted clock. It returns a
// stable denial code (empty when allowed).
func validateDirectoryRead(ctx context.Context, tx *sql.Tx, space *spaceRow, req domain.ReadRequest, wantKind string, now int64) (string, error) {
	if space == nil {
		return domain.CodeSpaceNotInitialized, nil
	}
	if req.SpaceID != space.SpaceID || req.TargetService != domain.TargetServiceControl ||
		req.RequestKind != wantKind || req.SignerID == "" || req.RequestID == "" {
		return domain.CodeInvalidReadRequest, nil
	}
	switch req.SignerKind {
	case domain.SignerKindNode:
		node, err := loadNodeByID(ctx, tx, req.SignerID)
		if err != nil {
			return "", err
		}
		if node == nil {
			return domain.CodeMembershipNotActive, nil
		}
		if err := domain.VerifyReadRequest(ed25519.PublicKey(node.Ed25519Public), req); err != nil {
			code := domain.CodeInvalidReadRequest
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			return code, nil
		}
		if node.Status == domain.StatusRevoked {
			return domain.CodeNodeRevoked, nil
		}
		if node.Status != domain.StatusActive {
			return domain.CodeMembershipNotActive, nil
		}
	case domain.SignerKindDevice:
		if req.TargetID != space.SpaceID {
			return domain.CodeInvalidReadRequest, nil
		}
		device, err := loadDeviceByID(ctx, tx, req.SignerID)
		if err != nil {
			return "", err
		}
		if device == nil {
			return domain.CodeMembershipNotActive, nil
		}
		if err := domain.VerifyReadRequest(ed25519.PublicKey(device.Ed25519Public), req); err != nil {
			code := domain.CodeInvalidReadRequest
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			return code, nil
		}
		if device.Status == domain.StatusRevoked {
			return domain.CodeMembershipRevoked, nil
		}
		if device.Status != domain.StatusActive {
			return domain.CodeMembershipNotActive, nil
		}
		if !domain.ValidRole(device.Role) {
			return domain.CodeRoleDenied, nil
		}
	default:
		return domain.CodeInvalidReadRequest, nil
	}
	if now > req.ExpiresAt || now+maxClockSkewMs < req.IssuedAt {
		return domain.CodeReadExpired, nil
	}
	return "", nil
}

// verifyDirectoryRead validates a directory read request and records a denial
// audit row in the caller's transaction on failure.
func (s *Service) verifyDirectoryRead(ctx context.Context, tx *sql.Tx, req domain.ReadRequest, wantKind, action string, now int64) (*spaceRow, *domain.Error, error) {
	space, err := loadSpace(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	code, err := validateDirectoryRead(ctx, tx, space, req, wantKind, now)
	if err != nil {
		return nil, nil, err
	}
	if code != "" {
		spaceID := req.SpaceID
		var av, ds uint64
		if space != nil {
			spaceID = space.SpaceID
			av = space.AuthVersion
			ds = space.DirectorySeq
		}
		rec := auditRecord{
			At: now, SpaceID: spaceID, ActorKind: readActorKind(req), ActorID: req.SignerID,
			Action: action, TargetKind: "directory", TargetID: req.SpaceID,
			AuthVersion: av, DirectorySeq: ds, CorrelationID: req.RequestID,
		}
		_, derr, aerr := s.failAudit(ctx, tx, rec, code)
		return nil, derr, aerr
	}
	return space, nil, nil
}

func (s *Service) GetDirectorySnapshot(ctx context.Context, req domain.ReadRequest) (*domain.SignedSnapshot, error) {
	const action = "get_directory_snapshot"
	var out *domain.SignedSnapshot
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		space, derr, txerr := s.verifyDirectoryRead(ctx, tx, req, domain.RequestKindDirectorySnapshot, action, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		latest, err := loadLatestSnapshot(ctx, tx)
		if err != nil {
			return false, nil, err
		}
		if latest == nil {
			return false, nil, domain.Err(domain.CodeInternal)
		}
		if now+s.cfg.RenewalLead.Milliseconds() >= latest.ValidUntil {
			newSeq := latest.DirectorySeq + 1
			if _, err := tx.ExecContext(ctx, `UPDATE spaces SET directory_seq = ?, updated_at = ? WHERE id = 1`, int64(newSeq), now); err != nil {
				return false, nil, err
			}
			signed, err := s.signSnapshot(ctx, tx, space, newSeq, space.AuthVersion, now, "renewal", "")
			if err != nil {
				return false, nil, err
			}
			out = signed
			return true, nil, nil
		}
		out = snapshotFromRow(latest)
		return false, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) recordReadDenial(ctx context.Context, req domain.ReadRequest, action, code string) error {
	return s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		space, err := loadSpace(ctx, tx)
		if err != nil {
			return false, nil, err
		}
		spaceID := req.SpaceID
		var av, ds uint64
		if space != nil {
			spaceID = space.SpaceID
			av = space.AuthVersion
			ds = space.DirectorySeq
		}
		rec := auditRecord{
			At: now, SpaceID: spaceID, ActorKind: readActorKind(req), ActorID: req.SignerID,
			Action: action, TargetKind: "directory", TargetID: req.SpaceID,
			AuthVersion: av, DirectorySeq: ds, CorrelationID: req.RequestID,
		}
		_, derr, aerr := s.failAudit(ctx, tx, rec, code)
		return false, derr, aerr
	})
}

func (s *Service) watchWake(ctx context.Context, req domain.ReadRequest, action string, now int64) (domain.DirectoryVersion, *domain.Error, error) {
	var version domain.DirectoryVersion
	var denialCode string
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		space, err := loadSpace(ctx, tx)
		if err != nil {
			return err
		}
		denialCode, err = validateDirectoryRead(ctx, tx, space, req, domain.RequestKindWatchDirectory, now)
		if err != nil || denialCode != "" {
			return err
		}
		latest, err := loadLatestSnapshot(ctx, tx)
		if err != nil {
			return err
		}
		if latest == nil {
			return domain.Err(domain.CodeInternal)
		}
		version = versionFromSnapshot(latest)
		return nil
	})
	if err != nil {
		return domain.DirectoryVersion{}, nil, err
	}
	if denialCode != "" {
		if derr := s.recordReadDenial(ctx, req, action, denialCode); derr != nil {
			if de, ok := domain.AsError(derr); ok {
				return domain.DirectoryVersion{}, de, nil
			}
			return domain.DirectoryVersion{}, nil, derr
		}
		return domain.DirectoryVersion{}, domain.Err(denialCode), nil
	}
	return version, nil, nil
}

func (s *Service) WatchDirectoryVersion(ctx context.Context, req domain.ReadRequest, cb func(domain.DirectoryVersion) error) error {
	const action = "watch_directory_version"
	if cb == nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if ctx.Err() != nil {
		return nil
	}
	sig := s.watchSignal()
	var initial domain.DirectoryVersion
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		_, derr, txerr := s.verifyDirectoryRead(ctx, tx, req, domain.RequestKindWatchDirectory, action, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		latest, err := loadLatestSnapshot(ctx, tx)
		if err != nil {
			return false, nil, err
		}
		if latest == nil {
			return false, nil, domain.Err(domain.CodeInternal)
		}
		initial = versionFromSnapshot(latest)
		return false, nil, nil
	})
	if err != nil {
		return err
	}
	if err := cb(initial); err != nil {
		return err
	}
	lastSeq := initial.DirectorySeq
	lastDigest := cloneBytes(initial.Digest)
	for {
		now := domain.NowMillis(s.clock)
		if now > req.ExpiresAt || now+maxClockSkewMs < req.IssuedAt {
			if err := s.recordReadDenial(ctx, req, action, domain.CodeReadExpired); err != nil {
				if de, ok := domain.AsError(err); ok {
					return de
				}
				return domain.Err(domain.CodeInternal)
			}
			return domain.Err(domain.CodeReadExpired)
		}
		remaining := req.ExpiresAt - now
		if remaining < 1 {
			remaining = 1
		}
		timer := time.NewTimer(msDuration(remaining))
		select {
		case <-ctx.Done():
			stopTimer(timer)
			return nil
		case <-sig:
			stopTimer(timer)
			sig = s.watchSignal()
			v, derr, txerr := s.watchWake(ctx, req, action, domain.NowMillis(s.clock))
			if txerr != nil {
				return sanitizeError(txerr)
			}
			if derr != nil {
				return derr
			}
			if v.DirectorySeq != lastSeq || !bytes.Equal(v.Digest, lastDigest) {
				lastSeq = v.DirectorySeq
				lastDigest = cloneBytes(v.Digest)
				if err := cb(v); err != nil {
					return err
				}
			}
		case <-timer.C:
		}
	}
}

func msDuration(ms int64) time.Duration {
	const maxMs = int64(1<<62) / int64(time.Millisecond)
	if ms > maxMs {
		ms = maxMs
	}
	return time.Duration(ms) * time.Millisecond
}

func stopTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}
