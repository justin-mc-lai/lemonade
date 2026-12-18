(function () {
  "use strict";

  const state = {
    dictionary: null,
    pairing: null,
    projection: null,
    superbot: null,
    commands: [],
    lastError: null,
  };

  const snake = (a, b) => a + "_" + b;
  const el = (tag, className, text) => {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  };
  const byId = (id) => document.getElementById(id);

  async function api(path, options) {
    const opts = options || {};
    const headers = {"Accept": "application/json"};
    if (opts.body !== undefined) headers["Content-Type"] = "application/json";
    let resp;
    try {
      resp = await fetch(path, {
        method: opts.method || "GET",
        headers: headers,
        body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
      });
    } catch (err) {
      return {ok: false, status: 0, data: {code: "path_unavailable", message: "暂时无法连接，点击重试", retained_state: "已保留上次内容。", next_action: {id: "retry", kind: "retry", label: "重试", target: "/api/refresh", enabled: true}}};
    }
    let data = {};
    try { data = await resp.json(); } catch (err) { data = {}; }
    return {ok: resp.ok, status: resp.status, data: data};
  }

  function dictLookup(value, group) {
    const fallback = {label: "状态未知", icon: "help"};
    if (!state.dictionary) return fallback;
    if (group) {
      const rows = state.dictionary[group];
      if (Array.isArray(rows)) {
        for (const row of rows) {
          if (row.value === value) return row;
        }
      } else if (rows && typeof rows === "object" && rows[value]) {
        return rows[value];
      }
    }
    const groups = ["connections", "control_plane", "freshness"];
    for (const name of groups) {
      const rows = state.dictionary[name] || [];
      for (const row of rows) {
        if (row.value === value) return row;
      }
    }
    const statuses = state.dictionary.statuses || [];
    for (const row of statuses) {
      if (row.status === value) return {label: row.label, icon: row.icon};
    }
    const vocabGroups = ["ticket_states", "milestone_states", "attempt_states", "evidence_states", "review_states", "delivery_states"];
    for (const name of vocabGroups) {
      if (name === group) continue;
      const rows = state.dictionary[name] || [];
      for (const row of rows) {
        if (row.value === value) return row;
      }
    }
    if (state.dictionary.errors && state.dictionary.errors[value]) return state.dictionary.errors[value];
    return fallback;
  }

  function statusChip(value, group, label, icon) {
    let item;
    if (label) {
      item = {label: label, icon: icon || "help"};
    } else {
      item = dictLookup(value, group);
    }
    const wrap = el("span", "status");
    const iconEl = el("span", "status-icon", "[" + item.icon + "]");
    iconEl.setAttribute("aria-hidden", "true");
    const labelEl = el("span", "status-label", item.label);
    wrap.appendChild(iconEl);
    wrap.appendChild(labelEl);
    return wrap;
  }

  function showError(ev, fallbackContext) {
    if (!ev) {
      byId("error-panel").hidden = true;
      return;
    }
    state.lastError = ev;
    const panel = byId("error-panel");
    panel.hidden = false;
    byId("error-desc").textContent = ev.description || ev.message || "";
    byId("error-retained").textContent = ev.retained_state || "";
    const actions = byId("error-actions");
    actions.textContent = "";
    const next = ev.next_action;
    if (next) {
      const btn = el("button", "primary", next.label);
      btn.type = "button";
      btn.addEventListener("click", function () { performAction(next, fallbackContext); });
      actions.appendChild(btn);
    }
  }

  async function performAction(action, ctx) {
    if (!action) { await loadAll(); return; }
    const kind = action.kind || "";
    const target = action.target || "";
    if (kind === "rescan" || kind === "scan") {
      byId("invite-input").focus();
      byId("pairing-section").scrollIntoView({behavior: "smooth"});
      return;
    }
    if (kind === "diagnostics" || kind === "configure_agent") {
      const details = byId("diagnostics");
      details.open = true;
      await loadDiagnostics();
      if (kind === "configure_agent") {
        byId("nodes").scrollIntoView({behavior: "smooth"});
      }
      return;
    }
    if (kind === "reconnect") {
      const res = await api("/api/reconnect", {method: "POST"});
      if (!res.ok) { showError(res.data.error || res.data); return; }
      showError(null);
      await loadAll();
      return;
    }
    if (kind === "reconcile" || kind === "query_confirmation") {
      let path = target;
      if (!path || path.indexOf("/reconcile") < 0) {
        if (ctx && ctx.commandId) {
          path = "/api/approvals/" + encodeURIComponent(ctx.commandId) + "/reconcile";
        } else {
          path = "/api/refresh";
        }
      }
      if (path === "/api/approvals/reconcile" || path === "/api/approvals") {
        if (state.commands.length > 0) {
          const pending = state.commands.find(function (c) { return c.state === "awaiting_confirmation" || c.state === "unconfirmed"; });
          if (pending) path = "/api/approvals/" + encodeURIComponent(pending.command_id) + "/reconcile";
          else path = "/api/refresh";
        } else {
          path = "/api/refresh";
        }
      }
      const res = await api(path, {method: "POST"});
      if (!res.ok) { showError(res.data.error || res.data); return; }
      if (res.data && res.data.error) showError(res.data.error, {commandId: res.data.command_id});
      else showError(null);
      await loadCommands();
      return;
    }
    if (kind === "retry") {
      if (ctx && ctx.nodeId && target && target.indexOf("/api/connect") === 0) {
        const body = {};
        body[snake("node", "id")] = ctx.nodeId;
        const res = await api("/api/connect", {method: "POST", body: body});
        if (!res.ok) { showError(res.data.error || res.data, ctx); return; }
        showError(null);
        await loadAll();
        return;
      }
      await loadAll();
      return;
    }
    if (kind === "evidence") {
      const evidence = document.querySelector(".evidence-groups");
      if (evidence) evidence.scrollIntoView({behavior: "smooth"});
      else await loadAll();
      return;
    }
    if (kind === "approval") {
      await loadAll();
      return;
    }
    if (kind === "wait_owner") {
      await refreshPairing();
      return;
    }
    if (kind === "refresh") {
      if (state.pairing && state.pairing.state !== "active") {
        await refreshPairing();
        return;
      }
      await loadAll();
      return;
    }
    if (kind === "reconcile") {
      await loadAll();
      return;
    }
    await loadAll();
  }

  async function loadDictionary() {
    const res = await api("/api/dictionary");
    if (res.ok) state.dictionary = res.data;
  }

  async function loadPairing() {
    const res = await api("/api/pairing");
    if (!res.ok) { showError(res.data.error || res.data); return; }
    state.pairing = res.data;
    renderPairing();
  }

  async function refreshPairing() {
    if (state.pairing && state.pairing.state === "active") {
      await loadAll();
      return;
    }
    const res = await api("/api/pairing/refresh", {method: "POST"});
    if (!res.ok) {
      showError(res.data.error || res.data);
      await loadPairing();
      return;
    }
    showError(null);
    state.pairing = res.data;
    renderPairing();
    if (state.pairing && state.pairing.state === "active") {
      await loadAll();
    } else {
      await loadOverview(false);
    }
  }

  async function loadSuperBot() {
    const res = await api("/api/superbot/goals");
    if (!res.ok) {
      showError(res.data.error || res.data);
      return;
    }
    state.superbot = res.data;
    renderSuperBot();
  }

  async function loadCommands() {
    const res = await api("/api/approvals");
    if (res.ok) {
      state.commands = res.data.approvals || [];
      renderCommands();
    }
  }

  async function loadOverview(forceRefresh) {
    if (!state.pairing || state.pairing.state !== "active") {
      const res = await api("/api/overview");
      if (res.ok) {
        state.projection = res.data;
        renderOverview();
      }
      return;
    }
    let res;
    if (forceRefresh) {
      res = await api("/api/refresh", {method: "POST"});
    } else {
      res = await api("/api/overview");
    }
    if (!res.ok) {
      showError(res.data.error || res.data);
      return;
    }
    state.projection = res.data;
    showError(null);
    renderOverview();
  }

  async function loadAll() {
    await loadPairing();
    await loadOverview(true);
    await loadCommands();
    await loadSuperBot();
  }

  async function loadDiagnostics() {
    const res = await api("/api/diagnostics");
    const pre = byId("diagnostics-content");
    if (!res.ok) {
      pre.textContent = "暂时无法读取诊断信息";
      return;
    }
    pre.textContent = JSON.stringify(res.data, null, 2);
  }

  function renderOwnerConfirm() {
    const box = byId("owner-confirm");
    if (!box) return;
    const p = state.pairing;
    box.hidden = !(p && p.state === "active" && p.can_confirm);
  }

  function renderPairing() {
    const p = state.pairing;
    if (!p) return;
    const pairingSection = byId("pairing-section");
    const overview = byId("overview-section");
    const stateBox = byId("pairing-state");
    const actions = byId("pairing-actions");
    stateBox.textContent = "";
    actions.textContent = "";
    if (p.state === "active") {
      pairingSection.hidden = true;
      overview.hidden = false;
      renderOwnerConfirm();
      return;
    }
    pairingSection.hidden = false;
    overview.hidden = true;
    renderOwnerConfirm();
    let label = "尚未连接";
    if (p.state === "confirming_owner") label = "等待主人确认";
    if (p.state === "revoked") label = "访问已撤销";
    const line = el("p", "", "当前状态：" + label);
    stateBox.appendChild(line);
    if (p.space_label) stateBox.appendChild(el("p", "muted", "空间：" + p.space_label));
    if (p.state === "confirming_owner") {
      stateBox.appendChild(el("p", "muted", "第 2 步：请主人在已连接的设备上确认，完成后刷新状态。"));
      if (p.claim_id) {
        const codeLine = el("p", "muted", "配对确认码：");
        codeLine.appendChild(el("code", "", p.claim_id));
        stateBox.appendChild(codeLine);
      }
      const btn = el("button", "primary", "刷新配对状态");
      btn.type = "button";
      btn.addEventListener("click", function () { refreshPairing(); });
      actions.appendChild(btn);
    } else if (p.state === "revoked") {
      const btn = el("button", "primary", "重新扫码");
      btn.type = "button";
      btn.addEventListener("click", function () { byId("invite-input").focus(); });
      actions.appendChild(btn);
    } else if (p.state === "unpaired") {
      stateBox.appendChild(el("p", "muted", "扫码后由主人在已连接的设备上确认一次，即可查看全部已授权机器和工单。"));
    }
  }

  function renderOverview() {
    const proj = state.projection;
    if (!proj) return;
    const statusRow = byId("overview-status");
    statusRow.textContent = "";
    if (proj.control_plane_status) statusRow.appendChild(statusChip(proj.control_plane_status));
    if (proj.freshness) statusRow.appendChild(statusChip(proj.freshness));
    if (proj.last_sync_at) {
      const d = new Date(proj.last_sync_at);
      statusRow.appendChild(el("span", "muted", "上次同步：" + d.toLocaleString()));
    }
    if (proj.error_code) statusRow.appendChild(statusChip(proj.error_code, "errors", proj.error_label, proj.error_icon));
    const reconnectBox = byId("reconnect-box");
    reconnectBox.hidden = !(proj.control_plane_status && proj.control_plane_status !== "online");
    renderOwnerConfirm();
    const nodesBox = byId("nodes");
    nodesBox.textContent = "";
    const nodes = proj.nodes || [];
    if (nodes.length === 0) {
      nodesBox.appendChild(el("p", "muted", "暂无已授权机器"));
    }
    for (const node of nodes) {
      nodesBox.appendChild(renderNode(node, proj));
    }
    const ticketsBox = byId("tickets");
    ticketsBox.textContent = "";
    const tickets = proj.tickets || [];
    if (tickets.length === 0) {
      ticketsBox.appendChild(el("p", "muted", "暂无工单"));
    }
    for (const ticket of tickets) {
      ticketsBox.appendChild(renderTicket(ticket));
    }
    renderCommands();
  }

  function renderNode(node, proj) {
    const card = el("div", "card");
    const head = el("div", "row");
    head.appendChild(el("h3", "", node.label || "节点"));
    const statusWrap = el("div", "status-row");
    statusWrap.appendChild(statusChip(node.online ? "success" : "offline"));
    if (node.connection_status) statusWrap.appendChild(statusChip(node.connection_status));
    if (node.freshness) statusWrap.appendChild(statusChip(node.freshness));
    head.appendChild(statusWrap);
    card.appendChild(head);
    if (node.connection_text) {
      card.appendChild(el("p", "muted", "连接状态：" + node.connection_text));
    }
    if (node.pause_reason) {
      card.appendChild(el("p", "", node.pause_reason));
      const configure = el("button", "primary", "在本机 Agent 配置模型");
      configure.type = "button";
      configure.addEventListener("click", function () {
        byId("diagnostics").open = true;
        loadDiagnostics();
      });
      card.appendChild(configure);
    }
    const agents = node.agents || [];
    if (agents.length > 0) {
      card.appendChild(el("p", "muted", "可用 Agent 与模型"));
      const list = el("ul", "list");
      for (const agent of agents) {
        const item = el("li", "");
        const title = (agent.agent || "") + (agent.available ? " · 可用" : " · 不可用");
        item.appendChild(el("strong", "", title));
        const models = (agent.models || []).map(function (m) { return m.display_name || m.id; });
        if (models.length > 0) {
          item.appendChild(el("span", "muted", " 模型：" + models.join("、")));
        }
        list.appendChild(item);
      }
      card.appendChild(list);
    }
    const sessions = node.sessions || [];
    if (sessions.length > 0) {
      card.appendChild(el("p", "muted", "会话摘要"));
      const list = el("ul", "list");
      for (const sess of sessions) {
        const item = el("li", "");
        const label = (sess.adapter || "会话") + " · " + (sess.summary || "会话");
        item.appendChild(el("span", "", label));
        if (sess.model_label) item.appendChild(el("span", "muted", " · 模型 " + sess.model_label));
        if (!sess.read_only && sess.state !== "paused") {
          const pauseBtn = el("button", "secondary", "暂停");
          pauseBtn.type = "button";
          pauseBtn.addEventListener("click", async function () {
            const body = {};
            body[snake("session", "id")] = sess.session_id;
            body[snake("node", "id")] = node[snake("node", "id")];
            if (sess.incarnation_id) body[snake("incarnation", "id")] = sess.incarnation_id;
            body.epoch = sess.epoch;
            body.state = sess.state;
            const res = await api("/api/pauses", {method: "POST", body: body});
            if (!res.ok) { showError(res.data.error || res.data); return; }
            if (res.data && res.data.error) showError(res.data.error, {commandId: res.data.command_id});
            await loadCommands();
          });
          item.appendChild(pauseBtn);
        }
        list.appendChild(item);
      }
      card.appendChild(list);
    }
    const approvals = node.approvals || [];
    if (approvals.length > 0) {
      card.appendChild(el("p", "muted", "等待处理的请求"));
      for (const ap of approvals) {
        const item = el("div", "card");
        item.appendChild(el("p", "", ap.action_summary || ap.action_kind || "需要确认的请求"));
        const actions = el("div", "approval-actions");
        const approve = el("button", "primary", "批准");
        approve.type = "button";
        approve.addEventListener("click", function () { submitDecision(node, ap, "approve"); });
        const deny = el("button", "danger", "拒绝");
        deny.type = "button";
        deny.addEventListener("click", function () { submitDecision(node, ap, "deny"); });
        actions.appendChild(approve);
        actions.appendChild(deny);
        item.appendChild(actions);
        card.appendChild(item);
      }
    }
    if (node.next_action && node.next_action.label && node.next_action.kind !== "configure_agent") {
      const primary = !!node.reason_code;
      const retry = el("button", primary ? "primary" : "secondary", node.next_action.label);
      retry.type = "button";
      retry.addEventListener("click", function () { performAction(node.next_action, {nodeId: node[snake("node", "id")]}); });
      card.appendChild(retry);
    }
    if (node.diagnostics && node.diagnostics.attempts && node.diagnostics.attempts.length > 0) {
      const details = el("details", "");
      details.appendChild(el("summary", "", "连接详情 / 诊断"));
      const pre = el("pre", "", JSON.stringify(node.diagnostics, null, 2));
      details.appendChild(pre);
      card.appendChild(details);
    }
    return card;
  }

  async function submitDecision(node, ap, decision) {
    const body = {};
    body[snake("approval", "id")] = ap.approval_id;
    body.decision = decision;
    body[snake("session", "id")] = ap.session_id;
    body[snake("node", "id")] = node[snake("node", "id")];
    if (ap.incarnation_id) body[snake("incarnation", "id")] = ap.incarnation_id;
    body.epoch = ap.epoch;
    const sess = (node.sessions || []).find(function (s) { return s.session_id === ap.session_id; });
    if (sess && sess.state) body.state = sess.state;
    const res = await api("/api/approvals", {method: "POST", body: body});
    if (!res.ok) { showError(res.data.error || res.data); return; }
    if (res.data && res.data.error) {
      showError(res.data.error, {commandId: res.data.command_id});
    } else {
      showError(null);
    }
    await loadCommands();
  }

  function renderTicket(ticket) {
    const card = el("div", "card");
    const head = el("div", "row");
    head.appendChild(el("h3", "", ticket.label || "工单"));
    head.appendChild(statusChip(ticket.state, "ticket_states", ticket.state_label, ticket.state_icon));
    card.appendChild(head);
    card.appendChild(el("p", "", "进展：" + (ticket.progress || "")));
    card.appendChild(el("p", "", "风险：" + (ticket.risk || "")));
    if (ticket.review_state) {
      const review = el("p", "muted", "查看状态：");
      review.appendChild(statusChip(ticket.review_state, "review_states", ticket.review_label, ticket.review_icon));
      card.appendChild(review);
    }
    if (ticket.next_action) {
      const btn = el("button", "secondary", ticket.next_action.label || "下一步");
      btn.type = "button";
      btn.addEventListener("click", function () { performAction(ticket.next_action, {}); });
      card.appendChild(btn);
    }
    const milestones = ticket.milestones || [];
    if (milestones.length > 0) {
      card.appendChild(el("p", "muted", "里程碑"));
      const list = el("ul", "list");
      for (const m of milestones) {
        const item = el("li", "");
        item.appendChild(el("span", "", (m.text || "") + " · "));
        item.appendChild(statusChip(m.state, "milestone_states", m.state_label, m.state_icon));
        list.appendChild(item);
      }
      card.appendChild(list);
    }
    const attempts = ticket.attempts || [];
    if (attempts.length > 0) {
      card.appendChild(el("p", "muted", "执行记录"));
      const list = el("ul", "list");
      for (const a of attempts) {
        const item = el("li", "");
        item.appendChild(statusChip(a.state, "attempt_states", a.state_label, a.state_icon));
        const rest = [a.agent || "", a.slice_description || ""].filter(Boolean).join(" · ");
        if (rest) item.appendChild(el("span", "", " · " + rest));
        list.appendChild(item);
      }
      card.appendChild(list);
    }
    const groups = ticket.evidence_groups || [];
    if (groups.length > 0) {
      card.appendChild(el("p", "muted", "交付证据"));
      const wrap = el("div", "evidence-groups");
      for (const g of groups) {
        const badge = el("span", "badge", g.group + " · " + g.count + " · ");
        badge.appendChild(statusChip(g.state, "evidence_states", g.state_label, g.state_icon));
        wrap.appendChild(badge);
      }
      card.appendChild(wrap);
    }
    return card;
  }

  function renderCommands() {
    const box = byId("commands");
    if (!box) return;
    box.textContent = "";
    const commands = state.commands || [];
    if (commands.length === 0) {
      box.appendChild(el("p", "muted", "暂无提交记录"));
      return;
    }
    for (const cmd of commands) {
      const card = el("div", "card");
      card.appendChild(el("p", "", cmd.display_state || cmd.user_text || ""));
      if (cmd.action_summary) card.appendChild(el("p", "muted", cmd.action_summary));
      if (cmd.error) {
        card.appendChild(el("p", "", cmd.error.description));
        card.appendChild(el("p", "muted", cmd.error.retained_state));
      }
      if (cmd.next_action) {
        const btn = el("button", "primary", cmd.next_action.label);
        btn.type = "button";
        btn.addEventListener("click", function () { performAction(cmd.next_action, {commandId: cmd.command_id}); });
        card.appendChild(btn);
      }
      box.appendChild(card);
    }
  }

  function renderSuperBot() {
    const box = byId("superbot-goals");
    if (!box) return;
    box.textContent = "";
    const proj = state.superbot;
    if (!proj) {
      box.appendChild(el("p", "muted", "正在加载目标进展"));
      return;
    }
    if (proj.freshness || proj.control_plane_status) {
      const meta = el("div", "status-row");
      if (proj.freshness) meta.appendChild(statusChip(proj.freshness));
      if (proj.control_plane_status) meta.appendChild(statusChip(proj.control_plane_status));
      box.appendChild(meta);
    }
    const goals = proj.goals || [];
    if (goals.length === 0) {
      box.appendChild(el("p", "muted", "暂无目标进展"));
      return;
    }
    for (const goal of goals) {
      box.appendChild(renderSuperBotGoal(goal));
    }
  }

  function renderSuperBotGoal(goal) {
    const card = el("div", "card");
    const head = el("div", "row");
    head.appendChild(el("h3", "", goal.title || "目标"));
    const stateLabel = goal.state_label || "状态未知";
    const stateIcon = goal.state_icon || "help-circle";
    head.appendChild(statusChip(goal.state_status || "", "superbot_states", stateLabel, stateIcon));
    card.appendChild(head);
    if (goal.state_meaning) card.appendChild(el("p", "muted", goal.state_meaning));
    if (goal.reason_label) {
      const reasonRow = el("p", "");
      reasonRow.appendChild(el("span", "muted", "原因："));
      reasonRow.appendChild(statusChip(goal.reason_status || "", "superbot_reasons", goal.reason_label, goal.reason_icon || "help-circle"));
      card.appendChild(reasonRow);
      const meaning = goal.reason_meaning || goal.reason_description || "";
      if (meaning) card.appendChild(el("p", "", meaning));
    }
    const nextLabel = typeof goal.next_action === "string"
      ? goal.next_action
      : (goal.next_action && goal.next_action.label);
    if (nextLabel) {
      card.appendChild(el("p", "next-action", "下一步：" + nextLabel));
    }
    if (goal.draft) card.appendChild(renderSuperBotDraft(goal.draft));
    const clarifications = goal.clarifications || [];
    if (clarifications.length > 0) {
      card.appendChild(el("p", "muted", "需要补充的信息"));
      const list = el("ul", "list");
      for (const c of clarifications) {
        const item = el("li", "");
        item.appendChild(el("span", "", c.question || ""));
        if (c.answer) item.appendChild(el("span", "muted", " 回答：" + c.answer));
        else item.appendChild(el("span", "muted", " 等待补充"));
        list.appendChild(item);
      }
      card.appendChild(list);
    }
    const reminders = goal.reminders || [];
    if (reminders.length > 0) {
      card.appendChild(el("p", "muted", "提醒"));
      const list = el("ul", "list");
      for (const r of reminders) {
        list.appendChild(renderSuperBotReminder(r));
      }
      card.appendChild(list);
    }
    return card;
  }

  function superbotStringList(title, items) {
    const values = (items || []).filter(function (v) { return typeof v === "string" && v; });
    if (values.length === 0) return null;
    const wrap = el("div", "");
    wrap.appendChild(el("p", "muted", title));
    const list = el("ul", "list");
    for (const v of values) list.appendChild(el("li", "", v));
    wrap.appendChild(list);
    return wrap;
  }

  function superbotRoleLabel(role) {
    if (role === "primary") return "主仓库";
    if (role === "secondary") return "辅助仓库";
    return "工作区";
  }

  function renderSuperBotDraft(draft) {
    const wrap = el("div", "");
    wrap.appendChild(el("p", "muted", "目标草案"));
    if (draft.title) wrap.appendChild(el("p", "", "标题：" + draft.title));
    const structured = draft.structured_goal || {};
    if (structured.summary) wrap.appendChild(el("p", "", "概要：" + structured.summary));
    const constraints = superbotStringList("约束", structured.constraints);
    if (constraints) wrap.appendChild(constraints);
    const deliverables = superbotStringList("交付物", structured.deliverables);
    if (deliverables) wrap.appendChild(deliverables);
    const criteria = draft.acceptance_criteria || [];
    if (criteria.length > 0) {
      wrap.appendChild(el("p", "muted", "完成标准"));
      const list = el("ul", "list");
      for (const c of criteria) {
        let line = c.text || "";
        if (c.verified_by) line += "（验证：" + c.verified_by + "）";
        list.appendChild(el("li", "", line));
      }
      wrap.appendChild(list);
    }
    const milestones = draft.milestones || [];
    if (milestones.length > 0) {
      wrap.appendChild(el("p", "muted", "里程碑"));
      const list = el("ul", "list");
      for (const m of milestones) list.appendChild(el("li", "", m.text || ""));
      wrap.appendChild(list);
    }
    const roots = (draft.workspace_spec && draft.workspace_spec.roots) || draft.workspace_roots || [];
    if (roots.length > 0) {
      wrap.appendChild(el("p", "muted", "工作区"));
      const list = el("ul", "list");
      for (const r of roots) {
        const parts = [];
        if (r.repo_id) parts.push("仓库：" + r.repo_id);
        if (r.path_prefix) parts.push("路径：" + r.path_prefix);
        if (r.base_ref) parts.push("基础分支：" + r.base_ref);
        if (r.role) parts.push("角色：" + superbotRoleLabel(r.role));
        if (r.purpose) parts.push("用途：" + r.purpose);
        list.appendChild(el("li", "", parts.join(" · ")));
      }
      wrap.appendChild(list);
    }
    return wrap;
  }

  function renderSuperBotReminder(r) {
    const item = el("li", "");
    const label = r.reminder_label || "状态未知";
    item.appendChild(statusChip(r.status || "", "superbot_reminders", label, r.icon || "help-circle"));
    const objectText = [r.object_kind, r.object_label].filter(Boolean).join("：");
    if (objectText) item.appendChild(el("span", "", " " + objectText));
    if (r.state_hint) item.appendChild(el("span", "", " · " + r.state_hint));
    if (r.next_action) item.appendChild(el("span", "muted", " · 下一步：" + r.next_action));
    if (r.occurred_at) {
      const d = new Date(r.occurred_at);
      item.appendChild(el("span", "muted", " · " + d.toLocaleString()));
    }
    if (r.space_label) item.appendChild(el("span", "muted", " · 空间：" + r.space_label));
    return item;
  }

  function wire() {
    byId("scan-btn").addEventListener("click", async function () {
      const raw = byId("invite-input").value;
      const res = await api("/api/pairing/scan", {method: "POST", body: {payload: raw}});
      if (!res.ok) { showError(res.data.error || res.data); await loadPairing(); return; }
      showError(null);
      state.pairing = res.data;
      renderPairing();
      if (state.pairing.state === "active") await loadAll();
    });
    byId("refresh-btn").addEventListener("click", function () { refreshPairing(); });
    byId("reconnect-btn").addEventListener("click", function () { performAction({kind: "reconnect", label: "等待重连", target: "/api/reconnect"}); });
    const confirmBtn = byId("confirm-pair-btn");
    if (confirmBtn) {
      confirmBtn.addEventListener("click", async function () {
        const code = (byId("confirm-code").value || "").trim();
        if (!code) {
          byId("confirm-result").textContent = "请先粘贴配对确认码。";
          return;
        }
        const res = await api("/api/pairing/confirm", {method: "POST", body: {claim_id: code}});
        if (!res.ok) {
          showError(res.data.error || res.data);
          return;
        }
        showError(null);
        byId("confirm-code").value = "";
        byId("confirm-result").textContent = "已确认，新手机刷新后即可加入。";
        await loadAll();
      });
    }
    byId("diagnostics").addEventListener("toggle", function () {
      if (byId("diagnostics").open) loadDiagnostics();
    });
  }

  async function start() {
    wire();
    await loadDictionary();
    await loadPairing();
    await loadOverview(true);
    await loadCommands();
    await loadSuperBot();
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", start);
  } else {
    start();
  }
})();
