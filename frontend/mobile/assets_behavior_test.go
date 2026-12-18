package mobileui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMobileUIRendersUserVocabularyAndPairingActions drives the production
// embedded app.js in Node with a minimal DOM and mocked production HTTP
// endpoints. It asserts rendered labels, pairing refresh through the UI button,
// and owner confirmation posting the entered claim code.
func TestMobileUIRendersUserVocabularyAndPairingActions(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	appJS := fetchAsset(t, AssetHandler(), "/app.js")
	dir := t.TempDir()
	appPath := filepath.Join(dir, "app.js")
	harnessPath := filepath.Join(dir, "harness.js")
	if err := os.WriteFile(appPath, []byte(appJS), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(harnessPath, []byte(uiBehaviorHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, harnessPath, appPath)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("mobile UI behavior harness failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "UI_BEHAVIOR_OK") {
		t.Fatalf("unexpected harness output: %s", out)
	}
}

const uiBehaviorHarness = `"use strict";
const fs = require("fs");
const vm = require("vm");
const appSource = fs.readFileSync(process.argv[2], "utf8");

class FakeElement {
  constructor(tag) {
    this.tagName = tag;
    this.id = "";
    this.className = "";
    this.children = [];
    this._text = "";
    this.hidden = false;
    this.value = "";
    this.open = false;
    this.attrs = {};
    this.listeners = {};
  }
  get textContent() {
    if (this.children.length === 0) return this._text;
    return this._text + this.children.map((c) => c.textContent).join("");
  }
  set textContent(v) {
    this.children = [];
    this._text = String(v == null ? "" : v);
  }
  appendChild(child) { this.children.push(child); return child; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  addEventListener(type, fn) { (this.listeners[type] = this.listeners[type] || []).push(fn); }
  focus() {}
  scrollIntoView() {}
  click() {
    const fns = this.listeners.click || [];
    for (const fn of fns) fn({});
  }
  findAll(pred, out) {
    const list = out || [];
    if (pred(this)) list.push(this);
    for (const child of this.children) child.findAll(pred, list);
    return list;
  }
}

function makeDocument() {
  const ids = [
    "error-panel", "error-desc", "error-retained", "error-actions",
    "pairing-section", "invite-input", "scan-btn", "pairing-state", "pairing-actions",
    "overview-section", "refresh-btn", "overview-status", "reconnect-box", "reconnect-btn",
    "owner-confirm", "confirm-code", "confirm-pair-btn", "confirm-result",
    "nodes", "tickets", "commands", "diagnostics", "diagnostics-content", "superbot-goals",
  ];
  const byId = {};
  for (const id of ids) {
    const e = new FakeElement("div");
    e.id = id;
    byId[id] = e;
  }
  byId["error-panel"].hidden = true;
  byId["overview-section"].hidden = true;
  byId["reconnect-box"].hidden = true;
  byId["owner-confirm"].hidden = true;
  return {
    readyState: "complete",
    getElementById(id) { return byId[id] || null; },
    createElement(tag) { return new FakeElement(tag); },
    querySelector() { return null; },
    addEventListener() {},
    _byId: byId,
  };
}

const dictionary = {
  statuses: [
    {status: "loading", label: "正在加载", icon: "spinner"},
    {status: "empty", label: "暂无内容", icon: "inbox"},
    {status: "offline", label: "连接中断", icon: "cloud-off"},
    {status: "in_progress", label: "正在处理", icon: "clock"},
    {status: "success", label: "已完成", icon: "check"},
    {status: "failure", label: "未完成", icon: "alert"},
    {status: "stale", label: "信息可能过期", icon: "history"},
    {status: "unsupported", label: "暂不支持", icon: "info"},
  ],
  connections: [
    {value: "direct_lan", label: "局域网直连", icon: "link"},
    {value: "offline", label: "连接中断", icon: "cloud-off"},
    {value: "unknown", label: "连接状态未知", icon: "help"},
  ],
  control_plane: [
    {value: "online", label: "控制面在线", icon: "check"},
    {value: "degraded_offline", label: "控制面离线 / 节点直连可用", icon: "cloud-off"},
  ],
  freshness: [
    {value: "fresh", label: "最新", icon: "check"},
    {value: "stale", label: "信息可能过期", icon: "history"},
    {value: "offline", label: "离线", icon: "cloud-off"},
  ],
  ticket_states: [
    {value: "review", label: "等待验收", icon: "clock", status: "in_progress"},
    {value: "delivered", label: "已交付", icon: "check", status: "success"},
    {value: "blocked", label: "暂时受阻", icon: "alert", status: "failure"},
  ],
  milestone_states: [{value: "pending", label: "待开始", icon: "clock", status: "in_progress"}],
  attempt_states: [{value: "queued", label: "排队中", icon: "clock", status: "in_progress"}],
  evidence_states: [{value: "ready", label: "已收集", icon: "check", status: "success"}],
  review_states: [{value: "pending", label: "等待查看", icon: "clock", status: "in_progress"}],
  errors: {credential_expired: {value: "credential_expired", label: "访问已过期", icon: "alert", status: "failure"}},
  superbot: {
    states: {awaiting_confirmation: {value: "awaiting_confirmation", label: "等待确认草案", icon: "check-circle", status: "pending"}},
    reasons: {goal_draft_changed: {value: "goal_draft_changed", label: "草案已更新", icon: "refresh-cw", status: "paused", next_action: {label: "确认最新草案"}}},
    reminders: {draft_ready: {value: "draft_ready", label: "草案已就绪", icon: "file-check", status: "pending"}},
    unknown_label: "状态未知",
    next_actions: {retry: {id: "retry", kind: "retry", label: "重试", enabled: true}},
  },
};

function jsonResponse(data) {
  return Promise.resolve({ok: true, status: 200, json: () => Promise.resolve(data)});
}

async function runScenario(handler) {
  const document = makeDocument();
  const calls = [];
  const fetch = (path, opts) => {
    const method = (opts && opts.method) || "GET";
    let body;
    if (opts && opts.body !== undefined) body = JSON.parse(opts.body);
    calls.push({path: path, method: method, body: body});
    return handler(path, opts, calls);
  };
  const sandbox = {document: document, fetch: fetch, console: console, Date: Date, JSON: JSON, encodeURIComponent: encodeURIComponent, Promise: Promise, setTimeout: setTimeout};
  vm.runInNewContext(appSource, sandbox, {filename: "app.js"});
  await new Promise((resolve) => setTimeout(resolve, 80));
  return {document: document, calls: calls};
}

function assert(condition, message) {
  if (!condition) throw new Error(message);
}

async function scenarioSuperBotReadOnly() {
  const projection = {
    freshness: "fresh",
    control_plane_status: "online",
    goals: [{
      title: "修复登录失败",
      state_label: "等待确认草案", state_icon: "check-circle", state_status: "pending",
      reason_label: "草案已更新", reason_meaning: "确认的草案摘要与当前草案不一致，需要重新确认最新草案。",
      reason_icon: "refresh-cw", reason_status: "paused",
      next_action: {label: "确认最新草案"},
      draft: {
        title: "修复登录失败",
        structured_goal: {summary: "修复登录失败并补充测试", constraints: ["保持现有接口"], deliverables: ["修复补丁"]},
        acceptance_criteria: [{text: "登录成功", verified_by: "自动化测试"}],
        milestones: [{text: "定位问题"}, {text: "提交修复"}],
        workspace_roots: [{repo_id: "repo-main", path_prefix: "apps/web", base_ref: "main", role: "primary", purpose: "修复登录"}],
      },
      clarifications: [{question: "需要哪个仓库？", answer: "repo-main"}],
      reminders: [{
        reminder_kind: "draft_ready", reminder_label: "草案已就绪", icon: "file-check", status: "pending",
        object_kind: "目标", object_label: "修复登录失败", state_hint: "草案已就绪，等待确认",
        next_action: "确认草案", space_label: "演示空间", occurred_at: 1766000000000, seq: 1,
      }],
    }],
  };
  const pairing = {state: "active", can_confirm: false, member: {role: "collaborator", member_state: "active"}};
  const result = await runScenario((path) => {
    if (path === "/api/dictionary") return jsonResponse(dictionary);
    if (path === "/api/pairing") return jsonResponse(pairing);
    if (path === "/api/overview" || path === "/api/refresh") return jsonResponse({pairing_state: "active", control_plane_status: "online", freshness: "fresh", nodes: [], tickets: []});
    if (path === "/api/approvals") return jsonResponse({approvals: []});
    if (path === "/api/superbot/goals") return jsonResponse(projection);
    return jsonResponse({});
  });
  const doc = result.document;
  const box = doc.getElementById("superbot-goals");
  const text = box.textContent;
  for (const want of [
    "修复登录失败", "等待确认草案", "草案已更新", "确认最新草案", "修复登录失败并补充测试",
    "完成标准", "登录成功", "里程碑", "定位问题", "仓库：repo-main", "需要哪个仓库？",
    "repo-main", "草案已就绪", "草案已就绪，等待确认", "确认草案", "演示空间",
  ]) {
    assert(text.includes(want), "superbot section missing " + want + " in " + text);
  }
  for (const raw of ["awaiting_confirmation", "goal_draft_changed", "draft_ready", "goal_secret", "ticket_secret", "attempt_secret", "session_secret"]) {
    assert(!text.includes(raw), "superbot raw value leaked " + raw + " in " + text);
  }
  const superbotCalls = result.calls.filter((c) => c.path.indexOf("/api/superbot") === 0);
  assert(superbotCalls.some((c) => c.path === "/api/superbot/goals" && c.method === "GET"), "superbot read call missing");
  assert(!superbotCalls.some((c) => c.method !== "GET"), "superbot write call must not exist");
  assert(box.findAll((e) => e.tagName === "button").length === 0, "superbot section must be read-only");
  assert(box.findAll((e) => e.tagName === "input" || e.tagName === "textarea").length === 0, "superbot section must not have inputs");
}

async function scenarioLabels() {
  const projection = {
    space_id: "space_demo", pairing_state: "active", control_plane_status: "online", freshness: "fresh",
    last_sync_at: 1766000000000,
    error_code: "credential_expired", error_label: "访问已过期", error_icon: "alert", error_status: "failure",
    nodes: [{label: "节点甲", online: true, connection_status: "direct_lan", connection_text: "局域网直连", freshness: "fresh", agents: [], sessions: [], approvals: []}],
    tickets: [
      {
        label: "工单甲", state: "review", state_label: "等待验收", state_icon: "clock",
        progress: "等待查看证据", risk: "暂无已知风险",
        review_state: "candidate", review_label: "等待验收", review_icon: "clock",
        milestones: [{text: "里程碑甲", state: "pending", state_label: "待开始", state_icon: "clock"}],
        attempts: [{state: "queued", state_label: "排队中", state_icon: "clock", agent: "codex", slice_description: "实现"}],
        evidence_groups: [{group: "测试", state: "ready", state_label: "已收集", state_icon: "check", count: 1}],
      },
      {label: "工单乙", state: "delivered", state_label: "已交付", state_icon: "check", progress: "已交付", risk: "暂无已知风险", review_state: "accepted", review_label: "已接受", review_icon: "check", milestones: [], attempts: [], evidence_groups: []},
      {label: "工单丙", state: "blocked", state_label: "暂时受阻", state_icon: "alert", progress: "暂时受阻", risk: "暂无已知风险", review_state: "rejected", review_label: "已拒绝", review_icon: "alert", milestones: [], attempts: [], evidence_groups: []},
    ],
  };
  const pairing = {state: "active", can_confirm: true, member: {role: "owner", member_state: "active"}};
  const result = await runScenario((path) => {
    if (path === "/api/dictionary") return jsonResponse(dictionary);
    if (path === "/api/pairing") return jsonResponse(pairing);
    if (path === "/api/overview" || path === "/api/refresh") return jsonResponse(projection);
    if (path === "/api/approvals") return jsonResponse({approvals: []});
    return jsonResponse({});
  });
  const doc = result.document;
  const ticketsText = doc.getElementById("tickets").textContent;
  const statusText = doc.getElementById("overview-status").textContent;
  const ownerText = doc.getElementById("owner-confirm").textContent;
  const allText = ticketsText + " " + statusText + " " + ownerText;
  for (const want of ["等待验收", "已交付", "暂时受阻", "待开始", "排队中", "已收集", "已接受", "已拒绝", "访问已过期"]) {
    assert(allText.includes(want), "missing user label " + want + " in " + allText);
  }
  for (const raw of ["credential_expired", "delivered", "blocked", "pending", "queued", "candidate", "accepted", "rejected", "review"]) {
    assert(!allText.includes(raw), "raw state leaked " + raw + " in " + allText);
  }
  assert(doc.getElementById("owner-confirm").hidden === false, "owner confirm should be visible for active owner");
  assert(doc.getElementById("pairing-section").hidden === true, "pairing section should be hidden when active");
  assert(doc.getElementById("overview-section").hidden === false, "overview should be visible when active");
}

async function scenarioPairingRefresh() {
  let active = false;
  let refreshCalls = 0;
  const pairingPending = {state: "confirming_owner", claim_id: "claim_demo", space_label: "演示空间", can_confirm: false, steps_required: 2};
  const pairingActive = {state: "active", can_confirm: false, member: {role: "collaborator", member_state: "active"}};
  const projPending = {pairing_state: "confirming_owner", control_plane_status: "online", freshness: "fresh", nodes: [], tickets: []};
  const projActive = {
    pairing_state: "active", control_plane_status: "online", freshness: "fresh", nodes: [],
    tickets: [{label: "工单甲", state: "review", state_label: "等待验收", state_icon: "clock", progress: "等待查看证据", risk: "暂无已知风险", review_state: "candidate", review_label: "等待验收", review_icon: "clock", milestones: [], attempts: [], evidence_groups: []}],
  };
  const result = await runScenario((path) => {
    if (path === "/api/dictionary") return jsonResponse(dictionary);
    if (path === "/api/pairing") return jsonResponse(active ? pairingActive : pairingPending);
    if (path === "/api/pairing/refresh") { active = true; refreshCalls += 1; return jsonResponse(pairingActive); }
    if (path === "/api/refresh" || path === "/api/overview") return jsonResponse(active ? projActive : projPending);
    if (path === "/api/approvals") return jsonResponse({approvals: []});
    return jsonResponse({});
  });
  const doc = result.document;
  assert(doc.getElementById("pairing-section").hidden === false, "pairing section should show while confirming");
  assert(doc.getElementById("pairing-state").textContent.includes("claim_demo"), "pairing view should show confirmation code");
  const buttons = doc.getElementById("pairing-actions").findAll((e) => e.tagName === "button" && e.textContent.includes("刷新配对状态"));
  assert(buttons.length === 1, "refresh pairing button missing");
  buttons[0].click();
  await new Promise((resolve) => setTimeout(resolve, 100));
  assert(refreshCalls === 1, "refresh pairing button must POST /api/pairing/refresh, calls=" + refreshCalls);
  assert(result.calls.some((c) => c.path === "/api/pairing/refresh" && c.method === "POST"), "production pairing refresh route not called");
  assert(doc.getElementById("pairing-section").hidden === true, "pairing section should hide after becoming active");
  assert(doc.getElementById("overview-section").hidden === false, "overview should show after becoming active");
  assert(doc.getElementById("tickets").textContent.includes("等待验收"), "active projection should render tickets");
  assert(doc.getElementById("owner-confirm").hidden === true, "non-owner must not see owner confirmation");
}

async function scenarioOwnerConfirm() {
  const pairing = {state: "active", can_confirm: true, member: {role: "owner", member_state: "active"}};
  const projection = {pairing_state: "active", control_plane_status: "online", freshness: "fresh", nodes: [], tickets: []};
  const result = await runScenario((path) => {
    if (path === "/api/dictionary") return jsonResponse(dictionary);
    if (path === "/api/pairing") return jsonResponse(pairing);
    if (path === "/api/pairing/confirm") return jsonResponse(pairing);
    if (path === "/api/refresh" || path === "/api/overview") return jsonResponse(projection);
    if (path === "/api/approvals") return jsonResponse({approvals: []});
    return jsonResponse({});
  });
  const doc = result.document;
  assert(doc.getElementById("owner-confirm").hidden === false, "owner confirmation surface should show");
  doc.getElementById("confirm-code").value = "claim_demo";
  doc.getElementById("confirm-pair-btn").click();
  await new Promise((resolve) => setTimeout(resolve, 100));
  const confirmCall = result.calls.find((c) => c.path === "/api/pairing/confirm" && c.method === "POST");
  assert(confirmCall && confirmCall.body && confirmCall.body.claim_id === "claim_demo", "owner confirm must POST claim_id");
  assert(doc.getElementById("confirm-result").textContent.includes("已确认"), "owner confirm should show result");
}

(async () => {
  try {
    await scenarioLabels();
    await scenarioSuperBotReadOnly();
    await scenarioPairingRefresh();
    await scenarioOwnerConfirm();
    console.log("UI_BEHAVIOR_OK");
  } catch (err) {
    console.error(err && err.stack ? err.stack : String(err));
    process.exit(1);
  }
})();
`
