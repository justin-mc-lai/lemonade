package domain

import (
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/hex"
)

const (
	CommandTypeSessionStart     = "session.start"
	CommandTypeSessionSend      = "session.send_prompt"
	CommandTypeSessionPause     = "session.pause"
	CommandTypeSessionResume    = "session.resume"
	CommandTypeSessionStop      = "session.stop"
	CommandTypeSessionRestore   = "session.restore"
	CommandTypeSessionInterrupt = "session.interrupt"
	CommandTypeApprovalResolve  = "approval.resolve"

	CommandTypeWorkspaceResolve      = "workspace.resolve"
	CommandTypeWorkspaceLeaseAcquire = "workspace.lease.acquire"
	CommandTypeWorkspaceLeaseRenew   = "workspace.lease.renew"
	CommandTypeWorkspaceLeaseRelease = "workspace.lease.release"
	CommandTypeWorkspaceCheckpoint   = "workspace.checkpoint"
	CommandTypeWorkspaceCleanup      = "workspace.cleanup"

	OutcomeCompleted   = "completed"
	OutcomeFailed      = "failed"
	OutcomeInterrupted = "interrupted"
)

type CommandTarget struct {
	NodeID        string
	SessionID     string
	IncarnationID string
}

type CommandActor struct {
	Kind     string
	ID       string
	DeviceID string
}

type CommandPreconditions struct {
	Epoch       uint64
	State       string
	ExpectedSeq uint64
}

type CommandEnvelope struct {
	SchemaVersion uint32
	SpaceID       string
	CommandID     string
	Type          string
	Target        CommandTarget
	Actor         CommandActor
	IssuedAt      int64
	ExpiresAt     int64
	Preconditions CommandPreconditions
	Payload       []byte
	PayloadHash   []byte
	SignerID      string
	Signature     []byte
}

func commandTargetValue(t CommandTarget) Value {
	return StructValue(F(1, TextValue(t.NodeID)), F(2, TextValue(t.SessionID)), F(3, TextValue(t.IncarnationID)))
}
func commandActorValue(a CommandActor) Value {
	return StructValue(F(1, TextValue(a.Kind)), F(2, TextValue(a.ID)), F(3, TextValue(a.DeviceID)))
}
func commandPreconditionsValue(p CommandPreconditions) Value {
	return StructValue(F(1, U64Value(p.Epoch)), F(2, TextValue(p.State)), F(3, U64Value(p.ExpectedSeq)))
}

func commandEnvelopeValue(env CommandEnvelope) Value {
	return StructValue(
		F(1, U32Value(env.SchemaVersion)),
		F(2, TextValue(env.SpaceID)),
		F(3, TextValue(env.CommandID)),
		F(4, TextValue(env.Type)),
		F(5, commandTargetValue(env.Target)),
		F(6, commandActorValue(env.Actor)),
		F(7, U64Value(uint64(env.IssuedAt))),
		F(8, U64Value(uint64(env.ExpiresAt))),
		F(9, commandPreconditionsValue(env.Preconditions)),
		F(10, BytesValue(env.PayloadHash)),
		F(11, TextValue(env.SignerID)),
	)
}

func SignCommandEnvelope(priv ed25519.PrivateKey, env *CommandEnvelope) error {
	if env.PayloadHash == nil {
		env.PayloadHash = SHA256(env.Payload)
	}
	if subtle.ConstantTimeCompare(env.PayloadHash, SHA256(env.Payload)) != 1 {
		return Err(CodeInvalidPayload)
	}
	sig, err := SignEd25519(priv, DomainCommand, commandEnvelopeValue(*env))
	if err != nil {
		return err
	}
	env.Signature = sig
	return nil
}

func VerifyCommandEnvelope(pub ed25519.PublicKey, env CommandEnvelope) error {
	if env.SchemaVersion != 1 || env.CommandID == "" || env.Type == "" || env.SpaceID == "" ||
		env.SignerID == "" || env.ExpiresAt <= env.IssuedAt {
		return Err(CodeInvalidSignature)
	}
	if len(env.Payload) > MaxEncodedSize {
		return Err(CodeInvalidPayload)
	}
	if subtle.ConstantTimeCompare(env.PayloadHash, SHA256(env.Payload)) != 1 {
		return Err(CodeInvalidSignature)
	}
	return VerifyEd25519(pub, DomainCommand, commandEnvelopeValue(env), env.Signature)
}

func CommandEnvelopeDigest(env CommandEnvelope) string {
	value := commandEnvelopeValue(env)
	value = StructValue(append(value.Fields, F(12, BytesValue(env.Signature)))...)
	b, _ := Encode(value)
	return hex.EncodeToString(SHA256(b))
}

// CommandEnvelopeValueForControl returns the canonical value including the
// signature, so control-plane idempotency fingerprints the fully signed command.
func CommandEnvelopeValueForControl(env CommandEnvelope) Value {
	value := commandEnvelopeValue(env)
	return StructValue(append(value.Fields, F(12, BytesValue(env.Signature)))...)
}

// Payload codecs

type SessionStartPayload struct {
	Adapter  string
	Scenario []byte
}

func EncodeSessionStartPayload(p SessionStartPayload) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(p.Adapter)), F(2, BytesValue(p.Scenario))))
	return b
}

func DecodeSessionStartPayload(b []byte) (SessionStartPayload, error) {
	v, err := Decode(b)
	if err != nil {
		return SessionStartPayload{}, Err(CodeInvalidPayload)
	}
	adapter, err := fieldText(v, 1)
	if err != nil {
		return SessionStartPayload{}, Err(CodeInvalidPayload)
	}
	scenario, err := fieldBytes(v, 2)
	if err != nil {
		return SessionStartPayload{}, Err(CodeInvalidPayload)
	}
	return SessionStartPayload{Adapter: adapter, Scenario: scenario}, nil
}

type SessionSendPromptPayload struct{ Text string }

func EncodeSessionSendPromptPayload(p SessionSendPromptPayload) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(p.Text))))
	return b
}

func DecodeSessionSendPromptPayload(b []byte) (SessionSendPromptPayload, error) {
	v, err := Decode(b)
	if err != nil {
		return SessionSendPromptPayload{}, Err(CodeInvalidPayload)
	}
	text, err := fieldText(v, 1)
	if err != nil {
		return SessionSendPromptPayload{}, Err(CodeInvalidPayload)
	}
	return SessionSendPromptPayload{Text: text}, nil
}

type SessionPausePayload struct{}

func EncodeSessionPausePayload() []byte {
	b, _ := Encode(StructValue())
	return b
}

func DecodeSessionPausePayload(b []byte) error {
	v, err := Decode(b)
	if err != nil || v.Kind != KindStruct {
		return Err(CodeInvalidPayload)
	}
	return nil
}

type SessionResumePayload struct{}

func EncodeSessionResumePayload() []byte {
	b, _ := Encode(StructValue())
	return b
}

func DecodeSessionResumePayload(b []byte) error {
	v, err := Decode(b)
	if err != nil || v.Kind != KindStruct {
		return Err(CodeInvalidPayload)
	}
	return nil
}

type SessionStopPayload struct{ Reason string }

func EncodeSessionStopPayload(p SessionStopPayload) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(p.Reason))))
	return b
}

func DecodeSessionStopPayload(b []byte) (SessionStopPayload, error) {
	v, err := Decode(b)
	if err != nil {
		return SessionStopPayload{}, Err(CodeInvalidPayload)
	}
	reason, err := fieldText(v, 1)
	if err != nil {
		return SessionStopPayload{}, Err(CodeInvalidPayload)
	}
	return SessionStopPayload{Reason: reason}, nil
}

type ApprovalResolvePayload struct {
	ApprovalID string
	Decision   string
}

func EncodeApprovalResolvePayload(p ApprovalResolvePayload) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(p.ApprovalID)), F(2, TextValue(p.Decision))))
	return b
}

func DecodeApprovalResolvePayload(b []byte) (ApprovalResolvePayload, error) {
	v, err := Decode(b)
	if err != nil {
		return ApprovalResolvePayload{}, Err(CodeInvalidPayload)
	}
	id, err := fieldText(v, 1)
	if err != nil {
		return ApprovalResolvePayload{}, Err(CodeInvalidPayload)
	}
	dec, err := fieldText(v, 2)
	if err != nil {
		return ApprovalResolvePayload{}, Err(CodeInvalidPayload)
	}
	return ApprovalResolvePayload{ApprovalID: id, Decision: dec}, nil
}

type SessionRestorePayload struct {
	Adapter         string
	NativeSessionID string
	Scenario        []byte
}

func EncodeSessionRestorePayload(p SessionRestorePayload) []byte {
	b, _ := Encode(StructValue(F(1, TextValue(p.Adapter)), F(2, TextValue(p.NativeSessionID)), F(3, BytesValue(p.Scenario))))
	return b
}

func DecodeSessionRestorePayload(b []byte) (SessionRestorePayload, error) {
	v, err := Decode(b)
	if err != nil {
		return SessionRestorePayload{}, Err(CodeInvalidPayload)
	}
	adapter, err := fieldText(v, 1)
	if err != nil {
		return SessionRestorePayload{}, Err(CodeInvalidPayload)
	}
	nativeID, err := fieldText(v, 2)
	if err != nil {
		return SessionRestorePayload{}, Err(CodeInvalidPayload)
	}
	scenario, err := fieldBytes(v, 3)
	if err != nil {
		return SessionRestorePayload{}, Err(CodeInvalidPayload)
	}
	return SessionRestorePayload{Adapter: adapter, NativeSessionID: nativeID, Scenario: scenario}, nil
}

type SessionInterruptPayload struct{}

func EncodeSessionInterruptPayload() []byte {
	b, _ := Encode(StructValue())
	return b
}

func DecodeSessionInterruptPayload(b []byte) error {
	v, err := Decode(b)
	if err != nil || v.Kind != KindStruct {
		return Err(CodeInvalidPayload)
	}
	return nil
}
