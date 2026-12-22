package superbot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	maxRawGoalBytes        = 4000
	maxTitleBytes          = 200
	maxSummaryBytes        = 2000
	maxListItems           = 32
	maxListItemBytes       = 1000
	maxRoots               = 16
	maxBudgetBytes         = 128
	maxStopConditions      = 32
	maxClarificationBytes  = 2000
	maxClarifications      = 8
	maxAgentPreference     = 256
	maxVerifiedByBytes     = 256
	maxPathPrefixBytes     = 1024
	maxRepoIDBytes         = 256
	maxBaseRefBytes        = 256
	maxRootRoleBytes       = 64
	maxRootPurposeBytes    = 256
	maxDeadlineAheadMillis = int64(365 * 24 * time.Hour / time.Millisecond)
)

func byteLen(s string) int { return len([]byte(s)) }

func trimRequired(s string, max int) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && byteLen(s) <= max
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return strings.Contains(p, "..") && !strings.Contains(p, "/")
}

func validateRoot(r RepoRoot) *domain.Error {
	if !trimRequired(r.RepoID, maxRepoIDBytes) ||
		!trimRequired(r.PathPrefix, maxPathPrefixBytes) ||
		!trimRequired(r.BaseRef, maxBaseRefBytes) ||
		!trimRequired(r.Role, maxRootRoleBytes) ||
		!trimRequired(r.Purpose, maxRootPurposeBytes) {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if r.Role != "primary" && r.Role != "secondary" {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if strings.HasPrefix(r.PathPrefix, "/") || strings.Contains(r.PathPrefix, "\\") || strings.ContainsAny(r.PathPrefix, "\x00") {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if strings.Contains(r.PathPrefix, "..") || hasDotDotSegment(r.PathPrefix) {
		return domain.Err(domain.CodeInvalidPayload)
	}
	for _, seg := range strings.Split(r.PathPrefix, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return domain.Err(domain.CodeInvalidPayload)
		}
	}
	return nil
}

func validateRoots(roots []RepoRoot, requireExactPrimary bool) *domain.Error {
	if len(roots) < 1 || len(roots) > maxRoots {
		return domain.Err(domain.CodeInvalidPayload)
	}
	primary := 0
	primaryRepos := map[string]bool{}
	for _, r := range roots {
		if err := validateRoot(r); err != nil {
			return err
		}
		if r.Role == "primary" {
			primary++
			primaryRepos[r.RepoID] = true
		}
	}
	if primary != 1 || (requireExactPrimary && len(primaryRepos) != 1) {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}

func validateRequestBase(req GoalRequest, now int64) *domain.Error {
	if strings.TrimSpace(req.RawGoal) == "" || !utf8.ValidString(req.RawGoal) || byteLen(req.RawGoal) > maxRawGoalBytes {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if req.Title != "" && (!utf8.ValidString(req.Title) || byteLen(req.Title) > maxTitleBytes) {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if req.AgentPreference != "" && (!utf8.ValidString(req.AgentPreference) || byteLen(req.AgentPreference) > maxAgentPreference) {
		return domain.Err(domain.CodeInvalidPayload)
	}
	switch req.AutonomyLevel {
	case "", AutonomySuggest, AutonomyConfirmExecute:
	default:
		return domain.Err(domain.CodeInvalidPayload)
	}
	if req.Budget != "" && (!utf8.ValidString(req.Budget) || strings.TrimSpace(req.Budget) == "" || byteLen(req.Budget) > maxBudgetBytes) {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if req.Deadline != 0 {
		if req.Deadline <= now || req.Deadline > now+maxDeadlineAheadMillis {
			return domain.Err(domain.CodeInvalidPayload)
		}
	}
	if len(req.StopConditions) > 0 {
		if len(req.StopConditions) > maxStopConditions {
			return domain.Err(domain.CodeInvalidPayload)
		}
		for _, s := range req.StopConditions {
			if !trimRequired(s, maxListItemBytes) {
				return domain.Err(domain.CodeInvalidPayload)
			}
		}
	}
	if req.RepoRootsSet {
		if len(req.RepoRoots) < 1 || len(req.RepoRoots) > maxRoots {
			return domain.Err(domain.CodeInvalidPayload)
		}
		if err := validateRoots(req.RepoRoots, true); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, n := range req.AllowedNodes {
		if strings.TrimSpace(n) == "" || seen[n] {
			return domain.Err(domain.CodeInvalidPayload)
		}
		seen[n] = true
	}
	return nil
}

// ValidateRequest validates the request shape before node resolution.
func ValidateRequest(req GoalRequest, now int64) (GoalRequest, *domain.Error) {
	if derr := validateRequestBase(req, now); derr != nil {
		return req, derr
	}
	if req.AutonomyLevel == "" {
		req.AutonomyLevel = AutonomyConfirmExecute
	}
	if req.AllowedNodes == nil {
		req.AllowedNodes = []string{}
	}
	if req.StopConditions == nil {
		req.StopConditions = []string{}
	}
	if req.RepoRootsSet && req.RepoRoots == nil {
		req.RepoRoots = []RepoRoot{}
	}
	return req, nil
}

func rejectDuplicateAndSecretKeys(raw []byte, rejectSecrets bool) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	fail := domain.Err(domain.CodeInvalidPayload)
	if err := scanValue(dec, rejectSecrets); err != nil {
		return fail
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail
	}
	return nil
}

func scanValue(dec *json.Decoder, rejectSecrets bool) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return domain.Err(domain.CodeInvalidPayload)
			}
			if seen[key] {
				return domain.Err(domain.CodeInvalidPayload)
			}
			seen[key] = true
			if isSecretKey(key) && rejectSecrets {
				return domain.Err(domain.CodeInvalidPayload)
			}
			if err := scanValue(dec, rejectSecrets); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
	case '[':
		for dec.More() {
			if err := scanValue(dec, rejectSecrets); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
	}
	return nil
}

func normalizeKey(k string) string {
	k = strings.ToLower(k)
	repl := strings.NewReplacer("_", "", "-", "", ".", "", " ", "")
	return repl.Replace(k)
}

func isSecretKey(k string) bool {
	n := normalizeKey(k)
	if n == "key" || n == "token" {
		return true
	}
	for _, bad := range []string{"provider", "apikey", "secret", "password", "credential", "privatekey", "accesskey", "modelkey", "authtoken"} {
		if strings.Contains(n, bad) {
			return true
		}
	}
	return false
}

// DecodeStrictJSON parses exactly one JSON value, rejecting duplicate keys,
// secret-like keys, unknown fields and trailing data.
func DecodeStrictJSON(raw []byte, dst any) error {
	return decodeStrict(raw, dst, true)
}

func decodeStrict(raw []byte, dst any, rejectSecrets bool) error {
	raw = append([]byte(nil), raw...)
	if len(bytes.TrimSpace(raw)) == 0 {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if err := rejectDuplicateAndSecretKeys(raw, rejectSecrets); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if err := ensureJSONEOF(dec); err != nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}

// ParseDraftOutput parses the untrusted assistant output into a normalized
// draft or a clarification question. It returns domain errors with
// CodeGoalDraftInvalid or CodeGoalClarificationRequired? (callers map parse
// failures to goal_draft_invalid; clarification is signaled separately).
type DraftParseResult struct {
	Draft         *Draft
	Digest        string
	Clarification string
}

func extractJSONObject(text string) ([]byte, bool) {
	s := strings.TrimSpace(text)
	if strings.HasPrefix(s, "```json") {
		rest := strings.TrimPrefix(s, "```json")
		if !strings.HasSuffix(strings.TrimSpace(rest), "```") {
			return nil, false
		}
		body := strings.TrimSpace(rest)
		body = strings.TrimSuffix(body, "```")
		body = strings.TrimSpace(body)
		if strings.Contains(body, "```") {
			return nil, false
		}
		s = body
	} else if strings.Contains(s, "```") {
		return nil, false
	}
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return nil, false
	}
	return []byte(s), true
}

func marshalNormalizedDraft(d Draft) []byte {
	type normDraft struct {
		Title              string                `json:"title"`
		StructuredGoal     StructuredGoal        `json:"structured_goal"`
		AcceptanceCriteria []AcceptanceCriterion `json:"acceptance_criteria"`
		Milestones         []Milestone           `json:"milestones"`
		WorkspaceSpec      WorkspaceSpecDraft    `json:"workspace_spec"`
		AllowedNodes       []string              `json:"allowed_nodes"`
		AgentPreference    string                `json:"agent_preference,omitempty"`
		AutonomyLevel      string                `json:"autonomy_level"`
		Budget             string                `json:"budget,omitempty"`
		Deadline           int64                 `json:"deadline,omitempty"`
		StopConditions     []string              `json:"stop_conditions"`
	}
	nd := normDraft{
		Title: d.Title, StructuredGoal: d.StructuredGoal,
		AcceptanceCriteria: d.AcceptanceCriteria, Milestones: d.Milestones,
		WorkspaceSpec: d.WorkspaceSpec, AllowedNodes: d.AllowedNodes,
		AgentPreference: d.AgentPreference, AutonomyLevel: d.AutonomyLevel,
		Budget: d.Budget, Deadline: d.Deadline, StopConditions: d.StopConditions,
	}
	if nd.StructuredGoal.Constraints == nil {
		nd.StructuredGoal.Constraints = []string{}
	}
	if nd.StructuredGoal.Deliverables == nil {
		nd.StructuredGoal.Deliverables = []string{}
	}
	b, _ := json.Marshal(nd)
	return b
}

// DraftDigest returns the canonical SHA-256 hex digest of a normalized draft.
func DraftDigest(d Draft) string {
	sum := sha256.Sum256(marshalNormalizedDraft(d))
	return hex.EncodeToString(sum[:])
}

func requestRootsEqual(a, b RepoRoot) bool {
	return a.RepoID == b.RepoID && a.PathPrefix == b.PathPrefix && a.BaseRef == b.BaseRef && a.Role == b.Role && a.Purpose == b.Purpose
}

func draftRootsMatchRequest(roots []RepoRoot, requestRoots []RepoRoot) bool {
	for _, r := range roots {
		ok := false
		for _, rr := range requestRoots {
			if requestRootsEqual(r, rr) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func ValidateDraft(d Draft, req GoalRequest, resolvedAllowed []string, existingClarifications int, now int64) *domain.Error {
	if !trimRequired(d.Title, maxTitleBytes) {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	if !trimRequired(d.StructuredGoal.Summary, maxSummaryBytes) {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	if len(d.StructuredGoal.Constraints) > maxListItems || len(d.StructuredGoal.Deliverables) > maxListItems {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	for _, s := range append(append([]string(nil), d.StructuredGoal.Constraints...), d.StructuredGoal.Deliverables...) {
		if !trimRequired(s, maxListItemBytes) {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	}
	if len(d.AcceptanceCriteria) < 1 || len(d.AcceptanceCriteria) > maxListItems {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	for _, c := range d.AcceptanceCriteria {
		if !trimRequired(c.Text, maxListItemBytes) || (c.VerifiedBy != "" && (!utf8.ValidString(c.VerifiedBy) || byteLen(c.VerifiedBy) > maxVerifiedByBytes)) {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	}
	if len(d.Milestones) < 1 || len(d.Milestones) > maxListItems {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	for _, m := range d.Milestones {
		if !trimRequired(m.Text, maxListItemBytes) {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	}
	if err := validateRoots(d.WorkspaceSpec.Roots, false); err != nil {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	if req.RepoRootsSet && !draftRootsMatchRequest(d.WorkspaceSpec.Roots, req.RepoRoots) {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	if len(d.AllowedNodes) == 0 {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	allowedSet := map[string]bool{}
	for _, n := range resolvedAllowed {
		allowedSet[n] = true
	}
	seenNodes := map[string]bool{}
	for _, n := range d.AllowedNodes {
		if strings.TrimSpace(n) == "" || seenNodes[n] || !allowedSet[n] {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
		seenNodes[n] = true
	}
	reqAutonomy := req.AutonomyLevel
	if reqAutonomy == "" {
		reqAutonomy = AutonomyConfirmExecute
	}
	switch d.AutonomyLevel {
	case AutonomySuggest:
		// narrower than confirm_execute and equal to suggest
	case AutonomyConfirmExecute:
		if reqAutonomy != AutonomyConfirmExecute {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	default:
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	if d.AgentPreference != "" && (!utf8.ValidString(d.AgentPreference) || byteLen(d.AgentPreference) > maxAgentPreference) {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	if req.Budget != "" {
		if d.Budget != "" && d.Budget != req.Budget {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	} else if d.Budget != "" {
		if !trimRequired(d.Budget, maxBudgetBytes) {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	}
	if req.Deadline != 0 {
		if d.Deadline != 0 && d.Deadline != req.Deadline {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	} else if d.Deadline != 0 {
		if d.Deadline <= now || d.Deadline > now+maxDeadlineAheadMillis {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	}
	if len(d.StopConditions) < 1 || len(d.StopConditions) > maxStopConditions {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	for _, s := range d.StopConditions {
		if !trimRequired(s, maxListItemBytes) {
			return domain.Err(domain.CodeGoalDraftInvalid)
		}
	}
	if existingClarifications > maxClarifications {
		return domain.Err(domain.CodeGoalDraftInvalid)
	}
	return nil
}

func ParseDraftOutput(text string, req GoalRequest, resolvedAllowed []string, existingClarifications int, now int64) (DraftParseResult, *domain.Error) {
	raw, ok := extractJSONObject(text)
	if !ok {
		return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
	}
	if err := rejectDuplicateAndSecretKeys(raw, true); err != nil {
		return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
	}
	var top map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&top); err != nil {
		return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
	}
	if err := ensureJSONEOF(dec); err != nil {
		return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
	}
	if qraw, hasQ := top["clarification_question"]; hasQ {
		if len(top) != 1 {
			return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
		}
		var q string
		if err := json.Unmarshal(qraw, &q); err != nil {
			return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
		}
		if !trimRequired(q, maxClarificationBytes) {
			return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
		}
		if existingClarifications >= maxClarifications {
			return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
		}
		return DraftParseResult{Clarification: strings.TrimSpace(q)}, nil
	}

	type rawStructuredGoal struct {
		Summary      *string  `json:"summary"`
		Constraints  []string `json:"constraints"`
		Deliverables []string `json:"deliverables"`
	}
	type rawCriterion struct {
		Text       *string `json:"text"`
		VerifiedBy string  `json:"verified_by"`
	}
	type rawMilestone struct {
		Text *string `json:"text"`
	}
	type rawWorkspaceSpec struct {
		Roots *[]RepoRoot `json:"roots"`
	}
	type rawDraft struct {
		Title                 *string            `json:"title"`
		StructuredGoal        *rawStructuredGoal `json:"structured_goal"`
		AcceptanceCriteria    *[]rawCriterion    `json:"acceptance_criteria"`
		Milestones            *[]rawMilestone    `json:"milestones"`
		WorkspaceSpec         *rawWorkspaceSpec  `json:"workspace_spec"`
		AllowedNodes          *[]string          `json:"allowed_nodes"`
		AgentPreference       string             `json:"agent_preference"`
		AutonomyLevel         *string            `json:"autonomy_level"`
		Budget                string             `json:"budget"`
		Deadline              int64              `json:"deadline"`
		StopConditions        *[]string          `json:"stop_conditions"`
		ClarificationQuestion *string            `json:"clarification_question"`
	}
	var rd rawDraft
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rd); err != nil {
		return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
	}
	if rd.ClarificationQuestion != nil {
		// Checked above: any other field alongside a clarification is invalid.
		return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
	}
	if rd.Title == nil || rd.StructuredGoal == nil || rd.StructuredGoal.Summary == nil ||
		rd.AcceptanceCriteria == nil || rd.Milestones == nil || rd.WorkspaceSpec == nil ||
		rd.WorkspaceSpec.Roots == nil || rd.AllowedNodes == nil || rd.StopConditions == nil ||
		rd.AutonomyLevel == nil {
		return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
	}
	d := Draft{
		Title: *rd.Title,
		StructuredGoal: StructuredGoal{
			Summary:      *rd.StructuredGoal.Summary,
			Constraints:  dedupeStrings(rd.StructuredGoal.Constraints),
			Deliverables: dedupeStrings(rd.StructuredGoal.Deliverables),
		},
		AllowedNodes:    append([]string(nil), (*rd.AllowedNodes)...),
		AgentPreference: rd.AgentPreference,
		AutonomyLevel:   *rd.AutonomyLevel,
		Budget:          rd.Budget,
		Deadline:        rd.Deadline,
		StopConditions:  dedupeStrings(*rd.StopConditions),
		WorkspaceSpec:   WorkspaceSpecDraft{Roots: append([]RepoRoot(nil), (*rd.WorkspaceSpec.Roots)...)},
	}
	for _, c := range *rd.AcceptanceCriteria {
		if c.Text == nil {
			return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
		}
		d.AcceptanceCriteria = append(d.AcceptanceCriteria, AcceptanceCriterion{Text: *c.Text, VerifiedBy: c.VerifiedBy})
	}
	for _, m := range *rd.Milestones {
		if m.Text == nil {
			return DraftParseResult{}, domain.Err(domain.CodeGoalDraftInvalid)
		}
		d.Milestones = append(d.Milestones, Milestone{Text: *m.Text})
	}
	if d.StructuredGoal.Constraints == nil {
		d.StructuredGoal.Constraints = []string{}
	}
	if d.StructuredGoal.Deliverables == nil {
		d.StructuredGoal.Deliverables = []string{}
	}
	if derr := ValidateDraft(d, req, resolvedAllowed, existingClarifications, now); derr != nil {
		return DraftParseResult{}, derr
	}
	return DraftParseResult{Draft: &d, Digest: DraftDigest(d)}, nil
}

// ConfirmValues returns the authoritative ticket fields after confirmation.
func ConfirmValues(req GoalRequest, draft *Draft) (autonomy, budget string, deadline int64, stops []string) {
	reqAutonomy := req.AutonomyLevel
	if reqAutonomy == "" {
		reqAutonomy = AutonomyConfirmExecute
	}
	autonomy = reqAutonomy
	if draft.AutonomyLevel == AutonomySuggest {
		autonomy = AutonomySuggest
	}
	budget = draft.Budget
	if req.Budget != "" {
		budget = req.Budget
	}
	deadline = draft.Deadline
	if req.Deadline != 0 {
		deadline = req.Deadline
	}
	stops = dedupeStrings(append(append([]string(nil), req.StopConditions...), draft.StopConditions...))
	return
}

// SelectCandidate performs deterministic BYOK selection over signed node
// probes and the Driver capability matrix. Driver IDs come from the probe or
// are resolved through the matrix by agent name; agent names are never
// hardcoded in selection logic.
func SelectCandidate(allowedNodes []string, probes []NodeAgentProbe, preference string) *Candidate {
	nodeOrder := map[string]int{}
	for i, n := range allowedNodes {
		nodeOrder[n] = i
	}
	probeByNode := map[string]NodeAgentProbe{}
	for _, p := range probes {
		if p.Error == "" {
			probeByNode[p.NodeID] = p
		}
	}
	var best *Candidate
	bestPref, bestNode := 2, 0
	bestAgent, bestModel := "", ""
	for _, nodeID := range allowedNodes {
		p, ok := probeByNode[nodeID]
		if !ok {
			continue
		}
		agents := append([]AgentProbe(nil), p.Agents...)
		sort.SliceStable(agents, func(i, j int) bool { return agents[i].Agent < agents[j].Agent })
		for _, ag := range agents {
			row, driverID, ok := matrixDriverForProbe(ag)
			if !ok || !CandidateAgentUsable(ag) {
				continue
			}
			models := make([]ModelLabel, 0, len(ag.Models))
			for _, m := range ag.Models {
				if m.IsDefault && strings.TrimSpace(m.ID) != "" {
					models = append(models, m)
				}
			}
			sort.SliceStable(models, func(i, j int) bool { return models[i].ID < models[j].ID })
			if len(models) == 0 {
				continue
			}
			m := models[0]
			prefRank := 1
			if preference != "" && strings.EqualFold(ag.Agent, preference) {
				prefRank = 0
			}
			nrank := nodeOrder[nodeID]
			c := Candidate{
				NodeID:           nodeID,
				MachineLabel:     machineLabelForNode(allowedNodes, nodeID),
				Agent:            ag.Agent,
				AgentLabel:       ag.Agent,
				DriverID:         driverID,
				ModelLabel:       m.ID,
				ModelName:        m.DisplayName,
				CapabilityReason: capabilityReason(row),
			}
			if best == nil || prefRank < bestPref ||
				(prefRank == bestPref && (nrank < bestNode ||
					(nrank == bestNode && (ag.Agent < bestAgent ||
						(ag.Agent == bestAgent && m.ID < bestModel))))) {
				best = &c
				bestPref, bestNode, bestAgent, bestModel = prefRank, nrank, ag.Agent, m.ID
			}
		}
	}
	return best
}

func CandidateAgentUsable(ag AgentProbe) bool {
	if strings.TrimSpace(ag.Agent) == "" {
		return false
	}
	if _, _, ok := matrixDriverForProbe(ag); !ok {
		return false
	}
	if !ag.Installed || !ag.Available || ag.Status != "available" {
		return false
	}
	if ag.ModelSelection != "cli_default" {
		return false
	}
	hasStart, hasPrompt := false, false
	for _, c := range ag.Capabilities {
		if c == domain.CommandTypeSessionStart {
			hasStart = true
		}
		if c == domain.CommandTypeSessionSend {
			hasPrompt = true
		}
	}
	if !hasStart || !hasPrompt {
		return false
	}
	for _, m := range ag.Models {
		if m.IsDefault && strings.TrimSpace(m.ID) != "" {
			return true
		}
	}
	return false
}

func matrixDriverForProbe(ag AgentProbe) (adapter.CapabilityMatrixDriver, string, bool) {
	m, err := adapter.ParseCapabilityMatrix()
	if err != nil {
		return adapter.CapabilityMatrixDriver{}, "", false
	}
	var agentRow *adapter.CapabilityMatrixDriver
	for i := range m.Drivers {
		if strings.EqualFold(m.Drivers[i].AgentName, ag.Agent) {
			agentRow = &m.Drivers[i]
			break
		}
	}
	driverID := strings.TrimSpace(ag.DriverID)
	if driverID != "" {
		row, ok := m.DriverByID(driverID)
		if !ok || row.TestOnly {
			return adapter.CapabilityMatrixDriver{}, "", false
		}
		if agentRow != nil && (agentRow.TestOnly || agentRow.DriverID != driverID) {
			return adapter.CapabilityMatrixDriver{}, "", false
		}
		return row, driverID, true
	}
	if agentRow == nil || agentRow.TestOnly {
		return adapter.CapabilityMatrixDriver{}, "", false
	}
	return *agentRow, agentRow.DriverID, true
}

func capabilityReason(row adapter.CapabilityMatrixDriver) string {
	verified := map[string]bool{}
	for _, c := range row.Capabilities {
		if c.Status == "verified" {
			verified[c.ID] = true
		}
	}
	if verified[domain.CommandTypeSessionStart] && verified[domain.CommandTypeSessionSend] {
		return "探测可用，支持启动会话与发送指令"
	}
	return "探测可用，等待节点复核能力"
}

func MatrixDriverForAgent(agent string) (adapter.CapabilityMatrixDriver, string, bool) {
	return matrixDriverForProbe(AgentProbe{Agent: agent})
}

func CapabilityReasonForDriver(row adapter.CapabilityMatrixDriver) string {
	return capabilityReason(row)
}

func MachineLabelForNode(allowedNodes []string, nodeID string) string {
	return machineLabelForNode(allowedNodes, nodeID)
}

func machineLabelForNode(allowedNodes []string, nodeID string) string {
	for i, n := range allowedNodes {
		if n == nodeID {
			return "机器 " + itoa(i+1)
		}
	}
	return "当前机器"
}

// IntakePrompt builds the fixed-template user prompt for draft generation.
func IntakePrompt(goal Goal) string {
	var b strings.Builder
	b.WriteString("You are SuperBot preparing a goal draft for a user. Return ONLY a single JSON object matching the schema below, or ONLY {\"clarification_question\":\"...\"} when you need one fact from the user. Do not return markdown, explanations, provider settings, API keys, secrets, or extra fields.\n")
	b.WriteString("User raw goal (verbatim, do not rewrite it):\n")
	b.WriteString(goal.RawGoal)
	b.WriteString("\n\n")
	if len(goal.Clarifications) > 0 {
		b.WriteString("Clarifications already answered:\n")
		for i, c := range goal.Clarifications {
			b.WriteString("Q")
			b.WriteString(itoa(i + 1))
			b.WriteString(": ")
			b.WriteString(c.Question)
			b.WriteString("\nA")
			b.WriteString(itoa(i + 1))
			b.WriteString(": ")
			b.WriteString(c.Answer)
			b.WriteString("\n")
		}
	}
	b.WriteString("Authorized allowed_nodes (draft allowed_nodes must be a non-empty unique subset): ")
	b.WriteString(mustJSON(goal.ResolvedAllowedNodes))
	b.WriteString("\n")
	if goal.Request.RepoRootsSet {
		b.WriteString("Authorized repo_roots (each draft workspace_spec.roots item must exactly match one of these in repo_id,path_prefix,base_ref,role,purpose): ")
		b.WriteString(mustJSON(goal.Request.RepoRoots))
		b.WriteString("\n")
	} else {
		b.WriteString("No repo_roots were fixed by the user; propose safe relative logical roots with exactly one primary role.\n")
	}
	b.WriteString("Request constraints: autonomy_level=")
	autonomy := goal.Request.AutonomyLevel
	if autonomy == "" {
		autonomy = AutonomyConfirmExecute
	}
	b.WriteString(autonomy)
	if goal.Request.Budget != "" {
		b.WriteString(" budget=")
		b.WriteString(goal.Request.Budget)
	}
	if goal.Request.Deadline != 0 {
		b.WriteString(" deadline=")
		b.WriteString(itoa(int(goal.Request.Deadline)))
	}
	if len(goal.Request.StopConditions) > 0 {
		b.WriteString(" stop_conditions=")
		b.WriteString(mustJSON(goal.Request.StopConditions))
	}
	b.WriteString("\nSchema: {title, structured_goal:{summary,constraints[],deliverables[]}, acceptance_criteria:[{text,verified_by?}], milestones:[{text}], workspace_spec:{roots:[{repo_id,path_prefix,base_ref,role,purpose}]}, allowed_nodes[], agent_preference?, autonomy_level, budget?, deadline?, stop_conditions[]}. autonomy_level may be suggest or confirm_execute and must not be broader than the request. budget/deadline must match the request when the request set them. Stop conditions must be non-empty.\n")
	return b.String()
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// GoalTargetPrompt constructs the goal prompt sent to the started attempt.
func GoalTargetPrompt(goal Goal, ticket *domain.TicketTargetShape) string {
	var b strings.Builder
	b.WriteString("You are working on the confirmed goal.\nRaw goal:\n")
	b.WriteString(goal.RawGoal)
	b.WriteString("\n")
	if ticket != nil {
		if ticket.StructuredGoal.Summary != "" {
			b.WriteString("Summary: ")
			b.WriteString(ticket.StructuredGoal.Summary)
			b.WriteString("\n")
		}
		b.WriteString("Acceptance criteria:\n")
		for _, c := range ticket.AcceptanceCriteria {
			b.WriteString("- ")
			b.WriteString(c.Text)
			b.WriteString("\n")
		}
		b.WriteString("Milestones:\n")
		for _, m := range ticket.Milestones {
			b.WriteString("- ")
			b.WriteString(m.Text)
			b.WriteString("\n")
		}
		b.WriteString("Workspace declarations (logical roots, no host paths):\n")
		for _, r := range ticket.WorkspaceSpec.Roots {
			b.WriteString("- ")
			b.WriteString(r.RepoID)
			b.WriteString(" prefix=")
			b.WriteString(r.PathPrefix)
			b.WriteString(" base=")
			b.WriteString(r.BaseRef)
			b.WriteString(" role=")
			b.WriteString(r.Role)
			b.WriteString("\n")
		}
		if len(ticket.StopConditions) > 0 {
			b.WriteString("Stop conditions:\n")
			for _, s := range ticket.StopConditions {
				b.WriteString("- ")
				b.WriteString(s)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}
