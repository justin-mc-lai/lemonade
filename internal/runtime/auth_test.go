package runtime_test

import (
	"context"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

func TestDirectorySyncAndVerification(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// The directory read request is node-signed and carries the expected fields.
	last := h.client.lastRequest()
	if last.SchemaVersion != 1 || last.SpaceID != h.spaceID ||
		last.SignerKind != domain.SignerKindNode || last.SignerID != h.nodeID ||
		last.TargetService != domain.TargetServiceControl ||
		last.RequestKind != domain.RequestKindDirectorySnapshot ||
		last.TargetID != h.nodeID || last.RequestID == "" || last.ExpiresAt <= last.IssuedAt {
		t.Fatalf("directory read request: %+v", last)
	}
	if err := domain.VerifyReadRequest(h.nodeKeyPub(), last); err != nil {
		t.Fatalf("directory read request signature: %v", err)
	}

	// Higher directory_seq is accepted.
	h.publishVersion(2, 1, nil)
	if err := h.node.SyncDirectory(ctx); err != nil {
		t.Fatalf("sync seq2: %v", err)
	}
	if got := h.queryInt(`SELECT directory_seq FROM node_meta WHERE id = 1`); got != 2 {
		t.Fatalf("directory_seq = %d, want 2", got)
	}
	// Same seq + same digest is an idempotent no-op.
	if err := h.node.SyncDirectory(ctx); err != nil {
		t.Fatalf("idempotent sync: %v", err)
	}
	// Same seq + different digest conflicts.
	h.publishVersion(2, 1, func(s *domain.DirectorySnapshot) { s.AuthorityKeyID = "auth-other" })
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeConflict)
	// Lower directory_seq conflicts.
	h.publishVersion(1, 1, nil)
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeConflict)
	// Higher seq with lower auth_version conflicts.
	h.publishVersion(3, 0, nil)
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeConflict)
	// Higher seq with same auth_version (renewal) is accepted and keeps auth_version.
	h.publishVersion(3, 1, nil)
	if err := h.node.SyncDirectory(ctx); err != nil {
		t.Fatalf("renewal sync: %v", err)
	}
	if h.queryInt(`SELECT directory_seq FROM node_meta WHERE id = 1`) != 3 ||
		h.queryInt(`SELECT auth_version FROM node_meta WHERE id = 1`) != 1 {
		t.Fatal("renewal versions not persisted")
	}
	// Higher auth_version with higher seq is accepted.
	h.publishVersion(4, 2, nil)
	h.sync()
	if h.queryInt(`SELECT directory_seq FROM node_meta WHERE id = 1`) != 4 ||
		h.queryInt(`SELECT auth_version FROM node_meta WHERE id = 1`) != 2 {
		t.Fatal("auth version bump not persisted")
	}

	// Cross-space snapshot is rejected.
	h.publish(h.buildSnapshot(5, 2, func(s *domain.DirectorySnapshot) { s.SpaceID = "spc_other" }))
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeInvalidSignature)
	// Tampered signature, blob, digest and metadata are rejected.
	good := h.publishVersion(5, 2, nil)
	tampered := cloneSigned(good)
	tampered.Signature[0] ^= 1
	h.client.set(tampered)
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeInvalidSignature)
	tampered = cloneSigned(good)
	tampered.Blob[0] ^= 1
	h.client.set(tampered)
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeInvalidSignature)
	badDigest := cloneSigned(good)
	badDigest.Digest = domain.SHA256([]byte("bad"))
	h.client.set(badDigest)
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeInvalidSignature)
	badMeta := cloneSigned(good)
	badMeta.DirectorySeq = 99
	h.client.set(badMeta)
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeInvalidSignature)
	// Snapshot signed by a different authority key is rejected.
	_, otherPriv, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	wrongSnap := h.buildSnapshot(5, 2, nil)
	blob, sig, digest, err := domain.SignDirectorySnapshot(otherPriv, wrongSnap)
	if err != nil {
		t.Fatal(err)
	}
	h.client.set(&domain.SignedSnapshot{Blob: blob, Signature: sig, Digest: digest, DirectorySeq: 5, AuthVersion: 2, IssuedAt: wrongSnap.IssuedAt, ValidUntil: wrongSnap.ValidUntil, SpaceID: wrongSnap.SpaceID})
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeInvalidSignature)
	// Nil snapshot is rejected.
	h.client.set(nil)
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeInvalidSignature)
	// Expired and not-yet-valid snapshots are retryable authorization failures.
	now := domain.NowMillis(h.clock)
	expired := h.buildSnapshot(5, 2, func(s *domain.DirectorySnapshot) { s.IssuedAt = now - 1000; s.ValidUntil = now - 1 })
	h.publish(expired)
	requireRetryable(t, h.node.SyncDirectory(ctx), domain.CodeAuthorizationUnavailable)
	future := h.buildSnapshot(5, 2, func(s *domain.DirectorySnapshot) { s.IssuedAt = now + 1000; s.ValidUntil = now + 2000 })
	h.publish(future)
	requireRetryable(t, h.node.SyncDirectory(ctx), domain.CodeAuthorizationUnavailable)
	// None of the rejected snapshots advanced the persisted versions.
	if h.queryInt(`SELECT directory_seq FROM node_meta WHERE id = 1`) != 4 ||
		h.queryInt(`SELECT auth_version FROM node_meta WHERE id = 1`) != 2 {
		t.Fatal("rejected snapshots changed applied versions")
	}
}

func TestDirectoryPersistenceAndOfflineMode(t *testing.T) {
	// Cached snapshot works offline when the control plane is unreachable.
	h := newHarness(t)
	sessionID, _ := h.startPlainSession("offline")
	if h.queryInt(`SELECT directory_seq FROM node_meta WHERE id = 1`) != 1 {
		t.Fatal("initial snapshot not applied")
	}
	// Reopen with the directory unavailable: cached snapshot is reused.
	h.close()
	h.client.setError(domain.ErrRetry(domain.CodeAuthorizationUnavailable))
	h.reopen()
	if v := h.view(sessionID); v.State != domain.IncarnationRunning {
		t.Fatalf("offline cached view: %+v", v)
	}
	// New commands still work offline while the snapshot is within grace.
	if _, env := h.promptPlain(sessionID, "offline prompt"); env.CommandID == "" {
		t.Fatal("offline prompt failed")
	}

	// Offline grace expiry fails closed with retryable authorization_unavailable
	// and does not write an inbox terminal row.
	h.clock.Advance(13 * time.Hour) // snapshot valid 24h, offline grace 12h
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: []byte(`{"mode":"plain"}`)})
	env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	inboxBefore := h.queryInt(`SELECT COUNT(*) FROM command_inbox`)
	if _, err := h.submit(env); err == nil {
		t.Fatal("offline grace expiry accepted command")
	} else {
		requireRetryable(t, err, domain.CodeAuthorizationUnavailable)
	}
	if h.queryInt(`SELECT COUNT(*) FROM command_inbox`) != inboxBefore {
		t.Fatal("authorization_unavailable wrote inbox row")
	}
	rr := h.ownerRead(domain.RequestKindSnapshot, sessionID)
	if _, err := h.node.GetSnapshot(context.Background(), rr, sessionID, sessionID); err == nil {
		t.Fatal("offline grace expiry allowed read")
	} else {
		requireRetryable(t, err, domain.CodeAuthorizationUnavailable)
	}
	// A fresh snapshot restores service and the same command succeeds (no sticky failure).
	h.client.clearError()
	h.publishVersion(2, 1, nil)
	if res := h.mustSubmit(env); res.Status != domain.CommandCompleted || res.SessionID == "" {
		t.Fatalf("command after recovery: %+v", res)
	}
	if h.queryInt(`SELECT COUNT(*) FROM command_inbox WHERE command_id = ?`, env.CommandID) != 1 {
		t.Fatal("recovered command missing from inbox")
	}

	// Snapshot valid_until expiry also fails closed until a new snapshot arrives.
	h2 := newHarness(t)
	h2.clock.Advance(25 * time.Hour)
	h2.client.setError(domain.ErrRetry(domain.CodeAuthorizationUnavailable))
	env2 := h2.newCommand(h2.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	if _, err := h2.submit(env2); err == nil {
		t.Fatal("expired snapshot accepted command")
	} else {
		requireRetryable(t, err, domain.CodeAuthorizationUnavailable)
	}
	if h2.queryInt(`SELECT COUNT(*) FROM command_inbox`) != 0 {
		t.Fatal("expired snapshot wrote inbox row")
	}
	h2.client.clearError()
	h2.publishVersion(2, 1, nil)
	if res := h2.mustSubmit(env2); res.Status != domain.CommandCompleted {
		t.Fatalf("command after snapshot renewal: %+v", res)
	}
}

func TestNodeRevocationViaClientAndSnapshot(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	sessionID, _ := h.startPlainSession("ok")
	term, promptEnv := h.promptPlain(sessionID, "hi")
	eventsBefore := h.eventCount(sessionID)

	// Explicit control-plane node_revoked stops all new commands and reads.
	h.client.setError(domain.Err(domain.CodeNodeRevoked))
	requireCode(t, h.node.SyncDirectory(ctx), domain.CodeNodeRevoked)
	// Existing command retry still returns its stored terminal result.
	dup := h.mustSubmit(promptEnv)
	if dup.Status != term.Status || dup.Outcome != term.Outcome || h.eventCount(sessionID) != eventsBefore {
		t.Fatalf("retry after revoke changed result/events: %+v", dup)
	}
	// New command is rejected deterministically node_revoked.
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: []byte(`{"mode":"plain"}`)})
	newEnv := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	res := h.mustReject(newEnv, domain.CodeNodeRevoked)
	if res.Status != domain.CommandRejected || res.ReasonCode != domain.CodeNodeRevoked {
		t.Fatalf("revoked reject: %+v", res)
	}
	if got := h.queryString(`SELECT status FROM command_inbox WHERE command_id = ?`, newEnv.CommandID); got != domain.CommandRejected {
		t.Fatalf("revoked inbox status = %q", got)
	}
	if got := h.queryString(`SELECT reason_code FROM command_inbox WHERE command_id = ?`, newEnv.CommandID); got != domain.CodeNodeRevoked {
		t.Fatalf("revoked inbox reason = %q", got)
	}
	// Reads are rejected node_revoked.
	if _, err := h.node.GetSession(ctx, h.ownerRead(domain.RequestKindSession, sessionID), sessionID); err == nil {
		t.Fatal("revoked node served read")
	} else {
		requireCode(t, err, domain.CodeNodeRevoked)
	}

	// Revocation signalled by a signed snapshot behaves the same and persists.
	h2 := newHarness(t)
	h2.publishVersion(2, 1, func(s *domain.DirectorySnapshot) {
		s.Nodes[0].Status = domain.StatusRevoked
		s.Nodes[0].RevokedAtVersion = 2
	})
	h2.sync()
	env := h2.newCommand(h2.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	h2.mustReject(env, domain.CodeNodeRevoked)
	if _, err := h2.node.GetSession(ctx, h2.ownerRead(domain.RequestKindSession, "ses_x"), "ses_x"); err == nil {
		t.Fatal("snapshot-revoked node served read")
	} else {
		requireCode(t, err, domain.CodeNodeRevoked)
	}
	// Reopen with the directory unavailable: stored revoked snapshot still blocks.
	h2.close()
	h2.client.setError(domain.ErrRetry(domain.CodeAuthorizationUnavailable))
	h2.reopen()
	if _, err := h2.node.GetSession(ctx, h2.ownerRead(domain.RequestKindSession, "ses_x"), "ses_x"); err == nil {
		t.Fatal("reopened revoked node served read")
	} else {
		requireCode(t, err, domain.CodeNodeRevoked)
	}
}

func TestCommandValidationAndSignatureOrder(t *testing.T) {
	h := newHarness(t)
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: []byte(`{"mode":"plain"}`)})
	base := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	inboxCount := func() int { return h.queryInt(`SELECT COUNT(*) FROM command_inbox`) }
	eventsCount := func() int { return h.eventCount("node:" + h.nodeID) }
	beforeInbox := inboxCount()
	beforeEvents := eventsCount()

	// Envelope shape/size failures never touch the inbox.
	shapeCases := []struct {
		name   string
		mutate func(*domain.CommandEnvelope)
		code   string
	}{
		{"schema", func(e *domain.CommandEnvelope) { e.SchemaVersion = 2 }, domain.CodeInvalidSignature},
		{"missing_command_id", func(e *domain.CommandEnvelope) { e.CommandID = "" }, domain.CodeInvalidSignature},
		{"missing_type", func(e *domain.CommandEnvelope) { e.Type = "" }, domain.CodeInvalidSignature},
		{"missing_signer", func(e *domain.CommandEnvelope) { e.SignerID = "" }, domain.CodeInvalidSignature},
		{"bad_window", func(e *domain.CommandEnvelope) { e.ExpiresAt = e.IssuedAt }, domain.CodeInvalidSignature},
		{"missing_signature", func(e *domain.CommandEnvelope) { e.Signature = nil }, domain.CodeInvalidSignature},
		{"short_signature", func(e *domain.CommandEnvelope) { e.Signature = e.Signature[:10] }, domain.CodeInvalidSignature},
		{"bad_payload_hash", func(e *domain.CommandEnvelope) { e.PayloadHash = []byte{1, 2} }, domain.CodeInvalidSignature},
		{"oversized_payload", func(e *domain.CommandEnvelope) {
			e.Payload = make([]byte, domain.MaxEncodedSize+1)
			e.PayloadHash = domain.SHA256(e.Payload)
		}, domain.CodeInvalidPayload},
	}
	for _, tc := range shapeCases {
		env := base
		tc.mutate(&env)
		if _, err := h.submit(env); err == nil {
			t.Fatalf("%s: accepted", tc.name)
		} else {
			requireCode(t, err, tc.code)
		}
	}

	// Unknown signer is rejected before any inbox write.
	unknown := base
	unknown.SignerID = "dev_unknown"
	unknown = h.sign(h.owner, unknown)
	requireCode(t, h.mustSubmitErr(unknown), domain.CodeInvalidSignature)
	// Signature made with the wrong key is rejected.
	wrongKey := h.sign(h.collab, base)
	requireCode(t, h.mustSubmitErr(wrongKey), domain.CodeInvalidSignature)
	// Tampering any signed field invalidates the signature.
	tamperCases := map[string]func(*domain.CommandEnvelope){
		"space":       func(e *domain.CommandEnvelope) { e.SpaceID = "spc_2" },
		"type":        func(e *domain.CommandEnvelope) { e.Type = domain.CommandTypeSessionStop },
		"target":      func(e *domain.CommandEnvelope) { e.Target.SessionID = "ses_other" },
		"target_node": func(e *domain.CommandEnvelope) { e.Target.NodeID = "node_2" },
		"actor":       func(e *domain.CommandEnvelope) { e.Actor.ID = "usr_other" },
		"time":        func(e *domain.CommandEnvelope) { e.ExpiresAt++ },
		"precond":     func(e *domain.CommandEnvelope) { e.Preconditions.Epoch = 9 },
		"payload":     func(e *domain.CommandEnvelope) { e.Payload = []byte("tampered") },
		"payloadhash": func(e *domain.CommandEnvelope) { e.PayloadHash = domain.SHA256([]byte("other")) },
		"signer":      func(e *domain.CommandEnvelope) { e.SignerID = h.collab.id },
	}
	for name, mutate := range tamperCases {
		env := base
		mutate(&env)
		if _, err := h.submit(env); err == nil {
			t.Fatalf("tampered %s accepted", name)
		} else {
			requireCode(t, err, domain.CodeInvalidSignature)
		}
	}
	// Cross-space envelope validly signed by a known device is still rejected.
	cross := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	cross.SpaceID = "spc_2"
	cross = h.sign(h.owner, cross)
	requireCode(t, h.mustSubmitErr(cross), domain.CodeInvalidSignature)
	if inboxCount() != beforeInbox || eventsCount() != beforeEvents {
		t.Fatalf("unauthenticated commands touched inbox/events: inbox %d->%d events %d->%d",
			beforeInbox, inboxCount(), beforeEvents, eventsCount())
	}
}

func TestCommandAuthorizationRejectionsAndStoredResults(t *testing.T) {
	h := newHarness(t)
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: []byte(`{"mode":"plain"}`)})

	// Deterministic authorization rejections persist a terminal rejected row and
	// append a single command.rejected event on the node stream.
	reject := func(env domain.CommandEnvelope, code string) *runtime.CommandResult {
		t.Helper()
		res := h.mustReject(env, code)
		stored := h.commandResult(env.CommandID)
		if stored.Status != domain.CommandRejected || stored.ReasonCode != code {
			t.Fatalf("stored rejection for %s: %+v", env.CommandID, stored)
		}
		if got := h.queryString(`SELECT status FROM command_inbox WHERE command_id = ?`, env.CommandID); got != domain.CommandRejected {
			t.Fatalf("inbox status for %s = %q", env.CommandID, got)
		}
		return res
	}
	// viewer -> role_denied
	viewerEnv := h.newCommand(h.viewer, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	reject(viewerEnv, domain.CodeRoleDenied)
	// pending -> membership_not_active
	pendingEnv := h.newCommand(h.pending, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	reject(pendingEnv, domain.CodeMembershipNotActive)
	// revoked -> membership_revoked
	revokedEnv := h.newCommand(h.revoked, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	reject(revokedEnv, domain.CodeMembershipRevoked)
	// out of scope -> node_out_of_scope
	scopeEnv := h.newCommand(h.outOfScope, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	reject(scopeEnv, domain.CodeNodeOutOfScope)
	// target other node -> node_out_of_scope
	targetEnv := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	targetEnv.Target.NodeID = "node_2"
	targetEnv = h.sign(h.owner, targetEnv)
	reject(targetEnv, domain.CodeNodeOutOfScope)
	// expired by trusted clock -> command_expired
	now := domain.NowMillis(h.clock)
	expiredEnv := h.newCommandAt(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload, now-1000, now-1)
	reject(expiredEnv, domain.CodeCommandExpired)

	// Each rejection wrote exactly one command.rejected event on the node stream.
	nodeStream := "node:" + h.nodeID
	if got := h.eventCountType(nodeStream, "command.rejected"); got != 6 {
		t.Fatalf("command.rejected events = %d, want 6", got)
	}
	// Replaying a rejected command returns the stored rejection without new events.
	before := h.eventCount(nodeStream)
	dup := h.mustSubmit(viewerEnv)
	if dup.Status != domain.CommandRejected || dup.ReasonCode != domain.CodeRoleDenied || h.eventCount(nodeStream) != before {
		t.Fatalf("rejected replay: %+v events %d -> %d", dup, before, h.eventCount(nodeStream))
	}

	// After the viewer is promoted, the same command id still returns the
	// original rejected terminal result (inbox checked before authorization).
	h.publishVersion(2, 1, func(s *domain.DirectorySnapshot) {
		for i := range s.Devices {
			if s.Devices[i].DeviceID == h.viewer.id {
				s.Devices[i].Role = string(domain.RoleCollaborator)
			}
		}
	})
	h.sync()
	after := h.eventCount(nodeStream)
	dup = h.mustSubmit(viewerEnv)
	if dup.Status != domain.CommandRejected || dup.ReasonCode != domain.CodeRoleDenied || h.eventCount(nodeStream) != after {
		t.Fatalf("promoted replay changed stored result: %+v", dup)
	}
	// A new command id from the now-collaborator viewer succeeds.
	fresh := h.newCommand(h.viewer, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	if res := h.mustSubmit(fresh); res.Status != domain.CommandCompleted || res.SessionID == "" {
		t.Fatalf("promoted viewer new command: %+v", res)
	}

	// Revoked device retry still returns the stored membership_revoked result.
	before = h.eventCount(nodeStream)
	dup = h.mustSubmit(revokedEnv)
	if dup.Status != domain.CommandRejected || dup.ReasonCode != domain.CodeMembershipRevoked || h.eventCount(nodeStream) != before {
		t.Fatalf("revoked replay: %+v", dup)
	}
}

func TestCommandIDConflictAndCompletedRetryAfterConditionChanges(t *testing.T) {
	h := newHarness(t)
	// Use collaborator so we can revoke it later.
	sessionID, _ := h.startPlainSessionWith(h.collab, "ok")
	promptRes, promptEnv := h.sendPrompt(h.collab, sessionID, "hello")
	if promptRes.Status != domain.CommandAccepted {
		t.Fatalf("send_prompt status = %s", promptRes.Status)
	}
	h.waitIdle()
	term := h.commandResult(promptEnv.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("prompt terminal: %+v", term)
	}

	// Same command id with changed payload is a conflict and preserves the row.
	conflict := promptEnv
	conflict.Payload = domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "different"})
	conflict.PayloadHash = nil
	conflict = h.sign(h.collab, conflict)
	requireCode(t, h.mustSubmitErr(conflict), domain.CodeCommandIDConflict)
	// Same command id from a different signer is also a conflict.
	otherSigner := h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, term.IncarnationID,
		domain.CommandPreconditions{Epoch: 1, State: domain.IncarnationWaitingInput},
		domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "hello"}))
	otherSigner.CommandID = promptEnv.CommandID
	otherSigner = h.sign(h.owner, otherSigner)
	requireCode(t, h.mustSubmitErr(otherSigner), domain.CodeCommandIDConflict)
	// Original stored result is unchanged.
	stored := h.commandResult(promptEnv.CommandID)
	if stored.Status != term.Status || stored.Outcome != term.Outcome || string(stored.ResultJSON) != string(term.ResultJSON) {
		t.Fatalf("stored result changed after conflicts: %+v", stored)
	}

	// Pause (epoch change), revoke the device, and let the command expire.
	if r := h.pause(sessionID); r.Status != domain.CommandCompleted {
		t.Fatalf("pause: %+v", r)
	}
	h.publishVersion(2, 1, func(s *domain.DirectorySnapshot) {
		for i := range s.Devices {
			if s.Devices[i].DeviceID == h.collab.id {
				s.Devices[i].Status = domain.StatusRevoked
				s.Devices[i].RevokedAtVersion = 2
			}
		}
	})
	h.sync()
	h.clock.Advance(61 * time.Second)
	eventsBefore := h.eventCount(sessionID)
	dup := h.mustSubmit(promptEnv)
	if dup.Status != term.Status || dup.Outcome != term.Outcome || string(dup.ResultJSON) != string(term.ResultJSON) {
		t.Fatalf("retry after pause/revoke/expiry changed result: %+v vs %+v", dup, term)
	}
	if h.eventCount(sessionID) != eventsBefore {
		t.Fatalf("retry after condition change appended events: %d -> %d", eventsBefore, h.eventCount(sessionID))
	}
	// A new command from the revoked collaborator is now rejected.
	newEnv := h.newCommand(h.collab, domain.CommandTypeSessionSend, sessionID, term.IncarnationID,
		domain.CommandPreconditions{Epoch: 2, State: domain.IncarnationPaused},
		domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "new"}))
	h.mustReject(newEnv, domain.CodeMembershipRevoked)
}

func TestReadAuthorizationMatrix(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	sessionID, _ := h.startPlainSession("ok")
	_, promptEnv := h.promptPlain(sessionID, "hi")

	// Owner, scoped collaborator, and viewer can all read node projections.
	for _, dev := range []*testDevice{h.owner, h.collab, h.viewer} {
		if _, err := h.node.GetSession(ctx, h.readRequest(dev, domain.RequestKindSession, sessionID, time.Minute), sessionID); err != nil {
			t.Fatalf("GetSession as %s: %v", dev.id, err)
		}
		if _, err := h.node.GetSnapshot(ctx, h.readRequest(dev, domain.RequestKindSnapshot, sessionID, time.Minute), sessionID, sessionID); err != nil {
			t.Fatalf("GetSnapshot as %s: %v", dev.id, err)
		}
		if _, err := h.node.ListApprovals(ctx, h.readRequest(dev, domain.RequestKindListApprovals, sessionID, time.Minute), sessionID); err != nil {
			t.Fatalf("ListApprovals as %s: %v", dev.id, err)
		}
		if _, err := h.node.GetCommandResult(ctx, h.readRequest(dev, domain.RequestKindCommandResult, promptEnv.CommandID, time.Minute), promptEnv.CommandID); err != nil {
			t.Fatalf("GetCommandResult as %s: %v", dev.id, err)
		}
	}

	// Structurally invalid read requests.
	if _, err := h.node.GetSession(ctx, domain.ReadRequest{}, sessionID); err == nil {
		t.Fatal("empty read request accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	badService := h.readRequest(h.owner, domain.RequestKindSession, sessionID, time.Minute)
	badService.TargetService = domain.TargetServiceControl
	badService = h.signReadRequest(h.owner, badService)
	if _, err := h.node.GetSession(ctx, badService, sessionID); err == nil {
		t.Fatal("control-targeted read request accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	// Request kind must match the called method.
	wrongKind := h.readRequest(h.owner, domain.RequestKindSnapshot, sessionID, time.Minute)
	if _, err := h.node.GetSession(ctx, wrongKind, sessionID); err == nil {
		t.Fatal("mismatched request kind accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	// Node signer kind is not allowed for node data reads.
	nodeSigner := h.readRequest(h.owner, domain.RequestKindSession, sessionID, time.Minute)
	nodeSigner.SignerKind = domain.SignerKindNode
	nodeSigner.SignerID = h.nodeID
	nodeSigner = h.signReadRequest(h.owner, nodeSigner)
	if _, err := h.node.GetSession(ctx, nodeSigner, sessionID); err == nil {
		t.Fatal("node signer read accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	// Cross-space read request is rejected with no data.
	crossSpace := h.readRequest(h.owner, domain.RequestKindSession, sessionID, time.Minute)
	crossSpace.SpaceID = "spc_2"
	crossSpace = h.signReadRequest(h.owner, crossSpace)
	if _, err := h.node.GetSession(ctx, crossSpace, sessionID); err == nil {
		t.Fatal("cross-space read accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}

	// Signature failures.
	tampered := h.readRequest(h.owner, domain.RequestKindSnapshot, sessionID, time.Minute)
	tampered.Signature[0] ^= 1
	if _, err := h.node.GetSnapshot(ctx, tampered, sessionID, sessionID); err == nil {
		t.Fatal("tampered read accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidSignature)
	}
	tamperedField := h.readRequest(h.owner, domain.RequestKindSnapshot, sessionID, time.Minute)
	tamperedField.TargetID = "ses_other"
	if _, err := h.node.GetSnapshot(ctx, tamperedField, sessionID, sessionID); err == nil {
		t.Fatal("tampered target id accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidSignature)
	}
	wrongKey := h.readRequest(h.owner, domain.RequestKindSession, sessionID, time.Minute)
	wrongKey = h.signReadRequest(h.collab, wrongKey)
	if _, err := h.node.GetSession(ctx, wrongKey, sessionID); err == nil {
		t.Fatal("wrong-key read accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidSignature)
	}

	// Device state/role/scope checks.
	unknown := h.readRequest(h.owner, domain.RequestKindSession, sessionID, time.Minute)
	unknown.SignerID = "dev_unknown"
	unknown = h.signReadRequest(h.owner, unknown)
	if _, err := h.node.GetSession(ctx, unknown, sessionID); err == nil {
		t.Fatal("unknown device read accepted")
	} else {
		requireCode(t, err, domain.CodeMembershipNotActive)
	}
	if _, err := h.node.GetSession(ctx, h.readRequest(h.pending, domain.RequestKindSession, sessionID, time.Minute), sessionID); err == nil {
		t.Fatal("pending device read accepted")
	} else {
		requireCode(t, err, domain.CodeMembershipNotActive)
	}
	if _, err := h.node.GetSession(ctx, h.readRequest(h.revoked, domain.RequestKindSession, sessionID, time.Minute), sessionID); err == nil {
		t.Fatal("revoked device read accepted")
	} else {
		requireCode(t, err, domain.CodeMembershipRevoked)
	}
	if _, err := h.node.GetSession(ctx, h.readRequest(h.outOfScope, domain.RequestKindSession, sessionID, time.Minute), sessionID); err == nil {
		t.Fatal("out-of-scope read accepted")
	} else {
		requireCode(t, err, domain.CodeNodeOutOfScope)
	}

	// Expired read request by trusted clock.
	short := h.readRequest(h.owner, domain.RequestKindSnapshot, sessionID, time.Second)
	h.clock.Advance(2 * time.Second)
	if _, err := h.node.GetSnapshot(ctx, short, sessionID, sessionID); err == nil {
		t.Fatal("expired read accepted")
	} else {
		requireCode(t, err, domain.CodeReadExpired)
	}

	// SubscribeEvents rejects empty stream and unauthorized requests before streaming.
	if _, err := h.node.SubscribeEvents(ctx, h.ownerRead(domain.RequestKindSubscribeEvents, ""), "", 0); err == nil {
		t.Fatal("empty stream subscribe accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidPayload)
	}
	if _, err := h.node.SubscribeEvents(ctx, h.readRequest(h.revoked, domain.RequestKindSubscribeEvents, sessionID, time.Minute), sessionID, 0); err == nil {
		t.Fatal("revoked device subscribe accepted")
	} else {
		requireCode(t, err, domain.CodeMembershipRevoked)
	}

	// Invalid role in snapshot -> role_denied.
	h.publishVersion(2, 1, func(s *domain.DirectorySnapshot) {
		for i := range s.Devices {
			if s.Devices[i].DeviceID == h.viewer.id {
				s.Devices[i].Role = "guest"
			}
		}
	})
	h.sync()
	if _, err := h.node.GetSession(ctx, h.readRequest(h.viewer, domain.RequestKindSession, sessionID, time.Minute), sessionID); err == nil {
		t.Fatal("invalid-role read accepted")
	} else {
		requireCode(t, err, domain.CodeRoleDenied)
	}

	// No snapshot: reads fail closed with retryable authorization_unavailable.
	h2 := newHarnessWith(t, func(h *harness, cfg *runtime.Config) {
		h.client.setError(domain.ErrRetry(domain.CodeAuthorizationUnavailable))
	})
	if _, err := h2.node.GetSession(ctx, h2.ownerRead(domain.RequestKindSession, "ses_x"), "ses_x"); err == nil {
		t.Fatal("no-snapshot read accepted")
	} else {
		requireRetryable(t, err, domain.CodeAuthorizationUnavailable)
	}
	if _, err := h2.node.SubscribeEvents(ctx, h2.ownerRead(domain.RequestKindSubscribeEvents, "ses_x"), "ses_x", 0); err == nil {
		t.Fatal("no-snapshot subscribe accepted")
	} else {
		requireRetryable(t, err, domain.CodeAuthorizationUnavailable)
	}
}

func (h *harness) signReadRequest(dev *testDevice, rr domain.ReadRequest) domain.ReadRequest {
	h.t.Helper()
	if err := domain.SignReadRequest(dev.priv, &rr); err != nil {
		h.t.Fatalf("sign read request: %v", err)
	}
	return rr
}

func (h *harness) mustSubmitErr(env domain.CommandEnvelope) error {
	h.t.Helper()
	_, err := h.submit(env)
	if err == nil {
		h.t.Fatalf("submit %s unexpectedly succeeded", env.Type)
	}
	return err
}

func (h *harness) startPlainSessionWith(dev *testDevice, assistant string) (string, string) {
	h.t.Helper()
	scenario := []byte(`{"mode":"plain","assistant":"` + assistant + `"}`)
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: scenario})
	env := h.newCommand(dev, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	res := h.mustSubmit(env)
	if res.Status != domain.CommandCompleted || res.SessionID == "" || res.IncarnationID == "" {
		h.t.Fatalf("session.start result: %+v", res)
	}
	return res.SessionID, res.IncarnationID
}

func TestReadRequestTargetBinding(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	sessionID, _ := h.startPlainSession("ok")
	_, promptEnv := h.promptPlain(sessionID, "hi")

	// A validly signed read request for a different target is rejected.
	if _, err := h.node.GetSession(ctx, h.readRequest(h.owner, domain.RequestKindSession, "ses_other", time.Minute), sessionID); err == nil {
		t.Fatal("GetSession accepted a read request for another target")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	if _, err := h.node.GetSnapshot(ctx, h.readRequest(h.owner, domain.RequestKindSnapshot, "ses_other", time.Minute), sessionID, sessionID); err == nil {
		t.Fatal("GetSnapshot accepted a read request for another target")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	if _, err := h.node.ListApprovals(ctx, h.readRequest(h.owner, domain.RequestKindListApprovals, "ses_other", time.Minute), sessionID); err == nil {
		t.Fatal("ListApprovals accepted a read request for another target")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	if _, err := h.node.GetCommandResult(ctx, h.readRequest(h.owner, domain.RequestKindCommandResult, "cmd_other", time.Minute), promptEnv.CommandID); err == nil {
		t.Fatal("GetCommandResult accepted a read request for another target")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	if _, err := h.node.SubscribeEvents(ctx, h.readRequest(h.owner, domain.RequestKindSubscribeEvents, "ses_other", time.Minute), sessionID, 0); err == nil {
		t.Fatal("SubscribeEvents accepted a read request for another target")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}
	if _, err := h.node.GetSnapshot(ctx, h.readRequest(h.owner, domain.RequestKindSnapshot, "", time.Minute), sessionID, sessionID); err == nil {
		t.Fatal("GetSnapshot accepted an empty target id")
	} else {
		requireCode(t, err, domain.CodeInvalidReadRequest)
	}

	// Empty stream_id falls back to session_id and still requires target binding.
	snap, err := h.node.GetSnapshot(ctx, h.readRequest(h.owner, domain.RequestKindSnapshot, sessionID, time.Minute), "", sessionID)
	if err != nil {
		t.Fatalf("GetSnapshot with empty stream id: %v", err)
	}
	if snap.StreamID != sessionID || snap.Session == nil || snap.Session.SessionID != sessionID {
		t.Fatalf("GetSnapshot fallback snapshot: %+v", snap)
	}

	// Changing the target id without re-signing fails signature verification first.
	tampered := h.readRequest(h.owner, domain.RequestKindSnapshot, sessionID, time.Minute)
	tampered.TargetID = "ses_other"
	if _, err := h.node.GetSnapshot(ctx, tampered, sessionID, sessionID); err == nil {
		t.Fatal("tampered target id accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidSignature)
	}
}
