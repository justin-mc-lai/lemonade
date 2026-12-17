package e2e

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/transport"
)

func TestE2ETransportSecrets(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	ctrlProc, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Secrets Space")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()
	authHex := hex.EncodeToString(authPub)
	nodeID := "node_secret"
	nodeKeysDir := filepath.Join(tmp, nodeID, "keys")
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, nodeKeysDir, "Secret Node")

	pki := newRelayPKI(t, filepath.Join(tmp, "pki"))
	relayToken := "relay-token-secret-9d3a1f2b"
	relay := startRelayBinary(t, tmp, "relay", pki, relayToken)
	tap := startTCPTap(t, relay.addr)
	tapURL := "https://" + tap.Addr()
	tokenFile := filepath.Join(relay.dir, "token")

	opts := nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex}
	opts.extra = []string{"--relay-url", tapURL, "--relay-ca", pki.caFile, "--relay-token-file", tokenFile}
	nodeProc, _ := startNodeNamed(t, tmp, nodeID, opts)
	waitFor(t, 5*time.Second, "tunnel through tap", func() (bool, error) {
		tunnels, _, err := relayHealthCounts(relay.url, pki.tlsConfig)
		return err == nil && tunnels == 1, err
	})

	dev := addSpaceDevice(t, ctrl, owner, tmp, spaceID, "dev_secret", "collaborator")
	cachePath := filepath.Join(tmp, "directory-cache.json")
	cache := newDirectoryCache(t, dev, spaceID, authPub, ctrl, cachePath)
	if err := cache.Refresh(ctx); err != nil {
		t.Fatalf("directory cache refresh: %v", err)
	}
	nodePub, err := cache.NodeX25519Public(nodeID)
	if err != nil {
		t.Fatalf("cache node key: %v", err)
	}
	res, err := transport.SelectPath(ctx, transport.PathTarget{
		SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: nodePub,
		Device: credsFor(dev, 0, 0), Clock: domain.RealClock{},
		RelayURL: tapURL, RelayTLSConfig: pki.tlsConfig,
	})
	if err != nil {
		t.Fatalf("select relay path: %v attempts=%+v", err, res.Attempts)
	}
	defer closePathResult(res)
	if res.Kind != "relay" || res.Source != "relay" {
		t.Fatalf("path: %+v", res)
	}
	remote := nodeFromPath(t, res)

	// Ordinary prompt body is persisted only as a node content event.
	sessionID, _ := startPlainSession(t, remote, dev, spaceID, nodeID)
	ordinary := "SENTINEL_ORDINARY_BODY_3f8a2c7e9b1d"
	promptRes, _ := sendPrompt(t, remote, dev, spaceID, nodeID, sessionID, ordinary)
	if promptRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("prompt rejected: %s", promptRes.GetReasonCode())
	}
	nodeDBPath := filepath.Join(tmp, nodeID, "node.db")
	nodeDB := openReadOnly(t, nodeDBPath)
	waitFor(t, 5*time.Second, "ordinary content event", func() (bool, error) {
		var n int
		err := nodeDB.QueryRow(`SELECT COUNT(*) FROM events WHERE type='message.user' AND visibility='content' AND instr(CAST(payload AS TEXT), ?) > 0`, ordinary).Scan(&n)
		return n == 1, err
	})
	if got := queryInt(t, nodeDB, `SELECT COUNT(*) FROM events WHERE instr(CAST(payload AS TEXT), ?) > 0 AND (visibility != 'content' OR type != 'message.user')`, ordinary); got != 0 {
		t.Fatalf("ordinary body persisted outside content event: %d", got)
	}

	// Secret sentinel payloads are rejected without being persisted or echoed.
	secret := "SENTINEL_SECRET_DO_NOT_PERSIST_5a6b7c8d"
	now := time.Now().UnixMilli()
	badScenario := []byte(`{"mode":"bogus","assistant":"` + secret + `"}`)
	badPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: badScenario})
	badEnv, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeSessionStart, domain.CommandTarget{NodeID: nodeID}, domain.CommandPreconditions{}, badPayload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	badRes, err := remote.SubmitCommand(ctx, badEnv)
	if err != nil {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("rejected command error leaked secret sentinel: %v", err)
		}
		t.Fatalf("rejected command RPC: %v", err)
	}
	if badRes.GetStatus() != domain.CommandRejected || badRes.GetReasonCode() != domain.CodeInvalidPayload {
		t.Fatalf("secret scenario command: %+v", badRes)
	}
	if strings.Contains(string(badRes.GetResultJson()), secret) || strings.Contains(badRes.String(), secret) {
		t.Fatal("rejected command result leaked secret sentinel")
	}
	unsupportedPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "real", Scenario: []byte(`{"mode":"plain","assistant":"` + secret + `"}`)})
	unsupportedEnv, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeSessionStart, domain.CommandTarget{NodeID: nodeID}, domain.CommandPreconditions{}, unsupportedPayload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	unsupportedRes, err := remote.SubmitCommand(ctx, unsupportedEnv)
	if err != nil {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("unsupported adapter error leaked secret sentinel: %v", err)
		}
		t.Fatalf("unsupported adapter RPC: %v", err)
	}
	if unsupportedRes.GetStatus() != domain.CommandRejected || unsupportedRes.GetReasonCode() != domain.CodeUnsupportedCapability {
		t.Fatalf("unsupported adapter command: %+v", unsupportedRes)
	}
	if strings.Contains(string(unsupportedRes.GetResultJson()), secret) || strings.Contains(unsupportedRes.String(), secret) {
		t.Fatal("unsupported adapter result leaked secret sentinel")
	}
	if got := queryInt(t, nodeDB, `SELECT COUNT(*) FROM events WHERE visibility='secret'`); got != 0 {
		t.Fatalf("secret events persisted: %d", got)
	}

	// Collect private key material that must never appear outside key stores.
	nodeEd, nodeX := nodePrivateKeys(t, nodeKeysDir, nodeID)
	ctrlKS, err := keystore.NewFileKeyStore(filepath.Join(tmp, "control", "keys"))
	if err != nil {
		t.Fatal(err)
	}
	authPriv, err := ctrlKS.Get(ctx, "authority", keystore.KindEd25519)
	if err != nil {
		t.Fatal(err)
	}
	privNeedles := [][]byte{
		owner.EdPriv, owner.XPriv, dev.EdPriv, dev.XPriv, nodeEd, nodeX, authPriv,
	}
	for _, k := range privNeedles {
		if len(k) == 0 {
			t.Fatal("empty private key material")
		}
	}

	// Give relay logs a moment to flush, then scan every artifact.
	time.Sleep(150 * time.Millisecond)
	otherNeedles := [][]byte{[]byte(ordinary), []byte(secret), []byte(relayToken)}
	allNeedles := append(append([][]byte(nil), otherNeedles...), privNeedles...)

	relayLogNeedles := append(append([][]byte(nil), otherNeedles...), privNeedles...)
	scanFiles(t, "relay log", []string{relay.proc.logPath}, relayLogNeedles...)
	assertNoNeedles(t, "relay forwarded bytes", tap.Bytes(), allNeedles...)

	entries, err := os.ReadDir(relay.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if name == "token" || name == "relay.log" {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(relay.dir, name))
		if rerr != nil {
			t.Fatal(rerr)
		}
		assertNoNeedles(t, "relay state "+name, data, allNeedles...)
	}
	for _, e := range entries {
		if e.Name() != "token" && e.Name() != "relay.log" {
			t.Fatalf("unexpected relay state file %q", e.Name())
		}
	}

	ctrlDB := filepath.Join(tmp, "control", "control.db")
	scanFiles(t, "control db", []string{ctrlDB, ctrlDB + "-wal"}, allNeedles...)
	scanFiles(t, "control log", []string{ctrlProc.logPath}, allNeedles...)
	scanFiles(t, "node log", []string{nodeProc.logPath}, allNeedles...)
	scanFiles(t, "directory cache", []string{cachePath}, allNeedles...)
	scanFiles(t, "node db", []string{nodeDBPath, nodeDBPath + "-wal"}, append([][]byte{[]byte(secret), []byte(relayToken)}, privNeedles...)...)

	foundInDB := false
	for _, p := range []string{nodeDBPath, nodeDBPath + "-wal"} {
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			if os.IsNotExist(rerr) {
				continue
			}
			t.Fatal(rerr)
		}
		if bytes.Contains(data, []byte(ordinary)) {
			foundInDB = true
		}
	}
	if !foundInDB {
		t.Fatal("ordinary body missing from node SQLite content event")
	}
}
