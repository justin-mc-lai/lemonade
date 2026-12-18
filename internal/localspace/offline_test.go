package localspace

import (
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func signedForReconnect(t *testing.T, s *testSpace, seq, auth uint64) *domain.SignedSnapshot {
	t.Helper()
	s.snap.DirectorySeq = seq
	s.snap.AuthVersion = auth
	s.snap.IssuedAt = s.now
	s.snap.ValidUntil = s.now + int64(time.Hour/time.Millisecond)
	s.resign(t)
	return s.signed
}

func TestOfflineGatePausesGlobalWritesKeepsLocalReads(t *testing.T) {
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	g := NewOfflineGate(clock, time.Hour, VersionState{DirectorySeq: 3, AuthVersion: 2})
	if !g.AllowGlobalWrite() {
		t.Fatal("online gate blocks writes")
	}
	ops := []PendingOp{
		{OpKey: "invite-1", Operation: OpIssueInvite},
		{OpKey: "pair-1", Operation: OpPairDevice},
		{OpKey: "schedule-1", Operation: OpSuperBotSchedule},
	}
	if err := g.Offline(ops...); err != nil {
		t.Fatal(err)
	}
	st := g.State()
	if st.State != ControlDegradedOffline || st.Freshness != Stale || !st.DirectReadable {
		t.Fatalf("offline state = %+v", st)
	}
	if st.UserMessage != "控制面离线 / 节点直连可用" {
		t.Fatalf("offline copy = %q", st.UserMessage)
	}
	if g.AllowGlobalWrite() {
		t.Fatal("offline gate allowed a global write")
	}
	// Paused ops are keyed once; repeats are replays, not new objects.
	accepted, replayed, err := g.SubmitGlobal(ops[0])
	if accepted || !replayed || err != nil {
		t.Fatalf("resubmit = %v %v %v", accepted, replayed, err)
	}
	if len(g.State().Pending) != 3 {
		t.Fatalf("pending = %+v", g.State().Pending)
	}
	// Local operations are not in the paused set.
	for _, op := range GlobalOperations() {
		switch op {
		case OpPairDevice, OpIssueInvite, OpRevokeSync, OpNewTicket, OpSuperBotSchedule, OpRelayAuthorize, OpRelayRenew, OpDirectoryWrite:
		default:
			t.Fatalf("unexpected paused op %q", op)
		}
	}
}

func TestReconnectIsIdempotentAndMonotonic(t *testing.T) {
	s := newTestSpace(t)
	clock := domain.NewFakeClock(time.UnixMilli(s.now))
	g := NewOfflineGate(clock, time.Hour, VersionState{DirectorySeq: s.snap.DirectorySeq, AuthVersion: s.snap.AuthVersion})
	if err := g.Offline(
		PendingOp{OpKey: "invite-1", Operation: OpIssueInvite},
		PendingOp{OpKey: "invite-1", Operation: OpIssueInvite},
		PendingOp{OpKey: "revoke-1", Operation: OpRevokeSync},
	); err != nil {
		t.Fatal(err)
	}
	signed := signedForReconnect(t, s, s.snap.DirectorySeq+1, s.snap.AuthVersion+1)
	res, err := g.Reconnect(signed, s.authorityP)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Applied) != 2 {
		t.Fatalf("applied = %+v, want 2 unique keys", res.Applied)
	}
	if g.State().State != ControlOnline || g.State().Freshness != Fresh {
		t.Fatalf("reconnected state = %+v", g.State())
	}
	seen := map[string]bool{}
	if ApplyReplay(seen, "invite-1") || !ApplyReplay(seen, "invite-1") {
		t.Fatal("idempotent replay not observed")
	}
	// A stale signed directory is rejected and the gate stays degraded.
	s.snap.DirectorySeq = 1
	s.resign(t)
	if err := g.Offline(); err != nil {
		t.Fatal(err)
	}
	_, err = g.Reconnect(s.signed, s.authorityP)
	if code(t, err) != domain.CodeStaleEpoch || g.State().State != ControlDegradedOffline {
		t.Fatalf("stale reconnect = %v, state=%+v", err, g.State())
	}
}

func TestExpiredGraceFailsClosed(t *testing.T) {
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	g := NewOfflineGate(clock, time.Second, VersionState{})
	if err := g.Offline(); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * time.Second)
	if !g.ExpiredGrace() || g.State().Freshness != Offline {
		t.Fatalf("expired gate = %+v", g.State())
	}
	// Expired fail-closed is reported as a stable code clients branch on.
	if got := UserText(domain.CodeCredentialExpired); got != "需要重新配对" {
		t.Fatalf("expired copy = %q", got)
	}
}

func TestSharedVocabularyHasTextAndIcon(t *testing.T) {
	for _, v := range []string{
		string(ConnectionDirectLAN), string(ConnectionTailscale), string(ConnectionRelay),
		string(ConnectionOffline), string(ConnectionUnknown),
		string(ControlOnline), string(ControlDegradedOffline), string(ControlReconnecting),
		string(Fresh), string(Stale), string(Offline),
	} {
		s := StatusText(v)
		if s.Label == "" || s.Icon == "" {
			t.Fatalf("status %q has no text/icon: %+v", v, s)
		}
	}
	if len(StatusDictionary()) < 11 {
		t.Fatalf("dictionary missing shared values: %+v", StatusDictionary())
	}
	if StatusText(domain.CodeCredentialExpired).Label == "" {
		t.Fatal("stable error code has no user copy")
	}
}
