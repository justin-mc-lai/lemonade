package localapi

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func TestToConnectErrorStableCodes(t *testing.T) {
	cases := map[string]connect.Code{
		domain.CodeInvalidSignature:         connect.CodeUnauthenticated,
		domain.CodeReadExpired:              connect.CodeUnauthenticated,
		domain.CodeMembershipRevoked:        connect.CodePermissionDenied,
		domain.CodeRoleDenied:               connect.CodePermissionDenied,
		domain.CodeNodeOutOfScope:           connect.CodePermissionDenied,
		domain.CodeInviteExpired:            connect.CodeNotFound,
		domain.CodeApprovalConflict:         connect.CodeFailedPrecondition,
		domain.CodeLastOwnerRequired:        connect.CodeFailedPrecondition,
		domain.CodeUnsupportedCapability:    connect.CodeUnimplemented,
		domain.CodeAuthorizationUnavailable: connect.CodeUnavailable,
		domain.CodeSlowConsumer:             connect.CodeResourceExhausted,
	}
	for code, want := range cases {
		err := ToConnectError(domain.Err(code))
		var ce *connect.Error
		if !asConnectError(err, &ce) {
			t.Fatalf("%s: not a connect error", code)
		}
		if ce.Code() != want {
			t.Fatalf("%s: got %v want %v", code, ce.Code(), want)
		}
		if ce.Message() != code {
			t.Fatalf("%s: message leaked %q", code, ce.Message())
		}
		details := ce.Details()
		if len(details) != 1 {
			t.Fatalf("%s: expected detail", code)
		}
		d, err := details[0].Value()
		if err != nil {
			t.Fatal(err)
		}
		ed, ok := d.(*lemonadev1.ErrorDetail)
		if !ok || ed.GetCode() != code {
			t.Fatalf("%s: detail mismatch %v", code, d)
		}
	}
	raw := ToConnectError(domain.Err(domain.CodeInvalidSignature))
	ce := raw.(*connect.Error)
	_ = ce
	if ToConnectError(nil) != nil {
		t.Fatal("nil error must stay nil")
	}
}

func asConnectError(err error, target **connect.Error) bool {
	ce, ok := err.(*connect.Error)
	if ok {
		*target = ce
	}
	return ok
}
