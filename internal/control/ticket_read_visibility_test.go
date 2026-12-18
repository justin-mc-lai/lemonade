package control

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestTicketListVisibilityAndAuthorizationDenials(t *testing.T) {
	e := newTicketTestEnv(t)
	allowedA := createTicket(t, e)
	allowedB := e.mustCommand(t, domain.CommandTypeTicketCreate, domain.TicketCommandPayload{
		Title: "节点 B 的任务", RawGoal: "完成 B",
		AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-b", Text: "B 完成"}},
		WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "app"}}},
		AllowedNodes:       []string{"node-b"},
	})
	nodeA := newTestDevice(t, "node")
	e.registerNode(e.owner, e.spaceID, nodeA, "Node A")
	allowedNode := e.mustCommand(t, domain.CommandTypeTicketCreate, domain.TicketCommandPayload{
		Title: "节点 A 的任务", RawGoal: "完成 A",
		AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-na", Text: "A 完成"}},
		WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "app"}}},
		AllowedNodes:       []string{nodeA.id},
	})
	viewer, _ := e.addMember(e.owner, e.spaceID, string(domain.RoleViewer), domain.NodeScope{NodeIDs: []string{"node-a"}})
	ctx := context.Background()

	// Owner with all scope sees the whole Space ticket list.
	raw, err := e.svc.ReadTicket(ctx, e.readRequest(t, e.owner, domain.ReadRequestKindTicketList, e.spaceID))
	if err != nil {
		t.Fatalf("owner ticket_list: %v", err)
	}
	var list struct {
		Tickets []struct {
			TicketID   string   `json:"ticket_id"`
			AttemptIDs []string `json:"attempt_ids"`
		} `json:"tickets"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Tickets) != 3 {
		t.Fatalf("owner ticket_list = %+v", list)
	}

	// Viewer scoped to node-a sees only the node-a ticket and can read it.
	raw, err = e.svc.ReadTicket(ctx, e.readRequest(t, viewer, domain.ReadRequestKindTicketList, e.spaceID))
	if err != nil {
		t.Fatalf("viewer ticket_list: %v", err)
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Tickets) != 1 || list.Tickets[0].TicketID != allowedA.TicketID {
		t.Fatalf("viewer scope ticket_list = %+v", list)
	}
	if _, err := e.svc.ReadTicket(ctx, e.readRequest(t, viewer, domain.ReadRequestKindTicket, allowedA.TicketID)); err != nil {
		t.Fatalf("viewer read allowed ticket: %v", err)
	}
	// Out-of-scope ticket is denied and audited without content.
	_, err = e.svc.ReadTicket(ctx, e.readRequest(t, viewer, domain.ReadRequestKindTicket, allowedB.TicketID))
	requireCode(t, err, domain.CodeNodeOutOfScope)
	// A viewer cannot write ticket commands through the same control surface.
	_, err = e.svc.SubmitTicketCommand(ctx, e.command(t, viewer, domain.CommandTypeTicketCreate, domain.TicketCommandPayload{
		Title: "越权", RawGoal: "不应创建",
		AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "c", Text: "x"}},
		WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "app"}}},
	}))
	requireCode(t, err, domain.CodeInsufficientRole)

	// Node-signed ticket list only includes tickets allowed to that node.
	issued, exp := e.window(10 * time.Minute)
	rr := e.readReqWithTimes(e.spaceID, nodeA, domain.ReadRequestKindTicketList, issued, exp)
	raw, err = e.svc.ReadTicket(ctx, TicketReadRequest{Request: rr})
	if err != nil {
		t.Fatalf("node ticket_list: %v", err)
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Tickets) != 1 || list.Tickets[0].TicketID != allowedNode.TicketID {
		t.Fatalf("node ticket_list = %+v", list)
	}
	// Target id must be the Space id for ticket_list.
	badTarget := e.readRequest(t, viewer, domain.ReadRequestKindTicketList, "space_other")
	_, err = e.svc.ReadTicket(ctx, badTarget)
	requireCode(t, err, domain.CodeSpaceMismatch)

	// Tampered signature is rejected and audited.
	tampered := e.readRequest(t, viewer, domain.ReadRequestKindTicket, allowedA.TicketID)
	tampered.Request.Signature[0] ^= 0xff
	_, err = e.svc.ReadTicket(ctx, tampered)
	requireCode(t, err, domain.CodeInvalidSignature)

	// Revoked device is denied fail-closed.
	if _, err := e.svc.RevokeDevice(ctx, e.revokeDeviceReq(e.owner, e.spaceID, domain.NewID("op"), viewer.id)); err != nil {
		t.Fatalf("revoke viewer: %v", err)
	}
	_, err = e.svc.ReadTicket(ctx, e.readRequest(t, viewer, domain.ReadRequestKindTicketList, e.spaceID))
	requireCode(t, err, domain.CodeMembershipRevoked)

	// Expired snapshot fails closed with credential_expired even for a fresh read window.
	e.clock.Advance(73 * time.Hour)
	_, err = e.svc.ReadTicket(ctx, e.readRequest(t, e.owner, domain.ReadRequestKindTicketList, e.spaceID))
	requireCode(t, err, domain.CodeCredentialExpired)

	rows := e.auditRows()
	denied := map[string]int{}
	for _, r := range rows {
		if r.Action == "read_ticket" && (r.Result == "denied" || r.Result == "failed") {
			denied[r.ReasonCode]++
		}
		if r.Action == "read_ticket" && r.Detail != "" && (containsAny(r.Detail, "secret", "model_key", "invite_token")) {
			t.Fatalf("ticket read audit leaked sensitive detail: %+v", r)
		}
	}
	for _, code := range []string{domain.CodeNodeOutOfScope, domain.CodeInvalidSignature, domain.CodeMembershipRevoked, domain.CodeCredentialExpired} {
		if denied[code] == 0 {
			t.Fatalf("missing denial audit for %s: %+v", code, denied)
		}
	}
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		for i := 0; i+len(n) <= len(s); i++ {
			if s[i:i+len(n)] == n {
				return true
			}
		}
	}
	return false
}
