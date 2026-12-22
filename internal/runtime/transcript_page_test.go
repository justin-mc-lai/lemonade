package runtime_test

import (
	"context"
	"testing"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestGetTranscriptPageAuthorizationAndPagination(t *testing.T) {
	ad := newManagedAdapter("pages", adapter.Capabilities{HistoryDiscovery: true, Probe: true})
	ad.transcriptPageFn = func(_ context.Context, req adapter.TranscriptPageRequest) (adapter.TranscriptPage, error) {
		if req.NativeSessionID != "native-1" || req.Limit != 2 {
			t.Fatalf("unexpected page request: %+v", req)
		}
		return adapter.TranscriptPage{
			Generation: "g1", Entries: []adapter.ObservedEvent{{Seq: 9, Text: "latest"}},
			OlderCursor: "pages:g1:0", NewerCursor: "pages:g1:10", HasOlder: true,
		}, nil
	}
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"pages": ad}))
	ctx := context.Background()
	rr := h.ownerRead(domain.RequestKindTranscriptPage, "pages:native-1")
	page, err := h.node.GetTranscriptPage(ctx, rr, "pages", "native-1", "newer", "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if page.Generation != "g1" || len(page.Entries) != 1 || page.Entries[0].Text != "latest" || !page.HasOlder {
		t.Fatalf("page=%+v", page)
	}
	wrong := h.ownerRead(domain.RequestKindObservedSession, "pages:native-1")
	if _, err := h.node.GetTranscriptPage(ctx, wrong, "pages", "native-1", "newer", "", 2); err == nil {
		t.Fatal("wrong read kind must be denied")
	}
	wrongTarget := h.ownerRead(domain.RequestKindTranscriptPage, "pages:other")
	if _, err := h.node.GetTranscriptPage(ctx, wrongTarget, "pages", "native-1", "newer", "", 2); err == nil {
		t.Fatal("wrong target must be denied")
	}
}
