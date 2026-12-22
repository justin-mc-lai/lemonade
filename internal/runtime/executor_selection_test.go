package runtime_test

import (
	"context"
	"testing"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestExecutorSelectionRevalidatedAtNode(t *testing.T) {
	caps := managedAllCaps()
	ad := newManagedAdapter("exec", caps)
	ad.probeFn = func(context.Context) (adapter.ProbeResult, error) {
		return adapter.ProbeResult{
			Agent: "exec", Installed: true, Available: true, Status: adapter.ProbeStatusAvailable,
			Capabilities: caps.List(), Models: []adapter.ModelLabel{{ID: "model-approved", DisplayName: "Approved", IsDefault: true}},
			ModelSelection: "cli_default",
		}, nil
	}
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"exec": ad}))

	badAgent := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "",
		domain.CommandPreconditions{},
		domain.EncodeSessionStartPayload(domain.SessionStartPayload{
			Adapter: "exec", Scenario: []byte(`{"mode":"plain"}`), ExecutorAgent: "other",
		}))
	h.mustReject(badAgent, domain.CodeExecutorUnavailable)

	badModel := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "",
		domain.CommandPreconditions{},
		domain.EncodeSessionStartPayload(domain.SessionStartPayload{
			Adapter: "exec", Scenario: []byte(`{"mode":"plain"}`), ExecutorAgent: "exec", ExecutorModelLabel: "retired-model",
		}))
	h.mustReject(badModel, domain.CodeModelNotAvailable)

	good := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "",
		domain.CommandPreconditions{},
		domain.EncodeSessionStartPayload(domain.SessionStartPayload{
			Adapter: "exec", Scenario: []byte(`{"mode":"plain"}`), ExecutorAgent: "exec", ExecutorModelLabel: "model-approved",
		}))
	res := h.mustSubmit(good)
	if res.Status != domain.CommandAccepted {
		t.Fatalf("valid selection status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term := h.commandResult(good.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("valid selection terminal=%+v", term)
	}
	if len(ad.starts) != 1 {
		t.Fatalf("rejected commands must not touch driver: starts=%v", ad.starts)
	}
}
