package localapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func ToConnectError(err error) error {
	if err == nil {
		return nil
	}
	var de *domain.Error
	if !errors.As(err, &de) {
		return connect.NewError(connect.CodeInternal, errors.New("internal"))
	}
	code := connect.CodeInternal
	switch de.Code {
	case domain.CodeInvalidSignature, domain.CodeInvalidReadRequest, domain.CodeReadExpired,
		domain.CodeRequestExpired, domain.CodeUnauthenticated, domain.CodeInvalidPayload,
		domain.CodeCredentialExpired, domain.CodeSpaceMismatch, domain.CodeKeyMismatch:
		code = connect.CodeUnauthenticated
	case domain.CodeTicketReused, domain.CodeTicketExpired, domain.CodeTicketRevoked,
		domain.CodeTicketSpaceMismatch, domain.CodeTicketDeviceMismatch, domain.CodeTicketOperatorMismatch,
		domain.CodeTicketRegionMismatch, domain.CodePermissionCeilingExceeded, domain.CodeInsufficientRole,
		domain.CodeNodeKeyMismatch:
		code = connect.CodeFailedPrecondition
	case domain.CodeMembershipNotActive, domain.CodeMembershipRevoked, domain.CodeRoleDenied,
		domain.CodeNodeOutOfScope, domain.CodeForbidden:
		code = connect.CodePermissionDenied
	case domain.CodeInviteUnavailable, domain.CodeInviteExpired, domain.CodeInviteConsumed,
		domain.CodeApprovalExpired, domain.CodeApprovalNotPending, domain.CodeNotFound:
		code = connect.CodeNotFound
	case domain.CodeIdempotencyConflict, domain.CodeSpaceAlreadyInitialized, domain.CodeNodeKeyConflict,
		domain.CodeCommandIDConflict, domain.CodeApprovalConflict, domain.CodeConflict,
		domain.CodeNodeRevoked, domain.CodeLastOwnerRequired:
		code = connect.CodeFailedPrecondition
	case domain.CodeCommandExpired, domain.CodeStaleEpoch, domain.CodePreconditionFailed,
		domain.CodeInvalidState, domain.CodeApprovalSkipped, domain.CodeApprovalInputChanged,
		domain.CodeGoalDraftChanged, domain.CodeGoalClarificationRequired, domain.CodeModelLabelMismatch,
		domain.CodeAgentApprovalRequired, domain.CodeSessionReplaceFailed, domain.CodeSuperBotInterrupted:
		code = connect.CodeFailedPrecondition
	case domain.CodeGoalDraftInvalid, domain.CodeNoAvailableAgentModel:
		code = connect.CodeInvalidArgument
	case domain.CodeSuperBotExecutorUnavail:
		code = connect.CodeUnavailable
	case domain.CodeSuperBotTimeout:
		code = connect.CodeDeadlineExceeded
	case domain.CodeLeaseConflict, domain.CodeLeaseNotActive, domain.CodeStaleLease,
		domain.CodeDirtyWorkspace, domain.CodeWorktreeConflict, domain.CodeUnsafeWorkspacePath:
		code = connect.CodeFailedPrecondition
	case domain.CodeCheckpointLimit:
		code = connect.CodeResourceExhausted
	case domain.CodeInvalidBaseRef:
		code = connect.CodeInvalidArgument
	case domain.CodeUnsupportedCapability:
		code = connect.CodeUnimplemented
	case domain.CodeAuthorizationUnavailable, domain.CodeSpaceNotInitialized,
		domain.CodePathUnavailable, domain.CodeRelayUnavailable,
		domain.CodeControlPlaneOffline,
		domain.CodeAgentUnavailable, domain.CodeAgentProtocolError:
		code = connect.CodeUnavailable
	case domain.CodeSlowConsumer:
		code = connect.CodeResourceExhausted
	}
	ce := connect.NewError(code, errors.New(de.Code))
	detail, derr := connect.NewErrorDetail(&lemonadev1.ErrorDetail{Code: de.Code, Retryable: de.Retryable, Version: de.Version})
	if derr == nil {
		ce.AddDetail(detail)
	}
	return ce
}

func FromProtoReadRequest(p *lemonadev1.ReadRequest) domain.ReadRequest {
	if p == nil {
		return domain.ReadRequest{}
	}
	return domain.ReadRequest{
		SchemaVersion: p.GetSchemaVersion(),
		SpaceID:       p.GetSpaceId(),
		RequestID:     p.GetRequestId(),
		SignerKind:    p.GetSignerKind(),
		SignerID:      p.GetSignerId(),
		TargetService: p.GetTargetService(),
		RequestKind:   p.GetRequestKind(),
		TargetID:      p.GetTargetId(),
		Query:         p.GetQuery(),
		IssuedAt:      p.GetIssuedAt(),
		ExpiresAt:     p.GetExpiresAt(),
		Signature:     p.GetSignature(),
	}
}

func scopeToProto(s domain.NodeScope) *lemonadev1.NodeScope {
	return &lemonadev1.NodeScope{All: s.All, NodeIds: append([]string(nil), s.NodeIDs...)}
}

func scopeFromProto(s *lemonadev1.NodeScope) domain.NodeScope {
	if s == nil {
		return domain.NodeScope{}
	}
	return domain.NormalizeScope(domain.NodeScope{All: s.GetAll(), NodeIDs: s.GetNodeIds()})
}

func SignedSnapshotToProto(s *domain.SignedSnapshot) *lemonadev1.SignedDirectorySnapshot {
	if s == nil {
		return nil
	}
	return &lemonadev1.SignedDirectorySnapshot{
		SnapshotBytes: s.Blob,
		Signature:     s.Signature,
		DirectorySeq:  s.DirectorySeq,
		AuthVersion:   s.AuthVersion,
		IssuedAt:      s.IssuedAt,
		ValidUntil:    s.ValidUntil,
		Digest:        s.Digest,
	}
}

func DirectoryVersionToProto(v domain.DirectoryVersion) *lemonadev1.WatchDirectoryVersionResponse {
	return &lemonadev1.WatchDirectoryVersionResponse{
		SpaceId:      v.SpaceID,
		DirectorySeq: v.DirectorySeq,
		AuthVersion:  v.AuthVersion,
		Digest:       v.Digest,
		IssuedAt:     v.IssuedAt,
		ValidUntil:   v.ValidUntil,
	}
}

// ServeUnix listens on a 0600 Unix socket only (never TCP) and serves h2c.
func ServeUnix(ctx context.Context, socketPath string, handler http.Handler) error {
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = ln.Close()
		return domain.Err(domain.CodeInternal)
	}
	srv := &http.Server{
		Handler:           h2c.NewHandler(handler, &http2.Server{}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		_ = os.Remove(socketPath)
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return domain.Err(domain.CodeInternal)
	}
}
