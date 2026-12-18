package domain

import "sort"

// Ticket and delivery stable error codes. These names are the public contract
// used by the control plane and the desktop view model.
const (
	CodeTicketNotFound         = "ticket_not_found"
	CodeScopeUnchanged         = "scope_unchanged"
	CodeAttemptNotActive       = "attempt_not_active"
	CodeEvidenceIncomplete     = "evidence_incomplete"
	CodeEvidenceDigestMismatch = "evidence_digest_mismatch"
	CodeBundleStale            = "bundle_stale"
	CodeReviewRequired         = "review_required"
	CodePolicyNotApplicable    = "policy_not_applicable"
	CodeIllegalTransition      = "illegal_transition"
	CodeOfflineWritePaused     = "offline_write_paused"
)

// Ticket states. delivered, closed and cancelled are terminal.
const (
	TicketOpen        = "open"
	TicketReady       = "ready"
	TicketInProgress  = "in_progress"
	TicketBlocked     = "blocked"
	TicketReview      = "review"
	TicketDelivered   = "delivered"
	TicketClosed      = "closed"
	TicketCancelled   = "cancelled"
)

// Attempt states. completed, failed and cancelled are terminal.
const (
	AttemptQueued     = "queued"
	AttemptRunning    = "running"
	AttemptBlocked    = "blocked"
	AttemptCompleted  = "completed"
	AttemptFailed     = "failed"
	AttemptCancelled  = "cancelled"
)

// Evidence bundle states. ready is immutable; stale bundles are never revived.
const (
	BundleCollecting = "collecting"
	BundleReady      = "ready"
	BundleStale      = "stale"
	BundleArchived   = "archived"
)

// Review decision states.
const (
	DecisionPending          = "pending"
	DecisionAccepted         = "accepted"
	DecisionRejected         = "rejected"
	DecisionChangesRequested = "changes_requested"
	DecisionSuperseded       = "superseded"
)

// Decision and decider values.
const (
	DecisionAccept         = "accept"
	DecisionReject         = "reject"
	DecisionRequestChanges = "request_changes"

	DeciderKindHuman  = "human"
	DeciderKindPolicy = "policy"
)

// Forbidden delivery signals. A policy listing is invalid unless it contains
// all four; a bundle carrying any of them can never be auto-accepted.
var ForbiddenDeliverySignals = []string{
	"agent_self_report",
	"session_exit",
	"policy_without_explicit_criteria",
	"evidence_missing",
}

var ticketTransitions = map[string]map[string]bool{
	TicketOpen:       {TicketReady: true, TicketClosed: true, TicketCancelled: true},
	TicketReady:      {TicketInProgress: true, TicketClosed: true, TicketCancelled: true},
	TicketInProgress: {TicketReview: true, TicketBlocked: true, TicketClosed: true, TicketCancelled: true},
	TicketBlocked:    {TicketInProgress: true, TicketReview: true, TicketClosed: true, TicketCancelled: true},
	TicketReview:     {TicketDelivered: true, TicketInProgress: true, TicketClosed: true, TicketCancelled: true},
	TicketDelivered:  {},
	TicketClosed:     {},
	TicketCancelled:  {},
}

var attemptTransitions = map[string]map[string]bool{
	AttemptQueued:    {AttemptRunning: true, AttemptCancelled: true},
	AttemptRunning:   {AttemptBlocked: true, AttemptCompleted: true, AttemptFailed: true, AttemptCancelled: true},
	AttemptBlocked:   {AttemptRunning: true, AttemptFailed: true, AttemptCancelled: true},
	AttemptCompleted: {},
	AttemptFailed:    {},
	AttemptCancelled: {},
}

var bundleTransitions = map[string]map[string]bool{
	BundleCollecting: {BundleReady: true, BundleStale: true},
	BundleReady:      {BundleStale: true},
	BundleStale:      {BundleArchived: true},
	BundleArchived:   {},
}

var decisionTransitions = map[string]map[string]bool{
	DecisionPending:          {DecisionAccepted: true, DecisionRejected: true, DecisionChangesRequested: true},
	DecisionAccepted:         {DecisionSuperseded: true},
	DecisionRejected:         {DecisionSuperseded: true},
	DecisionChangesRequested: {DecisionSuperseded: true},
	DecisionSuperseded:       {},
}

func canTransition(table map[string]map[string]bool, from, to string) bool {
	return table[from][to]
}

func CanTicketTransition(from, to string) bool              { return canTransition(ticketTransitions, from, to) }
func CanAttemptTransition(from, to string) bool             { return canTransition(attemptTransitions, from, to) }
func CanBundleTransition(from, to string) bool              { return canTransition(bundleTransitions, from, to) }
func CanDecisionTransition(from, to string) bool            { return canTransition(decisionTransitions, from, to) }
func IsTerminalTicketState(s string) bool                   { return len(ticketTransitions[s]) == 0 && ticketTransitions[s] != nil }
func IsTerminalAttemptState(s string) bool                  { return len(attemptTransitions[s]) == 0 && attemptTransitions[s] != nil }
func TicketStates() []string                                { return sortedKeys(ticketTransitions) }
func AttemptStates() []string                               { return sortedKeys(attemptTransitions) }
func BundleStates() []string                                { return sortedKeys(bundleTransitions) }
func DecisionStates() []string                              { return sortedKeys(decisionTransitions) }

func sortedKeys(m map[string]map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The policy check is deliberately a conjunction. A decision alone, or a
// decider kind alone, never authorizes delivery.
func DeliveryAuthorized(decision, deciderKind string, policyApplicable bool) bool {
	if decision != DecisionAccept {
		return false
	}
	switch deciderKind {
	case DeciderKindHuman:
		return true
	case DeciderKindPolicy:
		return policyApplicable
	default:
		return false
	}
}
