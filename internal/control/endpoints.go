package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	OpUpdateNodeEndpoints = "update_node_endpoints"
	nodeEndpointOpScope   = "node_endpoint_op"
	endpointUpdateMaxTTL  = int64(10 * time.Minute / time.Millisecond)
)

type UpdateNodeEndpointsRequest struct {
	SpaceID   string
	NodeID    string
	OpID      string
	Endpoints []domain.EndpointHint
	Nonce     string
	IssuedAt  int64
	ExpiresAt int64
	Signature []byte
}

type UpdateNodeEndpointsResult struct {
	NodeID              string
	SpaceID             string
	AuthVersion         uint64
	DirectorySeq        uint64
	AppliedDirectorySeq uint64
	Replayed            bool
	Snapshot            *domain.SignedSnapshot
}

type endpointUpdateMeta struct {
	AppliedDirectorySeq uint64 `json:"applied_directory_seq"`
}

func nodeEndpointKey(spaceID, nodeID, opID string) string {
	return spaceID + "|" + nodeID + "|" + opID
}

func (s *Service) UpdateNodeEndpoints(ctx context.Context, req UpdateNodeEndpointsRequest) (*UpdateNodeEndpointsResult, error) {
	const action = "update_node_endpoints"
	var result *UpdateNodeEndpointsResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		space, err := loadSpace(ctx, tx)
		if err != nil {
			return false, nil, err
		}
		deny := func(code string) (bool, *domain.Error, error) {
			spaceID := req.SpaceID
			var av, ds uint64
			if space != nil {
				spaceID = space.SpaceID
				av = space.AuthVersion
				ds = space.DirectorySeq
			}
			rec := auditRecord{
				At: now, SpaceID: spaceID, ActorKind: "node", ActorID: req.NodeID,
				Action: action, TargetKind: "node", TargetID: req.NodeID,
				AuthVersion: av, DirectorySeq: ds, CorrelationID: req.OpID,
			}
			_, derr, aerr := s.failAudit(ctx, tx, rec, code)
			return false, derr, aerr
		}
		if space == nil {
			return deny(domain.CodeSpaceNotInitialized)
		}
		update := domain.NodeEndpointUpdate{
			SchemaVersion: 1,
			SpaceID:       req.SpaceID,
			NodeID:        req.NodeID,
			OpID:          req.OpID,
			Endpoints:     req.Endpoints,
			Nonce:         req.Nonce,
			IssuedAt:      req.IssuedAt,
			ExpiresAt:     req.ExpiresAt,
			Signature:     req.Signature,
		}
		if _, err := domain.NodeEndpointUpdateSignedBytes(update); err != nil {
			return deny(domain.CodeInvalidPayload)
		}
		if req.SpaceID != space.SpaceID {
			return deny(domain.CodeInvalidPayload)
		}
		node, err := loadNodeByID(ctx, tx, req.NodeID)
		if err != nil {
			return false, nil, err
		}
		if node == nil {
			return deny(domain.CodeNotFound)
		}
		if node.Status == domain.StatusRevoked {
			return deny(domain.CodeNodeRevoked)
		}
		if node.Status != domain.StatusActive {
			return deny(domain.CodeMembershipNotActive)
		}
		if err := domain.VerifyNodeEndpointUpdate(ed25519.PublicKey(node.Ed25519Public), update); err != nil {
			return deny(domain.CodeInvalidSignature)
		}
		digest, err := domain.NodeEndpointUpdateDigest(update)
		if err != nil {
			return deny(domain.CodeInvalidPayload)
		}
		key := nodeEndpointKey(space.SpaceID, req.NodeID, req.OpID)
		idem, err := loadIdem(ctx, tx, nodeEndpointOpScope, key)
		if err != nil {
			return false, nil, err
		}
		if idem != nil {
			if !bytes.Equal(idem.RequestDigest, digest) {
				return deny(domain.CodeIdempotencyConflict)
			}
			var meta endpointUpdateMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			latest, err := loadLatestSnapshot(ctx, tx)
			if err != nil {
				return false, nil, err
			}
			if latest == nil {
				return false, nil, domain.Err(domain.CodeInternal)
			}
			result = &UpdateNodeEndpointsResult{
				NodeID: req.NodeID, SpaceID: space.SpaceID,
				AuthVersion: space.AuthVersion, DirectorySeq: latest.DirectorySeq,
				AppliedDirectorySeq: meta.AppliedDirectorySeq, Replayed: true,
				Snapshot: snapshotFromRow(latest),
			}
			return false, nil, nil
		}
		if req.IssuedAt < now-maxClockSkewMs || req.IssuedAt > now+maxClockSkewMs ||
			req.ExpiresAt <= now || req.ExpiresAt > req.IssuedAt+endpointUpdateMaxTTL {
			return deny(domain.CodeRequestExpired)
		}
		endpoints := domain.SortEndpointHints(req.Endpoints)
		endpointsJSON, err := encodeEndpointsJSON(endpoints)
		if err != nil {
			return false, nil, err
		}
		newSeq := space.DirectorySeq + 1
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET endpoints_json=?, updated_at=? WHERE node_id=? AND status=?`,
			endpointsJSON, now, req.NodeID, domain.StatusActive); err != nil {
			return false, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spaces SET directory_seq=?, updated_at=? WHERE id=1`,
			int64(newSeq), now); err != nil {
			return false, nil, err
		}
		space.DirectorySeq = newSeq
		signed, err := s.signSnapshot(ctx, tx, space, newSeq, space.AuthVersion, now, "endpoint_update", req.OpID)
		if err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "node", ActorID: req.NodeID,
			Action: action, TargetKind: "node", TargetID: req.NodeID,
			AuthVersion: space.AuthVersion, DirectorySeq: newSeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"endpoints_count": len(endpoints)}),
		}); err != nil {
			return false, nil, err
		}
		meta := endpointUpdateMeta{AppliedDirectorySeq: newSeq}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, nodeEndpointOpScope, key, digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &UpdateNodeEndpointsResult{
			NodeID: req.NodeID, SpaceID: space.SpaceID,
			AuthVersion: space.AuthVersion, DirectorySeq: newSeq,
			AppliedDirectorySeq: newSeq, Replayed: false, Snapshot: signed,
		}
		return true, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
