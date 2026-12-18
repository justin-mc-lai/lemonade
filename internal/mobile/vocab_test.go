package mobile

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

func TestErrorVocabCoversEveryGuidanceCode(t *testing.T) {
	forbidden := []string{"协议", "租约", "票据", "worktree", "endpoint", "node_id", "ticket_id", "attempt_id", "mdns", "txt", "noise", "provider", "api key", "api_key", "模型密钥", "密钥"}
	for _, code := range guidanceCodes() {
		entry := errorVocab(code)
		if entry.Label == "" || entry.Icon == "" || entry.Status == "" {
			t.Fatalf("incomplete error vocab for %s: %+v", code, entry)
		}
		if entry.Label == code || strings.Contains(entry.Label, "_") {
			t.Fatalf("error vocab for %s exposes raw code label %q", code, entry.Label)
		}
		for _, term := range forbidden {
			if strings.Contains(strings.ToLower(entry.Label+entry.Meaning), strings.ToLower(term)) {
				t.Fatalf("error vocab for %s leaks forbidden term %q", code, term)
			}
		}
	}
	fallback := errorVocab("some_future_code")
	if fallback.Label != "需要处理" || fallback.Label == "some_future_code" || fallback.Icon == "" {
		t.Fatalf("unknown error fallback=%+v", fallback)
	}
	expired := errorVocab(domain.CodeCredentialExpired)
	if expired.Label != "访问已过期" || expired.Icon == "" || expired.Status == "" {
		t.Fatalf("credential_expired vocab=%+v", expired)
	}
}

func TestProjectionStatusVocabularyUsesSharedLabels(t *testing.T) {
	p := MobileProjection{
		PairingState: "active", ErrorCode: domain.CodeCredentialExpired,
		Tickets: []MobileTicketSummary{
			{
				TicketID: "t_review", State: domain.TicketReview, ReviewState: "candidate",
				Milestones: []MilestoneView{{MilestoneID: "m1", Text: "里程碑", State: "pending"}},
				Attempts:   []AttemptView{{AttemptID: "a1", State: domain.AttemptQueued}},
				EvidenceGroups: []EvidenceGroupView{
					{Group: "测试", State: domain.BundleReady, Count: 1},
					{Group: "提交", State: domain.BundleCollecting, Count: 1},
				},
			},
			{TicketID: "t_delivered", State: domain.TicketDelivered, ReviewState: domain.DecisionAccepted},
			{TicketID: "t_blocked", State: domain.TicketBlocked, ReviewState: domain.DecisionRejected},
			{TicketID: "t_unknown", State: "future_state"},
		},
	}
	normalizeProjectionVocab(&p)
	if p.ErrorLabel != "访问已过期" || p.ErrorIcon == "" || p.ErrorStatus == "" {
		t.Fatalf("projection error vocab=%q/%q/%q", p.ErrorLabel, p.ErrorIcon, p.ErrorStatus)
	}
	review := p.Tickets[0]
	if review.StateLabel != "等待验收" || review.StateLabel == review.State {
		t.Fatalf("review ticket state label=%q", review.StateLabel)
	}
	if review.ReviewLabel != "等待验收" || review.ReviewLabel == review.ReviewState {
		t.Fatalf("candidate review label=%q", review.ReviewLabel)
	}
	if review.Milestones[0].StateLabel != "待开始" {
		t.Fatalf("pending milestone label=%q", review.Milestones[0].StateLabel)
	}
	if review.Attempts[0].StateLabel != "排队中" {
		t.Fatalf("queued attempt label=%q", review.Attempts[0].StateLabel)
	}
	if review.EvidenceGroups[0].StateLabel != "已收集" || review.EvidenceGroups[1].StateLabel != "收集中" {
		t.Fatalf("evidence labels=%q/%q", review.EvidenceGroups[0].StateLabel, review.EvidenceGroups[1].StateLabel)
	}
	if p.Tickets[1].StateLabel != "已交付" || p.Tickets[1].ReviewLabel != "已接受" {
		t.Fatalf("delivered labels=%q/%q", p.Tickets[1].StateLabel, p.Tickets[1].ReviewLabel)
	}
	if p.Tickets[2].StateLabel != "暂时受阻" || p.Tickets[2].ReviewLabel != "已拒绝" {
		t.Fatalf("blocked labels=%q/%q", p.Tickets[2].StateLabel, p.Tickets[2].ReviewLabel)
	}
	if p.Tickets[3].StateLabel != "状态未知" || p.Tickets[3].StateLabel == "future_state" {
		t.Fatalf("unknown state label=%q", p.Tickets[3].StateLabel)
	}
	for _, entry := range localspace.VocabDictionary()["ticket_states"] {
		if entry.Label == "" || entry.Icon == "" || entry.Status == "" || entry.Label == entry.Value {
			t.Fatalf("incomplete ticket vocab: %+v", entry)
		}
	}
}

func TestPendingClaimsStoreEncryptsInviteToken(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := openMobileDB(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	token := "SENTINEL_INVITE_TOKEN_pending_8b2f"
	claims := map[string]pendingClaim{
		"claim:abc:dev": {
			OpKey: "claim:abc:dev", Token: token, SpaceID: "space_1",
			SpaceLabel: "Home", AuthorityPublicKey: strings.Repeat("ab", 32),
		},
	}
	if err := db.savePendingClaims(ctx, claims); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(db.db.Path())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(token)) || bytes.Contains(raw, []byte("SENTINEL_INVITE_TOKEN")) {
		t.Fatal("pending claim invite token stored in plaintext")
	}
	loaded, err := db.loadPendingClaims(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded["claim:abc:dev"]; got.Token != token || got.SpaceID != "space_1" || got.OpKey != "claim:abc:dev" {
		t.Fatalf("loaded pending claim=%+v", got)
	}
	if err := db.savePendingClaims(ctx, map[string]pendingClaim{}); err != nil {
		t.Fatal(err)
	}
	loaded, err = db.loadPendingClaims(ctx)
	if err != nil || len(loaded) != 0 {
		t.Fatalf("cleared pending claims=%+v err=%v", loaded, err)
	}
}
