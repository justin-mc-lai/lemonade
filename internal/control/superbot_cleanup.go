package control

import (
	"context"
	"strconv"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type sbLeaseCleanupScope struct {
	GoalID        string
	TicketID      string
	AttemptID     string
	Generation    int
	ReplaceSeq    int
	NodeID        string
	SessionID     string
	AcquireKind   string
	ReleaseKind   string
	CleanupKind   string
	ReleaseReason string
	ReleasePrefix string
	CleanupPrefix string
	CommandID     func(suffix string) string
}

type sbLeaseAuthority int

const (
	sbLeaseAuthorityUnresolved sbLeaseAuthority = iota
	sbLeaseAuthorityNotFound
	sbLeaseAuthorityActive
	sbLeaseAuthorityTerminal
)

const sbCleanupRetryInterval = 500 * time.Millisecond

func (s *Service) sbCleanupDriveTimeout() time.Duration {
	t := s.sbCmdTimeout
	if t <= 0 || t > 10*time.Second {
		t = 10 * time.Second
	}
	return t
}

func (s *Service) driveCleanupAction(ctx context.Context, actionID string) {
	timeout := s.sbCleanupDriveTimeout()
	cctx, cancel := context.WithTimeout(ctx, timeout)
	_, _ = s.driveAction(cctx, actionID, timeout)
	cancel()
}

func scopeActionMatches(sc sbLeaseCleanupScope, a *superbotActionRecord, kind string, leaseID string) bool {
	if a == nil || a.Kind != kind || a.Meta.LeaseID != leaseID {
		return false
	}
	if sc.AcquireKind == "lease" {
		return a.Generation == sc.Generation && a.AttemptID == sc.AttemptID
	}
	return a.ReplaceSeq == sc.ReplaceSeq
}

func filterScopeActions(acts []*superbotActionRecord, sc sbLeaseCleanupScope, kind string, leaseID string) []*superbotActionRecord {
	var out []*superbotActionRecord
	for _, a := range acts {
		if scopeActionMatches(sc, a, kind, leaseID) {
			out = append(out, a)
		}
	}
	return out
}

func lastScopeAction(acts []*superbotActionRecord) *superbotActionRecord {
	var last *superbotActionRecord
	for _, a := range acts {
		if a == nil {
			continue
		}
		if last == nil || a.CreatedAt > last.CreatedAt ||
			(a.CreatedAt == last.CreatedAt && a.ActionID > last.ActionID) {
			last = a
		}
	}
	return last
}

func (s *Service) cleanupRetryAllowed(last *superbotActionRecord) bool {
	if last == nil {
		return true
	}
	return domain.NowMillis(s.clock)-last.UpdatedAt >= sbCleanupRetryInterval.Milliseconds()
}

func (s *Service) reconcileLeaseAcquireForCleanup(ctx context.Context, act *superbotActionRecord) (sbLeaseAcquired, bool, bool) {
	if act.State != superbot.ActionStateCompleted && act.State != superbot.ActionStateFailed {
		s.driveCleanupAction(ctx, act.ActionID)
		fresh, err := s.loadAction(act.ActionID)
		if err != nil || fresh == nil {
			return sbLeaseAcquired{}, false, false
		}
		act = fresh
	}
	if act.State != superbot.ActionStateCompleted && act.State != superbot.ActionStateFailed {
		return sbLeaseAcquired{}, false, false
	}
	leaseID := ""
	if act.Result != nil {
		leaseID = act.Result.LeaseID
	}
	if leaseID == "" {
		if act.State == superbot.ActionStateFailed {
			return sbLeaseAcquired{}, false, true
		}
		return sbLeaseAcquired{}, false, false
	}
	l := sbLeaseAcquired{
		Ordinal: act.Meta.RepoOrdinal, RepoID: act.Meta.RepoID, LeaseID: leaseID,
	}
	if act.Result != nil {
		l.Epoch = act.Result.LeaseEpoch
		l.WorktreeID = act.Result.WorktreeID
		if l.RepoID == "" {
			l.RepoID = act.Result.RepoID
		}
	}
	return l, true, true
}

func (s *Service) ensureLeaseReleaseAction(ctx context.Context, sc sbLeaseCleanupScope, l sbLeaseAcquired, epoch uint64, actionID string) (*superbotActionRecord, error) {
	return s.ensureAction(ctx, sc.GoalID, superbotActionSpec{
		CommandID: actionID, CommandType: domain.CommandTypeWorkspaceLeaseRelease,
		NodeID: sc.NodeID, TargetSessionID: sc.SessionID,
		Payload: domain.EncodeWorkspaceLeaseReleasePayload(domain.WorkspaceLeaseReleasePayload{
			LeaseID: l.LeaseID, ExpectedEpoch: epoch, Reason: sc.ReleaseReason,
		}),
		Window: s.sbCmdTimeout + time.Minute,
		Meta: superbotActionMeta{
			Kind: sc.ReleaseKind, Generation: sc.Generation, ReplaceSeq: sc.ReplaceSeq,
			TicketID: sc.TicketID, AttemptID: sc.AttemptID, RepoID: l.RepoID, RepoOrdinal: l.Ordinal,
			LeaseID: l.LeaseID, ExpectedEpoch: epoch, TargetSessionID: sc.SessionID, ReleaseReason: sc.ReleaseReason,
		},
	})
}

func (s *Service) ensureLeaseCleanupAction(ctx context.Context, sc sbLeaseCleanupScope, l sbLeaseAcquired, view *superbot.LeaseView, actionID string) (*superbotActionRecord, error) {
	return s.ensureAction(ctx, sc.GoalID, superbotActionSpec{
		CommandID: actionID, CommandType: domain.CommandTypeWorkspaceCleanup,
		NodeID: sc.NodeID,
		Payload: domain.EncodeWorkspaceCleanupPayload(domain.WorkspaceCleanupPayload{
			RepoID: l.RepoID, WorktreeID: view.WorktreeID, LeaseID: l.LeaseID, ExpectedEpoch: view.Epoch,
		}),
		Window: s.sbCmdTimeout + time.Minute,
		Meta: superbotActionMeta{
			Kind: sc.CleanupKind, Generation: sc.Generation, ReplaceSeq: sc.ReplaceSeq,
			TicketID: sc.TicketID, AttemptID: sc.AttemptID, RepoID: l.RepoID, RepoOrdinal: l.Ordinal,
			LeaseID: l.LeaseID, ExpectedEpoch: view.Epoch, TargetSessionID: sc.SessionID,
		},
	})
}

func (s *Service) readLeaseAuthorityForCleanup(ctx context.Context, sc sbLeaseCleanupScope, l sbLeaseAcquired) (sbLeaseAuthority, *superbot.LeaseView) {
	exec := s.superbotExecutor()
	if exec == nil {
		return sbLeaseAuthorityUnresolved, nil
	}
	sp, err := s.superbotSpaceRow()
	if err != nil || sp == nil {
		return sbLeaseAuthorityUnresolved, nil
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	view, gerr := exec.GetLease(lctx, sp.SpaceID, sc.NodeID, l.LeaseID)
	cancel()
	if gerr != nil {
		if de, ok := domain.AsError(gerr); ok && de.Code == domain.CodeNotFound {
			return sbLeaseAuthorityNotFound, nil
		}
		return sbLeaseAuthorityUnresolved, nil
	}
	if view == nil {
		return sbLeaseAuthorityUnresolved, nil
	}
	if view.LeaseID != l.LeaseID || view.RepositoryID != l.RepoID || view.AttemptID != sc.AttemptID ||
		view.SessionID != sc.SessionID || view.WorktreeID == "" {
		return sbLeaseAuthorityUnresolved, view
	}
	switch view.State {
	case domain.LeaseStateReleased, domain.LeaseStateExpired, domain.LeaseStateRevoked:
		return sbLeaseAuthorityTerminal, view
	default:
		return sbLeaseAuthorityActive, view
	}
}

func (s *Service) reconcileLeaseCleanupAction(ctx context.Context, sc sbLeaseCleanupScope, l sbLeaseAcquired, view *superbot.LeaseView, ord string) bool {
	for pass := 0; pass < 2; pass++ {
		acts, err := s.listActions(sc.GoalID, sc.ReplaceSeq)
		if err != nil {
			return false
		}
		cleanActs := filterScopeActions(acts, sc, sc.CleanupKind, l.LeaseID)
		if len(cleanActs) == 0 {
			cleanID := sc.CommandID(sc.CleanupPrefix + ord)
			if _, err := s.ensureLeaseCleanupAction(ctx, sc, l, view, cleanID); err != nil {
				return false
			}
			continue
		}
		drove := false
		for _, a := range cleanActs {
			if a.State == superbot.ActionStatePrepared || a.State == superbot.ActionStatePending {
				s.driveCleanupAction(ctx, a.ActionID)
				drove = true
			}
		}
		if drove {
			acts, err = s.listActions(sc.GoalID, sc.ReplaceSeq)
			if err != nil {
				return false
			}
			cleanActs = filterScopeActions(acts, sc, sc.CleanupKind, l.LeaseID)
			for _, a := range cleanActs {
				if a.State != superbot.ActionStateCompleted && a.State != superbot.ActionStateFailed {
					return false
				}
			}
		}
		last := lastScopeAction(cleanActs)
		if last == nil {
			return false
		}
		switch last.State {
		case superbot.ActionStateCompleted:
			return true
		case superbot.ActionStateFailed:
			code := ""
			if last.Result != nil {
				code = last.Result.ReasonCode
			}
			if replacementCleanupFailedAuthority(code) {
				return true
			}
			if s.cleanupRetryAllowed(last) {
				nextID := sc.CommandID(sc.CleanupPrefix + ord + ":r" + strconv.Itoa(len(cleanActs)))
				if _, err := s.ensureLeaseCleanupAction(ctx, sc, l, view, nextID); err != nil {
					return false
				}
				continue
			}
			return false
		default:
			return false
		}
	}
	return false
}

func (s *Service) reconcileSingleLeaseCleanup(ctx context.Context, sc sbLeaseCleanupScope, l sbLeaseAcquired) bool {
	ord := strconv.Itoa(l.Ordinal)
	for pass := 0; pass < 2; pass++ {
		acts, err := s.listActions(sc.GoalID, sc.ReplaceSeq)
		if err != nil {
			return false
		}
		relActs := filterScopeActions(acts, sc, sc.ReleaseKind, l.LeaseID)
		if len(relActs) == 0 {
			relID := sc.CommandID(sc.ReleasePrefix + ord)
			if _, err := s.ensureLeaseReleaseAction(ctx, sc, l, l.Epoch, relID); err != nil {
				return false
			}
			continue
		}
		drove := false
		for _, a := range relActs {
			if a.State == superbot.ActionStatePrepared || a.State == superbot.ActionStatePending {
				s.driveCleanupAction(ctx, a.ActionID)
				drove = true
			}
		}
		if drove {
			acts, err = s.listActions(sc.GoalID, sc.ReplaceSeq)
			if err != nil {
				return false
			}
			relActs = filterScopeActions(acts, sc, sc.ReleaseKind, l.LeaseID)
			for _, a := range relActs {
				if a.State != superbot.ActionStateCompleted && a.State != superbot.ActionStateFailed {
					return false
				}
			}
		}
		authority, view := s.readLeaseAuthorityForCleanup(ctx, sc, l)
		switch authority {
		case sbLeaseAuthorityNotFound:
			return true
		case sbLeaseAuthorityTerminal:
			return s.reconcileLeaseCleanupAction(ctx, sc, l, view, ord)
		case sbLeaseAuthorityActive:
			last := lastScopeAction(relActs)
			if last == nil || !s.cleanupRetryAllowed(last) {
				return false
			}
			nextID := sc.CommandID(sc.ReleasePrefix + ord + ":r" + strconv.Itoa(len(relActs)))
			epoch := l.Epoch
			if view != nil && view.Epoch != 0 {
				epoch = view.Epoch
			}
			if _, err := s.ensureLeaseReleaseAction(ctx, sc, l, epoch, nextID); err != nil {
				return false
			}
			continue
		default:
			return false
		}
	}
	return false
}

func (s *Service) reconcileLeaseCleanup(ctx context.Context, sc sbLeaseCleanupScope) bool {
	acts, err := s.listActions(sc.GoalID, sc.ReplaceSeq)
	if err != nil {
		return false
	}
	var acquires []*superbotActionRecord
	for _, a := range acts {
		if a == nil || a.Kind != sc.AcquireKind {
			continue
		}
		if sc.AcquireKind == "lease" {
			if a.Generation != sc.Generation || a.AttemptID != sc.AttemptID {
				continue
			}
		} else if a.ReplaceSeq != sc.ReplaceSeq {
			continue
		}
		acquires = append(acquires, a)
	}
	for i := 1; i < len(acquires); i++ {
		for j := i; j > 0; j-- {
			left, right := acquires[j-1], acquires[j]
			if left.Meta.RepoOrdinal < right.Meta.RepoOrdinal ||
				(left.Meta.RepoOrdinal == right.Meta.RepoOrdinal && left.ActionID <= right.ActionID) {
				break
			}
			acquires[j-1], acquires[j] = acquires[j], acquires[j-1]
		}
	}
	complete := true
	for _, aa := range acquires {
		if sc.SessionID == "" && aa.Meta.TargetSessionID != "" {
			sc.SessionID = aa.Meta.TargetSessionID
		}
		lease, hasLease, resolved := s.reconcileLeaseAcquireForCleanup(ctx, aa)
		if !resolved {
			complete = false
			continue
		}
		if !hasLease {
			continue
		}
		if lease.Ordinal == 0 {
			lease.Ordinal = aa.Meta.RepoOrdinal
		}
		if lease.RepoID == "" {
			lease.RepoID = aa.Meta.RepoID
		}
		if !s.reconcileSingleLeaseCleanup(ctx, sc, lease) {
			complete = false
		}
	}
	return complete
}
