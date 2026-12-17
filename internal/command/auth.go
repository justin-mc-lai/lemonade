package command

import "github.com/lemonade-app/lemonade/internal/domain"

// FindDevice returns the directory entry for deviceID, including revoked
// entries, or nil when the snapshot does not mention the device.
func FindDevice(snap *domain.DirectorySnapshot, deviceID string) *domain.DeviceEntry {
	if snap == nil {
		return nil
	}
	for i := range snap.Devices {
		if snap.Devices[i].DeviceID == deviceID {
			d := snap.Devices[i]
			return &d
		}
	}
	return nil
}

func FindNode(snap *domain.DirectorySnapshot, nodeID string) *domain.NodeEntry {
	if snap == nil {
		return nil
	}
	for i := range snap.Nodes {
		if snap.Nodes[i].NodeID == nodeID {
			n := snap.Nodes[i]
			return &n
		}
	}
	return nil
}

// AuthorizeNewCommand applies default-deny member, role, node scope, node
// status, target and trusted-clock expiry checks to a new command.
func AuthorizeNewCommand(snap *domain.DirectorySnapshot, spaceID, nodeID string, env domain.CommandEnvelope, nowMillis int64) error {
	if snap == nil {
		return domain.ErrRetry(domain.CodeAuthorizationUnavailable)
	}
	if snap.SpaceID != spaceID || env.SpaceID != spaceID {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if env.Target.NodeID != "" && env.Target.NodeID != nodeID {
		return domain.Err(domain.CodeNodeOutOfScope)
	}
	device := FindDevice(snap, env.SignerID)
	if device == nil {
		return domain.Err(domain.CodeMembershipNotActive)
	}
	if device.Status == domain.StatusRevoked {
		return domain.Err(domain.CodeMembershipRevoked)
	}
	if device.Status != domain.StatusActive {
		return domain.Err(domain.CodeMembershipNotActive)
	}
	switch device.Role {
	case string(domain.RoleOwner), string(domain.RoleCollaborator):
		// allowed to control
	case string(domain.RoleViewer):
		return domain.Err(domain.CodeRoleDenied)
	default:
		return domain.Err(domain.CodeRoleDenied)
	}
	if !domain.ScopeAllows(device.NodeScope, nodeID) {
		return domain.Err(domain.CodeNodeOutOfScope)
	}
	node := FindNode(snap, nodeID)
	if node == nil || node.Status != domain.StatusActive {
		return domain.Err(domain.CodeNodeRevoked)
	}
	if nowMillis > env.ExpiresAt {
		return domain.Err(domain.CodeCommandExpired)
	}
	return nil
}

// CheckPreconditions checks signed epoch/state/expected_seq preconditions.
// Zero-valued fields are treated as "not specified"; explicit non-zero values
// must match current state.
func CheckPreconditions(env domain.CommandEnvelope, epoch uint64, state string, lastSeq uint64) error {
	if env.Preconditions.Epoch != 0 && env.Preconditions.Epoch != epoch {
		return domain.Err(domain.CodeStaleEpoch)
	}
	if env.Preconditions.State != "" && env.Preconditions.State != state {
		return domain.Err(domain.CodePreconditionFailed)
	}
	if env.Preconditions.ExpectedSeq != 0 && env.Preconditions.ExpectedSeq != lastSeq {
		return domain.Err(domain.CodePreconditionFailed)
	}
	return nil
}
