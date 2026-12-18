package mobile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	desktop "github.com/lemonade-app/lemonade/frontend/desktop/backend"
)

var pushWhitelist = map[string]bool{
	"approval_requested":   true,
	"approval_resolved":    true,
	"agent_blocked":        true,
	"ticket_state_changed": true,
	"delivery_ready":       true,
	"superbot_message":     true,
}

type PushResult struct {
	Accepted   bool                `json:"accepted"`
	Duplicate  bool                `json:"duplicate"`
	Ignored    bool                `json:"ignored"`
	Code       string              `json:"code,omitempty"`
	EventID    string              `json:"event_id,omitempty"`
	EventType  string              `json:"event_type,omitempty"`
	Refreshed  bool                `json:"refreshed"`
	NextAction *desktop.NextAction `json:"next_action,omitempty"`
}

func validEventID(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == ':') {
			return false
		}
	}
	return true
}

func containsForbiddenPushContent(v string) bool {
	if strings.ContainsAny(v, "\r\n\t\x00") {
		return true
	}
	lower := strings.ToLower(v)
	for _, marker := range []string{
		"api_key", "api key", "apikey", "secret", "password", "bearer", "oauth",
		"sk-", "-----begin", "private_key", "invite_token", "invite token",
		"session_body", "request_body", "model_key", "tool_output", "assistant_text",
		"session body", "request body", "model key", "tool output", "assistant text",
		"模型密钥", "会话正文", "请求体",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func (s *Service) spaceLabelsMatchLocked(label string) bool {
	if label == "" || s.meta.SpaceID == "" {
		return false
	}
	if s.meta.SpaceLabel != "" && label == s.meta.SpaceLabel {
		return true
	}
	if label == s.meta.SpaceID {
		return true
	}
	if label == shortHash(s.meta.SpaceID) {
		return true
	}
	if auth, ok := parseHex32(s.meta.AuthorityPublicKey); ok {
		sum := sha256.Sum256(auth)
		if label == hex.EncodeToString(sum[:6]) {
			return true
		}
	}
	return false
}

func decodePushEnvelope(raw []byte) (PushEnvelope, bool) {
	if len(raw) == 0 || len(raw) > 4096 {
		return PushEnvelope{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var env PushEnvelope
	if err := dec.Decode(&env); err != nil {
		return PushEnvelope{}, false
	}
	if dec.More() {
		return PushEnvelope{}, false
	}
	// Ensure no trailing tokens.
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return PushEnvelope{}, false
	}
	return env, true
}

func (s *Service) validatePushLocked(env PushEnvelope) bool {
	if !pushWhitelist[env.EventType] {
		return false
	}
	if !validEventID(env.EventID) || containsForbiddenPushContent(env.EventID) || containsForbiddenPushContent(env.EventType) {
		return false
	}
	if !s.spaceLabelsMatchLocked(env.SpaceLabel) || containsForbiddenPushContent(env.SpaceLabel) {
		return false
	}
	if env.ObjectKind == "" || len(env.ObjectKind) > 64 || containsForbiddenPushContent(env.ObjectKind) {
		return false
	}
	if env.ObjectLabel == "" || len([]rune(env.ObjectLabel)) > 120 || containsForbiddenPushContent(env.ObjectLabel) {
		return false
	}
	if env.OccurredAt <= 0 {
		return false
	}
	if env.StateHint == "" || len(env.StateHint) > 64 || containsForbiddenPushContent(env.StateHint) {
		return false
	}
	if env.NextAction == "" || len([]rune(env.NextAction)) > 120 || containsForbiddenPushContent(env.NextAction) {
		return false
	}
	return true
}

func (s *Service) ignorePush(ctx context.Context) PushResult {
	_ = s.db.appendAudit(ctx, AuditEntry{
		At: s.nowMillis(), Actor: s.identity.ID, Action: "unknown_push_event", TargetKind: "push",
		Basis: "whitelist_validation", Result: "ignored", ReasonCode: CodeUnknownPushEvent,
	})
	_, _ = s.RefreshProjection(ctx)
	ev := guidanceFor(CodeUnknownPushEvent)
	return PushResult{Ignored: true, Code: CodeUnknownPushEvent, Refreshed: true, NextAction: &ev.NextAction}
}

// HandlePush validates, deduplicates and stores an encrypted push envelope. It
// only triggers a signed-read projection refresh and never writes approval or
// delivery state.
func (s *Service) HandlePush(ctx context.Context, raw []byte) PushResult {
	env, ok := decodePushEnvelope(raw)
	if !ok {
		return s.ignorePush(ctx)
	}
	s.mu.Lock()
	valid := s.validatePushLocked(env)
	s.mu.Unlock()
	if !valid {
		return s.ignorePush(ctx)
	}
	now := s.nowMillis()
	duplicate, err := s.db.storePushEvent(ctx, env, now)
	if err != nil {
		return s.ignorePush(ctx)
	}
	if duplicate {
		_ = s.db.appendAudit(ctx, AuditEntry{
			At: now, Actor: s.identity.ID, Action: "push_duplicate", TargetKind: env.ObjectKind,
			TargetID: env.EventID, Basis: "event_id_dedup", Result: "duplicate",
		})
		return PushResult{Accepted: true, Duplicate: true, EventID: env.EventID, EventType: env.EventType}
	}
	_ = s.db.appendAudit(ctx, AuditEntry{
		At: now, Actor: s.identity.ID, Action: "push_delivered", TargetKind: env.ObjectKind,
		TargetID: env.EventID, Basis: "whitelist_envelope", Result: "delivered",
	})
	_, _ = s.RefreshProjection(ctx)
	return PushResult{Accepted: true, EventID: env.EventID, EventType: env.EventType, Refreshed: true}
}

func (s *Service) PushEvents() ([]PushEventView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.listPushEvents(context.Background())
}

func (s *Service) PushPlatform() map[string]any {
	// APNS/FCM SDKs are not available in this offline build. Report the real
	// boundary instead of fabricating a registered device or delivered push.
	return map[string]any{
		"status": "unsupported", "code": CodePushPlatformUnavailable,
		"boundary":      "apns_fcm_sdk_unavailable",
		"message":       "当前构建未接入系统推送通道，已保留本地通知校验与刷新。",
		"next_action":   action("refresh", "refresh", "刷新", "/api/refresh"),
		"authoritative": false,
	}
}

func (s *Service) Audit(limit int) []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.db.listAudit(context.Background(), limit)
	if err != nil {
		return []AuditEntry{}
	}
	return entries
}
