package localapi

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func TestWorkspaceTargetMismatch(t *testing.T) {
	rr := domain.ReadRequest{TargetID: "spec_1"}
	if err := workspaceTargetMismatch(rr, "spec_1"); err != nil {
		t.Fatalf("matching target rejected: %v", err)
	}
	err := workspaceTargetMismatch(rr, "spec_2")
	if err == nil || codeOfLocal(err) != domain.CodeInvalidReadRequest {
		t.Fatalf("mismatch code = %v", err)
	}
}

func codeOfLocal(err error) string {
	e, ok := domain.AsError(err)
	if !ok {
		return ""
	}
	return e.Code
}

func TestWorkspaceErrorCodesMapToConnect(t *testing.T) {
	cases := map[string]connect.Code{
		domain.CodeLeaseConflict:       connect.CodeFailedPrecondition,
		domain.CodeLeaseNotActive:      connect.CodeFailedPrecondition,
		domain.CodeStaleLease:          connect.CodeFailedPrecondition,
		domain.CodeDirtyWorkspace:      connect.CodeFailedPrecondition,
		domain.CodeWorktreeConflict:    connect.CodeFailedPrecondition,
		domain.CodeUnsafeWorkspacePath: connect.CodeFailedPrecondition,
		domain.CodeInvalidBaseRef:      connect.CodeInvalidArgument,
		domain.CodeCheckpointLimit:     connect.CodeResourceExhausted,
		domain.CodeNotFound:            connect.CodeNotFound,
	}
	for code, want := range cases {
		err := ToConnectError(domain.Err(code))
		ce, ok := err.(*connect.Error)
		if !ok || ce.Code() != want {
			t.Fatalf("%s: got %v want %v", code, err, want)
		}
		details := ce.Details()
		if len(details) != 1 {
			t.Fatalf("%s: missing error detail", code)
		}
		v, derr := details[0].Value()
		if derr != nil {
			t.Fatal(derr)
		}
		ed, ok := v.(*lemonadev1.ErrorDetail)
		if !ok || ed.GetCode() != code {
			t.Fatalf("%s: detail = %v", code, v)
		}
	}
}
