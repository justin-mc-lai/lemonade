package localapi

import (
	"context"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// TestListManagedSessionsRPC lists a real managed session over the signed
// NodeService RPC. The session is created by a signed session.start command, not
// by inserting rows, so the whole path a desktop client uses is exercised.
func TestListManagedSessionsRPC(t *testing.T) {
	env := setupLocalEnv(t)
	ctx := context.Background()
	now := env.clock.Now().UnixMilli()
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{
		Adapter: "fake", Scenario: []byte(`{"mode":"plain","assistant":"ok"}`),
	})
	startEnv, err := env.owner.SignedCommand(env.spaceID, domain.NewID("cmd"),
		domain.CommandTypeSessionStart, domain.CommandTarget{NodeID: env.nodeID},
		domain.CommandPreconditions{}, startPayload, now, now+60_000)
	if err != nil {
		t.Fatal(err)
	}
	startRes, err := env.nodeClient.SubmitCommand(ctx, startEnv)
	if err != nil {
		t.Fatalf("session.start: %v", err)
	}
	sessionID := startRes.GetSessionId()
	if sessionID == "" {
		t.Fatalf("no session id: %+v", startRes)
	}
	env.node.WaitIdle(ctx)

	rr := env.readReq(env.owner, domain.RequestKindListManaged, env.nodeID, time.Minute)
	list, err := env.nodeClient.ListManagedSessions(ctx, rr)
	if err != nil {
		t.Fatalf("list managed sessions RPC: %v", err)
	}
	if len(list) != 1 || list[0].GetSessionId() != sessionID {
		t.Fatalf("managed sessions: got %+v, want session %s", list, sessionID)
	}
	s := list[0]
	if s.GetAdapter() != "fake" || s.GetState() == "" || len(s.GetCapabilities()) == 0 {
		t.Fatalf("observable session fields missing: %+v", s)
	}
	if s.GetNativeSessionRef() != "" || s.GetObservedSource() != "" {
		t.Fatalf("raw native source leaked: %+v", s)
	}

	// The read must still be bound to the node and signed by an active device.
	wrong := env.readReq(env.owner, domain.RequestKindListManaged, "node_other", time.Minute)
	if _, err := env.nodeClient.ListManagedSessions(ctx, wrong); err == nil ||
		(connCode(err) != domain.CodeInvalidReadRequest && connCode(err) != domain.CodeNodeOutOfScope) {
		t.Fatalf("wrong node target accepted: %v code=%s", err, connCode(err))
	}
	unsigned := domain.ReadRequest{}
	if _, err := env.nodeClient.ListManagedSessions(ctx, unsigned); err == nil {
		t.Fatal("unsigned managed-session read accepted")
	}
}
