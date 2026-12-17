package domain

import (
	"crypto/rand"
	"encoding/base64"
	"sort"
	"strings"
)

type NodeScope struct {
	All     bool
	NodeIDs []string
}

func NormalizeScope(scope NodeScope) NodeScope {
	if scope.All {
		return NodeScope{All: true}
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(scope.NodeIDs))
	for _, id := range scope.NodeIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return NodeScope{NodeIDs: ids}
}

func ScopeAllows(scope NodeScope, nodeID string) bool {
	if scope.All {
		return true
	}
	for _, id := range scope.NodeIDs {
		if id == nodeID {
			return true
		}
	}
	return false
}

type DeviceRole string

const (
	RoleOwner                  DeviceRole = "owner"
	RoleCollaborator           DeviceRole = "collaborator"
	RoleViewer                 DeviceRole = "viewer"
	StatusActive                          = "active"
	StatusRevoked                         = "revoked"
	InviteIssued                          = "issued"
	InviteClaimed                         = "claimed"
	InviteAccepted                        = "accepted"
	InviteRevoked                         = "revoked"
	InviteExpired                         = "expired"
	ClaimPending                          = "pending"
	ClaimApproved                         = "approved"
	ClaimRejected                         = "rejected"
	ClaimExpired                          = "expired"
	IncarnationCreated                    = "created"
	IncarnationRunning                    = "running"
	IncarnationWaitingInput               = "waiting_input"
	IncarnationWaitingApproval            = "waiting_approval"
	IncarnationPaused                     = "paused"
	IncarnationExited                     = "exited"
	IncarnationFailed                     = "failed"
	ApprovalPending                       = "pending"
	ApprovalApproved                      = "approved"
	ApprovalDenied                        = "denied"
	ApprovalExpired                       = "expired"
	ApprovalCancelled                     = "cancelled"
	ApprovalSuperseded                    = "superseded"
	CommandAccepted                       = "accepted"
	CommandRunning                        = "running"
	CommandCompleted                      = "completed"
	CommandFailed                         = "failed"
	CommandRejected                       = "rejected"
	CommandInterrupted                    = "interrupted"
)

func ValidRole(role string) bool {
	return role == string(RoleOwner) || role == string(RoleCollaborator) || role == string(RoleViewer)
}

func IsTerminalIncarnation(state string) bool {
	return state == IncarnationExited || state == IncarnationFailed
}

var incarnationTransitions = map[string]map[string]bool{
	IncarnationCreated: {
		IncarnationRunning: true,
		IncarnationFailed:  true,
	},
	IncarnationRunning: {
		IncarnationWaitingInput:    true,
		IncarnationWaitingApproval: true,
		IncarnationPaused:          true,
		IncarnationExited:          true,
		IncarnationFailed:          true,
	},
	IncarnationWaitingInput: {
		IncarnationRunning: true,
		IncarnationPaused:  true,
		IncarnationExited:  true,
		IncarnationFailed:  true,
	},
	IncarnationWaitingApproval: {
		IncarnationRunning:      true,
		IncarnationWaitingInput: true,
		IncarnationPaused:       true,
		IncarnationExited:       true,
		IncarnationFailed:       true,
	},
	IncarnationPaused: {
		IncarnationRunning: true,
		IncarnationExited:  true,
		IncarnationFailed:  true,
	},
	IncarnationExited: {},
	IncarnationFailed: {},
}

func CanIncarnationTransition(from, to string) bool {
	next, ok := incarnationTransitions[from]
	if !ok {
		return false
	}
	return next[to]
}

func IncarnationStates() []string {
	return []string{IncarnationCreated, IncarnationRunning, IncarnationWaitingInput, IncarnationWaitingApproval, IncarnationPaused, IncarnationExited, IncarnationFailed}
}

var approvalTransitions = map[string]map[string]bool{
	ApprovalPending: {
		ApprovalApproved:   true,
		ApprovalDenied:     true,
		ApprovalExpired:    true,
		ApprovalCancelled:  true,
		ApprovalSuperseded: true,
	},
	ApprovalApproved:   {},
	ApprovalDenied:     {},
	ApprovalExpired:    {},
	ApprovalCancelled:  {},
	ApprovalSuperseded: {},
}

func CanApprovalTransition(from, to string) bool {
	next, ok := approvalTransitions[from]
	if !ok {
		return false
	}
	return next[to]
}

func ApprovalStates() []string {
	return []string{ApprovalPending, ApprovalApproved, ApprovalDenied, ApprovalExpired, ApprovalCancelled, ApprovalSuperseded}
}

func IsTerminalApproval(state string) bool {
	return state != ApprovalPending
}

var inviteTransitions = map[string]map[string]bool{
	InviteIssued: {
		InviteClaimed: true,
		InviteRevoked: true,
		InviteExpired: true,
	},
	InviteClaimed: {
		InviteAccepted: true,
		InviteRevoked:  true,
		InviteExpired:  true,
	},
	InviteAccepted: {},
	InviteRevoked:  {},
	InviteExpired:  {},
}

func CanInviteTransition(from, to string) bool {
	next, ok := inviteTransitions[from]
	if !ok {
		return false
	}
	return next[to]
}

func InviteStates() []string {
	return []string{InviteIssued, InviteClaimed, InviteAccepted, InviteRevoked, InviteExpired}
}

func IsTerminalInvite(state string) bool {
	return state == InviteAccepted || state == InviteRevoked || state == InviteExpired
}

func IsTerminalCommandStatus(status string) bool {
	return status == CommandCompleted || status == CommandFailed || status == CommandRejected || status == CommandInterrupted
}

func GenerateInviteToken() (token string, raw, digest []byte, err error) {
	raw = make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return "", nil, nil, Err(CodeInternal)
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, raw, InviteTokenDigestFromRaw(raw), nil
}

func InviteTokenDigestFromRaw(raw []byte) []byte {
	h := append([]byte("lemonade.invite-token.v1\x00"), raw...)
	return SHA256(h)
}

func InviteTokenDigest(token string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		return nil, Err(CodeInviteUnavailable)
	}
	return InviteTokenDigestFromRaw(raw), nil
}
