package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

// SuperBotControl is the signed control-plane surface used by the desktop
// SuperBot panel. It is intentionally narrow so tests never need a live
// control daemon.
type SuperBotControl interface {
	ReadSuperBot(ctx context.Context, identity *client.Identity, spaceID, kind, targetID string, issuedAt, expiresAt int64) ([]byte, error)
	SubmitSuperBotCommand(ctx context.Context, identity *client.Identity, in client.SuperBotCommandInput) (*client.SuperBotResult, error)
}

// SuperBotController keeps the verbose SuperBot goal view in process memory.
// Internal identifiers, digests, node IDs and session IDs stay here and never
// cross the local HTTP boundary. Only the signed read and signed command
// surfaces leave the process.
type SuperBotController struct {
	Control  SuperBotControl
	Identity *client.Identity
	SpaceID  string
	Clock    domain.Clock

	mu            sync.Mutex
	currentGoalID string
	lastGoal      *superbot.GoalView
}

func NewSuperBotController(ctrl SuperBotControl, identity *client.Identity, spaceID string, clock domain.Clock) *SuperBotController {
	if clock == nil {
		clock = domain.RealClock{}
	}
	return &SuperBotController{Control: ctrl, Identity: identity, SpaceID: spaceID, Clock: clock}
}

func (c *SuperBotController) readList(ctx context.Context) ([]superbot.GoalView, map[string]any, error) {
	if c == nil || c.Control == nil || c.Identity == nil {
		return nil, nil, domain.Err(domain.CodeOfflineWritePaused)
	}
	now := domain.NowMillis(c.Clock)
	raw, err := c.Control.ReadSuperBot(ctx, c.Identity, c.SpaceID,
		superbot.ReadKindList, c.SpaceID, now, now+int64(time.Minute/time.Millisecond))
	if err != nil {
		return nil, nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, superbot.Dictionary(), nil
	}
	var parsed struct {
		Goals      []superbot.GoalView `json:"goals"`
		Dictionary json.RawMessage     `json:"dictionary"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, nil, domain.Err(domain.CodeInternal)
	}
	dict := superbot.Dictionary()
	if len(parsed.Dictionary) > 0 {
		var d map[string]any
		if json.Unmarshal(parsed.Dictionary, &d) == nil && len(d) > 0 {
			dict = d
		}
	}
	return parsed.Goals, dict, nil
}

// newestGoalIndex chooses the newest visible goal from the signed list read.
// The control reader orders goals by created_at, goal_id ascending.
func newestGoalIndex(goals []superbot.GoalView) int {
	best := 0
	for i := 1; i < len(goals); i++ {
		if goals[i].CreatedAt > goals[best].CreatedAt ||
			(goals[i].CreatedAt == goals[best].CreatedAt && goals[i].GoalID >= goals[best].GoalID) {
			best = i
		}
	}
	return best
}

func (c *SuperBotController) submit(ctx context.Context, cmdType string, payload any) (*client.SuperBotResult, error) {
	if c == nil || c.Control == nil || c.Identity == nil {
		return nil, domain.Err(domain.CodeOfflineWritePaused)
	}
	now := domain.NowMillis(c.Clock)
	return c.Control.SubmitSuperBotCommand(ctx, c.Identity, client.SuperBotCommandInput{
		CommandID: domain.NewID("cmd"),
		Type:      cmdType,
		SpaceID:   c.SpaceID,
		Payload:   payload,
		IssuedAt:  now,
		ExpiresAt: now + int64(5*time.Minute/time.Millisecond),
	})
}

// ReadPanel performs a signed list read, remembers the newest visible verbose
// goal internally and returns the safe user-facing projection.
func (c *SuperBotController) ReadPanel(ctx context.Context) (*SuperBotView, error) {
	goals, dict, err := c.readList(ctx)
	if err != nil {
		return nil, err
	}
	var chosen *superbot.GoalView
	if len(goals) > 0 {
		g := goals[newestGoalIndex(goals)]
		chosen = &g
	}
	c.mu.Lock()
	if chosen != nil {
		c.currentGoalID = chosen.GoalID
		c.lastGoal = chosen
	} else {
		c.currentGoalID = ""
		c.lastGoal = nil
	}
	c.mu.Unlock()
	return buildSuperBotView(chosen, dict), nil
}

// Submit sends the signed superbot.goal.submit command and remembers the
// returned goal ID internally.
func (c *SuperBotController) Submit(ctx context.Context, req superbot.GoalRequest) (*SuperBotView, error) {
	res, err := c.submit(ctx, superbot.CommandSubmitGoal, superbot.SubmitPayload{Request: req})
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.currentGoalID = res.GoalID
	c.lastGoal = nil
	c.mu.Unlock()
	return viewFromSuperBotResult(res, req.RawGoal), nil
}

// ensureGoal returns the most recent verbose goal view. When no signed list
// read has happened yet it refreshes once.
func (c *SuperBotController) ensureGoal(ctx context.Context) (*superbot.GoalView, error) {
	c.mu.Lock()
	g := c.lastGoal
	c.mu.Unlock()
	if g != nil {
		return g, nil
	}
	return c.refreshGoal(ctx)
}

// refreshGoal performs a signed list read, remembers the newest visible
// verbose goal and returns it.
func (c *SuperBotController) refreshGoal(ctx context.Context) (*superbot.GoalView, error) {
	goals, _, err := c.readList(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(goals) == 0 {
		c.currentGoalID = ""
		c.lastGoal = nil
		return nil, nil
	}
	chosen := goals[newestGoalIndex(goals)]
	c.currentGoalID = chosen.GoalID
	c.lastGoal = &chosen
	return &chosen, nil
}

// Confirm validates the recent goal view is awaiting confirmation and submits
// the signed superbot.goal.confirm command bound to its draft digest.
func (c *SuperBotController) Confirm(ctx context.Context) (*SuperBotView, error) {
	if c == nil || c.Control == nil || c.Identity == nil {
		return nil, domain.Err(domain.CodeOfflineWritePaused)
	}
	goal, err := c.ensureGoal(ctx)
	if err != nil {
		return nil, err
	}
	if goal == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	if goal.State != superbot.GoalStateAwaitingConfirmation || goal.DraftDigest == "" {
		// The cached view may predate the drafting transition to
		// awaiting_confirmation; refresh once before refusing.
		goal, err = c.refreshGoal(ctx)
		if err != nil {
			return nil, err
		}
		if goal == nil {
			return nil, domain.Err(domain.CodeNotFound)
		}
	}
	if goal.State != superbot.GoalStateAwaitingConfirmation || goal.DraftDigest == "" {
		return nil, domain.Err(domain.CodeInvalidState)
	}
	res, err := c.submit(ctx, superbot.CommandConfirmGoal, superbot.ConfirmPayload{
		GoalID: goal.GoalID, DraftDigest: goal.DraftDigest,
	})
	if err != nil {
		return nil, err
	}
	c.afterCommand(res)
	return viewFromSuperBotResult(res, ""), nil
}

// Retry submits the signed superbot.goal.retry command. clarification_answer
// is included only when the user supplied a non-empty answer.
func (c *SuperBotController) Retry(ctx context.Context, clarificationAnswer string) (*SuperBotView, error) {
	if c == nil || c.Control == nil || c.Identity == nil {
		return nil, domain.Err(domain.CodeOfflineWritePaused)
	}
	goalID := c.goalID()
	if goalID == "" {
		goal, err := c.ensureGoal(ctx)
		if err != nil {
			return nil, err
		}
		if goal == nil {
			return nil, domain.Err(domain.CodeNotFound)
		}
		goalID = goal.GoalID
	}
	payload := superbot.RetryPayload{GoalID: goalID}
	if strings.TrimSpace(clarificationAnswer) != "" {
		payload.ClarificationAnswer = clarificationAnswer
	}
	res, err := c.submit(ctx, superbot.CommandRetryGoal, payload)
	if err != nil {
		return nil, err
	}
	c.afterCommand(res)
	return viewFromSuperBotResult(res, ""), nil
}

// Replace submits the signed superbot.session.replace command using the
// current session ID from the last verbose signed read.
func (c *SuperBotController) Replace(ctx context.Context) (*SuperBotView, error) {
	if c == nil || c.Control == nil || c.Identity == nil {
		return nil, domain.Err(domain.CodeOfflineWritePaused)
	}
	goal, err := c.ensureGoal(ctx)
	if err != nil {
		return nil, err
	}
	if goal == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	if (goal.State != superbot.GoalStateActive && goal.State != superbot.GoalStatePaused) || goal.SessionID == "" {
		goal, err = c.refreshGoal(ctx)
		if err != nil {
			return nil, err
		}
		if goal == nil {
			return nil, domain.Err(domain.CodeNotFound)
		}
	}
	if (goal.State != superbot.GoalStateActive && goal.State != superbot.GoalStatePaused) || goal.SessionID == "" {
		return nil, domain.Err(domain.CodeInvalidState)
	}
	res, err := c.submit(ctx, superbot.CommandReplace, superbot.ReplacePayload{
		GoalID: goal.GoalID, FromSessionID: goal.SessionID,
	})
	if err != nil {
		return nil, err
	}
	c.afterCommand(res)
	return viewFromSuperBotResult(res, ""), nil
}

func (c *SuperBotController) goalID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentGoalID
}

func (c *SuperBotController) afterCommand(res *client.SuperBotResult) {
	if res == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if res.GoalID != "" {
		if c.currentGoalID != "" && c.currentGoalID != res.GoalID {
			c.lastGoal = nil
		}
		c.currentGoalID = res.GoalID
	}
	if c.lastGoal == nil || (res.GoalID != "" && c.lastGoal.GoalID != res.GoalID) {
		return
	}
	updated := *c.lastGoal
	if res.State != "" {
		updated.State = res.State
	}
	updated.ReasonCode = res.ReasonCode
	if res.DraftDigest != "" {
		updated.DraftDigest = res.DraftDigest
	}
	updated.TicketID = res.TicketID
	updated.AttemptID = res.AttemptID
	updated.SessionID = res.SessionID
	c.lastGoal = &updated
}

func viewFromSuperBotResult(res *client.SuperBotResult, rawGoal string) *SuperBotView {
	state, reason := "", ""
	if res != nil {
		state = res.State
		reason = res.ReasonCode
	}
	gv := superbot.ViewFor(superbot.Goal{State: state, ReasonCode: reason, RawGoal: rawGoal}, nil)
	return buildSuperBotView(&gv, superbot.Dictionary())
}
