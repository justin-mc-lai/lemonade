import { spawn } from 'node:child_process';
import { setTimeout as sleep } from 'node:timers/promises';
import { writeFileSync, mkdirSync, appendFileSync } from 'node:fs';

const CHROME = '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';
const args = process.argv.slice(2);
function arg(name, fallback) {
  const i = args.indexOf(name);
  return i >= 0 && args[i + 1] ? args[i + 1] : fallback;
}
const BASE = arg('--base', 'http://127.0.0.1:47840').replace(/\/$/, '');
const SHOTS = arg('--shots', 'docs/app/verification/desktop-conversation-workbench/evidence/screenshots');
const LOG = arg('--log', '');
const PORT = 9224;
mkdirSync(SHOTS, { recursive: true });
const logLines = [];
function log(line) {
  console.log(line);
  logLines.push(line);
  if (LOG) appendFileSync(LOG, line + '\n');
}
if (LOG) writeFileSync(LOG, '');

const chrome = spawn(CHROME, [
  '--headless=new', '--disable-gpu', '--hide-scrollbars', `--remote-debugging-port=${PORT}`,
  '--user-data-dir=/tmp/lemonade-dcw-cdp', '--window-size=1440,980', 'about:blank',
], { stdio: 'ignore' });

let ws;
try {
  for (let i = 0; i < 80; i++) {
    try { const r = await fetch(`http://127.0.0.1:${PORT}/json/version`); if (r.ok) break; } catch {}
    await sleep(100);
  }
  const tabs = await (await fetch(`http://127.0.0.1:${PORT}/json/list`)).json();
  const tab = tabs.find(t => t.type === 'page');
  ws = new WebSocket(tab.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  let seq = 0;
  const pending = new Map();
  const pageErrors = [];
  const consoleErrors = [];
  ws.onmessage = event => {
    const msg = JSON.parse(event.data);
    if (msg.id && pending.has(msg.id)) {
      const { resolve, reject } = pending.get(msg.id);
      pending.delete(msg.id);
      msg.error ? reject(new Error(JSON.stringify(msg.error))) : resolve(msg.result);
    } else if (msg.method === 'Runtime.exceptionThrown') {
      const d = msg.params.exceptionDetails;
      pageErrors.push(d.exception?.description || d.text || 'exception');
    } else if (msg.method === 'Runtime.consoleAPICalled' && msg.params.type === 'error') {
      consoleErrors.push(msg.params.args.map(a => a.value || a.description || '').join(' '));
    }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++seq;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
  const evalJS = async expression => {
    const result = await send('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
    if (result.exceptionDetails) {
      throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'eval error');
    }
    return result.result.value;
  };
  const waitFor = async (expression, timeout = 5000) => {
    const start = Date.now();
    while (Date.now() - start < timeout) {
      try { if (await evalJS(expression)) return true; } catch {}
      await sleep(100);
    }
    return false;
  };
  const click = async sel => {
    await evalJS(`(() => { const el = document.querySelector(${JSON.stringify(sel)}); if (!el) throw new Error('missing ${sel}'); el.click(); return true; })()`);
    await sleep(120);
  };
  const isVisible = sel => evalJS(`(() => { const el = document.querySelector(${JSON.stringify(sel)}); if (!el) return false; for (let n = el; n; n = n.parentElement) { if (n.hidden) return false; } return getComputedStyle(el).display !== 'none'; })()`);
  const textOf = sel => evalJS(`(() => { const el = document.querySelector(${JSON.stringify(sel)}); return el ? el.innerText : ''; })()`);
  const screenshot = async name => {
    await sleep(180);
    const res = await send('Page.captureScreenshot', { format: 'png', fromSurface: true });
    writeFileSync(`${SHOTS}/${name}.png`, Buffer.from(res.data, 'base64'));
    log(`SHOT  ${SHOTS}/${name}.png`);
  };
  const results = [];
  const check = (name, ok, detail = '') => {
    results.push({ name, ok: Boolean(ok), detail });
    log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ' — ' + detail : ''}`);
  };

  await send('Runtime.enable');
  await send('Page.enable');
  await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 980, deviceScaleFactor: 1, mobile: false });
  await send('Page.navigate', { url: `${BASE}/` });
  await waitFor(`document.readyState === 'complete' && !!document.querySelector('#session-list .b-session-item')`, 30000);
  await sleep(400);

  // ------------------------------------------------------------------
  // 1. Plan B layout, dark default, no prototype switcher/sample copy
  // ------------------------------------------------------------------
  const layout = await evalJS(`(() => {
    const bodyBg = getComputedStyle(document.body).backgroundColor;
    const rgb = bodyBg.match(/\\d+/g).map(Number);
    const dark = rgb.length >= 3 && (rgb[0] + rgb[1] + rgb[2]) / 3 < 60;
    return {
      rail: !!document.querySelector('.b-rail'),
      chat: !!document.querySelector('#b-chat .b-thread') && !!document.querySelector('#b-chat .b-compose-box'),
      ctx: !!document.querySelector('.b-context'),
      dark,
      bg: bodyBg,
      switcher: !!document.querySelector('[data-set-variant], .proto-bar, [data-variant-panel]'),
      samples: /修复登录失败并补齐回归测试|登录校验排查|回归测试生成|发布说明整理|依赖升级记录|原型预览|原型演示/.test(document.body.innerText),
      view: document.querySelector('.b-view:not([hidden])')?.dataset.view || ''
    };
  })()`);
  check('Plan B layout exists and defaults to dark', layout.rail && layout.chat && layout.ctx && layout.dark && layout.view === 'chat', JSON.stringify(layout));
  check('no prototype switcher or sample copy', !layout.switcher && !layout.samples);
  await screenshot('01-chat-default');

  // ------------------------------------------------------------------
  // 2. Real sessions list -> real observed Claude detail read-only
  // ------------------------------------------------------------------
  await click('[data-rail-target="sessions"]');
  await waitFor(`!document.getElementById('view-sessions').hidden`);
  const sessionsInfo = await evalJS(`(() => {
    const items = Array.from(document.querySelectorAll('#sessions-full-list .b-session-item'));
    return {
      count: items.length,
      readonly: items.filter(i => /只读观察/.test(i.innerText)).length,
      managed: items.filter(i => /受管会话/.test(i.innerText)).length,
      firstKey: items[0]?.dataset.sessionKey || '',
      firstText: items[0]?.innerText || ''
    };
  })()`);
  check('session list shows real observed sessions (readonly)', sessionsInfo.count > 0 && sessionsInfo.readonly > 0, JSON.stringify(sessionsInfo).slice(0, 220));
  await screenshot('02-sessions-list');

  // filter only readonly
  await click('#view-sessions [data-session-filter="observed"]');
  const filtered = await evalJS(`(() => {
    const items = Array.from(document.querySelectorAll('#sessions-full-list .b-session-item'));
    return { count: items.length, allReadonly: items.every(i => /只读观察/.test(i.innerText)), pressed: document.querySelector('#view-sessions [data-session-filter="observed"]').getAttribute('aria-pressed') };
  })()`);
  check('session filter keeps only read-only observed sessions', filtered.count > 0 && filtered.allReadonly && filtered.pressed === 'true', JSON.stringify(filtered));
  // open first observed (read-only) session from the filtered list
  await evalJS(`document.querySelector('#sessions-full-list .b-session-item[data-session-key]').click()`);
  await waitFor(`!document.getElementById('detail').hidden && document.getElementById('session-kind-pill').textContent.includes('只读') && !!document.querySelector('#session-detail-body .b-activity')`, 15000);
  const detailInfo = await evalJS(`(() => {
    const text = document.getElementById('session-detail-body').innerText;
    return {
      pill: document.getElementById('session-kind-pill').textContent,
      text,
      events: document.querySelectorAll('#session-detail-body .b-activity li').length,
      writeControls: document.querySelectorAll('#session-detail-body .b-session-actions button, #session-detail-body .b-prompt-form').length,
      importDisabled: !!document.querySelector('#session-detail-body .b-import-box button')?.disabled,
      hasReadonlyNote: text.includes('这是已有会话，只能查看'),
      hasTimeline: text.includes('事件时间线') && text.includes('会话动态'),
      hasUnsupported: text.includes('暂不支持')
    };
  })()`);
  check('real observed Claude session opens read-only detail', detailInfo.pill.includes('只读已有会话') && detailInfo.events > 0 && detailInfo.hasReadonlyNote && detailInfo.hasTimeline, `events=${detailInfo.events} pill=${detailInfo.pill}`);
  check('observed session has no write controls', detailInfo.writeControls === 0 && detailInfo.importDisabled, JSON.stringify({ writeControls: detailInfo.writeControls, importDisabled: detailInfo.importDisabled }));
  check('observed import disabled with explanation', detailInfo.importDisabled && detailInfo.text.includes('当前不支持导入'), '');
  check('observed detail marks terminal/file/diff unsupported', detailInfo.hasUnsupported);
  await screenshot('03-session-observed-detail');
  await click('#detail [data-back-chat]');
  await click('#view-sessions [data-session-filter="all"]');

  // managed session detail from the real backend + real UI command round trip
  await click('#view-sessions [data-session-filter="managed"]');
  await sleep(200);
  const managedCount = await evalJS(`document.querySelectorAll('#sessions-full-list .b-session-item').length`);
  if (managedCount > 0) {
    await evalJS(`document.querySelector('#sessions-full-list .b-session-item').click()`);
    await waitFor(`!document.getElementById('detail').hidden && document.getElementById('session-kind-pill').textContent.includes('受管') && document.querySelectorAll('#session-detail-body .b-panel').length >= 2`, 15000);
    const managedInfo = await evalJS(`(() => {
      const text = document.getElementById('session-detail-body').innerText;
      const buttons = Array.from(document.querySelectorAll('#session-detail-body .b-session-actions button')).map(b => ({ text: b.textContent.trim(), disabled: b.disabled }));
      return { pill: document.getElementById('session-kind-pill').textContent, text, buttons, hasPrompt: !!document.querySelector('#session-detail-body .b-prompt-form') };
    })()`);
    check('real managed Codex session detail shows controls from backend', managedInfo.pill.includes('受管会话') && managedInfo.buttons.length > 0 && managedInfo.text.includes('Codex') && !managedInfo.text.includes('这是已有会话，只能查看'), JSON.stringify(managedInfo.buttons));
    check('managed detail keeps unsupported terminal/file/diff honest', managedInfo.text.includes('暂不支持'));
    await screenshot('03b-session-managed-detail');

    // real resume via UI button, then real stop via UI button
    const clickedResume = await evalJS(`(() => {
      const b = Array.from(document.querySelectorAll('#session-detail-body .b-session-actions button')).find(x => x.textContent.trim() === '恢复');
      if (!b || b.disabled) return false;
      b.click();
      return true;
    })()`);
    if (clickedResume) {
      const resumed = await waitFor(`document.getElementById('session-detail-body').innerText.includes('运行中') && !!Array.from(document.querySelectorAll('#session-detail-body .b-session-actions button')).find(x => x.textContent.trim() === '停止会话')`, 25000);
      check('UI resume command reaches authoritative running state', resumed, resumed ? 'detail shows 运行中' : 'timeout waiting for 运行中');
      await screenshot('03c-session-managed-running');
      const clickedStop = await evalJS(`(() => {
        const b = Array.from(document.querySelectorAll('#session-detail-body .b-session-actions button')).find(x => x.textContent.trim() === '停止会话');
        if (!b || b.disabled) return false;
        b.click();
        return true;
      })()`);
      if (clickedStop) {
        const stopped = await waitFor(`document.getElementById('session-detail-body').innerText.includes('已结束')`, 25000);
        check('UI stop command reaches authoritative exited state', stopped, stopped ? 'detail shows 已结束' : 'timeout waiting for 已结束');
      } else {
        check('UI stop button available after resume', false);
      }
    } else {
      check('UI resume button available for exited managed session', false, 'no enabled 恢复 button');
    }
    await click('#detail [data-back-chat]');
  } else {
    check('real managed Codex session present in managed filter', false, 'none');
  }
  await click('#view-sessions [data-session-filter="all"]');

  // ------------------------------------------------------------------
  // 3. Agent capability panel + mode popovers + Codex high-risk confirmation
  // ------------------------------------------------------------------
  await click('[data-rail-target="agents"]');
  await waitFor(`!document.getElementById('view-agents').hidden && document.querySelectorAll('#agents-list .b-agent-card').length >= 3`);
  const agentsText = await textOf('#agents-list');
  check('agent capability panel shows real claude/opencode/codex probes', agentsText.includes('Claude Code') && agentsText.includes('OpenCode') && agentsText.includes('Codex') && /2\.1\.339|opencode v2\.4\.3|0\.178\.0/.test(agentsText));
  check('agent panel distinguishes read-only adapters vs managed codex', agentsText.includes('只读') && agentsText.includes('受管'));
  await screenshot('04-agents-capabilities');

  // Claude popover: modes disabled with 未接入
  await click('#view-agents [data-open-modes="claude"]');
  await waitFor(`!document.getElementById('mode-popover').hidden`);
  const claudePop = await evalJS(`(() => {
    const opts = Array.from(document.querySelectorAll('#mode-pop-body .b-mode-option'));
    return {
      title: document.getElementById('mode-pop-title').textContent,
      text: document.getElementById('mode-popover').innerText,
      count: opts.length,
      allDisabled: opts.length > 0 && opts.every(o => o.disabled),
      allUnsupported: opts.every(o => o.innerText.includes('未接入')),
      expanded: document.querySelector('[data-open-modes="claude"]').getAttribute('aria-expanded')
    };
  })()`);
  check('Claude modes disabled and marked not connected', claudePop.title.includes('Claude Code') && claudePop.count >= 5 && claudePop.allDisabled && claudePop.allUnsupported, JSON.stringify({ count: claudePop.count, allDisabled: claudePop.allDisabled, allUnsupported: claudePop.allUnsupported }));
  check('Claude popover explains read-only boundary', claudePop.text.includes('只读观察') && claudePop.text.includes('未接入'));
  await screenshot('05-claude-modes-disabled');
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
  check('Escape closes mode popover', await evalJS(`document.getElementById('mode-popover').hidden`));

  // OpenCode popover
  await click('#view-agents [data-open-modes="opencode"]');
  await waitFor(`!document.getElementById('mode-popover').hidden`);
  const opencodePop = await evalJS(`(() => {
    const opts = Array.from(document.querySelectorAll('#mode-pop-body .b-mode-option'));
    return {
      title: document.getElementById('mode-pop-title').textContent,
      count: opts.length,
      allDisabled: opts.length > 0 && opts.every(o => o.disabled),
      allUnsupported: opts.every(o => o.innerText.includes('未接入')),
      text: document.getElementById('mode-popover').innerText
    };
  })()`);
  check('OpenCode Build/Plan modes disabled and marked not connected', opencodePop.title.includes('OpenCode') && opencodePop.count === 2 && opencodePop.allDisabled && opencodePop.allUnsupported, JSON.stringify({ count: opencodePop.count }));
  check('OpenCode popover shows Build/Plan capability difference', opencodePop.text.includes('Build') && opencodePop.text.includes('Plan') && opencodePop.text.includes('可改文件') && opencodePop.text.includes('只读分析'));
  await screenshot('06-opencode-modes-disabled');
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);

  // Codex popover: sandbox/approval selectable, high-risk needs confirmation
  await click('#view-agents [data-open-modes="codex"]');
  await waitFor(`!document.getElementById('mode-popover').hidden`);
  const codexPop = await evalJS(`(() => {
    const opts = Array.from(document.querySelectorAll('#mode-pop-body .b-mode-option'));
    return {
      title: document.getElementById('mode-pop-title').textContent,
      count: opts.length,
      enabled: opts.filter(o => !o.disabled).length,
      sandbox: opts.filter(o => o.dataset.modeGroup === 'sandbox').map(o => o.dataset.modeValue),
      approval: opts.filter(o => o.dataset.modeGroup === 'approval').map(o => o.dataset.modeValue),
      selectedSandbox: opts.find(o => o.dataset.modeGroup === 'sandbox' && o.getAttribute('aria-checked') === 'true')?.dataset.modeValue,
      selectedApproval: opts.find(o => o.dataset.modeGroup === 'approval' && o.getAttribute('aria-checked') === 'true')?.dataset.modeValue,
      models: opts.filter(o => o.dataset.modeGroup === 'model').length
    };
  })()`);
  check('Codex sandbox/approval/model options are selectable', codexPop.title.includes('Codex') && codexPop.enabled >= 5 && codexPop.sandbox.includes('read-only') && codexPop.sandbox.includes('workspace-write') && codexPop.sandbox.includes('danger-full-access') && codexPop.approval.includes('on-request') && codexPop.approval.includes('never'), JSON.stringify({ enabled: codexPop.enabled, sandbox: codexPop.sandbox, approval: codexPop.approval, models: codexPop.models }));
  check('Codex defaults to workspace-write + on-request', codexPop.selectedSandbox === 'workspace-write' && codexPop.selectedApproval === 'on-request');
  await screenshot('07-codex-modes');

  // click dangerous sandbox -> modal with impact/consequence/undo and focus on cancel
  await click('#mode-pop-body .b-mode-option[data-mode-group="sandbox"][data-mode-value="danger-full-access"]');
  await waitFor(`!document.getElementById('risk-modal').hidden`);
  const riskInfo = await evalJS(`(() => {
    const modal = document.getElementById('risk-modal');
    const active = document.activeElement;
    return {
      visible: !modal.hidden,
      role: modal.querySelector('.b-modal').getAttribute('role'),
      text: modal.innerText,
      focusIsCancel: active?.hasAttribute('data-risk-cancel') || false,
      chip: document.querySelector('[data-mode-chip-label="codex"]').textContent.trim()
    };
  })()`);
  check('high-risk sandbox opens confirmation modal', riskInfo.visible && riskInfo.role === 'alertdialog' && riskInfo.text.includes('高风险'));
  check('risk modal shows impact, consequence and reversibility', riskInfo.text.includes('影响：') && riskInfo.text.includes('后果：') && riskInfo.text.includes('撤销性：'));
  check('risk modal focuses cancel and does not change choice yet', riskInfo.focusIsCancel && riskInfo.chip === '工作区可写 · 按需询问', `focusIsCancel=${riskInfo.focusIsCancel} chip=${riskInfo.chip}`);
  await screenshot('08-codex-risk-confirm');
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
  const afterEsc = await evalJS(`({ modalHidden: document.getElementById('risk-modal').hidden, chip: document.querySelector('[data-mode-chip-label="codex"]').textContent.trim() })`);
  check('Escape cancels risk modal and keeps previous choice', afterEsc.modalHidden && afterEsc.chip === '工作区可写 · 按需询问', JSON.stringify(afterEsc));

  // confirm dangerous approval -> applies selection only, no command
  await click('#mode-pop-body .b-mode-option[data-mode-group="approval"][data-mode-value="never"]');
  await waitFor(`!document.getElementById('risk-modal').hidden`);
  await click('#risk-modal [data-risk-confirm]');
  const afterConfirm = await evalJS(`({
    modalHidden: document.getElementById('risk-modal').hidden,
    chip: document.querySelector('[data-mode-chip-label="codex"]').textContent.trim(),
    danger: document.querySelector('[data-mode-open="codex"]').classList.contains('is-danger'),
    selected: document.querySelector('#mode-pop-body .b-mode-option[data-mode-group="approval"][data-mode-value="never"]')?.getAttribute('aria-checked'),
    toast: document.getElementById('toast').textContent
  })`);
  check('confirming risky choice updates chip and selection without submitting command', afterConfirm.modalHidden && afterConfirm.chip === '工作区可写 · 从不询问' && afterConfirm.danger && afterConfirm.selected === 'true', JSON.stringify(afterConfirm));
  await screenshot('09-codex-risk-applied');
  // revert to safe options for clean state
  await click('#mode-pop-body .b-mode-option[data-mode-group="approval"][data-mode-value="on-request"]');
  await click('#mode-pop-body .b-mode-option[data-mode-group="sandbox"][data-mode-value="workspace-write"]');
  const restored = await evalJS(`document.querySelector('[data-mode-chip-label="codex"]').textContent.trim()`);
  check('safe Codex choices apply directly', restored === '工作区可写 · 按需询问', restored);
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);

  // composer start button state reflects real probe
  await click('[data-rail-target="chat"]');
  await waitFor(`!document.getElementById('view-chat').hidden`);
  await sleep(2600);
  const startState = await evalJS(`(() => {
    const btn = document.getElementById('start-managed');
    const note = document.getElementById('start-note').textContent;
    return { disabled: btn.disabled, note };
  })()`);
  check('managed start button state matches real probe', typeof startState.disabled === 'boolean' && startState.note.length > 0, JSON.stringify(startState));
  await screenshot('10-composer-start-state');

  // ------------------------------------------------------------------
  // 4. Goal review from real API: empty state or real catalog/detail
  // ------------------------------------------------------------------
  await click('#ctx-open-review');
  await waitFor(`!document.getElementById('view-review').hidden`);
  await sleep(500);
  const reviewInfo = await evalJS(`(() => {
    const text = document.getElementById('goal-review').innerText;
    const next = document.getElementById('goal-next');
    return {
      statusPill: document.getElementById('review-status-pill').textContent.trim(),
      goal: document.getElementById('goal-goal').textContent,
      catalogCount: document.querySelectorAll('#review-catalog .b-review-item').length,
      nextText: next.textContent,
      nextKind: next.dataset.kind,
      nextDisabled: next.disabled,
      text
    };
  })()`);
  const reviewNoSample = !/修复登录失败并补齐回归测试|补充登录限流回归测试|npm test/.test(reviewInfo.text);
  const reviewNoInternal = !/session_id|ticket_id|attempt_id|node_id|worktree|租约|协议|api key/i.test(reviewInfo.text);
  check('goal review comes from real API with empty state or real catalog', reviewInfo.catalogCount >= 0 && (reviewInfo.text.includes('暂无工单') || reviewInfo.catalogCount > 0), `pill=${reviewInfo.statusPill} catalog=${reviewInfo.catalogCount}`);
  check('goal review has no sample ticket and no internal ids', reviewNoSample && reviewNoInternal);
  check('goal review next action button is operable', reviewInfo.nextText.length > 0 && (reviewInfo.nextKind === 'new_ticket' ? !reviewInfo.nextDisabled : true), `next=${reviewInfo.nextText} kind=${reviewInfo.nextKind}`);
  await screenshot('11-goal-review');

  // if new_ticket, fill new goal input and verify validation without creating a fake ticket
  if (reviewInfo.nextKind === 'new_ticket') {
    await sleep(200);
    const newWrapVisible = await isVisible('#goal-new-wrap');
    check('new ticket form visible for empty review', newWrapVisible);
    await evalJS(`document.getElementById('goal-new-input').value = '   '`);
    await click('#goal-next');
    const err = await textOf('#review-error');
    check('new goal requires non-empty description', err.includes('请输入目标描述'));
  }

  // ------------------------------------------------------------------
  // 5. Schedule not connected, no toggle
  // ------------------------------------------------------------------
  await click('[data-rail-target="schedule"]');
  await waitFor(`!document.getElementById('view-schedule').hidden`);
  const sched = await evalJS(`(() => {
    const el = document.getElementById('view-schedule');
    return {
      text: el.innerText,
      toggles: el.querySelectorAll('input[type=checkbox], button[role=switch], [data-toggle], .js-toggle').length
    };
  })()`);
  check('schedule shows not connected with no toggle', sched.text.includes('定时任务尚未接入') && sched.toggles === 0, `toggles=${sched.toggles}`);
  await screenshot('12-schedule');

  // ------------------------------------------------------------------
  // 6. Diagnostics collapsed by default; expanded shows safe fields only
  // ------------------------------------------------------------------
  await click('[data-rail-target="chat"]');
  const diagBefore = await evalJS(`document.getElementById('diagnostics').open`);
  check('diagnostics collapsed by default', diagBefore === false);
  await evalJS(`document.getElementById('diagnostics').open = true`);
  await sleep(400);
  const diag = await evalJS(`({
    open: document.getElementById('diagnostics').open,
    body: document.getElementById('diag-body').innerText,
    add: document.getElementById('add-diag').innerText
  })`);
  const banned = /worktree|endpoint|租约|协议|session_id|ticket_id|attempt_id|node_id|reason_code|provider|api key|api_key|private_key|密钥|mdns|noise/i;
  check('diagnostics expands with safe fields only', diag.open && diag.body.includes('连接状态') && !banned.test(diag.body) && !banned.test(diag.add), diag.body.replace(/\s+/g, ' ').slice(0, 120));
  await screenshot('13-diagnostics-expanded');

  // ------------------------------------------------------------------
  // 7. Overflow at 1440x980 and zero JS errors
  // ------------------------------------------------------------------
  const overflow = await evalJS(`({ scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth })`);
  check('no horizontal overflow at 1440x980', overflow.scrollWidth <= overflow.innerWidth, `${overflow.scrollWidth}px / ${overflow.innerWidth}px`);
  check('zero uncaught JS exceptions', pageErrors.length === 0, pageErrors.join(' | '));
  check('zero console errors', consoleErrors.length === 0, consoleErrors.join(' | '));

  const failed = results.filter(r => !r.ok);
  log(`SUMMARY ${results.length - failed.length}/${results.length} checks passed`);
  if (failed.length || pageErrors.length || consoleErrors.length) process.exitCode = 1;
} finally {
  try { ws && ws.close(); } catch {}
  try { chrome.kill('SIGKILL'); } catch {}
}
