package runtime_test

import (
	"testing"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestSessionTakeoverLifecycle(t *testing.T) {
	caps := managedAllCaps()
	caps.Takeover = true
	ad := newManagedAdapter("takeover", caps)
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"takeover": ad}))

	start := startManaged(t, h, "takeover", nil)
	sid := start.SessionID
	oldInc := resultString(t, start, "incarnation_id")
	oldEpoch := uint64(resultNumber(t, start, "epoch"))
	if oldInc == "" || oldEpoch == 0 {
		t.Fatalf("bad start result: %+v", start)
	}

	payload := domain.EncodeSessionTakeoverPayload(domain.SessionTakeoverPayload{
		Adapter: "takeover", NativeSessionID: sid, Reason: "verified handoff",
	})
	res, _ := submitManagedLifecycle(t, h, domain.CommandTypeSessionTakeover, sid, payload)
	if res.Status != domain.CommandCompleted || res.Outcome != domain.OutcomeCompleted {
		t.Fatalf("takeover terminal=%+v", res)
	}
	newInc := resultString(t, res, "incarnation_id")
	newEpoch := uint64(resultNumber(t, res, "epoch"))
	if newInc == "" || newInc == oldInc || newEpoch != oldEpoch+1 {
		t.Fatalf("takeover result inc=%q epoch=%d old=%q/%d", newInc, newEpoch, oldInc, oldEpoch)
	}
	v := h.view(sid)
	if v.State != domain.IncarnationRunning || v.IncarnationID != newInc || v.Epoch != newEpoch {
		t.Fatalf("view after takeover=%+v", v)
	}
	if len(ad.stops) != 1 || ad.stops[0] != sid {
		t.Fatalf("old instance was not officially stopped: %v", ad.stops)
	}
	if len(ad.resumes) != 1 || !ad.resumes[0].NewIncarnation || ad.resumes[0].IncarnationID != newInc || ad.resumes[0].Epoch != newEpoch {
		t.Fatalf("resume request=%+v", ad.resumes)
	}

	// The old incarnation's commands must be fenced by the old epoch.
	oldEnv := h.newCommand(h.owner, domain.CommandTypeSessionSend, sid, oldInc,
		domain.CommandPreconditions{Epoch: oldEpoch, State: domain.IncarnationRunning},
		domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "stale"}))
	h.mustReject(oldEnv, domain.CodeStaleEpoch)
}

func TestSessionTakeoverRequiresDeclaredCapability(t *testing.T) {
	ad := newManagedAdapter("readonly", managedAllCaps())
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"readonly": ad}))
	term := startManaged(t, h, "readonly", nil)
	sid := term.SessionID
	v := h.view(sid)
	payload := domain.EncodeSessionTakeoverPayload(domain.SessionTakeoverPayload{Adapter: "readonly", NativeSessionID: sid})
	env := h.newCommand(h.owner, domain.CommandTypeSessionTakeover, sid, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, payload)
	h.mustReject(env, domain.CodeUnsupportedCapability)
	if len(ad.stops) != 0 || len(ad.resumes) != 0 {
		t.Fatalf("unsupported takeover touched the driver: stops=%v resumes=%v", ad.stops, ad.resumes)
	}
}

func TestSessionTakeoverRejectsUnsafeNativeRef(t *testing.T) {
	caps := managedAllCaps()
	caps.Takeover = true
	ad := newManagedAdapter("takeover", caps)
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"takeover": ad}))
	term := startManaged(t, h, "takeover", nil)
	sid := term.SessionID
	v := h.view(sid)
	payload := domain.EncodeSessionTakeoverPayload(domain.SessionTakeoverPayload{
		Adapter: "takeover", NativeSessionID: "some-other-native-thread",
	})
	env := h.newCommand(h.owner, domain.CommandTypeSessionTakeover, sid, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, payload)
	h.mustReject(env, domain.CodeTakeoverUnsafe)
	if len(ad.stops) != 0 || len(ad.resumes) != 0 {
		t.Fatalf("unsafe takeover touched the driver: stops=%v resumes=%v", ad.stops, ad.resumes)
	}
}
