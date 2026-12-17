package localapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/control"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

type localEnv struct {
	dir        string
	clock      *domain.FakeClock
	ctrlSvc    *control.Service
	ctrlClient *client.Control
	node       *runtime.Node
	nodeClient *client.Node
	owner      *client.Identity
	collab     *client.Identity
	spaceID    string
	authPub    []byte
	nodeID     string
	nodeIdent  *client.Identity
}

func shortTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func startTestUnix(t *testing.T, sock string, mux *http.ServeMux) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- ServeUnix(ctx, sock, mux) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fi, err := os.Stat(sock); err == nil && fi.Mode()&os.ModeSocket != 0 {
			conn, derr := net.DialTimeout("unix", sock, 100*time.Millisecond)
			if derr == nil {
				_ = conn.Close()
				break
			}
		}
		select {
		case err := <-errCh:
			t.Fatalf("ServeUnix exited: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("socket not ready: %v", err)
	}
	return cancel
}

func setupLocalEnv(t *testing.T) *localEnv {
	t.Helper()
	dir := shortTemp(t)
	clock := domain.NewFakeClock(time.UnixMilli(1_700_000_000_000))
	ctrlKS, err := keystore.NewFileKeyStore(filepath.Join(dir, "control", "keys"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctrlSvc, err := control.Open(control.Config{
		DataDir: filepath.Join(dir, "control"), Clock: clock, Keys: ctrlKS,
		InviteTTL: time.Minute, OfflineGrace: time.Hour, RenewalLead: 10 * time.Minute,
		ReadRequestTTL: 5 * time.Minute, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrlSvc.Close() })
	ctrlSock := filepath.Join(dir, "c.sock")
	ctrlMux := http.NewServeMux()
	ctrlMux.Handle(lemonadev1connect.NewControlServiceHandler(NewControlHandler(ctrlSvc)))
	stopCtrl := startTestUnix(t, ctrlSock, ctrlMux)
	t.Cleanup(stopCtrl)
	ctrlClient := client.DialControl(ctrlSock)

	owner := loadIdent(t, filepath.Join(dir, "owner-keys"), "dev_owner")
	now := clock.Now().UnixMilli()
	initReq, err := owner.SignedInitRequest("Home", "n1", "idem1", now, now+60_000)
	if err != nil {
		t.Fatal(err)
	}
	initRes, err := ctrlClient.InitializeSpace(context.Background(), initReq)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()

	// Second device: collaborator with all-node scope.
	invReq, _ := owner.SignedIssueInviteRequest(spaceID, "op_inv", "collaborator", domain.NodeScope{All: true}, now, now+60_000)
	invRes, err := ctrlClient.IssueInvite(context.Background(), invReq)
	if err != nil {
		t.Fatal(err)
	}
	collab := loadIdent(t, filepath.Join(dir, "collab-keys"), "dev_collab")
	claimReq, _ := collab.SignedClaimRequest(invRes.GetToken(), "c1", now, now+60_000)
	claimRes, err := ctrlClient.ClaimInvite(context.Background(), claimReq)
	if err != nil {
		t.Fatal(err)
	}
	appReq, _ := owner.SignedApproveInviteClaimRequest(spaceID, "op_app", claimRes.GetClaimId(), now, now+60_000)
	if _, err := ctrlClient.ApproveInviteClaim(context.Background(), appReq); err != nil {
		t.Fatal(err)
	}

	// Register node and start runtime behind a real Unix socket.
	nodeID := "node_1"
	nodeKeysDir := filepath.Join(dir, "node", "keys")
	nodeIdent := loadIdent(t, nodeKeysDir, nodeID)
	nonce := "nn1"
	nodeSig, err := nodeIdent.SignNodeRegistration(spaceID, nodeID, nodeIdent.EdPub, nodeIdent.XPub, "Test Node", nonce, now, now+60_000)
	if err != nil {
		t.Fatal(err)
	}
	regReq, _ := owner.SignedRegisterNodeRequest(spaceID, nodeID, nodeIdent.EdPub, nodeIdent.XPub, "Test Node", nonce, now, now+60_000, nodeSig, "op_reg", now, now+60_000)
	if _, err := ctrlClient.RegisterNode(context.Background(), regReq); err != nil {
		t.Fatalf("register node: %v", err)
	}
	nodeKS, _ := keystore.NewFileKeyStore(nodeKeysDir)
	dirReader := &client.DirectoryReader{Control: ctrlClient, Node: nodeIdent, SpaceID: spaceID, Clock: clock}
	node, err := runtime.Open(context.Background(), runtime.Config{
		DataDir: filepath.Join(dir, "node"), NodeID: nodeID, SpaceID: spaceID, AuthorityPublicKey: authPub,
		Keys: nodeKS, Clock: clock, DirectoryClient: dirReader,
		ApprovalTTL: 5 * time.Minute, ReadRequestTTL: 5 * time.Minute, OfflineGrace: time.Hour,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("runtime open: %v", err)
	}
	t.Cleanup(func() { _ = node.Close() })
	nodeSock := filepath.Join(dir, "n.sock")
	nodeMux := http.NewServeMux()
	nodeMux.Handle(lemonadev1connect.NewNodeServiceHandler(NewNodeHandler(node)))
	stopNode := startTestUnix(t, nodeSock, nodeMux)
	t.Cleanup(stopNode)
	return &localEnv{dir: dir, clock: clock, ctrlSvc: ctrlSvc, ctrlClient: ctrlClient, node: node, nodeClient: client.DialNode(nodeSock), owner: owner, collab: collab, spaceID: spaceID, authPub: authPub, nodeID: nodeID, nodeIdent: nodeIdent}
}

func loadIdent(t *testing.T, keysDir, id string) *client.Identity {
	t.Helper()
	ks, err := keystore.NewFileKeyStore(keysDir)
	if err != nil {
		t.Fatal(err)
	}
	ident, err := client.LoadOrCreateIdentity(context.Background(), ks, id)
	if err != nil {
		t.Fatal(err)
	}
	return ident
}

func connCode(err error) string {
	var ce *connect.Error
	if errors.As(err, &ce) {
		for _, d := range ce.Details() {
			v, verr := d.Value()
			if verr != nil {
				continue
			}
			if ed, ok := v.(*lemonadev1.ErrorDetail); ok {
				return ed.GetCode()
			}
		}
		return ce.Code().String()
	}
	if e, ok := domain.AsError(err); ok {
		return e.Code
	}
	return err.Error()
}

func (e *localEnv) readReq(dev *client.Identity, kind, targetID string, ttl time.Duration) domain.ReadRequest {
	now := e.clock.Now().UnixMilli()
	rr, err := dev.SignedReadRequest(domain.SignerKindDevice, e.spaceID, domain.TargetServiceNode, kind, targetID, nil, now, now+int64(ttl/time.Millisecond))
	if err != nil {
		panic(err)
	}
	return rr
}

func (e *localEnv) nodeReadReq(kind string, ttl time.Duration) domain.ReadRequest {
	now := e.clock.Now().UnixMilli()
	rr, err := e.nodeIdent.SignedReadRequest(domain.SignerKindNode, e.spaceID, domain.TargetServiceControl, kind, "", nil, now, now+int64(ttl/time.Millisecond))
	if err != nil {
		panic(err)
	}
	return rr
}

func TestControlLocalAPISurface(t *testing.T) {
	env := setupLocalEnv(t)
	ctx := context.Background()
	now := env.clock.Now().UnixMilli()

	// Tampered init signature rejected with stable detail code.
	badReq, _ := env.owner.SignedInitRequest("Other", "n2", "idem2", now, now+60_000)
	badReq.Signature[0] ^= 1
	if _, err := env.ctrlClient.InitializeSpace(ctx, badReq); err == nil {
		t.Fatal("tampered init accepted")
	} else if code := connCode(err); code != domain.CodeInvalidSignature {
		t.Fatalf("tampered init code: %s (%v)", code, err)
	}
	dupReq, _ := env.owner.SignedInitRequest("Other", "n3", "idem3", now, now+60_000)
	if _, err := env.ctrlClient.InitializeSpace(ctx, dupReq); err == nil || connCode(err) != domain.CodeSpaceAlreadyInitialized {
		t.Fatalf("second init: got %v code=%s", err, connCode(err))
	}

	// Last owner protection over the wire.
	selfRevoke, _ := env.owner.SignedRevokeDeviceRequest(env.spaceID, "op_self", env.owner.ID, now, now+60_000)
	if _, err := env.ctrlClient.RevokeDevice(ctx, selfRevoke); err == nil || connCode(err) != domain.CodeLastOwnerRequired {
		t.Fatalf("last owner revoke: got %v code=%s", err, connCode(err))
	}

	// Directory snapshot requires active node signed read request.
	nodeRR := env.nodeReadReq(domain.RequestKindDirectorySnapshot, time.Minute)
	snap, err := env.ctrlClient.GetDirectorySnapshot(ctx, nodeRR)
	if err != nil {
		t.Fatalf("node snapshot read: %v", err)
	}
	decoded, err := domain.VerifyDirectorySnapshot(env.authPub, snap.Blob, snap.Signature)
	if err != nil || decoded.SpaceID != env.spaceID {
		t.Fatalf("snapshot verify: %v %+v", err, decoded)
	}
	// Device-signed read request is not accepted for directory snapshots.
	devRR := env.readReq(env.owner, domain.RequestKindDirectorySnapshot, "", time.Minute)
	devRR.TargetService = domain.TargetServiceControl
	if _, err := env.ctrlClient.GetDirectorySnapshot(ctx, devRR); err == nil {
		t.Fatal("device read request accepted for directory snapshot")
	}
	// Tampered signature rejected.
	tampered := nodeRR
	tampered.Signature = append([]byte(nil), nodeRR.Signature...)
	tampered.Signature[0] ^= 1
	if _, err := env.ctrlClient.GetDirectorySnapshot(ctx, tampered); err == nil || connCode(err) != domain.CodeInvalidSignature {
		t.Fatalf("tampered read request: %v code=%s", err, connCode(err))
	}

	// Snapshot renewal: advance into renewal lead; directory_seq increases, auth_version stays.
	beforeSeq := snap.DirectorySeq
	beforeAuth := snap.AuthVersion
	env.clock.Advance(55 * time.Minute)
	nodeRR2 := env.nodeReadReq(domain.RequestKindDirectorySnapshot, time.Minute)
	renewed, err := env.ctrlClient.GetDirectorySnapshot(ctx, nodeRR2)
	if err != nil {
		t.Fatalf("renew snapshot: %v", err)
	}
	if renewed.DirectorySeq <= beforeSeq || renewed.AuthVersion != beforeAuth {
		t.Fatalf("renewal versions: before seq=%d auth=%d after seq=%d auth=%d", beforeSeq, beforeAuth, renewed.DirectorySeq, renewed.AuthVersion)
	}
	if renewed.ValidUntil <= snap.ValidUntil {
		t.Fatalf("renewal did not extend valid_until: %d -> %d", snap.ValidUntil, renewed.ValidUntil)
	}

	// Watch stream delivers current version and then an auth change.
	watchRR := env.nodeReadReq(domain.RequestKindWatchDirectory, time.Minute)
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := env.ctrlClient.WatchDirectoryVersion(watchCtx, watchRR)
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("watch first receive failed: %v", stream.Err())
	}
	first := stream.Msg()
	if first.GetDirectorySeq() != renewed.DirectorySeq {
		t.Fatalf("watch initial version: %d want %d", first.GetDirectorySeq(), renewed.DirectorySeq)
	}
	// Register a second node to bump auth_version and notify watchers.
	now = env.clock.Now().UnixMilli()
	node2 := loadIdent(t, filepath.Join(env.dir, "node2-keys"), "node_2")
	nsig, _ := node2.SignNodeRegistration(env.spaceID, "node_2", node2.EdPub, node2.XPub, "Node 2", "n2", now, now+60_000)
	reg2, _ := env.owner.SignedRegisterNodeRequest(env.spaceID, "node_2", node2.EdPub, node2.XPub, "Node 2", "n2", now, now+60_000, nsig, "op_reg2", now, now+60_000)
	if _, err := env.ctrlClient.RegisterNode(ctx, reg2); err != nil {
		t.Fatalf("register node 2: %v", err)
	}
	gotNotify := false
	for stream.Receive() {
		if stream.Msg().GetAuthVersion() > renewed.AuthVersion {
			gotNotify = true
			cancel()
			break
		}
	}
	if !gotNotify {
		t.Fatalf("watch did not deliver auth change: %v", stream.Err())
	}
}

func TestNodeLocalAPISurfaceAndReadAuth(t *testing.T) {
	env := setupLocalEnv(t)
	ctx := context.Background()
	now := env.clock.Now().UnixMilli()
	scenario := []byte(`{"mode":"tool","tool_call_id":"tool-1","action_kind":"shell","action_summary":"Run demo","assistant":"done"}`)
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: scenario})
	startEnv, _ := env.owner.SignedCommand(env.spaceID, domain.NewID("cmd"), domain.CommandTypeSessionStart, domain.CommandTarget{NodeID: env.nodeID}, domain.CommandPreconditions{}, startPayload, now, now+60_000)
	startRes, err := env.nodeClient.SubmitCommand(ctx, startEnv)
	if err != nil {
		t.Fatalf("session.start: %v", err)
	}
	sessionID := startRes.GetSessionId()
	if sessionID == "" {
		t.Fatalf("no session id: %+v", startRes)
	}
	incarnationID := startRes.GetIncarnationId()
	// GetSession requires a signed read request.
	rrSession := env.readReq(env.owner, domain.RequestKindSession, sessionID, time.Minute)
	sess, err := env.nodeClient.GetSession(ctx, rrSession, sessionID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if sess.GetState() != domain.IncarnationRunning && sess.GetState() != domain.IncarnationWaitingInput {
		t.Fatalf("unexpected session state %s", sess.GetState())
	}
	if incarnationID == "" {
		incarnationID = sess.GetIncarnationId()
	}
	// Unsigned read request is rejected and returns no data.
	if _, err := env.nodeClient.GetSession(ctx, domain.ReadRequest{}, sessionID); err == nil {
		t.Fatal("unsigned read request accepted")
	} else if code := connCode(err); code != domain.CodeInvalidReadRequest && code != domain.CodeInvalidSignature {
		t.Fatalf("unsigned read code: %s", code)
	}

	// Send prompt -> waiting_approval -> approve -> waiting_input.
	promptPayload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "run"})
	promptEnv, _ := env.owner.SignedCommand(env.spaceID, domain.NewID("cmd"), domain.CommandTypeSessionSend, domain.CommandTarget{NodeID: env.nodeID, SessionID: sessionID, IncarnationID: incarnationID}, domain.CommandPreconditions{Epoch: sess.GetEpoch(), State: sess.GetState()}, promptPayload, now, now+60_000)
	if _, err := env.nodeClient.SubmitCommand(ctx, promptEnv); err != nil {
		t.Fatalf("send prompt: %v", err)
	}
	var snap *lemonadev1.SnapshotView
	deadline := time.Now().Add(3 * time.Second)
	for {
		rr := env.readReq(env.owner, domain.RequestKindSnapshot, sessionID, time.Minute)
		snap, err = env.nodeClient.GetSnapshot(ctx, rr, sessionID, sessionID)
		if err != nil {
			t.Fatalf("get snapshot: %v", err)
		}
		if snap.GetSession().GetState() == domain.IncarnationWaitingApproval && len(snap.GetPendingApprovals()) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting approval: %+v", snap)
		}
		time.Sleep(10 * time.Millisecond)
	}
	rrAppr := env.readReq(env.owner, domain.RequestKindListApprovals, sessionID, time.Minute)
	approvals, err := env.nodeClient.ListApprovals(ctx, rrAppr, sessionID)
	if err != nil || len(approvals) != 1 {
		t.Fatalf("list approvals: %v len=%d", err, len(approvals))
	}
	appr := approvals[0]
	resolvePayload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: appr.GetApprovalId(), Decision: "approve"})
	resolveEnv, _ := env.owner.SignedCommand(env.spaceID, domain.NewID("cmd"), domain.CommandTypeApprovalResolve, domain.CommandTarget{NodeID: env.nodeID, SessionID: sessionID, IncarnationID: incarnationID}, domain.CommandPreconditions{Epoch: snap.GetSession().GetEpoch(), State: domain.IncarnationWaitingApproval}, resolvePayload, now, now+60_000)
	if _, err := env.nodeClient.SubmitCommand(ctx, resolveEnv); err != nil {
		t.Fatalf("approval resolve: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		rr := env.readReq(env.owner, domain.RequestKindSnapshot, sessionID, time.Minute)
		snap, err = env.nodeClient.GetSnapshot(ctx, rr, sessionID, sessionID)
		if err != nil {
			t.Fatal(err)
		}
		if snap.GetSession().GetState() == domain.IncarnationWaitingInput && len(snap.GetPendingApprovals()) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting input: %+v", snap)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Command result query requires signed read request.
	rrCmd := env.readReq(env.owner, domain.RequestKindCommandResult, promptEnv.CommandID, time.Minute)
	res, err := env.nodeClient.GetCommandResult(ctx, rrCmd, promptEnv.CommandID)
	if err != nil || res.GetCommandId() != promptEnv.CommandID {
		t.Fatalf("get command result: %v %+v", err, res)
	}

	// Tampered and expired read requests are rejected.
	bad := env.readReq(env.owner, domain.RequestKindSnapshot, sessionID, time.Minute)
	bad.Signature[0] ^= 1
	if _, err := env.nodeClient.GetSnapshot(ctx, bad, sessionID, sessionID); err == nil || connCode(err) != domain.CodeInvalidSignature {
		t.Fatalf("tampered read: %v code=%s", err, connCode(err))
	}
	shortRR := env.readReq(env.owner, domain.RequestKindSnapshot, sessionID, time.Second)
	env.clock.Advance(2 * time.Second)
	if _, err := env.nodeClient.GetSnapshot(ctx, shortRR, sessionID, sessionID); err == nil || connCode(err) != domain.CodeReadExpired {
		t.Fatalf("expired read: %v code=%s", err, connCode(err))
	}

	// Out-of-scope collaborator cannot read node data; subscription is closed on scope narrowing.
	now = env.clock.Now().UnixMilli()
	upd, _ := env.owner.SignedUpdateDeviceAuthorizationRequest(env.spaceID, "op_scope_out", env.collab.ID, "collaborator", domain.NodeScope{NodeIDs: []string{"node_other"}}, now, now+60_000)
	if _, err := env.ctrlClient.UpdateDeviceAuthorization(ctx, upd); err != nil {
		t.Fatalf("update scope: %v", err)
	}
	if err := env.node.SyncDirectory(ctx); err != nil {
		t.Fatalf("sync directory: %v", err)
	}
	// Node reads use cached snapshot; out-of-scope read must be rejected.
	// Re-sync needs node read request signed at current fake clock time.
	collabRR := env.readReq(env.collab, domain.RequestKindSnapshot, sessionID, time.Minute)
	if _, err := env.nodeClient.GetSnapshot(ctx, collabRR, sessionID, sessionID); err == nil || connCode(err) != domain.CodeNodeOutOfScope {
		t.Fatalf("out-of-scope read: %v code=%s", err, connCode(err))
	}

	// Restore scope and verify active subscription closes when scope narrows.
	now = env.clock.Now().UnixMilli()
	updAll, _ := env.owner.SignedUpdateDeviceAuthorizationRequest(env.spaceID, "op_scope_all", env.collab.ID, "collaborator", domain.NodeScope{All: true}, now, now+60_000)
	if _, err := env.ctrlClient.UpdateDeviceAuthorization(ctx, updAll); err != nil {
		t.Fatal(err)
	}
	if err := env.node.SyncDirectory(ctx); err != nil {
		t.Fatal(err)
	}
	subRR := env.readReq(env.collab, domain.RequestKindSubscribeEvents, sessionID, time.Minute)
	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()
	stream, err := env.nodeClient.SubscribeEvents(subCtx, subRR, sessionID, 0)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	// Drain initial history; keep stream open.
	for i := 0; i < 100; i++ {
		if !stream.Receive() {
			t.Fatalf("stream ended early: %v", stream.Err())
		}
		if stream.Msg().GetEvent() != nil && stream.Msg().GetEvent().GetType() == "tool.completed" {
			break
		}
	}
	// Narrow scope and sync; the stream must close with node_out_of_scope.
	now = env.clock.Now().UnixMilli()
	updOut, _ := env.owner.SignedUpdateDeviceAuthorizationRequest(env.spaceID, "op_scope_out2", env.collab.ID, "collaborator", domain.NodeScope{NodeIDs: []string{"node_other"}}, now, now+60_000)
	if _, err := env.ctrlClient.UpdateDeviceAuthorization(ctx, updOut); err != nil {
		t.Fatal(err)
	}
	if err := env.node.SyncDirectory(ctx); err != nil {
		t.Fatal(err)
	}
	sawClose := false
	for stream.Receive() {
		if code := stream.Msg().GetErrorCode(); code != "" {
			if code != domain.CodeNodeOutOfScope {
				t.Fatalf("subscription close code %s", code)
			}
			sawClose = true
			break
		}
	}
	if !sawClose {
		// Stream may close without an error frame; acceptable only if Receive returned false.
		if stream.Err() == nil {
			t.Fatal("subscription stayed open after scope narrowing")
		}
	}

	// Expired read request closes an active subscription on next batch.
	now = env.clock.Now().UnixMilli()
	updBack, _ := env.owner.SignedUpdateDeviceAuthorizationRequest(env.spaceID, "op_scope_all2", env.collab.ID, "collaborator", domain.NodeScope{All: true}, now, now+60_000)
	if _, err := env.ctrlClient.UpdateDeviceAuthorization(ctx, updBack); err != nil {
		t.Fatal(err)
	}
	if err := env.node.SyncDirectory(ctx); err != nil {
		t.Fatal(err)
	}
	subRR2 := env.readReq(env.collab, domain.RequestKindSubscribeEvents, sessionID, time.Second)
	subCtx2, cancelSub2 := context.WithCancel(ctx)
	defer cancelSub2()
	type subResult struct {
		stream *connect.ServerStreamForClient[lemonadev1.SubscribeEventsResponse]
		err    error
	}
	subCh := make(chan subResult, 1)
	go func() {
		st, serr := env.nodeClient.SubscribeEvents(subCtx2, subRR2, sessionID, snap.GetSnapshotSeq())
		subCh <- subResult{st, serr}
	}()
	// Advance clock past read request expiry and trigger an event so the
	// server-side subscription re-checks authorization and closes.
	env.clock.Advance(2 * time.Second)
	now = env.clock.Now().UnixMilli()
	pausePayload := domain.EncodeSessionPausePayload()
	pauseEnv, _ := env.owner.SignedCommand(env.spaceID, domain.NewID("cmd"), domain.CommandTypeSessionPause, domain.CommandTarget{NodeID: env.nodeID, SessionID: sessionID, IncarnationID: incarnationID}, domain.CommandPreconditions{Epoch: snap.GetSession().GetEpoch(), State: domain.IncarnationWaitingInput}, pausePayload, now, now+60_000)
	if _, err := env.nodeClient.SubmitCommand(ctx, pauseEnv); err != nil {
		t.Fatalf("pause: %v", err)
	}
	var stream2 *connect.ServerStreamForClient[lemonadev1.SubscribeEventsResponse]
	select {
	case r := <-subCh:
		if r.err != nil {
			t.Fatalf("subscribe2: %v", r.err)
		}
		stream2 = r.stream
	case <-time.After(3 * time.Second):
		t.Fatal("subscribe2 did not return after expiry")
	}
	closed := false
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !stream2.Receive() {
			closed = true
			break
		}
		if code := stream2.Msg().GetErrorCode(); code != "" {
			if code != domain.CodeReadExpired {
				t.Fatalf("expiry close code: %s", code)
			}
			closed = true
			break
		}
	}
	if !closed {
		t.Fatal("subscription stayed open after read request expiry")
	}
}
