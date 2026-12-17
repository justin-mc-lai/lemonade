package runtime

import (
	"context"
	"database/sql"

	"github.com/lemonade-app/lemonade/internal/approval"
	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
)

// recoverLocked runs the D6 restart recovery order: in-flight commands become
// interrupted, queued/running executions become interrupted without executing,
// and waiting_approval sessions converge to waiting_input with a higher epoch.
func (n *Node) recoverLocked(ctx context.Context) error {
	now := domain.NowMillis(n.clock)
	var events []eventstore.Event
	err := n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		if err := n.recoverCommandsTx(ctx, tx, ap, now); err != nil {
			return err
		}
		if _, _, err := approval.RecoverTx(ctx, tx, ap, now); err != nil {
			return err
		}
		events = ap.Events()
		return nil
	})
	if err != nil {
		return err
	}
	n.publishLocked(events)
	return nil
}

func (n *Node) recoverCommandsTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT command_id, command_type, session_id, incarnation_id, approval_id
		FROM command_inbox WHERE status IN (?, ?) ORDER BY created_at, rowid`, domain.CommandAccepted, domain.CommandRunning)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	type pending struct {
		commandID     string
		commandType   string
		sessionID     string
		incarnationID string
		approvalID    string
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.commandID, &p.commandType, &p.sessionID, &p.incarnationID, &p.approvalID); err != nil {
			_ = rows.Close()
			return domain.Err(domain.CodeInternal)
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()
	for _, p := range list {
		streamID := p.sessionID
		if streamID == "" {
			streamID = n.nodeStreamID()
		}
		resJSON := encodeResult(resultPayload{
			CommandID: p.commandID, Status: domain.CommandInterrupted, ReasonCode: domain.OutcomeInterrupted,
			SessionID: p.sessionID, IncarnationID: p.incarnationID, ApprovalID: p.approvalID, StreamID: streamID,
		})
		if err := command.UpdateResultTx(ctx, tx, p.commandID, domain.CommandInterrupted, domain.OutcomeInterrupted, domain.OutcomeInterrupted, resJSON, p.sessionID, p.incarnationID, p.approvalID, now); err != nil {
			return err
		}
		if _, err := appendEvent(ctx, ap, streamID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
			"system", "daemon", p.commandID, "", "", "",
			eventPayload{
				CommandID: p.commandID, Type: p.commandType, Outcome: domain.OutcomeInterrupted,
				ReasonCode: domain.OutcomeInterrupted, ApprovalID: p.approvalID,
				SessionID: p.sessionID, IncarnationID: p.incarnationID, StreamID: streamID,
			}); err != nil {
			return err
		}
	}
	return nil
}
