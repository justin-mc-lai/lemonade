package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type SuperBotReadRequest struct {
	Request domain.ReadRequest
}

type superbotReadActor struct {
	signerKind string
	signerID   string
	nodeID     string
	scope      domain.NodeScope
	scopeAll   bool
}

func (a superbotReadActor) visible(rec *superbotGoalRecord) bool {
	if rec == nil {
		return false
	}
	nodes := rec.Goal.ResolvedAllowedNodes
	if len(nodes) == 0 {
		nodes = rec.Goal.Request.AllowedNodes
	}
	if a.signerKind == domain.SignerKindNode {
		for _, n := range nodes {
			if n == a.nodeID {
				return true
			}
		}
		return false
	}
	if a.scopeAll {
		return true
	}
	for _, n := range nodes {
		if domain.ScopeAllows(a.scope, n) {
			return true
		}
	}
	return false
}

func (s *Service) ReadSuperBot(ctx context.Context, req SuperBotReadRequest) ([]byte, error) {
	rr := req.Request
	if rr.TargetService != domain.TargetServiceControl {
		return nil, domain.Err(domain.CodeInvalidReadRequest)
	}
	switch rr.RequestKind {
	case superbot.ReadKindGoal, superbot.ReadKindList:
	default:
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	now := domain.NowMillis(s.clock)
	if derr := validWindow(now, rr.IssuedAt, rr.ExpiresAt); derr != nil {
		_ = s.recordSuperbotReadDenial(ctx, rr, derr.Code)
		return nil, derr
	}
	var out []byte
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		space, err := loadSpace(ctx, tx)
		if err != nil || space == nil {
			return domain.Err(domain.CodeSpaceNotInitialized)
		}
		if rr.SpaceID != space.SpaceID {
			return domain.Err(domain.CodeSpaceMismatch)
		}
		latest, err := loadLatestSnapshot(ctx, tx)
		if err != nil {
			return err
		}
		if latest == nil {
			return domain.Err(domain.CodeAuthorizationUnavailable)
		}
		if now > latest.ValidUntil || now < latest.IssuedAt {
			return domain.Err(domain.CodeCredentialExpired)
		}
		actor := superbotReadActor{signerKind: rr.SignerKind, signerID: rr.SignerID}
		switch rr.SignerKind {
		case domain.SignerKindDevice:
			dev, err := loadDeviceByID(ctx, tx, rr.SignerID)
			if err != nil {
				return err
			}
			if dev == nil {
				return domain.Err(domain.CodeMembershipNotActive)
			}
			if err := domain.VerifyReadRequest(ed25519.PublicKey(dev.Ed25519Public), rr); err != nil {
				return domain.Err(domain.CodeInvalidSignature)
			}
			if dev.Status == domain.StatusRevoked || (dev.RevokedAtVersion > 0 && latest.AuthVersion >= dev.RevokedAtVersion) {
				return domain.Err(domain.CodeMembershipRevoked)
			}
			if dev.Status != domain.StatusActive {
				return domain.Err(domain.CodeMembershipNotActive)
			}
			if !domain.ValidRole(dev.Role) {
				return domain.Err(domain.CodeRoleDenied)
			}
			actor.scope = domain.NormalizeScope(dev.NodeScope)
			actor.scopeAll = actor.scope.All
		case domain.SignerKindNode:
			pub, err := loadNodePublic(ctx, tx, rr.SignerID)
			if err != nil {
				return err
			}
			if pub == nil {
				return domain.Err(domain.CodeNodeRevoked)
			}
			if err := domain.VerifyReadRequest(ed25519.PublicKey(pub), rr); err != nil {
				return domain.Err(domain.CodeInvalidSignature)
			}
			node, err := loadNodeByID(ctx, tx, rr.SignerID)
			if err != nil {
				return err
			}
			if node == nil || node.Status != domain.StatusActive {
				return domain.Err(domain.CodeNodeRevoked)
			}
			actor.nodeID = node.NodeID
		default:
			return domain.Err(domain.CodeInvalidReadRequest)
		}
		out, err = s.buildSuperbotView(ctx, tx, rr, space.SpaceID, actor)
		return err
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok && de.Code != domain.CodeInternal {
			_ = s.recordSuperbotReadDenial(ctx, rr, de.Code)
		}
		return nil, err
	}
	return out, nil
}

func (s *Service) recordSuperbotReadDenial(ctx context.Context, rr domain.ReadRequest, code string) error {
	return s.runOp(ctx, "read_superbot", func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		space, err := loadSpace(ctx, tx)
		if err != nil {
			return false, nil, err
		}
		spaceID := rr.SpaceID
		var av, ds uint64
		if space != nil {
			spaceID = space.SpaceID
			av = space.AuthVersion
			ds = space.DirectorySeq
		}
		rec := auditRecord{
			At: now, SpaceID: spaceID, ActorKind: readActorKind(rr), ActorID: rr.SignerID,
			Action: "read_superbot", TargetKind: "superbot_goal", TargetID: rr.TargetID,
			AuthVersion: av, DirectorySeq: ds, CorrelationID: rr.RequestID,
		}
		_, derr, aerr := s.failAudit(ctx, tx, rec, code)
		return false, derr, aerr
	})
}

func (s *Service) buildSuperbotView(ctx context.Context, tx *sql.Tx, rr domain.ReadRequest, spaceID string, actor superbotReadActor) ([]byte, error) {
	switch rr.RequestKind {
	case superbot.ReadKindList:
		if rr.TargetID != "" && rr.TargetID != spaceID {
			return nil, domain.Err(domain.CodeSpaceMismatch)
		}
		rows, err := tx.QueryContext(ctx, `SELECT goal_id FROM superbot_goals WHERE space_id=? ORDER BY created_at, goal_id`, spaceID)
		if err != nil {
			return nil, err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		views := make([]superbot.GoalView, 0)
		for _, id := range ids {
			rec, err := loadGoalTX(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if !actor.visible(rec) {
				continue
			}
			msgs, err := loadMessagesTX(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			views = append(views, sanitizeSuperbotGoalView(superbot.ViewFor(rec.Goal, msgs)))
		}
		return json.Marshal(map[string]any{"goals": views, "dictionary": superbot.Dictionary()})
	case superbot.ReadKindGoal:
		if rr.TargetID == "" {
			return nil, domain.Err(domain.CodeNotFound)
		}
		rec, err := loadGoalTX(ctx, tx, rr.TargetID)
		if err != nil {
			return nil, err
		}
		if rec == nil {
			return nil, domain.Err(domain.CodeNotFound)
		}
		if !actor.visible(rec) {
			return nil, domain.Err(domain.CodeNodeOutOfScope)
		}
		msgs, err := loadMessagesTX(ctx, tx, rr.TargetID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(sanitizeSuperbotGoalView(superbot.ViewFor(rec.Goal, msgs)))
	default:
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
}

// sanitizeSuperbotGoalView strips internal node, driver, selection, generation
// and raw reason fields from the signed read view. The UI renders at most one
// user-facing executor object plus the mapped user reason and next action.
func sanitizeSuperbotGoalView(v superbot.GoalView) superbot.GoalView {
	v.SelectedNodeID = ""
	v.SelectedModelID = ""
	if v.ReasonCode != "" && v.ReasonLabel == "" {
		rv := superbot.ReasonTextFor(v.ReasonCode)
		v.ReasonLabel = rv.Label
		v.ReasonMeaning = rv.Description
		v.ReasonIcon = rv.Icon
		v.ReasonStatus = rv.Status
		if v.NextAction == nil {
			na := rv.NextAction
			v.NextAction = &na
		}
	}
	v.ReasonCode = ""
	if v.ExecutorSelection != nil {
		safe := v.ExecutorSelection.SafeView()
		v.ExecutorSelection = &safe
	}
	v.ExecutorSelectionHistory = nil
	for i := range v.Messages {
		v.Messages[i].ReasonCode = ""
	}
	return v
}
