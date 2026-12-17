package runtime_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// TestListManagedSessionsSeesSignedStart creates a real managed session through
// the signed session.start command and reads it back through the managed read
// surface. It asserts the fields a user can observe and that no native
// reference, adapter configuration or absolute path is exposed.
func TestListManagedSessionsSeesSignedStart(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	term := startManaged(t, h, "fake", []byte(`{"mode":"plain","assistant":"ok"}`))
	h.waitIdle()

	list, err := h.node.ListManagedSessions(ctx, h.ownerRead(domain.RequestKindListManaged, h.nodeID))
	if err != nil {
		t.Fatalf("list managed sessions: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("managed sessions: got %d, want 1: %+v", len(list), list)
	}
	view := list[0]
	if view.SessionID != term.SessionID || view.IncarnationID == "" {
		t.Fatalf("managed session identity missing: %+v", view)
	}
	if view.State == "" || len(view.Capabilities) == 0 {
		t.Fatalf("managed session state/capabilities missing: %+v", view)
	}
	if view.Adapter != "fake" || view.ModelLabel != "" {
		t.Fatalf("unexpected adapter/model: %+v", view)
	}
	// Native references, scenario blobs and paths are not part of the view.
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	blob := string(raw)
	for _, forbidden := range []string{"fake:", "/Users/", "/tmp/", "assistant", "scenario"} {
		if strings.Contains(blob, forbidden) {
			t.Fatalf("managed list leaked %q: %s", forbidden, blob)
		}
	}
}
