package desktop

import "testing"

func freshPageView() *WorkbenchView {
	return &WorkbenchView{Nodes: []NodeView{
		{Sessions: []SessionView{{SessionID: "a"}, {SessionID: "b"}}},
		{Sessions: []SessionView{{SessionID: "c"}, {SessionID: "d"}, {SessionID: "e"}}},
	}}
}

func pageIDs(view *WorkbenchView) []string {
	out := []string{}
	for _, n := range view.Nodes {
		for _, s := range n.Sessions {
			out = append(out, s.SessionID)
		}
	}
	return out
}

func TestPaginateWorkbenchSessions(t *testing.T) {
	first := freshPageView()
	first.PageLimit = 2
	paginateWorkbenchSessions(first, 2, "")
	if !first.HasMore || first.NextCursor != "wb:2" {
		t.Fatalf("first page meta=%+v", first)
	}
	got := pageIDs(first)
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("first page=%v", got)
	}

	second := freshPageView()
	paginateWorkbenchSessions(second, 2, "wb:2")
	got = pageIDs(second)
	if len(got) != 2 || got[0] != "c" || got[1] != "d" {
		t.Fatalf("second page=%v", got)
	}

	last := freshPageView()
	paginateWorkbenchSessions(last, 2, "wb:4")
	if last.HasMore || last.NextCursor != "" {
		t.Fatalf("last page meta=%+v", last)
	}
	got = pageIDs(last)
	if len(got) != 1 || got[0] != "e" {
		t.Fatalf("last page=%v", got)
	}
}
