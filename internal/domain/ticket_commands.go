package domain

import "encoding/json"

// Ticket command types. They use the lemonade.command.v1 signing domain via
// CommandEnvelope, but target the control plane rather than a node.
const (
	CommandTypeTicketCreate      = "ticket.create"
	CommandTypeTicketUpdateScope = "ticket.update_scope"
	CommandTypeTicketClose       = "ticket.close"
	CommandTypeTicketCancel      = "ticket.cancel"
	CommandTypeAttemptCreate     = "attempt.create"
	CommandTypeAttemptCancel     = "attempt.cancel"
	CommandTypeAttemptTransition = "attempt.transition"
	CommandTypeDeliverySubmit    = "delivery.submit"
	CommandTypeReviewDecide      = "review.decide"
	CommandTypeEvidenceIngest    = "evidence.ingest"

	// Node-side evidence collection is a command to the node and reuses the
	// existing CommandEnvelope node inbox.
	CommandTypeEvidenceCollect = "evidence.collect"

	ReadRequestKindTicket     = "ticket"
	ReadRequestKindTicketList = "ticket_list"
	ReadRequestKindAttempt  = "attempt"
	ReadRequestKindEvidence = "evidence"
	ReadRequestKindReview   = "review"
	ReadRequestKindDelivery = "delivery"
)

func IsTicketCommandType(t string) bool {
	switch t {
	case CommandTypeTicketCreate, CommandTypeTicketUpdateScope, CommandTypeTicketClose,
		CommandTypeTicketCancel, CommandTypeAttemptCreate, CommandTypeAttemptCancel,
		CommandTypeDeliverySubmit, CommandTypeReviewDecide,
		CommandTypeAttemptTransition, CommandTypeEvidenceIngest:
		return true
	default:
		return false
	}
}

// TicketCommandPayload is the JSON payload carried by a signed control command.
// Fields are command-specific; stable names are used across all commands.
type TicketCommandPayload struct {
	// common
	TicketID  string `json:"ticket_id,omitempty"`
	AttemptID string `json:"attempt_id,omitempty"`
	BundleID  string `json:"bundle_id,omitempty"`
	Reason    string `json:"reason,omitempty"`

	// ticket.create / update_scope
	Title              string                `json:"title,omitempty"`
	RawGoal            string                `json:"raw_goal,omitempty"`
	StructuredGoal     *StructuredGoal       `json:"structured_goal,omitempty"`
	AcceptanceCriteria []AcceptanceCriterion `json:"acceptance_criteria,omitempty"`
	Milestones         []Milestone           `json:"milestones,omitempty"`
	WorkspaceSpec      *WorkspaceSpec        `json:"workspace_spec,omitempty"`
	AllowedNodes       []string              `json:"allowed_nodes,omitempty"`
	AgentPreference    string                `json:"agent_preference,omitempty"`
	AutonomyLevel      string                `json:"autonomy_level,omitempty"`
	Budget             string                `json:"budget,omitempty"`
	Deadline           int64                 `json:"deadline,omitempty"`
	StopConditions     []string              `json:"stop_conditions,omitempty"`

	// attempt.create / attempt.transition
	Slice        *AttemptSlice `json:"slice,omitempty"`
	SpecID       string        `json:"spec_id,omitempty"`
	NodeID       string        `json:"node_id,omitempty"`
	Agent        string        `json:"agent,omitempty"`
	SessionID    string        `json:"session_id,omitempty"`
	AttemptState string        `json:"attempt_state,omitempty"`

	// evidence.ingest (signed control command)
	Bundle *EvidenceBundleShape `json:"bundle,omitempty"`

	// review.decide
	Decision          string `json:"decision,omitempty"`
	DeciderKind       string `json:"decider_kind,omitempty"`
	DeciderID         string `json:"decider_id,omitempty"`
	PolicyID          string `json:"policy_id,omitempty"`
	EvidenceAckDigest string `json:"evidence_ack_digest,omitempty"`

	// evidence.collect (node command)
	EvidenceWorkspaceSpec *WorkspaceSpec `json:"evidence_workspace_spec,omitempty"`
	SpecIDForEvidence     string         `json:"spec_id_for_evidence,omitempty"`
	BaseSHA               string         `json:"base_sha,omitempty"`
	HeadSHA               string         `json:"head_sha,omitempty"`
	TestCommands          []string       `json:"test_commands,omitempty"`
	CheckpointRefs        []string       `json:"checkpoint_refs,omitempty"`
}

func EncodeTicketCommandPayload(p TicketCommandPayload) []byte {
	b, _ := json.Marshal(p)
	return b
}

func DecodeTicketCommandPayload(b []byte) (TicketCommandPayload, error) {
	var p TicketCommandPayload
	if len(b) == 0 {
		return p, Err(CodeInvalidPayload)
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, Err(CodeInvalidPayload)
	}
	return p, nil
}
