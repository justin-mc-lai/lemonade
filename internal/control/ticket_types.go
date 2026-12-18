package control

import "github.com/lemonade-app/lemonade/internal/domain"

// TicketCommandRequest carries a signed lemonade.command.v1 envelope to the
// control plane. The payload is a TicketCommandPayload.
type TicketCommandRequest struct {
	Envelope domain.CommandEnvelope
}

// TicketReadRequest carries a signed lemonade.read-request.v1 request.
type TicketReadRequest struct {
	Request domain.ReadRequest
}

// TicketResult is a command-idempotent result. The same command_id always
// returns the stored JSON result.
type TicketResult struct {
	TicketID  string `json:"ticket_id,omitempty"`
	AttemptID string `json:"attempt_id,omitempty"`
	BundleID  string `json:"bundle_id,omitempty"`
	DecisionID string `json:"decision_id,omitempty"`
	State     string `json:"state,omitempty"`
	Replayed  bool   `json:"replayed,omitempty"`
}

// SetOfflineGate installs a predicate. When it returns true, global ticket
// writes pause with offline_write_paused. Reads and node commands are unaffected.
func (s *Service) SetOfflineGate(paused func() bool) { s.offlineGate = paused }

func (s *Service) ticketOffline() bool {
	if s.offlineGate == nil {
		return false
	}
	return s.offlineGate()
}

// SetOfflineGatewayForTest installs the offline predicate in tests.
func (s *Service) SetOfflineGatewayForTest(paused func() bool) { s.SetOfflineGate(paused) }
