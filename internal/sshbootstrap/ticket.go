package sshbootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// TicketBinding is the set of dimensions that must match a registration
// request before the ticket may be consumed.
type TicketBinding struct {
	BootstrapID       string
	SpaceID           string
	DeviceTag         string
	OperatorTag       string
	TargetRegion      string
	PermissionCeiling string
	OperatorRole      string
	RequestedRole     string
}

// RegistrationAttempt presents the fields a node supplies at registration.
// It never carries the ticket body; the body is resolved by ticket_id from the
// control plane store using only the opaque id.
type RegistrationAttempt struct {
	TicketID string
	Binding  TicketBinding
	NodeID   string
	// Node key fingerprints are compared with the record created on first
	// successful registration to enforce node_key_mismatch.
	NodeKeyFingerprint string
}

// RegistrationOutcome is the observable result of a registration attempt.
type RegistrationOutcome struct {
	NodeID    string
	Replayed  bool
	ErrorCode string
}

// TicketStore is the control-plane single-writer store. It is an in-memory
// implementation suitable for tests and for embedding in a control service;
// the atomicity guarantees are the same as a UNIQUE(bootstrap_id) table with
// a single write transaction.
type TicketStore struct {
	mu      sync.Mutex
	byID    map[string]*EnrollmentTicket
	byBoot  map[string]string // bootstrap_id -> ticket_id
	nodes   map[string]string // bootstrap_id -> node_id
	nodeKey map[string]string // node_id -> key fingerprint
	now     func() time.Time
}

func NewTicketStore(now func() time.Time) *TicketStore {
	if now == nil {
		now = time.Now
	}
	return &TicketStore{
		byID: map[string]*EnrollmentTicket{}, byBoot: map[string]string{},
		nodes: map[string]string{}, nodeKey: map[string]string{}, now: now,
	}
}

// Issue creates a ticket for a bootstrap_id. Reissuing for the same
// bootstrap_id returns the existing ticket id without creating a second valid
// ticket. It never returns the ticket body to control-plane callers.
func (s *TicketStore) Issue(_ context.Context, t EnrollmentTicket) (ticketID string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.byBoot[t.BootstrapID]; ok {
		return existing, nil
	}
	if t.TicketID == "" || t.BootstrapID == "" || t.SpaceID == "" {
		return "", fail(CodeTicketRevoked, "issue")
	}
	cp := t
	cp.State = TicketIssued
	cp.UsedAt = nil
	s.byID[cp.TicketID] = &cp
	s.byBoot[cp.BootstrapID] = cp.TicketID
	return cp.TicketID, nil
}

// Register consumes a ticket atomically and returns the stable node id.
// Handoff semantics: before the desktop confirms registration and writes
// result.node_id, a replay returns replayed=true with the same node_id. Once
// Handoff is called, further attempts return ticket_reused.
type TicketStore_Register = TicketStore

func (s *TicketStore) Register(_ context.Context, a RegistrationAttempt) (RegistrationOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.byID[a.TicketID]
	if !ok {
		return RegistrationOutcome{ErrorCode: CodeTicketRevoked}, nil
	}
	// Binding checks happen before consumption. A mismatch never consumes the
	// ticket and never creates a node.
	if a.Binding.BootstrapID != "" && a.Binding.BootstrapID != t.BootstrapID {
		return RegistrationOutcome{ErrorCode: CodeTicketDeviceMismatch}, nil
	}
	if a.Binding.SpaceID != t.SpaceID {
		return RegistrationOutcome{ErrorCode: CodeTicketSpaceMismatch}, nil
	}
	if a.Binding.DeviceTag != t.DeviceTag {
		return RegistrationOutcome{ErrorCode: CodeTicketDeviceMismatch}, nil
	}
	if a.Binding.OperatorTag != t.OperatorTag {
		return RegistrationOutcome{ErrorCode: CodeTicketOperatorMismatch}, nil
	}
	if a.Binding.TargetRegion != t.TargetRegion {
		return RegistrationOutcome{ErrorCode: CodeTicketRegionMismatch}, nil
	}
	if a.Binding.RequestedRole != "" && a.Binding.RequestedRole != t.PermissionCeiling {
		return RegistrationOutcome{ErrorCode: CodePermissionCeilingExceeded}, nil
	}
	if a.Binding.OperatorRole == "" || !roleAtLeast(a.Binding.OperatorRole, roleRequiredForRegister) {
		return RegistrationOutcome{ErrorCode: CodeInsufficientRole}, nil
	}

	now := s.now()
	if !t.ExpiresAt.IsZero() && now.After(t.ExpiresAt) {
		t.State = TicketExpired
		return RegistrationOutcome{ErrorCode: CodeTicketExpired}, nil
	}
	switch t.State {
	case TicketIssued:
		// Atomic consume: only the first caller reaches this branch.
		nodeID := s.nodes[t.BootstrapID]
		if nodeID == "" {
			nodeID = stableNodeID(t.BootstrapID)
			s.nodes[t.BootstrapID] = nodeID
		}
		if prev, exists := s.nodeKey[nodeID]; exists && prev != a.NodeKeyFingerprint {
			return RegistrationOutcome{ErrorCode: CodeNodeKeyMismatch}, nil
		}
		s.nodeKey[nodeID] = a.NodeKeyFingerprint
		used := now
		t.UsedAt = &used
		t.State = TicketConsumed
		return RegistrationOutcome{NodeID: nodeID}, nil
	case TicketConsumed:
		if nodeID, ok := s.nodes[t.BootstrapID]; ok {
			if prev, exists := s.nodeKey[nodeID]; exists && prev != a.NodeKeyFingerprint {
				return RegistrationOutcome{ErrorCode: CodeNodeKeyMismatch}, nil
			}
			return RegistrationOutcome{NodeID: nodeID, Replayed: true}, nil
		}
		return RegistrationOutcome{ErrorCode: CodeTicketReused}, nil
	case TicketExpired:
		return RegistrationOutcome{ErrorCode: CodeTicketExpired}, nil
	case TicketRevoked:
		return RegistrationOutcome{ErrorCode: CodeTicketRevoked}, nil
	case TicketHandedOff:
		return RegistrationOutcome{ErrorCode: CodeTicketReused}, nil
	default:
		return RegistrationOutcome{ErrorCode: CodeTicketReused}, nil
	}
}

// Handoff marks the desktop-side boundary. After this call the ticket is
// considered consumed-and-delivered; any repeat is ticket_reused.
func (s *TicketStore) Handoff(_ context.Context, ticketID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.byID[ticketID]; ok {
		t.State = TicketHandedOff
	}
}

// Revoke marks a ticket revoked (for example after host key change).
func (s *TicketStore) Revoke(_ context.Context, ticketID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.byID[ticketID]; ok && t.State == TicketIssued {
		t.State = TicketRevoked
	}
}

// NodeByBootstrap is the only control-plane lookup key permitted by the spec.
func (s *TicketStore) NodeByBootstrap(_ context.Context, bootstrapID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.nodes[bootstrapID]
	return id, ok
}

func stableNodeID(bootstrapID string) string {
	sum := sha256.Sum256([]byte(bootstrapID))
	return "node_" + hex.EncodeToString(sum[:12])
}

const roleRequiredForRegister = "member"

// roleAtLeast implements a minimal role ordering. Owner and admin are above
// member; anything else is insufficient.
func roleAtLeast(role, required string) bool {
	rank := map[string]int{"owner": 3, "admin": 2, "member": 1}
	return rank[role] >= rank[required]
}

// ReplayForBootstrap returns the existing node id and replayed=true for any
// attempt with the same bootstrap_id but a different ticket id. This models
// the "second ticket" case without consuming a new ticket.
func (s *TicketStore) ReplayForBootstrap(_ context.Context, bootstrapID string) (RegistrationOutcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.nodes[bootstrapID]; ok {
		return RegistrationOutcome{NodeID: id, Replayed: true}, true
	}
	return RegistrationOutcome{}, false
}
