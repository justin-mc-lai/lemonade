package domain

import "errors"

// Error is a stable, secret-free domain error. Callers must not include
// secrets, stack traces, or raw upstream errors in Code.
type Error struct {
	Code      string
	Retryable bool
	Version   uint64
}

func (e *Error) Error() string { return e.Code }

func Err(code string) *Error { return &Error{Code: code} }

func ErrRetry(code string) *Error { return &Error{Code: code, Retryable: true} }

func ErrVersion(code string, version uint64) *Error {
	return &Error{Code: code, Version: version}
}

func AsError(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

const (
	CodeInvalidSignature          = "invalid_signature"
	CodeInvalidReadRequest        = "invalid_read_request"
	CodeReadExpired               = "read_expired"
	CodeMembershipNotActive       = "membership_not_active"
	CodeMembershipRevoked         = "membership_revoked"
	CodeRoleDenied                = "role_denied"
	CodeNodeOutOfScope            = "node_out_of_scope"
	CodeInviteUnavailable         = "invite_unavailable"
	CodeInviteExpired             = "invite_expired"
	CodeInviteConsumed            = "invite_consumed"
	CodeNodeKeyConflict           = "node_key_conflict"
	CodeNodeRevoked               = "node_revoked"
	CodeTicketReused              = "ticket_reused"
	CodeTicketExpired             = "ticket_expired"
	CodeTicketRevoked             = "ticket_revoked"
	CodeTicketSpaceMismatch       = "ticket_space_mismatch"
	CodeTicketDeviceMismatch      = "ticket_device_mismatch"
	CodeTicketOperatorMismatch    = "ticket_operator_mismatch"
	CodeTicketRegionMismatch      = "ticket_region_mismatch"
	CodePermissionCeilingExceeded = "permission_ceiling_exceeded"
	CodeInsufficientRole          = "insufficient_role"
	CodeNodeKeyMismatch           = "node_key_mismatch"
	CodeLastOwnerRequired         = "last_owner_required"
	CodeCommandExpired            = "command_expired"
	CodeStaleEpoch                = "stale_epoch"
	CodePreconditionFailed        = "precondition_failed"
	CodeCommandIDConflict         = "command_id_conflict"
	CodeUnsupportedCapability     = "unsupported_capability"
	CodeAgentUnavailable          = "agent_unavailable"
	CodeAgentProtocolError        = "agent_protocol_error"
	CodeInvalidState              = "invalid_state"
	CodeApprovalExpired           = "approval_expired"
	CodeApprovalConflict          = "approval_conflict"
	CodeAuthorizationUnavailable  = "authorization_unavailable"
	CodeCredentialExpired         = "credential_expired"
	CodeSpaceMismatch             = "space_mismatch"
	CodeKeyMismatch               = "key_mismatch"
	CodeControlPlaneOffline       = "control_plane_offline"
	CodePathUnavailable           = "path_unavailable"
	CodeRelayUnavailable          = "relay_unavailable"
	CodeSlowConsumer              = "slow_consumer"
	CodeIdempotencyConflict       = "idempotency_conflict"
	CodeSpaceAlreadyInitialized   = "space_already_initialized"
	CodeSpaceNotInitialized       = "space_not_initialized"
	CodeInvalidPayload            = "invalid_payload"
	CodeInvalidRole               = "invalid_role"
	CodeInvalidScope              = "invalid_scope"
	CodeSecretInlinePayload       = "secret_inline_payload"
	CodeNotFound                  = "not_found"
	CodeRequestExpired            = "request_expired"
	CodeUnauthenticated           = "unauthenticated"
	CodeForbidden                 = "forbidden"
	CodeConflict                  = "conflict"
	CodeInternal                  = "internal"
	CodeSlowConsumerReason        = "slow_consumer"
	CodeApprovalSkipped           = "approval_skipped"
	CodeApprovalInputChanged      = "approval_input_changed"
	CodeApprovalNotPending        = "approval_not_pending"
	CodeKeyNotFound               = "key_not_found"
	CodeInvalidKey                = "invalid_key"
	CodeFileLocked                = "file_locked"
	CodeUnknownMigration          = "unknown_migration"
	CodeSecretRejected            = "secret_inline_payload"

	CodeLeaseConflict       = "lease_conflict"
	CodeLeaseNotActive      = "lease_not_active"
	CodeStaleLease          = "stale_lease"
	CodeUnsafeWorkspacePath = "unsafe_workspace_path"
	CodeDirtyWorkspace      = "dirty_workspace"
	CodeWorktreeConflict    = "worktree_conflict"
	CodeInvalidBaseRef      = "invalid_base_ref"
	CodeCheckpointLimit     = "checkpoint_limit"

	CodeGoalDraftChanged          = "goal_draft_changed"
	CodeNoAvailableAgentModel     = "no_available_agent_model"
	CodeSuperBotExecutorUnavail   = "superbot_executor_unavailable"
	CodeSuperBotTimeout           = "superbot_timeout"
	CodeAgentApprovalRequired     = "agent_approval_required"
	CodeGoalDraftInvalid          = "goal_draft_invalid"
	CodeGoalClarificationRequired = "goal_clarification_required"
	CodeModelLabelMismatch        = "model_label_mismatch"
	CodeSessionReplaceFailed      = "session_replace_failed"
	CodeTakeoverBusy              = "takeover_busy"
	CodeTakeoverUnsafe            = "takeover_unsafe"
	CodeModelNotAvailable         = "model_not_available"
	CodeExecutorUnavailable       = "executor_unavailable"
	CodeExecutorFallbackExhausted = "executor_fallback_exhausted"
	CodeExecutorConfirmPending    = "executor_confirmation_pending"
	CodeSuperBotInterrupted       = "superbot_interrupted"

	CodeWorkspaceDriftDetected  = "workspace_drift_detected"
	CodeWorkspaceStale          = "workspace_stale"
	CodeWorkspaceMissing        = "workspace_missing"
	CodeWorkspaceMoved          = "workspace_moved"
	CodeWorkspaceBaseChanged    = "workspace_base_changed"
	CodeWorkspaceRebindConflict = "workspace_rebind_conflict"
	CodeUnsupportedRebind       = "unsupported_rebind"
)
