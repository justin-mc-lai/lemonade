package runtime

import (
	"context"
	"database/sql"
	"sort"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// ListManagedSessions is the authoritative read surface for sessions this node
// created. It is deliberately separate from observed sessions, which are
// read-only discoveries of native CLI sessions. Every row comes from the node's
// sessions table joined to its current incarnation; adapter configuration,
// native references and absolute paths never enter the view.
func (n *Node) ListManagedSessions(ctx context.Context, rr domain.ReadRequest) ([]SessionView, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindListManaged, n.cfg.NodeID); err != nil {
		return nil, err
	}
	out := []SessionView{}
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT s.session_id, s.adapter, s.current_incarnation_id,
			s.control_epoch, s.model_label, s.created_at, s.updated_at,
			i.state, i.capabilities
			FROM sessions s
			JOIN session_incarnations i ON i.incarnation_id = s.current_incarnation_id`)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		defer rows.Close()
		for rows.Next() {
			var sess sessionRecord
			var inc incarnationRecord
			var capsJSON string
			if err := rows.Scan(&sess.SessionID, &sess.Adapter, &sess.CurrentIncarnationID,
				&sess.ControlEpoch, &sess.ModelLabel, &sess.CreatedAt, &sess.UpdatedAt,
				&inc.State, &capsJSON); err != nil {
				return domain.Err(domain.CodeInternal)
			}
			inc.IncarnationID = sess.CurrentIncarnationID
			if err := decodeCapabilities(capsJSON, &inc.Capabilities); err != nil {
				return err
			}
			out = append(out, *sessionView(&sess, &inc))
		}
		if err := rows.Err(); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out, nil
}
