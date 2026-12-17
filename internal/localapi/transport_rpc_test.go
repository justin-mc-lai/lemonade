package localapi

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func TestControlTransportRPCSurface(t *testing.T) {
	env := setupLocalEnv(t)
	ctx := context.Background()
	now := env.clock.Now().UnixMilli()

	// Device-signed directory read over the real ConnectRPC surface.
	devReq, err := env.collab.SignedReadRequest(domain.SignerKindDevice, env.spaceID, domain.TargetServiceControl, domain.RequestKindDirectorySnapshot, env.spaceID, nil, now, now+60_000)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := env.ctrlClient.GetDirectorySnapshot(ctx, devReq)
	if err != nil {
		t.Fatalf("device snapshot read: %v", err)
	}
	decoded, err := domain.VerifyDirectorySnapshot(env.authPub, snap.Blob, snap.Signature)
	if err != nil || decoded.SpaceID != env.spaceID {
		t.Fatalf("snapshot verify: %v", err)
	}

	// Device-signed watch delivers the current version.
	watchReq, err := env.collab.SignedReadRequest(domain.SignerKindDevice, env.spaceID, domain.TargetServiceControl, domain.RequestKindWatchDirectory, env.spaceID, nil, now, now+60_000)
	if err != nil {
		t.Fatal(err)
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := env.ctrlClient.WatchDirectoryVersion(watchCtx, watchReq)
	if err != nil {
		t.Fatalf("device watch: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("watch receive: %v", stream.Err())
	}
	if stream.Msg().GetDirectorySeq() != snap.DirectorySeq || stream.Msg().GetSpaceId() != env.spaceID {
		t.Fatalf("watch version: %+v want seq %d", stream.Msg(), snap.DirectorySeq)
	}
	cancel()

	// Node endpoint update round trip over ConnectRPC.
	eps := []domain.EndpointHint{
		{Kind: domain.EndpointKindTailscale, Address: "100.64.0.1:8443"},
		{Kind: domain.EndpointKindLAN, Address: "192.168.1.20:8443"},
	}
	updReq, err := env.nodeIdent.SignedUpdateNodeEndpointsRequest(env.spaceID, env.nodeID, "op_ep_rpc", eps, now, now+60_000)
	if err != nil {
		t.Fatal(err)
	}
	res, err := env.ctrlClient.UpdateNodeEndpoints(ctx, updReq)
	if err != nil {
		t.Fatalf("UpdateNodeEndpoints RPC: %v", err)
	}
	if res.GetReplayed() || res.GetNodeId() != env.nodeID || res.GetSpaceId() != env.spaceID || res.GetAppliedDirectorySeq() != res.GetDirectorySeq() || res.GetDirectorySeq() != snap.DirectorySeq+1 {
		t.Fatalf("update response: %+v", res)
	}
	if res.GetAuthVersion() != snap.AuthVersion {
		t.Fatalf("auth version changed: %d -> %d", snap.AuthVersion, res.GetAuthVersion())
	}
	if res.GetSnapshot() == nil {
		t.Fatal("missing snapshot")
	}
	decodedUpd, err := domain.VerifyDirectorySnapshot(env.authPub, res.GetSnapshot().GetSnapshotBytes(), res.GetSnapshot().GetSignature())
	if err != nil {
		t.Fatalf("verify update snapshot: %v", err)
	}
	found := false
	for _, n := range decodedUpd.Nodes {
		if n.NodeID == env.nodeID {
			found = len(n.Endpoints) == 2 && n.Endpoints[0].Kind == domain.EndpointKindLAN && n.Endpoints[1].Kind == domain.EndpointKindTailscale
		}
	}
	if !found {
		t.Fatalf("endpoints missing from snapshot: %+v", decodedUpd.Nodes)
	}

	// Exact replay over RPC returns replayed=true and the original applied seq.
	replay, err := env.ctrlClient.UpdateNodeEndpoints(ctx, updReq)
	if err != nil {
		t.Fatalf("replay RPC: %v", err)
	}
	if !replay.GetReplayed() || replay.GetAppliedDirectorySeq() != res.GetAppliedDirectorySeq() || replay.GetDirectorySeq() != res.GetDirectorySeq() {
		t.Fatalf("replay response: %+v", replay)
	}

	// Invalid signature over RPC maps to the stable code.
	bad := proto.Clone(updReq).(*lemonadev1.UpdateNodeEndpointsRequest)
	bad.Signature = append([]byte(nil), updReq.Signature...)
	bad.Signature[0] ^= 0x01
	if _, err := env.ctrlClient.UpdateNodeEndpoints(ctx, bad); err == nil || connCode(err) != domain.CodeInvalidSignature {
		t.Fatalf("bad signature RPC: %v code=%s", err, connCode(err))
	}
	_ = time.Minute
}
