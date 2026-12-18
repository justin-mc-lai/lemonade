package control

import (
	"context"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// TestProductionOfflineGatePausesWritesKeepsReads asserts that the same gate
// installed through production wiring pauses global writes while signed reads
// still work. It drives the public service entry points, not the predicate.
func TestProductionOfflineGatePausesWritesKeepsReads(t *testing.T) {
	paused := true
	env := newEnv(t, func(c *Config) { c.OfflineGate = func() bool { return paused } })
	owner, init := env.initOwner()
	spaceID := init.SpaceID

	issued, exp := env.window(10 * time.Minute)
	cmd := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: spaceID, CommandID: domain.NewID("cmd"), Type: domain.CommandTypeAttemptCreate,
		Actor: domain.CommandActor{Kind: "device", ID: owner.id, DeviceID: owner.id},
		IssuedAt: issued, ExpiresAt: exp, Payload: domain.EncodeTicketCommandPayload(domain.TicketCommandPayload{}),
		SignerID: owner.id,
	}
	if err := domain.SignCommandEnvelope(owner.edPriv, &cmd); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err := env.svc.SubmitTicketCommand(context.Background(), TicketCommandRequest{Envelope: cmd}); codeOf(t, err) != domain.CodeOfflineWritePaused {
		t.Fatalf("paused write code = %s, want %s", codeOf(t, err), domain.CodeOfflineWritePaused)
	}

	paused = false
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: spaceID, RequestID: domain.NewID("read"),
		SignerKind: domain.SignerKindDevice, SignerID: owner.id,
		TargetService: domain.TargetServiceControl, RequestKind: domain.ReadRequestKindTicket,
		TargetID: "missing", IssuedAt: issued, ExpiresAt: exp,
	}
	if err := domain.SignReadRequest(owner.edPriv, &rr); err != nil {
		t.Fatalf("sign read: %v", err)
	}
	if _, readErr := env.svc.ReadTicket(context.Background(), TicketReadRequest{Request: rr}); readErr == nil {
		t.Fatal("read unexpectedly succeeded for missing ticket")
	} else if code := codeOf(t, readErr); code == domain.CodeOfflineWritePaused {
		t.Fatalf("read was paused by the write gate: %s", code)
	}
}
