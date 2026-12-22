package client

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/localspace"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
)

func UnixHTTPClient(socketPath string) *http.Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
	}
	return &http.Client{Transport: tr}
}

type Control struct {
	raw  lemonadev1connect.ControlServiceClient
	gate *ControlGate
}

func DialControl(socketPath string) *Control {
	return &Control{raw: lemonadev1connect.NewControlServiceClient(UnixHTTPClient(socketPath), "http://localhost")}
}

func (c *Control) Raw() lemonadev1connect.ControlServiceClient { return c.raw }

func (c *Control) InitializeSpace(ctx context.Context, req *lemonadev1.InitializeSpaceRequest) (*lemonadev1.InitializeSpaceResponse, error) {
	finish, err := c.admitGlobal(req.GetIdempotencyKey(), localspace.OpPairDevice)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.InitializeSpace(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) IssueInvite(ctx context.Context, req *lemonadev1.IssueInviteRequest) (*lemonadev1.IssueInviteResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpIssueInvite)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.IssueInvite(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) ClaimInvite(ctx context.Context, req *lemonadev1.ClaimInviteRequest) (*lemonadev1.ClaimInviteResponse, error) {
	finish, err := c.admitGlobal(claimOpKey(req.GetToken(), req.GetDevice().GetDeviceId()), localspace.OpPairDevice)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.ClaimInvite(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) ApproveInviteClaim(ctx context.Context, req *lemonadev1.ApproveInviteClaimRequest) (*lemonadev1.ApproveInviteClaimResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpPairDevice)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.ApproveInviteClaim(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) RevokeInvite(ctx context.Context, req *lemonadev1.RevokeInviteRequest) (*lemonadev1.RevokeInviteResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpRevokeSync)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.RevokeInvite(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) UpdateDeviceAuthorization(ctx context.Context, req *lemonadev1.UpdateDeviceAuthorizationRequest) (*lemonadev1.UpdateDeviceAuthorizationResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpDirectoryWrite)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.UpdateDeviceAuthorization(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) RevokeDevice(ctx context.Context, req *lemonadev1.RevokeDeviceRequest) (*lemonadev1.RevokeDeviceResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpRevokeSync)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.RevokeDevice(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) RegisterNode(ctx context.Context, req *lemonadev1.RegisterNodeRequest) (*lemonadev1.RegisterNodeResponse, error) {
	finish, err := c.admitGlobal(req.GetOwnerOpId(), localspace.OpDirectoryWrite)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.RegisterNode(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) RevokeNode(ctx context.Context, req *lemonadev1.RevokeNodeRequest) (*lemonadev1.RevokeNodeResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpRevokeSync)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.RevokeNode(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) UpdateNodeEndpoints(ctx context.Context, req *lemonadev1.UpdateNodeEndpointsRequest) (*lemonadev1.UpdateNodeEndpointsResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpRelayAuthorize)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.UpdateNodeEndpoints(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) IssueEnrollmentTicket(ctx context.Context, req *lemonadev1.IssueEnrollmentTicketRequest) (*lemonadev1.IssueEnrollmentTicketResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpDirectoryWrite)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.IssueEnrollmentTicket(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) HandoffEnrollmentTicket(ctx context.Context, req *lemonadev1.HandoffEnrollmentTicketRequest) (*lemonadev1.HandoffEnrollmentTicketResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpDirectoryWrite)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.HandoffEnrollmentTicket(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (c *Control) RevokeEnrollmentTicket(ctx context.Context, req *lemonadev1.RevokeEnrollmentTicketRequest) (*lemonadev1.RevokeEnrollmentTicketResponse, error) {
	finish, err := c.admitGlobal(req.GetOpId(), localspace.OpRevokeSync)
	if err != nil {
		return nil, err
	}
	res, err := c.raw.RevokeEnrollmentTicket(ctx, connect.NewRequest(req))
	if err = finish(err); err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// DomainErrorFromConnect extracts the stable domain code from a connect
// error returned by the local control/client RPCs.
func DomainErrorFromConnect(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := domain.AsError(err); ok {
		return err
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		for _, d := range ce.Details() {
			v, derr := d.Value()
			if derr != nil {
				continue
			}
			if ed, ok := v.(*lemonadev1.ErrorDetail); ok && ed.GetCode() != "" {
				if ed.GetRetryable() {
					return domain.ErrRetry(ed.GetCode())
				}
				if ed.GetVersion() != 0 {
					return domain.ErrVersion(ed.GetCode(), ed.GetVersion())
				}
				return domain.Err(ed.GetCode())
			}
		}
	}
	return err
}

func (c *Control) GetDirectorySnapshot(ctx context.Context, rr domain.ReadRequest) (*domain.SignedSnapshot, error) {
	res, err := c.raw.GetDirectorySnapshot(ctx, connect.NewRequest(&lemonadev1.GetDirectorySnapshotRequest{ReadRequest: ReadRequestProto(rr)}))
	if err != nil {
		return nil, err
	}
	return SignedSnapshotFromProto(res.Msg.GetSnapshot()), nil
}

func (c *Control) WatchDirectoryVersion(ctx context.Context, rr domain.ReadRequest) (*connect.ServerStreamForClient[lemonadev1.WatchDirectoryVersionResponse], error) {
	return c.raw.WatchDirectoryVersion(ctx, connect.NewRequest(&lemonadev1.WatchDirectoryVersionRequest{ReadRequest: ReadRequestProto(rr)}))
}

type Node struct {
	raw lemonadev1connect.NodeServiceClient
}

func DialNode(socketPath string) *Node {
	return &Node{raw: lemonadev1connect.NewNodeServiceClient(UnixHTTPClient(socketPath), "http://localhost")}
}

func NewNodeFromRaw(raw lemonadev1connect.NodeServiceClient) *Node {
	return &Node{raw: raw}
}

func (n *Node) Raw() lemonadev1connect.NodeServiceClient { return n.raw }

func (n *Node) SubmitCommand(ctx context.Context, env domain.CommandEnvelope) (*lemonadev1.SubmitCommandResponse, error) {
	res, err := n.raw.SubmitCommand(ctx, connect.NewRequest(&lemonadev1.SubmitCommandRequest{Command: CommandToProto(env)}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (n *Node) GetCommandResult(ctx context.Context, rr domain.ReadRequest, commandID string) (*lemonadev1.SubmitCommandResponse, error) {
	res, err := n.raw.GetCommandResult(ctx, connect.NewRequest(&lemonadev1.GetCommandResultRequest{ReadRequest: ReadRequestProto(rr), CommandId: commandID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetResult(), nil
}

func (n *Node) GetSnapshot(ctx context.Context, rr domain.ReadRequest, streamID, sessionID string) (*lemonadev1.SnapshotView, error) {
	res, err := n.raw.GetSnapshot(ctx, connect.NewRequest(&lemonadev1.GetSnapshotRequest{ReadRequest: ReadRequestProto(rr), StreamId: streamID, SessionId: sessionID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetSnapshot(), nil
}

func (n *Node) SubscribeEvents(ctx context.Context, rr domain.ReadRequest, streamID string, afterSeq uint64) (*connect.ServerStreamForClient[lemonadev1.SubscribeEventsResponse], error) {
	return n.raw.SubscribeEvents(ctx, connect.NewRequest(&lemonadev1.SubscribeEventsRequest{ReadRequest: ReadRequestProto(rr), StreamId: streamID, AfterSeq: afterSeq}))
}

func (n *Node) GetSession(ctx context.Context, rr domain.ReadRequest, sessionID string) (*lemonadev1.SessionView, error) {
	res, err := n.raw.GetSession(ctx, connect.NewRequest(&lemonadev1.GetSessionRequest{ReadRequest: ReadRequestProto(rr), SessionId: sessionID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetSession(), nil
}

func (n *Node) ListApprovals(ctx context.Context, rr domain.ReadRequest, sessionID string) ([]*lemonadev1.ApprovalView, error) {
	res, err := n.raw.ListApprovals(ctx, connect.NewRequest(&lemonadev1.ListApprovalsRequest{ReadRequest: ReadRequestProto(rr), SessionId: sessionID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetApprovals(), nil
}

func (n *Node) ListAgents(ctx context.Context, rr domain.ReadRequest) ([]*lemonadev1.AgentView, error) {
	res, err := n.raw.ListAgents(ctx, connect.NewRequest(&lemonadev1.ListAgentsRequest{ReadRequest: ReadRequestProto(rr)}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetAgents(), nil
}

func (n *Node) ListObservedSessions(ctx context.Context, rr domain.ReadRequest, adapterName string) (*lemonadev1.ListObservedSessionsResponse, error) {
	res, err := n.raw.ListObservedSessions(ctx, connect.NewRequest(&lemonadev1.ListObservedSessionsRequest{ReadRequest: ReadRequestProto(rr), Adapter: adapterName}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (n *Node) ListManagedSessions(ctx context.Context, rr domain.ReadRequest) ([]*lemonadev1.SessionView, error) {
	res, err := n.raw.ListManagedSessions(ctx, connect.NewRequest(&lemonadev1.ListManagedSessionsRequest{ReadRequest: ReadRequestProto(rr)}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetSessions(), nil
}

func (n *Node) GetObservedSession(ctx context.Context, rr domain.ReadRequest, adapterName, nativeSessionID string) (*lemonadev1.GetObservedSessionResponse, error) {
	res, err := n.raw.GetObservedSession(ctx, connect.NewRequest(&lemonadev1.GetObservedSessionRequest{ReadRequest: ReadRequestProto(rr), Adapter: adapterName, NativeSessionId: nativeSessionID}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// WorkspaceView is a read-only view of a resolved workspace. It deliberately
// omits filesystem paths, raw git output, and secrets.
type WorkspaceView struct {
	SpecID    string
	AttemptID string
	Worktrees []WorktreeView
	Prefixes  map[string][]string
}

type WorktreeView struct {
	WorktreeID   string
	RepositoryID string
	AttemptID    string
	BaseSHA      string
	HeadSHA      string
	TreeSHA      string
	Branch       string
	Status       string
	Clean        bool
}

type WorktreeLeaseView struct {
	LeaseID       string
	WorktreeID    string
	RepositoryID  string
	AttemptID     string
	SessionID     string
	Epoch         uint64
	State         string
	ExpiresAt     int64
	CheckpointSeq uint64
}

type WorkspaceCheckpointView struct {
	CheckpointID   string
	WorktreeID     string
	LeaseID        string
	HeadSHA        string
	TreeSHA        string
	UntrackedFiles []string
	EventCursor    string
	Seq            uint64
	CreatedAt      int64
}

func workspaceViewFromProto(p *lemonadev1.WorkspaceView) *WorkspaceView {
	if p == nil {
		return nil
	}
	v := &WorkspaceView{SpecID: p.GetSpecId(), AttemptID: p.GetAttemptId(), Prefixes: make(map[string][]string)}
	for _, w := range p.GetWorktrees() {
		v.Worktrees = append(v.Worktrees, WorktreeView{
			WorktreeID: w.GetWorktreeId(), RepositoryID: w.GetRepositoryId(), AttemptID: w.GetAttemptId(),
			BaseSHA: w.GetBaseSha(), HeadSHA: w.GetHeadSha(), TreeSHA: w.GetTreeSha(),
			Branch: w.GetBranch(), Status: w.GetStatus(), Clean: w.GetClean(),
		})
	}
	for _, pg := range p.GetPrefixes() {
		v.Prefixes[pg.GetRepositoryId()] = append([]string(nil), pg.GetPathPrefixes()...)
	}
	return v
}

func worktreeViewFromProto(p *lemonadev1.WorktreeView) *WorktreeView {
	if p == nil {
		return nil
	}
	return &WorktreeView{
		WorktreeID: p.GetWorktreeId(), RepositoryID: p.GetRepositoryId(), AttemptID: p.GetAttemptId(),
		BaseSHA: p.GetBaseSha(), HeadSHA: p.GetHeadSha(), TreeSHA: p.GetTreeSha(),
		Branch: p.GetBranch(), Status: p.GetStatus(), Clean: p.GetClean(),
	}
}

func leaseViewFromProto(p *lemonadev1.WorktreeLeaseView) *WorktreeLeaseView {
	if p == nil {
		return nil
	}
	return &WorktreeLeaseView{
		LeaseID: p.GetLeaseId(), WorktreeID: p.GetWorktreeId(), RepositoryID: p.GetRepositoryId(),
		AttemptID: p.GetAttemptId(), SessionID: p.GetSessionId(), Epoch: p.GetEpoch(),
		State: p.GetState(), ExpiresAt: p.GetExpiresAt(), CheckpointSeq: p.GetCheckpointSeq(),
	}
}

func checkpointViewFromProto(p *lemonadev1.WorkspaceCheckpointView) WorkspaceCheckpointView {
	return WorkspaceCheckpointView{
		CheckpointID: p.GetCheckpointId(), WorktreeID: p.GetWorktreeId(), LeaseID: p.GetLeaseId(),
		HeadSHA: p.GetHeadSha(), TreeSHA: p.GetTreeSha(),
		UntrackedFiles: append([]string(nil), p.GetUntrackedFiles()...),
		EventCursor:    p.GetEventCursor(), Seq: p.GetSeq(), CreatedAt: p.GetCreatedAt(),
	}
}

var safeBindingDriftCodes = map[string]string{
	"原执行位置已不可用":    "workspace_missing",
	"执行位置已变更":      "workspace_moved",
	"基线已发生变化":      "workspace_base_changed",
	"执行位置发生变化":     "workspace_drift_detected",
	"重新确认位置时出现冲突":  "workspace_rebind_conflict",
	"位置信息已过期":      "workspace_stale",
	"当前会话无法重新确认位置": "unsupported_rebind",
	"执行位置需要重新确认":   "workspace_generation_mismatch",
}

func bindingDriftCode(text string) string {
	if code, ok := safeBindingDriftCodes[text]; ok {
		return code
	}
	return "workspace_generation_mismatch"
}

// WorkspaceBindingFromProto maps a node's safe binding summary into the domain
// shapes used by the desktop read model. A missing summary or status returns
// nils; the client never synthesizes a binding from a path or a guess.
func WorkspaceBindingFromProto(p *lemonadev1.WorkspaceBindingSummary) (*domain.WorkspaceBinding, *domain.WorkspaceRef, *domain.WorkspaceRef) {
	if p == nil {
		return nil, nil, nil
	}
	var binding *domain.WorkspaceBinding
	if domain.ValidWorkspaceBindingStatus(p.GetStatus()) {
		reasons := make([]string, 0, len(p.GetDriftReasons()))
		for _, text := range p.GetDriftReasons() {
			reasons = append(reasons, bindingDriftCode(text))
		}
		binding = &domain.WorkspaceBinding{
			Status:          p.GetStatus(),
			Generation:      p.GetGeneration(),
			LeaseEpoch:      p.GetLeaseEpoch(),
			LastConfirmedAt: p.GetLastConfirmedAt(),
			DriftReasons:    reasons,
		}
	}
	return binding, workspaceRefSummaryFromProto(p.GetRequestedRef()), workspaceRefSummaryFromProto(p.GetExecutionRef())
}

func workspaceRefSummaryFromProto(p *lemonadev1.WorkspaceRefSummary) *domain.WorkspaceRef {
	if p == nil {
		return nil
	}
	ref := &domain.WorkspaceRef{
		WorkspaceID:         safeBindingLabel(p.GetWorkspaceId()),
		CwdHandle:           safeBindingLabel(p.GetCwdHandle()),
		IsolationPreference: safeBindingLabel(p.GetIsolationPreference()),
		VerifiedAt:          safeBindingLabel(p.GetVerifiedAt()),
	}
	for _, wt := range p.GetWorktrees() {
		repo := safeBindingRepoLabel(wt.GetRepositoryId())
		if repo == "" {
			continue
		}
		ref.Worktrees = append(ref.Worktrees, domain.WorktreeRef{
			RepositoryID: repo,
			BaseSHA:      safeBindingLabel(wt.GetBaseSha()),
		})
	}
	return ref
}

func safeBindingRepoLabel(value string) string {
	if value == "" || len(value) > 256 || strings.ContainsAny(value, "\\ \t\r\n") ||
		strings.Contains(value, "..") || strings.Contains(value, "://") ||
		strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") ||
		strings.Count(value, "/") > 1 {
		return ""
	}
	return value
}

func safeBindingLabel(value string) string {
	if value == "" || len(value) > 256 || strings.ContainsAny(value, "/\\\t\r\n ") || strings.Contains(value, "..") {
		return ""
	}
	return value
}

func (n *Node) GetWorkspace(ctx context.Context, rr domain.ReadRequest, specID string) (*WorkspaceView, error) {
	res, err := n.raw.GetWorkspace(ctx, connect.NewRequest(&lemonadev1.GetWorkspaceRequest{ReadRequest: ReadRequestProto(rr), SpecId: specID}))
	if err != nil {
		return nil, err
	}
	return workspaceViewFromProto(res.Msg.GetWorkspace()), nil
}

func (n *Node) GetWorktree(ctx context.Context, rr domain.ReadRequest, worktreeID string) (*WorktreeView, error) {
	res, err := n.raw.GetWorktree(ctx, connect.NewRequest(&lemonadev1.GetWorktreeRequest{ReadRequest: ReadRequestProto(rr), WorktreeId: worktreeID}))
	if err != nil {
		return nil, err
	}
	return worktreeViewFromProto(res.Msg.GetWorktree()), nil
}

func (n *Node) GetLease(ctx context.Context, rr domain.ReadRequest, leaseID string) (*WorktreeLeaseView, error) {
	res, err := n.raw.GetLease(ctx, connect.NewRequest(&lemonadev1.GetLeaseRequest{ReadRequest: ReadRequestProto(rr), LeaseId: leaseID}))
	if err != nil {
		return nil, err
	}
	return leaseViewFromProto(res.Msg.GetLease()), nil
}

func (n *Node) ListCheckpoints(ctx context.Context, rr domain.ReadRequest, worktreeID string) ([]WorkspaceCheckpointView, error) {
	res, err := n.raw.ListCheckpoints(ctx, connect.NewRequest(&lemonadev1.ListCheckpointsRequest{ReadRequest: ReadRequestProto(rr), WorktreeId: worktreeID}))
	if err != nil {
		return nil, err
	}
	var out []WorkspaceCheckpointView
	for _, c := range res.Msg.GetCheckpoints() {
		out = append(out, checkpointViewFromProto(c))
	}
	return out, nil
}

func SignedSnapshotFromProto(p *lemonadev1.SignedDirectorySnapshot) *domain.SignedSnapshot {
	if p == nil {
		return nil
	}
	return &domain.SignedSnapshot{
		Blob: p.GetSnapshotBytes(), Signature: p.GetSignature(), Digest: p.GetDigest(),
		DirectorySeq: p.GetDirectorySeq(), AuthVersion: p.GetAuthVersion(),
		IssuedAt: p.GetIssuedAt(), ValidUntil: p.GetValidUntil(),
	}
}

func ReadRequestProto(rr domain.ReadRequest) *lemonadev1.ReadRequest {
	return &lemonadev1.ReadRequest{
		SchemaVersion: rr.SchemaVersion, SpaceId: rr.SpaceID, RequestId: rr.RequestID,
		SignerKind: rr.SignerKind, SignerId: rr.SignerID, TargetService: rr.TargetService,
		RequestKind: rr.RequestKind, TargetId: rr.TargetID, Query: rr.Query,
		IssuedAt: rr.IssuedAt, ExpiresAt: rr.ExpiresAt, Signature: rr.Signature,
	}
}

func CommandToProto(env domain.CommandEnvelope) *lemonadev1.CommandEnvelope {
	return &lemonadev1.CommandEnvelope{
		SchemaVersion: env.SchemaVersion, SpaceId: env.SpaceID, CommandId: env.CommandID, Type: env.Type,
		Target:   &lemonadev1.CommandTarget{NodeId: env.Target.NodeID, SessionId: env.Target.SessionID, IncarnationId: env.Target.IncarnationID},
		Actor:    &lemonadev1.CommandActor{Kind: env.Actor.Kind, Id: env.Actor.ID, DeviceId: env.Actor.DeviceID},
		IssuedAt: env.IssuedAt, ExpiresAt: env.ExpiresAt,
		Preconditions: &lemonadev1.CommandPreconditions{
			Epoch: env.Preconditions.Epoch, State: env.Preconditions.State, ExpectedSeq: env.Preconditions.ExpectedSeq,
			WorkspaceGeneration: env.Preconditions.WorkspaceGeneration, LeaseEpoch: env.Preconditions.LeaseEpoch,
		},
		Payload: env.Payload, PayloadHash: env.PayloadHash, SignerId: env.SignerID, Signature: env.Signature,
	}
}

// Identity is a device or node key pair loaded from the KeyStore.
type Identity struct {
	ID     string
	EdPriv []byte
	EdPub  []byte
	XPriv  []byte
	XPub   []byte
}

func LoadOrCreateIdentity(ctx context.Context, ks keystore.KeyStore, id string) (*Identity, error) {
	edPriv, err := ks.GetOrCreate(ctx, id, keystore.KindEd25519)
	if err != nil {
		return nil, err
	}
	edPub, err := ks.PublicKey(ctx, id, keystore.KindEd25519)
	if err != nil {
		return nil, err
	}
	xPriv, err := ks.GetOrCreate(ctx, id, keystore.KindX25519)
	if err != nil {
		return nil, err
	}
	xPub, err := ks.PublicKey(ctx, id, keystore.KindX25519)
	if err != nil {
		return nil, err
	}
	return &Identity{ID: id, EdPriv: edPriv, EdPub: edPub, XPriv: xPriv, XPub: xPub}, nil
}

func (d *Identity) ProtoKeys() *lemonadev1.DevicePublicKeys {
	return &lemonadev1.DevicePublicKeys{DeviceId: d.ID, Ed25519PublicKey: d.EdPub, X25519PublicKey: d.XPub}
}

func (d *Identity) SignedInitRequest(spaceName, nonce, idemKey string, issuedAt, expiresAt int64) (*lemonadev1.InitializeSpaceRequest, error) {
	sig, err := domain.SignInitProof(d.EdPriv, spaceName, d.ID, d.EdPub, d.XPub, nonce, issuedAt, expiresAt, idemKey)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.InitializeSpaceRequest{
		SpaceName: spaceName, Device: d.ProtoKeys(), Nonce: nonce,
		IssuedAt: issuedAt, ExpiresAt: expiresAt, IdempotencyKey: idemKey, Signature: sig,
	}, nil
}

func (d *Identity) SignedClaimRequest(token, nonce string, issuedAt, expiresAt int64) (*lemonadev1.ClaimInviteRequest, error) {
	digest, err := domain.InviteTokenDigest(token)
	if err != nil {
		return nil, err
	}
	sig, err := domain.SignClaimProof(d.EdPriv, digest, d.ID, d.EdPub, d.XPub, nonce, issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.ClaimInviteRequest{
		Token: token, Device: d.ProtoKeys(), Nonce: nonce,
		IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: sig,
	}, nil
}

func (d *Identity) signOp(spaceID, opID, opType, targetID string, payload []byte, issuedAt, expiresAt int64) ([]byte, error) {
	op := domain.SpaceOp{SpaceID: spaceID, OpID: opID, OpType: opType, DeviceID: d.ID, IssuedAt: issuedAt, ExpiresAt: expiresAt, TargetID: targetID, Payload: payload}
	return domain.SignSpaceOp(d.EdPriv, op)
}

func (d *Identity) SignedIssueInviteRequest(spaceID, opID, role string, scope domain.NodeScope, issuedAt, expiresAt int64) (*lemonadev1.IssueInviteRequest, error) {
	scope = domain.NormalizeScope(scope)
	sig, err := d.signOp(spaceID, opID, "issue_invite", "", domain.EncodeIssueInvitePayload(role, scope), issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.IssueInviteRequest{
		SpaceId: spaceID, OpId: opID, DeviceId: d.ID, Role: role,
		NodeScope: &lemonadev1.NodeScope{All: scope.All, NodeIds: scope.NodeIDs},
		IssuedAt:  issuedAt, ExpiresAt: expiresAt, Signature: sig,
	}, nil
}

func (d *Identity) SignedApproveInviteClaimRequest(spaceID, opID, claimID string, issuedAt, expiresAt int64) (*lemonadev1.ApproveInviteClaimRequest, error) {
	sig, err := d.signOp(spaceID, opID, "approve_invite_claim", claimID, domain.EncodeApproveClaimPayload(claimID), issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.ApproveInviteClaimRequest{SpaceId: spaceID, OpId: opID, DeviceId: d.ID, ClaimId: claimID, IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: sig}, nil
}

func (d *Identity) SignedRevokeInviteRequest(spaceID, opID, inviteID string, issuedAt, expiresAt int64) (*lemonadev1.RevokeInviteRequest, error) {
	sig, err := d.signOp(spaceID, opID, "revoke_invite", inviteID, domain.EncodeRevokeInvitePayload(inviteID), issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.RevokeInviteRequest{SpaceId: spaceID, OpId: opID, DeviceId: d.ID, InviteId: inviteID, IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: sig}, nil
}

func (d *Identity) SignedUpdateDeviceAuthorizationRequest(spaceID, opID, targetDeviceID, role string, scope domain.NodeScope, issuedAt, expiresAt int64) (*lemonadev1.UpdateDeviceAuthorizationRequest, error) {
	scope = domain.NormalizeScope(scope)
	sig, err := d.signOp(spaceID, opID, "update_device_authorization", targetDeviceID, domain.EncodeUpdateAuthPayload(targetDeviceID, role, scope), issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.UpdateDeviceAuthorizationRequest{
		SpaceId: spaceID, OpId: opID, DeviceId: d.ID, TargetDeviceId: targetDeviceID, Role: role,
		NodeScope: &lemonadev1.NodeScope{All: scope.All, NodeIds: scope.NodeIDs},
		IssuedAt:  issuedAt, ExpiresAt: expiresAt, Signature: sig,
	}, nil
}

func (d *Identity) SignedRevokeDeviceRequest(spaceID, opID, targetDeviceID string, issuedAt, expiresAt int64) (*lemonadev1.RevokeDeviceRequest, error) {
	sig, err := d.signOp(spaceID, opID, "revoke_device", targetDeviceID, domain.EncodeRevokeDevicePayload(targetDeviceID), issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.RevokeDeviceRequest{SpaceId: spaceID, OpId: opID, DeviceId: d.ID, TargetDeviceId: targetDeviceID, IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: sig}, nil
}

func (d *Identity) SignedRevokeNodeRequest(spaceID, opID, nodeID string, issuedAt, expiresAt int64) (*lemonadev1.RevokeNodeRequest, error) {
	sig, err := d.signOp(spaceID, opID, "revoke_node", nodeID, domain.EncodeRevokeNodePayload(nodeID), issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.RevokeNodeRequest{SpaceId: spaceID, OpId: opID, DeviceId: d.ID, NodeId: nodeID, IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: sig}, nil
}

// EnrollmentTicketFields are the ticket binding dimensions sent with the
// atomic registration RPC. TicketBody is secret and never logged or persisted
// in job diagnostics.
type EnrollmentTicketFields struct {
	TicketID          string
	TicketBody        string
	BootstrapID       string
	DeviceTag         string
	OperatorTag       string
	TargetRegion      string
	PermissionCeiling string
	RequestedRole     string
}

// SignedRegisterNodeRequest builds the owner-authorized registration carrying
// the node's self-signed proof.
func (d *Identity) SignedRegisterNodeRequest(spaceID, nodeID string, nodeEdPub, nodeXPub []byte, name, nodeNonce string, nodeIssuedAt, nodeExpiresAt int64, nodeSignature []byte, ownerOpID string, ownerIssuedAt, ownerExpiresAt int64) (*lemonadev1.RegisterNodeRequest, error) {
	return d.SignedRegisterNodeWithTicketRequest(spaceID, nodeID, nodeEdPub, nodeXPub, name, nodeNonce,
		nodeIssuedAt, nodeExpiresAt, nodeSignature, ownerOpID, ownerIssuedAt, ownerExpiresAt, EnrollmentTicketFields{})
}

// SignedRegisterNodeWithTicketRequest builds the owner-authorized registration
// carrying the node proof and atomic enrollment ticket fields.
func (d *Identity) SignedRegisterNodeWithTicketRequest(spaceID, nodeID string, nodeEdPub, nodeXPub []byte, name, nodeNonce string, nodeIssuedAt, nodeExpiresAt int64, nodeSignature []byte, ownerOpID string, ownerIssuedAt, ownerExpiresAt int64, ticket EnrollmentTicketFields) (*lemonadev1.RegisterNodeRequest, error) {
	payload := domain.EncodeRegisterNodePayload(spaceID, nodeID, nodeEdPub, nodeXPub, name, nodeNonce, nodeIssuedAt, nodeExpiresAt)
	sig, err := d.signOp(spaceID, ownerOpID, "register_node", nodeID, payload, ownerIssuedAt, ownerExpiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.RegisterNodeRequest{
		SpaceId: spaceID, NodeId: nodeID, Ed25519PublicKey: nodeEdPub, X25519PublicKey: nodeXPub,
		Name: name, Nonce: nodeNonce, NodeIssuedAt: nodeIssuedAt, NodeExpiresAt: nodeExpiresAt, NodeSignature: nodeSignature,
		OwnerOpId: ownerOpID, OwnerDeviceId: d.ID, OwnerIssuedAt: ownerIssuedAt, OwnerExpiresAt: ownerExpiresAt, OwnerSignature: sig,
		TicketId: ticket.TicketID, TicketBody: ticket.TicketBody, TicketBootstrapId: ticket.BootstrapID,
		TicketDeviceTag: ticket.DeviceTag, TicketOperatorTag: ticket.OperatorTag,
		TicketTargetRegion: ticket.TargetRegion, TicketPermissionCeiling: ticket.PermissionCeiling,
		TicketRequestedRole: ticket.RequestedRole,
	}, nil
}

func (d *Identity) SignedIssueEnrollmentTicketRequest(spaceID, opID, bootstrapID, deviceTag, operatorTag, targetRegion, permissionCeiling string, issuedAt, expiresAt int64) (*lemonadev1.IssueEnrollmentTicketRequest, error) {
	payload := domain.EncodeIssueEnrollmentTicketPayload(bootstrapID, deviceTag, operatorTag, targetRegion, permissionCeiling)
	sig, err := d.signOp(spaceID, opID, "issue_enrollment_ticket", bootstrapID, payload, issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.IssueEnrollmentTicketRequest{
		SpaceId: spaceID, OpId: opID, DeviceId: d.ID, BootstrapId: bootstrapID,
		DeviceTag: deviceTag, OperatorTag: operatorTag, TargetRegion: targetRegion,
		PermissionCeiling: permissionCeiling, IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: sig,
	}, nil
}

func (d *Identity) SignedHandoffEnrollmentTicketRequest(spaceID, opID, ticketID string, issuedAt, expiresAt int64) (*lemonadev1.HandoffEnrollmentTicketRequest, error) {
	sig, err := d.signOp(spaceID, opID, "handoff_enrollment_ticket", ticketID, domain.EncodeHandoffEnrollmentTicketPayload(ticketID), issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.HandoffEnrollmentTicketRequest{
		SpaceId: spaceID, OpId: opID, DeviceId: d.ID, TicketId: ticketID,
		IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: sig,
	}, nil
}

func (d *Identity) SignedRevokeEnrollmentTicketRequest(spaceID, opID, ticketID string, issuedAt, expiresAt int64) (*lemonadev1.RevokeEnrollmentTicketRequest, error) {
	sig, err := d.signOp(spaceID, opID, "revoke_enrollment_ticket", ticketID, domain.EncodeRevokeEnrollmentTicketPayload(ticketID), issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	return &lemonadev1.RevokeEnrollmentTicketRequest{
		SpaceId: spaceID, OpId: opID, DeviceId: d.ID, TicketId: ticketID,
		IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: sig,
	}, nil
}

func (d *Identity) SignNodeRegistration(spaceID, nodeID string, nodeEdPub, nodeXPub []byte, name, nonce string, issuedAt, expiresAt int64) ([]byte, error) {
	return domain.SignNodeRegistration(d.EdPriv, spaceID, nodeID, nodeEdPub, nodeXPub, name, nonce, issuedAt, expiresAt)
}

// SignedReadRequest creates a domain read request signed by this identity.
func (d *Identity) SignedReadRequest(signerKind, spaceID, targetService, requestKind, targetID string, query []byte, issuedAt, expiresAt int64) (domain.ReadRequest, error) {
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: spaceID, RequestID: domain.NewID("req"), SignerKind: signerKind,
		SignerID: d.ID, TargetService: targetService, RequestKind: requestKind, TargetID: targetID,
		Query: query, IssuedAt: issuedAt, ExpiresAt: expiresAt,
	}
	if err := domain.SignReadRequest(d.EdPriv, &rr); err != nil {
		return domain.ReadRequest{}, err
	}
	return rr, nil
}

// SignedCommand signs a command envelope for this device.
func (d *Identity) SignedCommand(spaceID, commandID, cmdType string, target domain.CommandTarget, preconditions domain.CommandPreconditions, payload []byte, issuedAt, expiresAt int64) (domain.CommandEnvelope, error) {
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: spaceID, CommandID: commandID, Type: cmdType, Target: target,
		Actor:    domain.CommandActor{Kind: "device", ID: d.ID, DeviceID: d.ID},
		IssuedAt: issuedAt, ExpiresAt: expiresAt, Preconditions: preconditions,
		Payload: payload, PayloadHash: domain.SHA256(payload), SignerID: d.ID,
	}
	if err := domain.SignCommandEnvelope(d.EdPriv, &env); err != nil {
		return domain.CommandEnvelope{}, err
	}
	return env, nil
}

// DirectoryReader implements the node runtime DirectoryClient using a node
// identity and control client.
type DirectoryReader struct {
	Control *Control
	Node    *Identity
	SpaceID string
	Clock   domain.Clock
}

func (r *DirectoryReader) GetDirectorySnapshot(ctx context.Context, rr domain.ReadRequest) (*domain.SignedSnapshot, error) {
	if r.Clock == nil {
		r.Clock = domain.RealClock{}
	}
	if rr.RequestID == "" {
		now := domain.NowMillis(r.Clock)
		var err error
		rr, err = r.Node.SignedReadRequest(domain.SignerKindNode, r.SpaceID, domain.TargetServiceControl, domain.RequestKindDirectorySnapshot, "", nil, now, now+int64(5*time.Minute/time.Millisecond))
		if err != nil {
			return nil, err
		}
	}
	return r.Control.GetDirectorySnapshot(ctx, rr)
}

// SignedUpdateNodeEndpointsRequest builds a signed node endpoint update RPC.
func (d *Identity) SignedUpdateNodeEndpointsRequest(spaceID, nodeID, opID string, endpoints []domain.EndpointHint, issuedAt, expiresAt int64) (*lemonadev1.UpdateNodeEndpointsRequest, error) {
	nonceRaw := make([]byte, 16)
	if _, err := rand.Read(nonceRaw); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	u := domain.NodeEndpointUpdate{
		SchemaVersion: 1, SpaceID: spaceID, NodeID: nodeID, OpID: opID,
		Endpoints: append([]domain.EndpointHint(nil), endpoints...),
		Nonce:     base64.RawURLEncoding.EncodeToString(nonceRaw), IssuedAt: issuedAt, ExpiresAt: expiresAt,
	}
	if err := domain.SignNodeEndpointUpdate(ed25519.PrivateKey(d.EdPriv), &u); err != nil {
		return nil, err
	}
	protoEndpoints := make([]*lemonadev1.EndpointHint, 0, len(endpoints))
	for _, ep := range endpoints {
		protoEndpoints = append(protoEndpoints, &lemonadev1.EndpointHint{Kind: ep.Kind, Address: ep.Address})
	}
	return &lemonadev1.UpdateNodeEndpointsRequest{
		SpaceId: spaceID, NodeId: nodeID, OpId: opID, Endpoints: protoEndpoints,
		Nonce: u.Nonce, IssuedAt: issuedAt, ExpiresAt: expiresAt, Signature: u.Signature,
	}, nil
}

// TicketCommandInput describes a signed control-plane ticket command.
type TicketCommandInput struct {
	CommandID  string
	Type       string
	SpaceID    string
	Target     domain.CommandTarget
	Payload    domain.TicketCommandPayload
	IssuedAt   int64
	ExpiresAt  int64
	SignerKind string
}

// SubmitTicketCommand signs a lemonade.command.v1 envelope and submits it to
// the control plane. The offline gate pauses global writes before signing.
func (c *Control) SubmitTicketCommand(ctx context.Context, identity *Identity, in TicketCommandInput) (*TicketResult, error) {
	finish, err := c.admitGlobal(in.CommandID, localspace.OpNewTicket)
	if err != nil {
		return nil, err
	}
	payload := domain.EncodeTicketCommandPayload(in.Payload)
	signerKind := in.SignerKind
	if signerKind == "" {
		signerKind = domain.SignerKindDevice
	}
	actorID := identity.ID
	actorDeviceID := identity.ID
	if signerKind == domain.SignerKindNode {
		actorDeviceID = ""
	}
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: in.SpaceID, CommandID: in.CommandID, Type: in.Type,
		Target: in.Target, Actor: domain.CommandActor{Kind: signerKind, ID: actorID, DeviceID: actorDeviceID},
		IssuedAt: in.IssuedAt, ExpiresAt: in.ExpiresAt, Payload: payload,
		PayloadHash: domain.SHA256(payload), SignerID: identity.ID,
	}
	if err := domain.SignCommandEnvelope(ed25519.PrivateKey(identity.EdPriv), &env); err != nil {
		_ = finish(err)
		return nil, err
	}
	wire := &lemonadev1.CommandEnvelopeWire{
		SchemaVersion: env.SchemaVersion, SpaceId: env.SpaceID, CommandId: env.CommandID, Type: env.Type,
		TargetNodeId: env.Target.NodeID, TargetSessionId: env.Target.SessionID, TargetIncarnationId: env.Target.IncarnationID,
		ActorKind: env.Actor.Kind, ActorId: env.Actor.ID, ActorDeviceId: env.Actor.DeviceID,
		IssuedAt: env.IssuedAt, ExpiresAt: env.ExpiresAt,
		PreconditionEpoch: env.Preconditions.Epoch, PreconditionState: env.Preconditions.State, PreconditionExpectedSeq: env.Preconditions.ExpectedSeq,
		PreconditionWorkspaceGeneration: env.Preconditions.WorkspaceGeneration, PreconditionLeaseEpoch: env.Preconditions.LeaseEpoch,
		Payload: env.Payload, PayloadHash: env.PayloadHash, SignerId: env.SignerID, Signature: env.Signature,
	}
	res, err := c.raw.SubmitTicketCommand(ctx, connect.NewRequest(&lemonadev1.SubmitTicketCommandRequest{Envelope: wire}))
	if err = finish(err); err != nil {
		return nil, err
	}
	m := res.Msg
	return &TicketResult{
		TicketID: m.GetTicketId(), AttemptID: m.GetAttemptId(), BundleID: m.GetBundleId(),
		DecisionID: m.GetDecisionId(), State: m.GetState(), Replayed: m.GetReplayed(),
	}, nil
}

// SubmitEvidenceBundle forwards a node-collected bundle through the signed
// control command surface. The caller verifies raw artifact digests first;
// control verifies the bundle digest on ingest.
func (c *Control) SubmitEvidenceBundle(ctx context.Context, identity *Identity, spaceID string, bundle domain.EvidenceBundleShape) (*TicketResult, error) {
	now := time.Now()
	return c.SubmitTicketCommand(ctx, identity, TicketCommandInput{
		CommandID:  domain.NewID("cmd"),
		Type:       domain.CommandTypeEvidenceIngest,
		SpaceID:    spaceID,
		Payload:    domain.TicketCommandPayload{Bundle: &bundle},
		IssuedAt:   now.UnixMilli(),
		ExpiresAt:  now.Add(5 * time.Minute).UnixMilli(),
		SignerKind: domain.SignerKindNode,
	})
}

// SubmitDelivery submits a verified evidence bundle for review through the
// signed control command surface. It is called after the bundle is ingested.
func (c *Control) SubmitDelivery(ctx context.Context, identity *Identity, spaceID, ticketID, bundleID string) (*TicketResult, error) {
	now := time.Now()
	return c.SubmitTicketCommand(ctx, identity, TicketCommandInput{
		CommandID: domain.NewID("cmd"),
		Type:      domain.CommandTypeDeliverySubmit,
		SpaceID:   spaceID,
		Payload:   domain.TicketCommandPayload{TicketID: ticketID, BundleID: bundleID},
		IssuedAt:  now.UnixMilli(),
		ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
	})
}

// TicketResult mirrors the control result without importing control into client.
type TicketResult struct {
	TicketID   string
	AttemptID  string
	BundleID   string
	DecisionID string
	State      string
	Replayed   bool
}

// ReadTicket signs a lemonade.read-request.v1 request and returns the
// user-facing ticket view JSON.
func (c *Control) ReadTicket(ctx context.Context, identity *Identity, spaceID, kind, targetID string, issuedAt, expiresAt int64) ([]byte, error) {
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: spaceID, RequestID: domain.NewID("read"),
		SignerKind: domain.SignerKindDevice, SignerID: identity.ID, TargetService: domain.TargetServiceControl,
		RequestKind: kind, TargetID: targetID, IssuedAt: issuedAt, ExpiresAt: expiresAt,
	}
	if err := domain.SignReadRequest(ed25519.PrivateKey(identity.EdPriv), &rr); err != nil {
		return nil, err
	}
	wire := &lemonadev1.ReadRequestWire{
		SchemaVersion: rr.SchemaVersion, SpaceId: rr.SpaceID, RequestId: rr.RequestID,
		SignerKind: rr.SignerKind, SignerId: rr.SignerID, TargetService: rr.TargetService,
		RequestKind: rr.RequestKind, TargetId: rr.TargetID, Query: rr.Query,
		IssuedAt: rr.IssuedAt, ExpiresAt: rr.ExpiresAt, Signature: rr.Signature,
	}
	res, err := c.raw.ReadTicket(ctx, connect.NewRequest(&lemonadev1.ReadTicketRequest{ReadRequest: wire}))
	if err != nil {
		return nil, DomainErrorFromConnect(err)
	}
	return []byte(res.Msg.GetPayloadJson()), nil
}
