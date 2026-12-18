package domain

// TicketTargetShape is the stable target container owned by the control plane.
// The ticket_id, goal, criteria and workspace declaration never change identity
// when sessions, attempts, worktrees or nodes change.
type TicketTargetShape struct {
	TicketID           string             `json:"ticket_id"`
	SpaceID            string             `json:"space_id"`
	Title              string             `json:"title"`
	RawGoal            string             `json:"raw_goal"`
	StructuredGoal     StructuredGoal     `json:"structured_goal"`
	AcceptanceCriteria []AcceptanceCriterion `json:"acceptance_criteria"`
	Milestones         []Milestone        `json:"milestones"`
	WorkspaceSpec      WorkspaceSpec      `json:"workspace_spec"`
	AllowedNodes       []string           `json:"allowed_nodes"`
	AgentPreference    string             `json:"agent_preference,omitempty"`
	AutonomyLevel      string             `json:"autonomy_level,omitempty"`
	Budget             string             `json:"budget,omitempty"`
	Deadline           int64              `json:"deadline,omitempty"`
	StopConditions     []string           `json:"stop_conditions,omitempty"`
	Creator            string             `json:"creator"`
	Owner              string             `json:"owner"`
	Participants       []string           `json:"participants,omitempty"`
	AccessScope        string             `json:"access_scope,omitempty"`
	State              string             `json:"state"`
	Version            uint64             `json:"version"`
	CaseRecords        []CaseRecord       `json:"case_records"`
	EvidenceRefs       []string           `json:"evidence_refs"`
	ReviewRefs         []string           `json:"review_refs"`
	Delivery           DeliveryRecord     `json:"delivery"`
	CreatedAt          int64              `json:"created_at"`
	UpdatedAt          int64              `json:"updated_at"`
}

type StructuredGoal struct {
	Summary      string   `json:"summary"`
	Constraints  []string `json:"constraints"`
	Deliverables []string `json:"deliverables"`
}

type AcceptanceCriterion struct {
	CriterionID string `json:"criterion_id"`
	Text        string `json:"text"`
	VerifiedBy  string `json:"verified_by,omitempty"`
	EvidenceRef string `json:"evidence_ref,omitempty"`
}

type Milestone struct {
	MilestoneID string `json:"milestone_id"`
	Text        string `json:"text"`
	State       string `json:"state"`
}

type CaseRecord struct {
	CaseID     string `json:"case_id"`
	Actor      string `json:"actor"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	EvidenceRef string `json:"evidence_ref,omitempty"`
	OccurredAt int64  `json:"occurred_at"`
}

const (
	CaseKindUserMessage  = "user_message"
	CaseKindDecision     = "decision"
	CaseKindScopeChange  = "scope_change"
	CaseKindRisk         = "risk"
	CaseKindMilestone    = "milestone"
	CaseKindDelivery     = "delivery"
)

type DeliveryRecord struct {
	DeliveryID        string `json:"delivery_id,omitempty"`
	CandidateAttemptID string `json:"candidate_attempt_id,omitempty"`
	BundleRef         string `json:"bundle_ref,omitempty"`
	DecisionRef       string `json:"decision_ref,omitempty"`
	State             string `json:"state"`
	AcceptedAt        int64  `json:"accepted_at,omitempty"`
	AcceptedBy        string `json:"accepted_by,omitempty"`
}

// AttemptShape is one execution attempt. It references node-owned workspace
// resolution and lease/checkpoint records rather than copying their paths.
type AttemptShape struct {
	AttemptID              string   `json:"attempt_id"`
	TicketID               string   `json:"ticket_id"`
	Creator                string   `json:"creator"`
	Reason                 string   `json:"reason,omitempty"`
	Slice                  AttemptSlice `json:"slice"`
	WorkspaceResolutionRef string   `json:"workspace_resolution_ref,omitempty"`
	PrimarySessionID       string   `json:"primary_session_id,omitempty"`
	ChildSessionIDs        []string `json:"child_session_ids,omitempty"`
	NodeID                 string   `json:"node_id,omitempty"`
	Agent                  string   `json:"agent,omitempty"`
	LeaseRefs              []string `json:"lease_refs,omitempty"`
	CheckpointRefs         []string `json:"checkpoint_refs,omitempty"`
	Budget                 string   `json:"budget,omitempty"`
	Deadline               int64    `json:"deadline,omitempty"`
	State                  string   `json:"state"`
	EvidenceRefs           []string `json:"evidence_refs,omitempty"`
	CreatedAt              int64    `json:"created_at"`
	UpdatedAt              int64    `json:"updated_at"`
}

type AttemptSlice struct {
	MilestoneID  string `json:"milestone_id,omitempty"`
	CriterionID  string `json:"criterion_id,omitempty"`
	Description  string `json:"description,omitempty"`
}

// EvidenceBundleShape is the control-plane summary of node-collected
// evidence. Raw artifacts stay on the node; only refs and digests are stored.
type EvidenceBundleShape struct {
	BundleID       string           `json:"bundle_id"`
	TicketID       string           `json:"ticket_id"`
	AttemptID      string           `json:"attempt_id"`
	GeneratedAt    int64            `json:"generated_at"`
	Generator      string           `json:"generator"`
	State          string           `json:"state"`
	CommitEvidence []CommitEvidence `json:"commit_evidence"`
	DiffEvidence   []DiffEvidence   `json:"diff_evidence"`
	TestEvidence   []TestEvidence   `json:"test_evidence"`
	RiskEvidence   []RiskEvidence   `json:"risk_evidence"`
	CheckpointRefs []string         `json:"checkpoint_refs"`
	Unresolved     []UnresolvedItem `json:"unresolved"`
	Integrity      EvidenceIntegrity `json:"integrity"`
}

type CommitEvidence struct {
	RepoID     string `json:"repo_id"`
	BaseSHA    string `json:"base_sha"`
	HeadSHA    string `json:"head_sha"`
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	OutputRef  string `json:"output_ref"`
	CapturedAt int64  `json:"captured_at"`
}

type DiffEvidence struct {
	RepoID     string `json:"repo_id"`
	BaseSHA    string `json:"base_sha"`
	HeadSHA    string `json:"head_sha"`
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	OutputRef  string `json:"output_ref"`
	StatsRef   string `json:"stats_ref"`
	CapturedAt int64  `json:"captured_at"`
}

type TestEvidence struct {
	SuiteID    string `json:"suite_id"`
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	OutputRef  string `json:"output_ref"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	Status     string `json:"status"`
}

type RiskEvidence struct {
	RiskID      string   `json:"risk_id"`
	Text        string   `json:"text"`
	SourceRef   string   `json:"source_ref,omitempty"`
	Severity    string   `json:"severity"`
	Mitigations []string `json:"mitigations,omitempty"`
}

type UnresolvedItem struct {
	CriterionID string `json:"criterion_id,omitempty"`
	Text        string `json:"text"`
	ReasonRef   string `json:"reason_ref,omitempty"`
}

type EvidenceIntegrity struct {
	ArtifactDigests map[string]string `json:"artifact_digests"`
	BundleDigest    string            `json:"bundle_digest"`
	CollectedBy     string            `json:"collected_by"`
	VerifiedAt      int64             `json:"verified_at"`
}

// ReviewDecisionShape binds a decision to one evidence bundle digest.
type ReviewDecisionShape struct {
	DecisionID         string `json:"decision_id"`
	TicketID           string `json:"ticket_id"`
	BundleID           string `json:"bundle_id"`
	Decision           string `json:"decision"`
	DeciderKind        string `json:"decider_kind"`
	DeciderID          string `json:"decider_id"`
	PolicyID           string `json:"policy_id,omitempty"`
	Reason             string `json:"reason,omitempty"`
	EvidenceAckDigest  string `json:"evidence_ack_digest"`
	State              string `json:"state"`
	CreatedAt          int64  `json:"created_at"`
}

// DeliveryPolicy is explicit control-plane configuration. It never lowers the
// human acceptance bar and cannot authorize merge/deploy/delete/secret access.
type DeliveryPolicy struct {
	PolicyID            string   `json:"policy_id"`
	SpaceID             string   `json:"space_id"`
	Scope               NodeScope `json:"scope"`
	ScopeRepos          []string `json:"scope_repos,omitempty"`
	ScopeRoots          []string `json:"scope_roots,omitempty"`
	AutoAcceptCriteria  []string `json:"auto_accept_criteria"`
	RequiredChecks      []string `json:"required_checks"`
	ForbiddenSignals    []string `json:"forbidden_signals"`
	RevokedAt           int64    `json:"revoked_at,omitempty"`
}

// PolicyApplicable reports whether an explicitly configured policy may accept
// a bundle. It is the sole gate used by review.decide for policy decisions.
func PolicyApplicable(p DeliveryPolicy, ticket TicketTargetShape, bundle EvidenceBundleShape, now int64) bool {
	if p.PolicyID == "" || p.SpaceID != ticket.SpaceID || p.RevokedAt > 0 && p.RevokedAt <= now {
		return false
	}
	if len(p.AutoAcceptCriteria) == 0 || len(p.RequiredChecks) == 0 {
		return false
	}
	for _, forbidden := range ForbiddenDeliverySignals {
		found := false
		for _, s := range p.ForbiddenSignals {
			if s == forbidden {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	// Scope must name at least one repo or root and the ticket must match it.
	if len(p.ScopeRepos) == 0 && len(p.ScopeRoots) == 0 {
		return false
	}
	scopeMatch := false
	for _, root := range ticket.WorkspaceSpec.Roots {
		for _, repo := range p.ScopeRepos {
			if repo == root.RepoID {
				scopeMatch = true
			}
		}
		for _, prefix := range p.ScopeRoots {
			if prefix == root.PathPrefix {
				scopeMatch = true
			}
		}
	}
	if !scopeMatch {
		return false
	}
	// Required checks are all real passes: all tests passed, no dirty or
	// failed evidence, no unresolved criteria, integrity digest present.
	if bundle.State != BundleReady || bundle.Integrity.BundleDigest == "" || len(bundle.Integrity.ArtifactDigests) == 0 {
		return false
	}
	if len(bundle.Unresolved) > 0 || len(bundle.RiskEvidence) > 0 {
		return false
	}
	for _, t := range bundle.TestEvidence {
		if t.Status != "passed" || t.ExitCode != 0 || t.OutputRef == "" {
			return false
		}
	}
	for _, c := range bundle.CommitEvidence {
		if c.ExitCode != 0 || c.OutputRef == "" {
			return false
		}
	}
	for _, d := range bundle.DiffEvidence {
		if d.ExitCode != 0 || d.OutputRef == "" || d.StatsRef == "" {
			return false
		}
	}
	return true
}

// NewTicketID and friends keep ID construction in one place so callers do not
// invent semantic prefixes.
func NewTicketID() string { return NewID("tkt") }
func NewAttemptID() string { return NewID("att") }
func NewBundleID() string { return NewID("bnd") }
func NewDecisionID() string { return NewID("dec") }
func NewCaseID() string { return NewID("case") }
func NewPolicyID() string { return NewID("pol") }
