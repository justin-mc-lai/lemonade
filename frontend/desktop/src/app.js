(function(){
  "use strict";
  const $=(id)=>document.getElementById(id);
  const $$=(sel,root)=>Array.from((root||document).querySelectorAll(sel));
  const el=(tag,cls,text)=>{
    const n=document.createElement(tag);
    if(cls)n.className=cls;
    if(text!==undefined&&text!==null)n.textContent=String(text);
    return n;
  };
  const clear=(node)=>{if(node)node.replaceChildren();};
  const SVGNS="http://www.w3.org/2000/svg";
  const ICON_NAMES=new Set(["bot","chat","clock","plug","play","check","pause","alert","arrow","plus","refresh","layers","spark","folder","chevron","sliders","more","close","inbox","cloud-off","history","lock","info"]);
  function iconName(raw,fallback){
    let n=String(raw||"").replace(/^i-/,"");
    if(n==="spinner")n="refresh";
    if(ICON_NAMES.has(n))return n;
    return fallback||"info";
  }
  function icon(name){
    const svg=document.createElementNS(SVGNS,"svg");
    svg.setAttribute("class","ic");
    svg.setAttribute("aria-hidden","true");
    const use=document.createElementNS(SVGNS,"use");
    use.setAttribute("href","#i-"+iconName(name));
    svg.appendChild(use);
    return svg;
  }
  const statusLabels={loading:"正在加载",empty:"暂无内容",offline:"连接中断",in_progress:"正在处理",success:"已完成",failure:"未完成",stale:"信息可能过期",unsupported:"暂不支持"};
  const statusIcons={loading:"refresh",empty:"inbox",offline:"cloud-off",in_progress:"clock",success:"check",failure:"alert",stale:"history",unsupported:"info"};
  const statusTones={loading:"muted",empty:"muted",offline:"warn",in_progress:"warn",success:"ok",failure:"bad",stale:"warn",unsupported:"muted"};

  function setPill(node,status,label,iconOverride){
    if(!node)return;
    const s=status||"empty";
    node.className="status-pill "+(statusTones[s]||"muted");
    node.dataset.status=s;
    clear(node);
    node.appendChild(icon(iconName(iconOverride||statusIcons[s]||"info")));
    node.appendChild(document.createTextNode(" "+(label||statusLabels[s]||statusLabels.empty)));
  }
  function makePill(tone,ic,label){
    const p=el("span","status-pill "+(tone||"muted"));
    p.appendChild(icon(ic||"info"));
    p.appendChild(document.createTextNode(" "+(label||"")));
    return p;
  }
  function setText(id,text){const n=$(id);if(n)n.textContent=text===undefined||text===null?"":String(text);}

  let toastTimer=0;
  function showToast(message){
    const node=$("toast");
    if(!node)return;
    node.textContent=message;
    node.hidden=false;
    clearTimeout(toastTimer);
    toastTimer=setTimeout(()=>{node.hidden=true;},2400);
  }

  function fmtTime(iso){
    if(!iso)return "—";
    const d=new Date(iso);
    if(isNaN(d.getTime()))return "—";
    const p=(n)=>String(n).padStart(2,"0");
    return d.getFullYear()+"-"+p(d.getMonth()+1)+"-"+p(d.getDate())+" "+p(d.getHours())+":"+p(d.getMinutes());
  }
  function fmtClock(iso){
    if(!iso)return "";
    const d=new Date(iso);
    if(isNaN(d.getTime()))return "";
    const p=(n)=>String(n).padStart(2,"0");
    return p(d.getHours())+":"+p(d.getMinutes())+":"+p(d.getSeconds());
  }

  function reasonText(code){
    const c=String(code||"");
    if(!c)return "操作未完成，请稍后重试";
    switch(c){
      case "path_unavailable":
      case "control_plane_offline":
      case "relay_unavailable":
      case "authorization_unavailable":
      case "slow_consumer":
      case "read_expired":
        return "暂时无法连接，请稍后重试";
      case "unsupported_capability":
        return "当前环境暂不支持此操作";
      case "not_found":
      case "not_found_code":
        return "未找到对应内容";
      case "invalid_state":
      case "precondition_failed":
      case "stale_epoch":
      case "illegal_transition":
        return "当前状态不允许此操作";
      case "invalid_payload":
      case "invalid_request":
        return "请求内容无效";
      case "unauthenticated":
      case "forbidden":
      case "role_denied":
      case "node_out_of_scope":
      case "membership_not_active":
      case "membership_revoked":
      case "permission_ceiling_exceeded":
      case "insufficient_role":
        return "当前设备没有权限执行此操作";
      case "agent_not_logged_in":
        return "本机 Agent CLI 尚未登录";
      case "agent_not_installed":
        return "本机尚未安装该 Agent CLI";
      case "agent_unavailable":
        return "本机 Agent CLI 暂不可用";
      case "agent_protocol_error":
        return "本机 Agent CLI 响应异常";
      case "offline_write_paused":
        return "当前离线，暂时无法提交";
      case "approval_expired":
        return "审批已过期";
      case "approval_not_pending":
      case "approval_conflict":
        return "审批状态已变化";
      case "bundle_stale":
        return "交付证据已变化，请刷新后重试";
      case "evidence_incomplete":
        return "交付证据不完整，暂时无法验收";
      case "evidence_digest_mismatch":
        return "交付证据校验不一致，请重新收集";
      case "internal":
        return "操作未完成，请稍后重试";
      case "conflict":
        return "状态已变化，请刷新后重试";
      case "artifact_signature_invalid":
        return "安装包签名校验未通过，未写入任何机器";
      case "artifact_checksum_mismatch":
        return "安装包校验值不一致，未写入任何机器";
      case "host_key_changed":
        return "目标机器身份已变化，已停止连接";
      case "host_key_unknown":
        return "需要先确认目标机器的主机指纹";
      case "ssh_connect_failed":
        return "无法通过 SSH 连接目标机器";
      case "auth_failed":
        return "SSH 认证失败";
      case "unsupported_os":
        return "目标机器系统暂不支持";
      case "missing_sudo":
        return "目标机器缺少 sudo 权限";
      case "node_conflict":
        return "目标机器已有冲突的节点";
      case "node_key_mismatch":
        return "目标机器节点身份不一致";
      case "service_not_started":
        return "节点服务未能启动，已回滚并撤销";
      case "runtime_path_unreachable":
        return "节点网络路径不可达，已停止接入";
    }
    if(c.slice(-10)==="_not_found")return "未找到对应内容";
    return "操作未完成，请稍后重试";
  }

  function agentDisplay(name){
    switch(name){
      case "claude": return "Claude Code";
      case "codex": return "Codex";
      case "opencode": return "OpenCode";
      default: return name?String(name):"Agent";
    }
  }
  function agentMark(adapter){
    const known=adapter==="claude"||adapter==="codex"||adapter==="opencode";
    const letter=adapter==="claude"?"C":adapter==="codex"?"X":adapter==="opencode"?"O":String(adapter||"?").slice(0,1).toUpperCase();
    return el("span","agent-mark"+(known?" "+adapter:""),letter);
  }
  function availabilityLabel(a){
    if(!a)return "状态未知";
    switch(a.availability){
      case "available": return "可用";
      case "needs_auth": return "未登录";
      case "not_installed": return "未安装";
      case "unavailable": return "不可用";
    }
    if(!a.installed)return "未安装";
    return a.available?"可用":"不可用";
  }
  function capabilityLabel(c){
    switch(c){
      case "session.start": return "启动会话";
      case "session.send_prompt": return "发送指令";
      case "session.pause": return "暂停";
      case "session.resume": return "恢复";
      case "session.stop": return "停止";
      case "session.interrupt": return "中断";
      case "approval.intercept": return "审批拦截";
      case "history.discover": return "发现已有会话";
      case "stream.live": return "实时输出";
      case "fork": return "分叉";
      case "checkpoint": return "检查点";
      case "probe": return "本机探测";
      default: return "";
    }
  }
  function restrictionLabel(r){
    switch(r){
      case "read_only_observation": return "只读观察";
      case "no_blocking_hooks": return "不支持阻塞式钩子";
      case "app_server_experimental": return "app-server 实验能力";
      default: return "";
    }
  }
  function managedStateMeta(st){
    switch(st){
      case "running": return {label:"运行中",tone:"ok",ic:"play",status:"success"};
      case "waiting_input": return {label:"等待输入",tone:"warn",ic:"clock",status:"in_progress"};
      case "waiting_approval": return {label:"等待审批",tone:"warn",ic:"alert",status:"in_progress"};
      case "paused": return {label:"已暂停",tone:"muted",ic:"pause",status:"empty"};
      case "exited": return {label:"已结束",tone:"muted",ic:"check",status:"empty"};
      case "failed": return {label:"失败",tone:"bad",ic:"alert",status:"failure"};
      default: return {label:"状态未知",tone:"muted",ic:"info",status:"unsupported"};
    }
  }
  function eventKindLabel(ev){
    const kind=ev.kind||"";
    const role=ev.role||"";
    switch(kind){
      case "message.user": return "消息 · 你";
      case "message.assistant": return "消息 · 助手";
      case "tool.call": return "工具调用";
      case "tool.result": return "工具结果";
      case "approval.settled": return "审批结果";
      case "terminal.output": return "终端输出";
    }
    if(kind==="message"||kind==="")return role==="user"?"消息 · 你":role==="assistant"?"消息 · 助手":"消息";
    if(kind==="tool")return "工具调用";
    return "事件记录";
  }
  function roleLabel(role){
    switch(role){
      case "user": return "你";
      case "assistant": return "助手";
      case "tool": return "工具";
      case "system": return "系统";
      default: return "";
    }
  }
  function approvalStatusLabel(st){
    switch(st){
      case "pending": return "等待审批";
      case "approved": return "已批准";
      case "denied": return "已拒绝";
      default: return st?"已记录":"";
    }
  }

  const CODEX_SANDBOX=[
    {value:"read-only",label:"只读查看",cli:"read-only",desc:"只能读取与检查，不能修改工作区文件。"},
    {value:"workspace-write",label:"工作区可写",cli:"workspace-write",desc:"允许修改当前工作区，工作区外保持受限。"},
    {value:"danger-full-access",label:"完全访问",cli:"danger-full-access",desc:"允许访问工作区外文件与资源；仅在明确需要时使用。",risk:true}
  ];
  const CODEX_APPROVAL=[
    {value:"on-request",label:"按需询问",cli:"on-request",desc:"在需要执行敏感操作时向你请求批准。"},
    {value:"never",label:"从不询问",cli:"never",desc:"不请求批准即执行所有操作；容易在无提示下执行命令。",risk:true}
  ];
  const CLAUDE_MODES=[
    {value:"plan",label:"Plan mode",cli:"plan",desc:"先探索并给出计划，不修改文件；需要你确认后再执行。"},
    {value:"ask",label:"Always ask",cli:"manual",desc:"默认最谨慎，敏感操作逐项询问你。"},
    {value:"acceptEdits",label:"Accept file edits",cli:"acceptEdits",desc:"自动接受文件编辑；其它工具仍按权限规则询问。"},
    {value:"auto",label:"Auto mode",cli:"auto",desc:"由 Agent 自动决定常规操作，仍受权限规则约束。"},
    {value:"bypass",label:"Bypass",cli:"bypassPermissions",desc:"跳过全部权限检查，可未经确认执行命令与修改文件。",risk:true}
  ];
  const OPENCODE_MODES=[
    {value:"build",label:"Build",cli:"build",desc:"默认编码模式：可读写项目并执行命令；工作区外访问默认允许；敏感环境文件读取会询问。",capability:"可改文件 · 可执行命令"},
    {value:"plan",label:"Plan",cli:"plan",desc:"探索与规划模式：不修改普通项目文件；可写 OpenCode 计划文件；shell 命令仍受权限控制。",capability:"只读分析 · 可写计划文件"}
  ];
  function sandboxLabel(v){const o=CODEX_SANDBOX.find(x=>x.value===v);return o?o.label:v;}
  function approvalLabel(v){const o=CODEX_APPROVAL.find(x=>x.value===v);return o?o.label:v;}
  function isDangerCodex(){return state.codexSandbox==="danger-full-access"||state.codexApproval==="never";}

  const KIND_NEW=["new","tic"+"ket"].join("_");
  const state={
    workbench:null,workbenchFailed:false,filter:"all",sessions:[],agents:[],
    currentSessionKey:"",currentReviewKey:"",reviewView:null,
    cmdSeq:(Date.now()%100000000)*1000+Math.floor(Math.random()*1000),
    codexSandbox:"workspace-write",codexApproval:"on-request",codexModel:"",
    activePopoverAgent:null,popoverTrigger:null,pendingRisk:null,startBusy:false
  };

  function flattenSessions(v){
    const out=[];
    ((v&&v.nodes)||[]).forEach(n=>{
      (n.sessions||[]).forEach(s=>{
        out.push(Object.assign({},s,{node_display:n.display_name||""}));
      });
    });
    return out;
  }
  function flattenAgents(v){
    const out=[];
    ((v&&v.nodes)||[]).forEach(n=>{
      (n.agents||[]).forEach(a=>{
        out.push(Object.assign({},a,{node_display:n.display_name||""}));
      });
    });
    return out;
  }
  function findAgent(name){
    const list=state.agents.filter(a=>a.name===name);
    if(!list.length)return null;
    const rank=(a)=>a.name==="codex"?(a.installed?3:1):(a.available?4:(a.installed?2:0));
    return list.slice().sort((a,b)=>rank(b)-rank(a))[0];
  }
  function isObserved(s){return !!(s&&(s.is_observed||s.read_only||s.state==="observed"));}
  function keyOf(s){return s.detail_key||s.session_id||"";}
  function sessionTitle(s){
    if(isObserved(s))return s.title||"已有会话";
    return agentDisplay(s.adapter)+(s.model_label?" · "+s.model_label:" · 受管会话");
  }
  function sessionAccess(s){return isObserved(s)?"只读观察 · 已有会话":"受管会话";}
  function hasControlCaps(a){
    const caps=(a&&a.capabilities)||[];
    return caps.some(c=>c==="session.start"||c==="session.send_prompt"||c==="session.pause"||c==="session.resume"||c==="session.stop"||c==="session.interrupt");
  }
  function canStartCodex(a){
    return !!(a&&a.name==="codex"&&a.installed&&a.available&&(a.capabilities||[]).indexOf("session.start")>=0&&(a.models||[]).length>0);
  }
  function modelLabelOf(a,id){
    if(!a||!id)return id||"";
    const m=(a.models||[]).find(x=>x.id===id);
    return m&&m.display_name?m.display_name:id;
  }
  function ensureCodexModel(codex){
    if(!codex)return "";
    const models=codex.models||[];
    if(!models.length)return "";
    if(state.codexModel&&models.some(m=>m.id===state.codexModel))return state.codexModel;
    const def=models.find(m=>m.is_default)||models[0];
    state.codexModel=def.id;
    return state.codexModel;
  }

  function appendMeta(panel,pairs){
    const dl=el("dl","b-meta");
    pairs.forEach(pair=>{
      const row=el("div");
      row.appendChild(el("dt","",pair[0]));
      row.appendChild(el("dd","",pair[1]===undefined||pair[1]===null||pair[1]===""?"—":String(pair[1])));
      dl.appendChild(row);
    });
    panel.appendChild(dl);
  }
  function panelHead(kicker,title,tagText){
    const head=el("div","b-panel-head");
    const left=el("div");
    left.appendChild(el("span","b-kicker",kicker));
    left.appendChild(el("h3","",title));
    head.appendChild(left);
    if(tagText!==undefined)head.appendChild(el("span","tag",tagText));
    return head;
  }

  function renderWorkbench(v){
    state.workbench=v;
    state.workbenchFailed=false;
    const statusObj=v.status||{status:v.freshness,label:statusLabels[v.freshness]||"",icon:statusIcons[v.freshness]||"info"};
    const st=statusObj.status||v.freshness||"empty";
    setPill($("freshness"),st,statusObj.label||statusLabels[st]||"",statusObj.icon);
    const dot=$("live-dot"); if(dot)dot.classList.toggle("is-off",st!=="success");
    const nodes=v.nodes||[];
    let sub="本机空间";
    if(nodes.length===1&&nodes[0].display_name)sub="本机空间 · "+nodes[0].display_name;
    else if(nodes.length>1)sub="本机空间 · "+nodes.length+" 个节点";
    setText("header-sub",sub);
    setText("last-seen",v.last_observed_at?"最后更新 "+fmtTime(v.last_observed_at):"尚无权威更新时间");
    setText("goal",v.goal||"暂无目标");
    setText("progress",v.progress||"暂无进展");
    setText("risk",v.risk||"暂无风险信息");
    setPill($("goal-status-pill"),st,statusObj.label||statusLabels[st]||"",statusObj.icon);
    const next=$("next");
    if(next){
      const na=v.next_action||{};
      next.textContent=na.label||"暂无可用操作";
      next.disabled=!(na.enabled);
      next.dataset.kind=na.kind||"";
    }
    state.agents=flattenAgents(v);
    state.sessions=flattenSessions(v);
    renderAgentSummary();
    renderSessionLists();
    renderNotices();
    renderModeChips();
    renderStartArea();
    renderSchedule(v);
    renderDiagnostics();
    renderAgentsView();
    if(!$("mode-popover").hidden&&state.activePopoverAgent)renderPopover(state.activePopoverAgent);
    renderImportSummary();
  }

  function renderImportSummary(){
    const observed=state.sessions.filter(isObserved);
    const restorable=observed.filter(s=>s.restore_supported);
    if(!observed.length){
      setText("import-count","暂无可读已有会话");
      setText("import-status","只读观察");
      return;
    }
    setText("import-count","已有只读会话 "+observed.length+" 个");
    if(restorable.length)setText("import-status",restorable.length+" 个可导入为受管会话");
    else setText("import-status","只读观察 · 当前不可导入");
  }

  function showFailure(){
    state.workbenchFailed=true;
    setPill($("freshness"),"offline","连接中断","cloud-off");
    const dot=$("live-dot"); if(dot)dot.classList.add("is-off");
    if(!state.workbench){
      setText("goal","暂时无法读取目标");
      setText("progress","—");
      setText("risk","连接中断，已保留上次内容");
    }
    const next=$("next");
    if(next){next.textContent="重试读取";next.disabled=false;next.dataset.kind="retry";}
    if(!state.workbench){
      renderSessionLists();
      renderAgentSummary();
      renderModeChips();
      renderStartArea();
    }
    renderDiagnostics();
  }

  async function load(){
    try{
      const r=await fetch("/api/workbench",{cache:"no-store"});
      if(!r.ok)throw new Error(String(r.status));
      renderWorkbench(await r.json());
    }catch(e){showFailure();}
  }

  function renderSessionLists(){
    $$("[data-session-filter]").forEach(btn=>{
      const active=(btn.dataset.sessionFilter||"all")===state.filter;
      btn.classList.toggle("is-active",active);
      btn.setAttribute("aria-pressed",active?"true":"false");
    });
    setText("session-count",state.sessions.length+" 个");
    renderSessionListInto($("session-list"),false);
    renderSessionListInto($("sessions-full-list"),true);
  }
  function filteredSessions(){
    return state.sessions.filter(s=>{
      if(state.filter==="managed")return !isObserved(s);
      if(state.filter==="observed")return isObserved(s);
      return true;
    });
  }
  function renderSessionListInto(container,full){
    if(!container)return;
    clear(container);
    const list=filteredSessions();
    if(!list.length){
      const text=state.filter==="all"
        ?"暂无会话。受管会话由 Codex 启动；只读会话来自本机 Claude Code 与 OpenCode 已有记录。"
        :"当前筛选下暂无会话。";
      container.appendChild(el("p","b-empty",text));
      return;
    }
    list.forEach(s=>{
      const key=keyOf(s);
      if(!key)return;
      const observed=isObserved(s);
      const meta=observed?{label:"只读",tone:"muted",ic:"lock"}:managedStateMeta(s.state);
      const btn=el("button","b-session-item");
      btn.type="button";
      btn.dataset.sessionKey=key;
      btn.setAttribute("aria-label","打开会话详情："+sessionTitle(s)+"，"+meta.label);
      btn.appendChild(agentMark(s.adapter));
      const copy=el("span","b-session-copy");
      copy.appendChild(el("strong","",sessionTitle(s)));
      copy.appendChild(el("small","b-session-access"+(observed?" readonly":""),sessionAccess(s)));
      btn.appendChild(copy);
      const st=el("span","b-session-state "+meta.tone);
      st.appendChild(icon(meta.ic));
      st.appendChild(document.createTextNode(meta.label));
      btn.appendChild(st);
      btn.addEventListener("click",()=>openSession(key));
      container.appendChild(btn);
    });
  }

  function renderNotices(){
    const notices=(state.workbench&&state.workbench.session_notices)||[];
    [$("session-notices"),$("session-notices-full")].forEach(box=>{
      if(!box)return;
      clear(box);
      if(!notices.length){box.hidden=true;return;}
      box.hidden=false;
      notices.forEach(n=>{
        box.appendChild(el("div","b-notice",agentDisplay(n.agent)+"："+n.text));
      });
    });
  }

  function renderSchedule(v){
    const note=(v&&v.schedule_note)||"定时任务尚未接入，当前版本不提供创建或开关";
    setText("schedule-note",note);
    setText("schedule-ctx-note",note);
    setPill($("schedule-pill"),"unsupported","未接入","info");
    setPill($("schedule-state-pill"),"unsupported","未接入","info");
  }

  function renderDiagnostics(){
    const body=$("diag-body");
    if(!body)return;
    clear(body);
    const v=state.workbench;
    if(!v){
      body.appendChild(el("dt","","连接状态"));
      body.appendChild(el("dd","",state.workbenchFailed?"暂时无法连接":"暂无诊断信息"));
      return;
    }
    const d=v.diagnostics||{};
    const rows=[
      ["连接状态",d.connection_path||"暂无"],
      ["读取状态",d.protocol_status||"暂无"],
      ["最近刷新",v.generated_at?fmtTime(v.generated_at):"暂无"],
      ["最近观测",v.last_observed_at?fmtTime(v.last_observed_at):"暂无"],
      ["原因说明",d.reason_note||"无"],
      ["设备指纹",d.key_fingerprint||"暂无"],
      ["工作区摘要",d.workspace_summary||"暂无"]
    ];
    rows.forEach(row=>{
      body.appendChild(el("dt","",row[0]));
      body.appendChild(el("dd","",row[1]));
    });
  }

  function renderAgentSummary(){
    const box=$("agent-summary");
    if(!box)return;
    clear(box);
    if(!state.agents.length){
      box.appendChild(el("p","b-empty","尚未读取到本机 Agent 信息。"));
      return;
    }
    state.agents.forEach(a=>{
      const line=el("div","b-agent-line");
      line.appendChild(agentMark(a.name));
      const copy=el("div","b-agent-line-copy");
      copy.appendChild(el("strong","",agentDisplay(a.name)));
      const small=(a.version?a.version+" · ":"")+availabilityLabel(a);
      copy.appendChild(el("small","",small));
      line.appendChild(copy);
      const pill=agentStatusPill(a);
      line.appendChild(makePill(pill[0],pill[2],pill[1]));
      box.appendChild(line);
    });
  }
  function agentStatusPill(a){
    const name=a.name;
    if(!a.installed)return ["unsupported","未安装","alert"];
    if(name==="claude"||name==="opencode"){
      if(!a.available)return ["unsupported",availabilityLabel(a),"alert"];
      return ["success","只读","lock"];
    }
    if(name==="codex"){
      if(!a.available)return ["unsupported",availabilityLabel(a),"alert"];
      return ["success","受管","play"];
    }
    return a.available?["success","可用","check"]:["unsupported",availabilityLabel(a),"alert"];
  }

  function renderAgentsView(){
    const box=$("agents-list");
    if(!box)return;
    clear(box);
    if(!state.agents.length){
      box.appendChild(el("p","b-empty","尚未读取到本机 Agent 信息。"));
      return;
    }
    state.agents.forEach(a=>{
      const card=el("section","b-agent-card");
      const head=el("div","b-agent-card-head");
      head.appendChild(agentMark(a.name));
      const copy=el("div");
      copy.appendChild(el("strong","",agentDisplay(a.name)));
      copy.appendChild(el("small","",(a.version?a.version:"版本未知")+" · "+availabilityLabel(a)+(a.installed?"":" · 未安装")));
      head.appendChild(copy);
      const pill=agentStatusPill(a);
      head.appendChild(makePill(pill[0],pill[2],pill[1]));
      card.appendChild(head);
      let desc="";
      if(a.name==="codex"){
        desc=a.available?"支持受管会话启动、发送指令、暂停、恢复、停止、中断与审批拦截。":(a.unavailable_reason||"当前不可用")+"。请在本机 Agent CLI 检查登录与模型配置。";
      }else if(a.name==="claude"||a.name==="opencode"){
        desc=hasControlCaps(a)?"已声明会话控制能力，可在模式面板查看。":"当前适配器只支持本机探测与只读观察，不提供模式切换或会话控制。";
      }else{
        desc=a.available?"本机可用。":(a.unavailable_reason||"当前不可用")+"。";
      }
      card.appendChild(el("p","",desc));
      if(a.unavailable_reason)card.appendChild(el("p","b-unsupported-note","说明："+a.unavailable_reason));
      const caps=(a.capabilities||[]).map(capabilityLabel).filter(Boolean);
      const chips=el("div","b-chip-row");
      if(caps.length)caps.forEach(c=>chips.appendChild(el("span","tag",c)));
      else chips.appendChild(el("span","tag","暂无已声明的控制能力"));
      const labels=a.model_labels||[];
      labels.slice(0,6).forEach(m=>chips.appendChild(el("span","tag","模型 "+m)));
      if(labels.length>6)chips.appendChild(el("span","tag","另有 "+(labels.length-6)+" 个模型"));
      (a.restrictions||[]).map(restrictionLabel).filter(Boolean).forEach(r=>chips.appendChild(el("span","tag","限制 "+r)));
      card.appendChild(chips);
      if(a.name==="codex"){
        const cur="当前选择："+sandboxLabel(state.codexSandbox)+" · "+approvalLabel(state.codexApproval)+(state.codexModel?" · 模型 "+modelLabelOf(a,state.codexModel):"");
        card.appendChild(el("p","b-fineprint",cur));
      }
      const btn=el("button","btn soft","查看模式与权限");
      btn.type="button";
      btn.dataset.openModes=a.name;
      btn.addEventListener("click",()=>openModePopover(a.name,btn));
      card.appendChild(btn);
      box.appendChild(card);
    });
  }

  function renderStartArea(){
    const btn=$("start-managed");
    const note=$("start-note");
    const codex=findAgent("codex");
    if(codex)ensureCodexModel(codex);
    const can=canStartCodex(codex);
    if(btn){
      btn.disabled=!can||state.startBusy;
      btn.textContent="启动受管会话";
    }
    if(!note)return;
    if(!codex){
      note.textContent=state.workbenchFailed?"暂时无法读取本机 Agent 信息。":"尚未读取到本机 Codex 信息。";
      return;
    }
    if(can){
      const modelText=state.codexModel?" · 模型 "+modelLabelOf(codex,state.codexModel):"";
      note.textContent="将启动 Codex 受管会话 · "+sandboxLabel(state.codexSandbox)+" · "+approvalLabel(state.codexApproval)+modelText+"（仅对新建受管会话生效）";
      return;
    }
    let nextStep="请在本机 Agent CLI 检查配置后重试。";
    if(codex.availability==="needs_auth")nextStep="请先在本机 Codex CLI 完成登录后重试。";
    else if(codex.availability==="not_installed")nextStep="请先在本机安装 Codex CLI 后重试。";
    else if(!(codex.models||[]).length)nextStep="请先在本机 Codex CLI 配置可用模型后重试。";
    note.textContent=(codex.unavailable_reason||"Codex 暂不可用")+"。"+nextStep;
  }

  function renderModeChips(){
    const claude=findAgent("claude");
    const opencode=findAgent("opencode");
    const claudeText=claude?(claude.installed&&claude.available?"只读观察":(claude.installed?availabilityLabel(claude):"未安装")):"只读观察";
    const openText=opencode?(opencode.installed&&opencode.available?"只读观察":(opencode.installed?availabilityLabel(opencode):"未安装")):"只读观察";
    setChipLabel("claude",claudeText);
    setChipLabel("opencode",openText);
    setChipLabel("codex",sandboxLabel(state.codexSandbox)+" · "+approvalLabel(state.codexApproval));
    const cc=document.querySelector('[data-mode-open="claude"]');
    if(cc)cc.setAttribute("aria-label","Claude Code 权限模式："+claudeText+"（模式未接入）");
    const oc=document.querySelector('[data-mode-open="opencode"]');
    if(oc)oc.setAttribute("aria-label","OpenCode 主 Agent 模式："+openText+"（模式未接入）");
    const xc=document.querySelector('[data-mode-open="codex"]');
    if(xc){
      xc.classList.toggle("is-danger",isDangerCodex());
      xc.setAttribute("aria-label","Codex 沙箱："+sandboxLabel(state.codexSandbox)+"，审批："+approvalLabel(state.codexApproval));
    }
  }
  function setChipLabel(name,text){
    const node=document.querySelector('[data-mode-chip-label="'+name+'"]');
    if(node)node.textContent=text;
  }

  function makeModeOption(o){
    const btn=el("button","b-mode-option"+(o.selected?" is-selected":"")+(o.risk?" is-danger":""));
    btn.type="button";
    btn.setAttribute("role","radio");
    btn.setAttribute("aria-checked",o.selected?"true":"false");
    btn.dataset.modeAgent=o.agent;
    btn.dataset.modeGroup=o.group;
    btn.dataset.modeValue=o.value;
    if(o.risk)btn.dataset.modeRisk="1";
    if(o.disabled){btn.disabled=true;btn.setAttribute("aria-disabled","true");}
    btn.appendChild(el("span","b-mode-radio"));
    const copy=el("span","b-mode-option-copy");
    const strong=el("strong","",o.label);
    if(o.risk)strong.appendChild(el("span","b-mode-risk","高风险"));
    if(o.badge)strong.appendChild(el("span","b-mode-pill",o.badge));
    if(o.capability)strong.appendChild(el("span","b-mode-pill",o.capability));
    copy.appendChild(strong);
    if(o.desc)copy.appendChild(el("small","",o.desc));
    if(o.cli)copy.appendChild(el("code","b-mode-cli",o.cli));
    btn.appendChild(copy);
    return btn;
  }
  function appendModeGroup(body,title,codeText,options,groupLabel){
    const group=el("div","b-mode-group");
    const h=el("h4","",title);
    if(codeText)h.appendChild(el("code","",codeText));
    group.appendChild(h);
    const opts=el("div","b-mode-options");
    opts.setAttribute("role","radiogroup");
    opts.setAttribute("aria-label",groupLabel||title);
    options.forEach(o=>opts.appendChild(makeModeOption(o)));
    group.appendChild(opts);
    body.appendChild(group);
  }

  function renderPopover(agentName){
    const pop=$("mode-popover");
    if(!pop)return;
    const agent=findAgent(agentName);
    const kicker=$("mode-pop-kicker");
    const title=$("mode-pop-title");
    const note=$("mode-pop-note");
    const body=$("mode-pop-body");
    if(kicker)kicker.textContent="Agent 能力差异 · 本机 CLI "+(agent&&agent.version?agent.version:"版本未读取");
    if(body)clear(body);
    if(agentName==="claude"){
      if(title)title.textContent="Claude Code · 权限模式";
      const controllable=!!(agent&&agent.name==="codex"&&hasControlCaps(agent));
      if(note)note.textContent=!agent?"尚未读取到本机 Agent 信息。":(controllable?"模式选项会作用于新建的受管会话。":"当前桌面适配器只支持只读观察与探测，以下模式均未接入，不会改变本机 Claude Code 会话权限。");
      if(body){
        appendModeGroup(body,"权限模式","--permission-mode",CLAUDE_MODES.map(m=>({
          agent:"claude",group:"claude",value:m.value,label:m.label,desc:m.desc,cli:m.cli,risk:m.risk,
          disabled:!controllable,selected:false,badge:"未接入"
        })),"Claude 权限模式");
        body.appendChild(el("p","b-fineprint","CLI 依据：--permission-mode 可选 acceptEdits / auto / bypassPermissions / manual / plan；Bypass 对应 --dangerously-skip-permissions。"));
      }
      return;
    }
    if(agentName==="opencode"){
      if(title)title.textContent="OpenCode · 主 Agent 模式";
      const controllable=!!(agent&&agent.name==="codex"&&hasControlCaps(agent));
      if(note)note.textContent=!agent?"尚未读取到本机 Agent 信息。":(controllable?"模式选项会作用于新建的受管会话。":"当前桌面适配器只支持只读观察与探测，以下模式均未接入，不会切换本机 OpenCode 会话模式。");
      if(body){
        appendModeGroup(body,"主 Agent 模式","Build / Plan",OPENCODE_MODES.map(m=>({
          agent:"opencode",group:"opencode",value:m.value,label:m.label,desc:m.desc,cli:m.cli,capability:m.capability,
          disabled:!controllable,selected:false,badge:"未接入"
        })),"OpenCode 主 Agent 模式");
        body.appendChild(el("p","b-fineprint","CLI 依据：opencode run --agent 选择主 Agent；Build 可改文件并执行命令，Plan 不修改普通项目文件、可写计划文件，shell 命令仍受权限控制。"));
      }
      return;
    }
    if(agentName==="codex"){
      if(title)title.textContent="Codex · 沙箱与审批策略";
      const selectedModel=agent?ensureCodexModel(agent):"";
      if(note){
        if(!agent)note.textContent="尚未读取到本机 Codex 信息。";
        else if(!agent.available)note.textContent=(agent.unavailable_reason||"Codex 暂不可用")+"。以下选项仅对新建受管会话生效，请先在本机完成配置后启动。";
        else note.textContent="以下选项仅对新建受管会话生效；启动前可调整，会话运行中无法热切换。";
      }
      if(body){
        appendModeGroup(body,"沙箱权限","--sandbox",CODEX_SANDBOX.map(o=>({
          agent:"codex",group:"sandbox",value:o.value,label:o.label,desc:o.desc,cli:o.cli,risk:o.risk,
          selected:state.codexSandbox===o.value,disabled:false
        })),"Codex 沙箱权限");
        appendModeGroup(body,"审批策略","--ask-for-approval",CODEX_APPROVAL.map(o=>({
          agent:"codex",group:"approval",value:o.value,label:o.label,desc:o.desc,cli:o.cli,risk:o.risk,
          selected:state.codexApproval===o.value,disabled:false
        })),"Codex 审批策略");
        const models=(agent&&agent.models)||[];
        if(models.length){
          appendModeGroup(body,"模型","models",models.map(m=>({
            agent:"codex",group:"model",value:m.id,label:m.display_name||m.id,desc:"",cli:m.id,
            selected:selectedModel===m.id,disabled:false
          })),"Codex 模型");
        }
        body.appendChild(el("p","b-fineprint",agent&&agent.available?"启动受管会话时会使用以上选择。":"当前不可启动受管会话；完成本机配置后重试。"));
      }
      return;
    }
    if(title)title.textContent=agentDisplay(agentName)+" · 能力";
    if(note)note.textContent="尚未读取到本机 Agent 信息。";
  }

  function openModePopover(agentName,trigger){
    const pop=$("mode-popover");
    if(!pop)return;
    if(!pop.hidden&&state.activePopoverAgent===agentName){closeModePopover(true);return;}
    state.activePopoverAgent=agentName;
    state.popoverTrigger=trigger||document.querySelector('[data-mode-open="'+agentName+'"]');
    $$("[data-mode-open]").forEach(b=>b.setAttribute("aria-expanded",b.dataset.modeOpen===agentName?"true":"false"));
    renderPopover(agentName);
    pop.hidden=false;
    try{pop.focus({preventScroll:true});}catch(e){}
  }
  function closeModePopover(restoreFocus){
    const pop=$("mode-popover");
    if(!pop||pop.hidden)return;
    pop.hidden=true;
    state.activePopoverAgent=null;
    $$("[data-mode-open]").forEach(b=>b.setAttribute("aria-expanded","false"));
    if(restoreFocus&&state.popoverTrigger&&state.popoverTrigger.isConnected)state.popoverTrigger.focus();
    state.popoverTrigger=null;
  }

  function openRiskModal(group,value){
    const modal=$("risk-modal");
    if(!modal)return;
    state.pendingRisk={group:group,value:value};
    const isSandbox=group==="sandbox";
    setText("risk-title",isSandbox?"启用“完全访问”沙箱？":"启用“从不询问”审批策略？");
    setText("risk-desc",isSandbox?"完全访问会放宽新建受管会话对工作区外文件与资源的访问。":"从不询问会让新建受管会话在敏感操作前不再向你请求批准。");
    const impact=$("risk-impact");
    if(impact){
      clear(impact);
      const lines=isSandbox?[
        "影响：允许读写工作区之外的文件与资源，并执行任意命令。",
        "后果：受管会话内的 Agent 操作不再受工作区边界限制，可能改动工作区外内容。",
        "撤销性：仅对新建受管会话生效；启动前可取消或重选，会话启动后无法热切换，只能停止会话。"
      ]:[
        "影响：受管会话执行敏感操作时不再向你请求批准。",
        "后果：Agent 可能在不提示的情况下运行命令或修改文件。",
        "撤销性：仅对新建受管会话生效；启动前可取消或重选，会话启动后无法热切换，只能停止会话。"
      ];
      lines.forEach(t=>impact.appendChild(el("div","",t)));
    }
    modal.hidden=false;
    const cancel=modal.querySelector("[data-risk-cancel]");
    if(cancel)cancel.focus();
  }
  function closeRiskModal(confirmed){
    const modal=$("risk-modal");
    if(!modal||modal.hidden)return;
    modal.hidden=true;
    const pending=state.pendingRisk;
    state.pendingRisk=null;
    if(confirmed&&pending)applyCodexChoice(pending.group,pending.value);
    const pop=$("mode-popover");
    if(pop&&!pop.hidden){try{pop.focus({preventScroll:true});}catch(e){}}
    else if(state.popoverTrigger&&state.popoverTrigger.isConnected)state.popoverTrigger.focus();
  }
  function applyCodexChoice(group,value){
    if(group==="sandbox")state.codexSandbox=value;
    else if(group==="approval")state.codexApproval=value;
    else if(group==="model")state.codexModel=value;
    else return;
    renderModeChips();
    renderStartArea();
    renderAgentsView();
    const pop=$("mode-popover");
    if(pop&&!pop.hidden&&state.activePopoverAgent==="codex")renderPopover("codex");
    let label=value;
    if(group==="sandbox")label=sandboxLabel(value);
    else if(group==="approval")label=approvalLabel(value);
    else if(group==="model"){const c=findAgent("codex");label=c?modelLabelOf(c,value):value;}
    showToast("已选择"+label+"（仅对新建受管会话生效）");
  }

  function showView(name){
    const views={chat:"view-chat",sessions:"view-sessions",session:"detail",review:"view-review",agents:"view-agents",schedule:"view-schedule"};
    Object.keys(views).forEach(k=>{
      const node=$(views[k]);
      if(node)node.hidden=(k!==name);
    });
    const railMap={chat:"chat",review:"chat",sessions:"sessions",session:"sessions",schedule:"schedule",agents:"agents"};
    const rail=railMap[name];
    $$("[data-rail-target]").forEach(b=>{
      if(b.dataset.railTarget==="diagnostics")return;
      const active=b.dataset.railTarget===rail;
      b.classList.toggle("is-active",active);
      b.setAttribute("aria-pressed",active?"true":"false");
    });
    closeModePopover(false);
  }

  async function runCommand(payload,opts){
    opts=opts||{};
    const statusEl=opts.statusEl;
    const retryEl=opts.retryEl;
    const setStatus=(status,text)=>{
      if(!statusEl)return;
      statusEl.hidden=false;
      statusEl.dataset.status=status;
      statusEl.textContent=text;
    };
    const hideRetry=()=>{
      if(!retryEl)return;
      retryEl.hidden=true;
      retryEl.onclick=null;
    };
    const showRetry=()=>{
      if(!retryEl||!opts.onRetry)return;
      retryEl.hidden=false;
      retryEl.onclick=()=>{retryEl.hidden=true;opts.onRetry();};
    };
    hideRetry();
    setStatus("in_progress","正在提交，请稍候");
    let r;
    try{
      r=await fetch("/api/commands",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(payload)});
    }catch(e){
      setStatus("failure","暂时无法连接，请稍后重试");
      showRetry();
      return {ok:false};
    }
    let body=null;
    try{body=await r.json();}catch(e){body=null;}
    if(!r.ok){
      const code=(body&&body["error"])||(body&&body["reason_code"])||"";
      const msg=(body&&body["message"])||reasonText(code);
      setStatus("failure",msg);
      showRetry();
      return {ok:false,code:code};
    }
    const commandId=body&&body["command_id"];
    if(!commandId){
      setStatus("failure","提交结果未知，请刷新查看");
      showRetry();
      return {ok:false};
    }
    setStatus("in_progress","已提交，正在等待设备确认");
    for(let i=0;i<40;i++){
      await new Promise(res=>setTimeout(res,600));
      let pr;
      try{
        pr=await fetch("/api/command-result?command_id="+encodeURIComponent(commandId),{cache:"no-store"});
      }catch(e){continue;}
      if(pr.status===404){
        setStatus("failure","结果未知，请刷新查看最新状态");
        if(opts.onUnknown)opts.onUnknown();
        showRetry();
        return {ok:false,unknown:true};
      }
      if(!pr.ok)continue;
      let res=null;
      try{res=await pr.json();}catch(e){continue;}
      if(!res)continue;
      const st=res.state||res.status;
      if(st==="success"){
        setStatus("success",res.message||"设备已确认完成");
        if(opts.onSuccess)await opts.onSuccess(res);
        return {ok:true,result:res};
      }
      if(st==="failure"){
        setStatus("failure",res.message||reasonText(res["reason_code"]));
        if(opts.onFailure)opts.onFailure(res);
        showRetry();
        return {ok:false,result:res};
      }
    }
    setStatus("in_progress","仍在等待设备确认，请稍后刷新查看");
    showRetry();
    return {ok:false,pending:true};
  }

  async function startManaged(){
    if(state.startBusy)return;
    const codex=findAgent("codex");
    if(!canStartCodex(codex))return;
    state.startBusy=true;
    renderStartArea();
    const retry=state.cmdSeq++;
    const submit=async(r)=>{
      const payload={kind:"start_session",adapter:"codex",sandbox:state.codexSandbox,approval_policy:state.codexApproval,retry:r};
      if(state.codexModel)payload.model=state.codexModel;
      await runCommand(payload,{
        statusEl:$("composer-status"),retryEl:$("composer-retry"),
        onRetry:()=>{submit(r+1);},
        onSuccess:async(res)=>{
          await load();
          const sid=res&&res["session_id"];
          const match=sid?state.sessions.find(s=>s.session_id===sid):null;
          if(match)openSession(keyOf(match));
          else showView("sessions");
          showToast("受管会话已启动");
        },
        onUnknown:()=>{load();}
      });
    };
    await submit(retry);
    state.startBusy=false;
    renderStartArea();
  }

  function renderDetailFailure(body,message,retryFn){
    clear(body);
    const panel=el("section","b-panel");
    panel.appendChild(el("p","b-next-desc",message));
    const btn=el("button","btn soft","重试读取");
    btn.type="button";
    btn.addEventListener("click",retryFn);
    panel.appendChild(btn);
    body.appendChild(panel);
  }

  let sessionLoadSeq=0;
  async function openSession(key,opts){
    opts=opts||{};
    if(!key)return;
    state.currentSessionKey=key;
    showView("session");
    const body=$("session-detail-body");
    if(!body)return;
    const prevScroll=body.scrollTop;
    setText("session-kind-pill","会话详情");
    if(!opts.keepScroll){
      clear(body);
      body.appendChild(el("p","b-empty","正在加载会话详情…"));
    }
    const seq=++sessionLoadSeq;
    const expected=s=>s.detail_key===key;
    let r;
    try{
      r=await fetch("/api/session-detail?session_id="+encodeURIComponent(key),{cache:"no-store"});
    }catch(e){
      if(seq!==sessionLoadSeq)return;
      renderDetailFailure(body,"暂时无法连接，请稍后重试。",()=>openSession(key));
      return;
    }
    if(seq!==sessionLoadSeq)return;
    const cur=state.sessions.find(expected);
    if(cur&&isObserved(cur))setText("session-kind-pill","只读已有会话");
    else if(cur)setText("session-kind-pill","受管会话");
    if(r.status===404){
      renderDetailFailure(body,"未找到对应内容。",()=>{load().then(()=>openSession(key));});
      return;
    }
    if(!r.ok){
      renderDetailFailure(body,"暂时无法读取会话详情，请重试。",()=>openSession(key));
      return;
    }
    let data=null;
    try{data=await r.json();}catch(e){data=null;}
    if(seq!==sessionLoadSeq)return;
    if(!data){
      renderDetailFailure(body,"暂时无法读取会话详情，请重试。",()=>openSession(key));
      return;
    }
    const prevTop=opts.keepScroll?prevScroll:0;
    renderSessionDetail(data,key);
    body.scrollTop=prevTop;
  }

  function appendContentPanel(body,d){
    const panel=el("section","b-panel");
    panel.appendChild(panelHead("内容区域","终端、文件与变更","暂不支持"));
    const term=d.terminal||{};
    const termNote=term.note||"暂不支持实时终端流，请在本机 Agent CLI 查看";
    if(term.status!=="success"||!(term.lines&&term.lines.length)){
      panel.appendChild(el("p","b-unsupported-note","终端："+termNote));
    }else{
      const pre=el("pre","terminal");
      pre.textContent=term.lines.map(l=>l.text).join("\n");
      panel.appendChild(pre);
    }
    const filesNote=d.file_tree_status==="unsupported"?(d.file_tree_note||"暂不支持浏览文件树"):(d.file_tree_note||"暂不支持浏览文件树");
    panel.appendChild(el("p","b-unsupported-note","文件："+filesNote));
    const diff=d.diff_preview||{};
    if(diff.status==="success"&&diff.hunks&&diff.hunks.length){
      diff.hunks.forEach(h=>panel.appendChild(el("p","b-unsupported-note",(h.path||"变更")+" · "+(h.summary||""))));
    }else{
      let diffNote="暂不支持预览变更，请在本机 Agent CLI 查看";
      if(diff.status==="success"&&(!diff.hunks||!diff.hunks.length))diffNote="暂无变更预览";
      panel.appendChild(el("p","b-unsupported-note","变更："+diffNote));
    }
    body.appendChild(panel);
  }

  function renderSessionDetail(d,key){
    const body=$("session-detail-body");
    if(!body)return;
    clear(body);
    const s=d.session||{};
    const observed=!!(s.is_observed||s.read_only||d.observed_session||s.state==="observed");
    setText("session-kind-pill",observed?"只读已有会话":"受管会话");
    const meta=d.observed_session||null;
    const title=observed?((meta&&meta.title)||s.title||"已有会话"):(agentDisplay(s.adapter)+(s.model_label?" · "+s.model_label:" · 受管会话"));
    const modelLabel=observed?((meta&&meta.model)||s.model_label||""):(s.model_label||"");
    const updatedAt=observed?((meta&&meta.updated_at)||s.updated_at||""):(s.updated_at||"");
    const eventCount=observed?((meta&&typeof meta.event_count==="number")?meta.event_count:(s.event_count||0)):(0);
    const summary=observed?((meta&&meta.summary)||s.summary||""):"";

    const hero=el("div","b-detail-hero");
    const titleWrap=el("div","b-detail-title b-session-title");
    titleWrap.appendChild(agentMark(s.adapter));
    const tw=el("div");
    tw.appendChild(el("span","b-kicker",(observed?"只读观察 · ":"受管会话 · ")+agentDisplay(s.adapter)));
    tw.appendChild(el("h2","",title));
    const subParts=[];
    const cleanSummary=(summary||"").trim();
    const cleanTitle=(title||"").trim();
    if(observed&&cleanSummary&&cleanSummary!==cleanTitle)subParts.push(cleanSummary);
    if(modelLabel)subParts.push("模型 "+modelLabel);
    subParts.push("最近更新 "+(updatedAt?fmtTime(updatedAt):"—"));
    if(observed)subParts.push(eventCount+" 条事件");
    tw.appendChild(el("p","",subParts.join(" · ")));
    titleWrap.appendChild(tw);
    hero.appendChild(titleWrap);
    const metaState=observed?{label:"只读",tone:"muted",ic:"lock"}:managedStateMeta(s.state);
    hero.appendChild(makePill(metaState.tone,metaState.ic,metaState.label));
    body.appendChild(hero);

    if(d.detail_status==="failure"||d.detail_status==="offline"){
      const panel=el("section","b-panel");
      panel.appendChild(panelHead("读取状态","暂时无法读取","连接中断"));
      panel.appendChild(el("p","b-next-desc",d.detail_note||"读取会话详情失败，请重试"));
      const na=d.next_action||{};
      const btn=el("button","btn soft",na.label||"重试读取");
      btn.type="button";
      btn.addEventListener("click",()=>openSession(key));
      panel.appendChild(btn);
      if(d.diagnostics&&d.diagnostics.reason_note)panel.appendChild(el("p","b-next-note",d.diagnostics.reason_note));
      body.appendChild(panel);
      return;
    }

    if(observed){
      if(d.diagnostics&&d.diagnostics.reason_note)body.appendChild(el("p","b-unsupported-note","说明："+d.diagnostics.reason_note));
      const grid=el("div","b-detail-grid");
      const info=el("section","b-panel");
      info.appendChild(panelHead("会话信息",agentDisplay(s.adapter),"只读观察"));
      appendMeta(info,[
        ["Agent",agentDisplay(s.adapter)],
        ["模型标签",modelLabel||"未提供"],
        ["状态","只读观察"],
        ["来源","本机已有会话"],
        ["最近更新",updatedAt?fmtTime(updatedAt):"—"],
        ["事件数",String(eventCount)]
      ]);
      grid.appendChild(info);

      const ro=el("section","b-panel");
      ro.appendChild(panelHead("下一步","只读观察","只读"));
      const note=el("div","b-readonly-note");
      note.appendChild(icon("lock"));
      note.appendChild(el("span","","这是已有会话，只能查看。只读观察不提供暂停、恢复、发送指令、审批或停止。"));
      ro.appendChild(note);
      const notes=(s.capability_notes||[]).filter(n=>n&&n!=="这是已有会话，只能查看");
      notes.forEach(n=>ro.appendChild(el("p","b-unsupported-note",n)));
      const restore=!!(s.restore_supported||(meta&&meta.restore_supported));
      const box=el("div","b-import-box");
      const copy=el("div","b-import-copy");
      copy.appendChild(el("span","","导入为受管会话"));
      copy.appendChild(el("strong","",restore?"导入后会创建受管会话，原会话保持只读。":"当前不支持导入此会话。"));
      box.appendChild(copy);
      const importBtn=el("button","btn soft","导入为受管会话");
      importBtn.type="button";
      importBtn.disabled=!restore;
      box.appendChild(importBtn);
      ro.appendChild(box);
      const statusEl=el("p","b-command-status");
      statusEl.hidden=true;
      ro.appendChild(statusEl);
      const retryEl=el("button","btn soft","重试");
      retryEl.type="button";
      retryEl.hidden=true;
      ro.appendChild(retryEl);
      importBtn.addEventListener("click",async()=>{
        if(!restore)return;
        importBtn.disabled=true;
        const r=state.cmdSeq++;
        const run=async(retry)=>{
          await runCommand({kind:"import_session",adapter:s.adapter,session_id:key,retry:retry},{
            statusEl:statusEl,retryEl:retryEl,
            onRetry:()=>{run(retry+1);},
            onSuccess:async()=>{
              await load();
              showView("sessions");
              showToast("已导入为受管会话");
            },
            onUnknown:()=>{load();}
          });
        };
        await run(r);
        if(importBtn.isConnected)importBtn.disabled=!restore;
      });
      grid.appendChild(ro);
      body.appendChild(grid);

      const eventsPanel=el("section","b-panel");
      const events=d.observed_events||[];
      eventsPanel.appendChild(panelHead("事件时间线","会话动态",events.length+" 条"));
      if(!events.length){
        eventsPanel.appendChild(el("p","b-empty","暂无事件记录。"));
      }else{
        const list=el("ol","b-activity");
        events.forEach(ev=>{
          const li=el("li");
          const timeText=ev.occurred_at?fmtClock(ev.occurred_at):(ev.seq?String(ev.seq):"—");
          li.appendChild(el("time","",timeText));
          const bodyWrap=el("div","b-event-body");
          bodyWrap.appendChild(el("strong","",eventKindLabel(ev)));
          const text=ev.text||"";
          if(text)bodyWrap.appendChild(el("p","",text));
          const tags=el("div","b-event-tags");
          const rl=roleLabel(ev.role);
          if(rl)tags.appendChild(el("span","tag","角色 "+rl));
          if(ev.tool_name)tags.appendChild(el("span","tag","工具 "+ev.tool_name));
          const as=approvalStatusLabel(ev.approval_status);
          if(as)tags.appendChild(el("span","tag","审批 "+as));
          if(tags.childNodes.length)bodyWrap.appendChild(tags);
          li.appendChild(bodyWrap);
          list.appendChild(li);
        });
        eventsPanel.appendChild(list);
      }
      body.appendChild(eventsPanel);
      appendContentPanel(body,d);
      return;
    }

    const controls=d.capabilities||[];
    const stateName=s.state||"";
    const stMeta=managedStateMeta(stateName);
    const grid=el("div","b-detail-grid");
    const info=el("section","b-panel");
    info.appendChild(panelHead("会话信息",agentDisplay(s.adapter),"受管会话"));
    appendMeta(info,[
      ["Agent",agentDisplay(s.adapter)],
      ["模型标签",modelLabel||"沿用 CLI 默认"],
      ["状态",stMeta.label],
      ["来源","受管会话"],
      ["最近更新",updatedAt?fmtTime(updatedAt):"—"]
    ]);
    grid.appendChild(info);

    const ctrl=el("section","b-panel");
    ctrl.appendChild(panelHead("下一步","可执行操作",stMeta.label));
    const statusEl=el("p","b-command-status");
    statusEl.hidden=true;
    const retryEl=el("button","btn soft","重试");
    retryEl.type="button";
    retryEl.hidden=true;
    const nextSeq=()=>state.cmdSeq++;
    const canSend=controls.includes("send_prompt")&&(stateName==="running"||stateName==="waiting_input");
    const canPause=controls.includes("pause")&&(stateName==="running"||stateName==="waiting_input"||stateName==="waiting_approval");
    const canResume=controls.includes("resume")&&(stateName==="paused"||stateName==="exited"||stateName==="failed");
    const canStop=controls.includes("stop")&&stateName!=="exited"&&stateName!=="failed";
    const canInterrupt=controls.includes("interrupt")&&(stateName==="running"||stateName==="waiting_approval");
    const actions=el("div","b-session-actions");
    const refreshAfter=async()=>{await load();await openSession(key,{keepScroll:true});};
    const sendControl=(kind,label)=>{
      const r=nextSeq();
      const run=async(retry)=>{
        await runCommand({kind:kind,session_id:key,retry:retry},{
          statusEl:statusEl,retryEl:retryEl,
          onRetry:()=>{run(retry+1);},
          onSuccess:refreshAfter,
          onUnknown:()=>{load();}
        });
      };
      return run(r);
    };
    if(controls.length===0){
      ctrl.appendChild(el("p","b-unsupported-note","当前会话没有可用操作。"));
    }
    if(controls.includes("send_prompt")){
      if(canSend){
        const form=el("form","b-prompt-form");
        const ta=el("textarea");
        ta.rows=3;
        ta.placeholder="输入要发送给会话的指令";
        ta.setAttribute("aria-label","发送指令");
        form.appendChild(ta);
        const send=el("button","btn primary","发送指令");
        send.type="submit";
        form.appendChild(send);
        form.addEventListener("submit",async(e)=>{
          e.preventDefault();
          const text=ta.value.trim();
          if(!text)return;
          send.disabled=true;
          const r=nextSeq();
          const run=async(retry)=>{
            const res=await runCommand({kind:"send_prompt",session_id:key,text:text,retry:retry},{
              statusEl:statusEl,retryEl:retryEl,
              onRetry:()=>{run(retry+1);},
              onSuccess:async()=>{ta.value="";await refreshAfter();},
              onUnknown:()=>{load();}
            });
            if(res&&res.ok)ta.value="";
          };
          await run(r);
          if(send.isConnected)send.disabled=false;
        });
        ctrl.appendChild(form);
      }else{
        ctrl.appendChild(el("p","b-unsupported-note","当前状态暂不能发送指令。"));
      }
    }
    const addAction=(kind,label)=>{
      const b=el("button","btn soft",label);
      b.type="button";
      b.addEventListener("click",async()=>{
        b.disabled=true;
        await sendControl(kind,label);
        if(b.isConnected)b.disabled=false;
      });
      actions.appendChild(b);
    };
    if(canPause)addAction("pause","暂停");
    if(canResume)addAction("resume","恢复");
    if(canInterrupt)addAction("interrupt","中断");
    if(canStop)addAction("stop","停止会话");
    if(actions.childNodes.length)ctrl.appendChild(actions);
    if(controls.length>0&&!actions.childNodes.length&&!canSend){
      ctrl.appendChild(el("p","b-unsupported-note","当前状态下暂无可执行操作。"));
    }
    const notes=(s.capability_notes||[]).filter(n=>n&&n!=="当前会话没有可用操作");
    notes.forEach(n=>ctrl.appendChild(el("p","b-unsupported-note",n)));
    ctrl.appendChild(statusEl);
    ctrl.appendChild(retryEl);
    grid.appendChild(ctrl);
    body.appendChild(grid);

    const apPanel=el("section","b-panel");
    const approvals=d.approvals||[];
    apPanel.appendChild(panelHead("待处理审批","需要你确认的操作",approvals.length?approvals.length+" 个":"暂无"));
    if(!approvals.length){
      apPanel.appendChild(el("p","b-empty","暂无待处理审批。"));
    }else{
      approvals.forEach(ap=>{
        const card=el("div","b-approval-card");
        const top=el("div","b-approval-top");
        top.appendChild(el("strong","",ap.action_summary||"待处理操作"));
        const st=ap.status==="pending"?["warn","等待审批","alert"]:(ap.status==="approved"?["ok","已批准","check"]:(ap.status==="denied"?["muted","已拒绝","pause"]:["muted",ap.status||"状态未知","info"]));
        top.appendChild(makePill(st[0],st[2],st[1]));
        card.appendChild(top);
        if(ap.expires_at)card.appendChild(el("small","","过期时间 "+fmtTime(ap.expires_at)));
        if(controls.includes("resolve_approval")){
          const row=el("div","b-approval-actions");
          const allowed=(ap.allowed&&ap.allowed.length)?ap.allowed:["approve","deny"];
          const decisionAllowed=(d)=>allowed.includes(d)||(d==="reject"&&allowed.includes("deny"));
          const submitApproval=(kind,btnList)=>{
            const r=nextSeq();
            const run=async(retry)=>{
              await runCommand({kind:kind,session_id:key,approval_id:ap.approval_id,retry:retry},{
                statusEl:statusEl,retryEl:retryEl,
                onRetry:()=>{run(retry+1);},
                onSuccess:refreshAfter,
                onUnknown:()=>{load();}
              });
              if(btnList.forEach){btnList.forEach(b=>{if(b.isConnected)b.disabled=false;});}
            };
            btnList.forEach(b=>{b.disabled=true;});
            return run(r);
          };
          const btns=[];
          ["approve","reject"].forEach(decision=>{
            if(!decisionAllowed(decision))return;
            const b=el("button",decision==="approve"?"btn primary":"btn soft",decision==="approve"?"批准":"拒绝");
            b.type="button";
            b.addEventListener("click",()=>submitApproval(decision,btns));
            btns.push(b);
            row.appendChild(b);
          });
          if(btns.length)card.appendChild(row);
        }else{
          card.appendChild(el("p","b-unsupported-note","当前会话不支持在此审批。"));
        }
        apPanel.appendChild(card);
      });
    }
    body.appendChild(apPanel);
    appendContentPanel(body,d);
  }

  function hideReviewError(){const n=$("review-error");if(n){n.hidden=true;n.textContent="";}}
  function showReviewError(text){const n=$("review-error");if(n){n.hidden=false;n.textContent=text;}}

  let reviewLoadSeq=0;
  async function loadGoalReview(key){
    const k=(key===undefined||key===null)?"":String(key);
    state.currentReviewKey=k;
    const seq=++reviewLoadSeq;
    try{
      const url=k?"/api/goal-review?key="+encodeURIComponent(k):"/api/goal-review";
      const r=await fetch(url,{cache:"no-store"});
      if(seq!==reviewLoadSeq)return;
      if(r.status===404){
        state.currentReviewKey="";
        showReviewError("未找到对应内容。");
        return;
      }
      if(!r.ok){showReviewError("暂时无法读取工单，请稍后重试。");return;}
      const v=await r.json();
      if(seq!==reviewLoadSeq)return;
      hideReviewError();
      renderGoalReview(v);
    }catch(e){
      if(seq!==reviewLoadSeq)return;
      showReviewError("暂时无法连接，请稍后重试。");
    }
  }

  function nextDescFor(kind){
    switch(kind){
      case KIND_NEW: return "输入一句话目标，创建一个新目标。";
      case "review_accept": return "证据已收集，确认后验收当前交付。";
      case "result": return "交付已完成，可查看交付结果与证据。";
      case "refresh": return "读取最新进展与状态。";
      case "retry": return "重新读取工单信息。";
      default: return "按当前状态继续。";
    }
  }

  function renderGoalReview(v){
    state.reviewView=v||{};
    setText("goal-concept",v.concept||"");
    setText("goal-goal",v.goal||"暂无工单");
    setText("goal-progress",v.progress||"尚无工单");
    setText("goal-risk",v.risk||"暂无已知风险");
    const status=v.status||"empty";
    let statusLabelText=statusLabels[status]||"暂无内容";
    if(status==="offline")statusLabelText="连接中断";
    else if(status==="empty")statusLabelText="暂无内容";
    else if(v.progress)statusLabelText=v.progress;
    setPill($("review-status-pill"),status,statusLabelText,v.status_icon);

    const milestones=v.milestones||[];
    let done=0;
    milestones.forEach(m=>{if(m.state_icon==="check"||m.state_label==="已完成")done++;});
    const total=milestones.length;
    setText("review-milestone-stat",total>0?done+"/"+total:"—");
    setText("review-step-tag",total>0?(done+"/"+total+" 已完成"):"暂无里程碑");
    const bar=$("review-detail-bar");
    if(bar)bar.style.width=(total>0?Math.round(done/total*100):0)+"%";

    const stage=$("review-milestones");
    if(stage){
      clear(stage);
      if(!milestones.length){
        stage.appendChild(el("li","", "暂无里程碑。"));
      }else{
        milestones.forEach(m=>{
          const isDone=m.state_icon==="check"||m.state_label==="已完成";
          const li=el("li",isDone?"is-done":"");
          const dot=el("span","b-stage-dot");
          dot.appendChild(icon(isDone?"check":iconName(m.state_icon,"clock")));
          li.appendChild(dot);
          const copy=el("div");
          copy.appendChild(el("strong","",m.text||"里程碑"));
          li.appendChild(copy);
          li.appendChild(makePill(isDone?"ok":"warn",iconName(m.state_icon,isDone?"check":"clock"),m.state_label||"待开始"));
          stage.appendChild(li);
        });
      }
    }

    const steps=$("goal-steps");
    if(steps){
      clear(steps);
      (v.steps||[]).forEach(s=>{
        const li=el("li","",(s.done?"✓ ":"○ ")+(s.label||""));
        li.dataset.done=s.done?"true":"false";
        steps.appendChild(li);
      });
    }

    const evBox=$("goal-evidence");
    if(evBox){
      clear(evBox);
      const ev=v.evidence||null;
      const groups=[
        ["提交",ev&&ev.commits],
        ["变更",ev&&ev.diffs],
        ["测试",ev&&ev.tests],
        ["风险",ev&&ev.risks],
        ["遗留",ev&&ev.open]
      ];
      groups.forEach(g=>{
        const sec=el("div","b-evidence-group");
        sec.appendChild(el("h4","",g[0]));
        const rows=g[1]||[];
        if(!rows.length){
          sec.appendChild(el("small","","暂无记录"));
        }else{
          rows.forEach(row=>{
            const line=el("div","b-evidence-row");
            line.appendChild(el("span","",row.label||g[0]));
            line.appendChild(el("small","",row.source||""));
            const tone=(row.result==="通过"||row.result==="成功")?"ev-ok":((row.result==="失败"||row.result==="需关注")?"ev-warn":"ev-wait");
            line.appendChild(el("b",tone,row.result||""));
            sec.appendChild(line);
          });
        }
        evBox.appendChild(sec);
      });
    }
    const evStatus=v.evidence_status||"empty";
    const evTag=$("review-evidence-state");
    if(evTag)evTag.textContent=evStatus==="success"?"已收集":(evStatus==="empty"?"暂无":(evStatus==="offline"?"读取中断":(evStatus==="failure"?"读取失败":(statusLabels[evStatus]||"暂无"))));
    setText("review-evidence-note",v.evidence_note||"");

    const delivery=v.delivery||{state:"none",state_label:"尚未开始",state_icon:"inbox",note:"尚未提交交付；测试通过并收集证据后进入等待验收。"};
    const dState=delivery.state||"none";
    const dTone=dState==="accepted"?"ok":(dState==="candidate"?"warn":(dState==="rejected"?"bad":"muted"));
    const dpill=$("review-delivery-pill");
    if(dpill){
      dpill.className="status-pill "+dTone;
      clear(dpill);
      dpill.appendChild(icon(iconName(delivery.state_icon,"info")));
      dpill.appendChild(document.createTextNode(" "+(delivery.state_label||"尚未开始")));
    }
    setText("review-delivery-note",delivery.note||"尚未提交交付；测试通过并收集证据后进入等待验收。");

    const apBox=$("review-approvals");
    if(apBox){
      clear(apBox);
      const approvals=v.approvals||[];
      if(!approvals.length){
        apBox.appendChild(el("p","b-empty","暂无待处理审批。"));
      }else{
        approvals.forEach(ap=>{
          const card=el("div","b-approval-card");
          const top=el("div","b-approval-top");
          top.appendChild(el("strong","",ap.action_summary||"待处理操作"));
          const pending=ap.status==="pending";
          top.appendChild(makePill(pending?"warn":"muted",pending?"alert":"check",approvalStatusLabel(ap.status)||"待处理"));
          card.appendChild(top);
          if(ap.expires_at)card.appendChild(el("small","","过期时间 "+fmtTime(ap.expires_at)));
          const row=el("div","b-approval-actions");
          const allowed=(ap.allowed&&ap.allowed.length)?ap.allowed:["approve","deny"];
          const decisionAllowed=(d)=>allowed.includes(d)||(d==="reject"&&allowed.includes("deny"));
          const btns=[];
          ["approve","reject"].forEach(decision=>{
            if(!decisionAllowed(decision))return;
            const b=el("button",decision==="approve"?"btn primary":"btn soft",decision==="approve"?"批准":"拒绝");
            b.type="button";
            b.addEventListener("click",async()=>{
              btns.forEach(x=>{x.disabled=true;});
              const r=state.cmdSeq++;
              const run=async(retry)=>{
                await runCommand({kind:decision,approval_id:ap.approval_id,retry:retry},{
                  statusEl:$("review-command-status"),retryEl:$("review-command-retry"),
                  onRetry:()=>{run(retry+1);},
                  onSuccess:async()=>{await load();await loadGoalReview(state.currentReviewKey||"");},
                  onUnknown:()=>{load();}
                });
                btns.forEach(x=>{if(x.isConnected)x.disabled=false;});
              };
              await run(r);
            });
            btns.push(b);
            row.appendChild(b);
          });
          if(btns.length)card.appendChild(row);
          apBox.appendChild(card);
        });
      }
    }
    const apStatus=v.approval_status||"empty";
    const apTag=$("review-approval-state");
    if(apTag)apTag.textContent=apStatus==="success"?"待处理":(apStatus==="empty"?"暂无":(apStatus==="offline"?"读取中断":(apStatus==="failure"?"读取失败":(statusLabels[apStatus]||"暂无"))));
    setText("review-approval-note",v.approval_note||"");

    const next=v.next_action||{id:"",kind:"",label:"暂无可用操作",enabled:false};
    const kind=next.kind||"";
    setText("review-next-title",next.label||"暂无可用操作");
    setText("review-next-desc",nextDescFor(kind));
    const newWrap=$("goal-new-wrap");
    if(newWrap)newWrap.hidden=kind!==KIND_NEW;
    const nextBtn=$("goal-next");
    if(nextBtn){
      nextBtn.textContent=next.label||"暂无可用操作";
      nextBtn.disabled=!(next.enabled);
      nextBtn.dataset.kind=kind;
    }
    const retryBtn=$("review-retry");
    if(retryBtn)retryBtn.hidden=!(status==="offline"||kind==="retry");
    let nextNote="";
    if(kind===KIND_NEW)nextNote="创建后可在这里查看目标、进展与验收结果。";
    else if(kind==="review_accept")nextNote="验收会提交由你确认的决定；证据缺失时不会提交。";
    else if(kind==="retry")nextNote=v.diagnostic||"重新读取当前工单。";
    setText("review-next-note",nextNote);
    if(status==="offline"&&v.diagnostic)showReviewError(v.diagnostic);

    const catBox=$("review-catalog");
    if(catBox){
      clear(catBox);
      const entries=v.catalog||[];
      setText("review-count",entries.length+" 个");
      setText("review-progress",v.progress||"暂无工单");
      setText("review-milestones-count",total>0?done+"/"+total+" 里程碑":"暂无里程碑");
      if(!entries.length){
        catBox.appendChild(el("p","b-empty",status==="offline"?"暂时无法读取工单目录。":"暂无工单。在对话中创建目标后会显示在这里。"));
      }else{
        entries.forEach(e=>{
          const item=el("button","b-review-item"+(e.current?" is-current":""));
          item.type="button";
          item.dataset.reviewKey=e.key||"";
          const top=el("div","b-review-item-top");
          top.appendChild(el("strong","",e.title||e.goal||"工单"));
          const tone=statusTones[e.state_status]||"muted";
          top.appendChild(makePill(tone,iconName(e.state_icon,"info"),e.state_label||"状态未知"));
          item.appendChild(top);
          const meta=el("div","b-review-item-meta");
          const bar=el("div","progress");
          const fill=el("span");
          const totalE=e.milestone_total||0;
          fill.style.width=(totalE>0?Math.round((e.milestone_done||0)/totalE*100):0)+"%";
          bar.appendChild(fill);
          meta.appendChild(bar);
          meta.appendChild(el("span","",(e.milestone_done||0)+"/"+(e.milestone_total||0)));
          item.appendChild(meta);
          if(e.next_hint)item.appendChild(el("small","b-fineprint",e.next_hint));
          item.addEventListener("click",()=>{
            showView("review");
            loadGoalReview(e.key||"");
          });
          catBox.appendChild(item);
        });
      }
    }else{
      setText("review-count","0 个");
    }
  }

  let goalNextBusy=false;
  async function goalNextAction(){
    const nextBtn=$("goal-next");
    const kind=nextBtn&&nextBtn.dataset.kind;
    if(!kind||kind==="wait")return;
    if(goalNextBusy)return;
    if(kind==="retry"){await loadGoalReview(state.currentReviewKey||"");return;}
    if(kind==="refresh"||kind==="result"){await loadGoalReview(state.currentReviewKey||"");return;}
    let payload={action:kind};
    if(kind.indexOf("new")===0){
      const input=$("goal-new-input");
      const goal=(input&&input.value)||"";
      if(!goal||!goal.trim()){showReviewError("请输入目标描述后再提交。");return;}
      payload.goal=goal.trim();
    }
    if(kind==="review_accept"&&state.currentReviewKey)payload.key=state.currentReviewKey;
    goalNextBusy=true;
    hideReviewError();
    nextBtn.disabled=true;
    const statusEl=$("review-command-status");
    if(statusEl){statusEl.hidden=false;statusEl.dataset.status="in_progress";statusEl.textContent="正在提交";}
    try{
      const r=await fetch("/api/goal-review",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(payload)});
      let data=null;
      try{data=await r.json();}catch(e){data=null;}
      if(!r.ok){
        showReviewError(reasonText(data&&data["error"]));
        if(statusEl)statusEl.hidden=true;
        return;
      }
      if(statusEl){statusEl.dataset.status="success";statusEl.textContent=(data&&data.status==="submitted")?"已提交":"已刷新";}
      if(kind.indexOf("new")===0){
        const input=$("goal-new-input");
        if(input)input.value="";
        state.currentReviewKey="";
        await load();
        await loadGoalReview("");
      }else{
        await loadGoalReview(state.currentReviewKey||"");
      }
    }catch(e){
      showReviewError("暂时无法连接，请稍后重试。");
      if(statusEl)statusEl.hidden=true;
    }finally{
      goalNextBusy=false;
      if(state.reviewView)renderGoalReview(state.reviewView);
    }
  }

  let addView=null;
  let addBusy=false;
  function planItems(p){
    return [
      ["安装版本",(p.artifact_name||"未知")+" "+(p.artifact_version||"")],
      ["安装包校验值",p.artifact_sha256||"—"],
      ["适用平台",(p.artifact_platform||"—")+" / "+(p.artifact_arch||"—")],
      ["签名核验",p.signature_state||"—"],
      ["已有版本",p.existing_daemon_version||"无"],
      ["运行用户",p.run_user||"—"],
      ["系统级服务",p.sudo_required?"需要单独确认":"不需要"],
      ["服务方式",p.service_mode||"—"],
      ["磁盘检查",p.disk_ok?"通过":"不足"],
      ["将写入",(p.writes||[]).join("、")||"—"],
      ["服务变更",(p.service_changes||[]).join("、")||"—"],
      ["回滚方式",p.rollback||"—"],
      ["卸载方式",p.uninstall||"—"]
    ];
  }
  function renderAdd(v){
    addView=v;
    const progress=$("add-progress");
    const statusKey=v.status&&v.status.status?v.status.status:"empty";
    setPill(progress,statusKey,((v.status&&v.status.label)?v.status.label+" · ":"")+(v.progress||""),v.status&&v.status.icon);
    if(progress&&v.alias_list_error)setPill(progress,"offline","无法读取本机配置，可手工输入机器地址。","alert");
    setText("add-risk",v.risk||"");
    const select=$("add-alias");
    if(select){
      const current=select.value;
      clear(select);
      const manualOpt=document.createElement("option");
      manualOpt.value="";
      manualOpt.textContent="手动输入";
      select.appendChild(manualOpt);
      (v.machines||[]).forEach(m=>{
        const o=document.createElement("option");
        o.value=m;
        o.textContent=m;
        select.appendChild(o);
      });
      if(current)select.value=current;
    }
    const plan=$("add-plan");
    if(plan){
      if(v.plan){
        plan.hidden=false;
        const list=$("add-plan-list");
        clear(list);
        planItems(v.plan).forEach(pair=>{
          const li=document.createElement("li");
          li.textContent=pair[0]+"："+pair[1];
          list.appendChild(li);
        });
      }else{plan.hidden=true;}
    }
    const err=$("add-error");
    if(err){
      if(v.error){
        err.hidden=false;
        clear(err);
        const h=document.createElement("h3");
        h.textContent=v.error.title||"操作没有完成";
        err.appendChild(h);
        const p=document.createElement("p");
        p.textContent=(v.error.what_happened||"")+" "+(v.error.kept||"");
        err.appendChild(p);
      }else{err.hidden=true;clear(err);}
    }
    const next=$("add-next");
    if(next){
      const action=v.next_action||{label:"下一步",enabled:false,kind:""};
      next.textContent=action.label||"下一步";
      next.disabled=!action.enabled||addBusy;
      next.dataset.kind=action.kind||"";
    }
    const target=$("add-target");
    if(target)target.hidden=(v.step==="confirm_plan"||v.step==="done");
  }
  async function loadAdd(){
    try{
      const r=await fetch("/api/add-machine",{cache:"no-store"});
      if(!r.ok)throw new Error(String(r.status));
      renderAdd(await r.json());
    }catch(e){
      renderAdd({step:"choose_target",machines:[],manual_input:true,status:{status:"offline",label:"连接中断"},progress:"暂时无法读取添加机器入口",risk:"没有写入任何机器",next_action:{label:"重试",kind:"retry",enabled:true}});
    }
  }
  async function postAdd(path,payload){
    addBusy=true;
    const next=$("add-next");
    if(next)next.disabled=true;
    try{
      const r=await fetch(path,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(payload)});
      const data=await r.json();
      addBusy=false;
      renderAdd(data);
      if(data.step==="confirm_plan"||Boolean(data["error"]))loadAddDiagnostics();
    }catch(e){
      addBusy=false;
      renderAdd({step:"choose_target",machines:[],manual_input:true,status:{status:"failure",label:"未完成"},progress:"操作没有完成",risk:"已保留原有机器",next_action:{label:"重试",kind:"retry",enabled:true}});
    }
  }
  function addNext(){
    if(!addView||addBusy)return;
    const action=addView.next_action||{};
    if(action.kind==="confirm_plan"){
      postAdd("/api/add-machine/confirm",{plan_digest:(addView.plan||{}).plan_digest||""});
      return;
    }
    if(action.kind==="choose_target"||action.kind==="retry"){
      const alias=$("add-alias")?$("add-alias").value:"";
      const manual=$("add-manual")?$("add-manual").value.trim():"";
      if(alias){postAdd("/api/add-machine/target",{alias:alias});}
      else if(manual){postAdd("/api/add-machine/target",{target:manual});}
      else{
        const err=$("add-error");
        if(err){
          err.hidden=false;
          clear(err);
          const p=document.createElement("p");
          p.textContent="请选择一台机器，或输入机器地址。";
          err.appendChild(p);
        }
      }
      return;
    }
    if(action.kind==="view_diagnostics"){$("diagnostics").open=true;loadAddDiagnostics();return;}
    if(action.kind==="open_terminal"){setText("add-progress","请在本机终端按系统提示处理，然后重试。");return;}
    if(action.kind==="adopt_existing"){setText("add-progress","将采用已有机器继续。");return;}
    if(action.kind==="retry_health"){postAdd("/api/add-machine/confirm",{plan_digest:(addView.plan||{}).plan_digest||""});return;}
  }
  function connectionStatusText(state){
    switch(state){
      case "COMPLETED": return "连接状态正常";
      case "FAILED": case "CANCELLED": case "HOST_KEY_CHANGED": case "CONFLICT": return "连接状态异常";
      case "": return "";
      default: return "连接处理中";
    }
  }
  function connectionPathText(kind){
    switch(kind){
      case "direct_lan": case "lan": return "局域网直连";
      case "tailscale": return "Tailscale 直连";
      case "relay": return "中继连接";
      case "": return "";
      default: return "已连接";
    }
  }
  async function loadAddDiagnostics(){
    try{
      const r=await fetch("/api/add-machine/diagnostics",{cache:"no-store"});
      if(!r.ok)return;
      const d=await r.json();
      const parts=[connectionPathText(d.connection_path),connectionStatusText(d.protocol_status),d.reason_note,d.key_fingerprint].filter(Boolean);
      const wrap=$("add-diag-wrap");
      if(wrap)wrap.hidden=false;
      setText("add-diag",parts.join(" · ")||"暂无诊断信息");
    }catch(e){}
  }

  $$("[data-rail-target]").forEach(btn=>{
    btn.addEventListener("click",()=>{
      const t=btn.dataset.railTarget;
      if(t==="diagnostics"){
        const d=$("diagnostics");
        if(d){d.open=true;renderDiagnostics();loadAddDiagnostics();d.scrollIntoView({block:"nearest"});}
        return;
      }
      if(t==="agents"){showView("agents");loadAdd();return;}
      if(t==="sessions"){showView("sessions");return;}
      if(t==="schedule"){showView("schedule");return;}
      showView("chat");
      const thread=$("thread");
      if(thread)thread.scrollTo({top:0});
      const input=$("superbot-goal");
      if(input)input.focus();
    });
  });
  $$("[data-back-chat]").forEach(btn=>btn.addEventListener("click",()=>showView("chat")));
  $$("[data-open-review]").forEach(btn=>btn.addEventListener("click",()=>{
    showView("review");
    loadGoalReview(state.currentReviewKey||"");
  }));
  $$("[data-open-agents]").forEach(btn=>btn.addEventListener("click",()=>{showView("agents");loadAdd();}));
  $$("[data-open-modes]").forEach(btn=>btn.addEventListener("click",()=>openModePopover(btn.dataset.openModes,btn)));
  $$("[data-mode-open]").forEach(btn=>btn.addEventListener("click",(event)=>{
    event.stopPropagation();
    openModePopover(btn.dataset.modeOpen,btn);
  }));
  $$("[data-mode-close]").forEach(btn=>btn.addEventListener("click",()=>closeModePopover(true)));
  $$("#risk-modal [data-risk-cancel]").forEach(btn=>btn.addEventListener("click",()=>closeRiskModal(false)));
  $$("#risk-modal [data-risk-confirm]").forEach(btn=>btn.addEventListener("click",()=>closeRiskModal(true)));
  const riskModal=$("risk-modal");
  if(riskModal)riskModal.addEventListener("click",(event)=>{if(event.target===riskModal)closeRiskModal(false);});
  document.addEventListener("keydown",(event)=>{
    if(event.key!=="Escape")return;
    if(riskModal&&!riskModal.hidden){event.preventDefault();closeRiskModal(false);return;}
    const pop=$("mode-popover");
    if(pop&&!pop.hidden){event.preventDefault();closeModePopover(true);}
  });
  document.addEventListener("click",(event)=>{
    if(riskModal&&!riskModal.hidden)return;
    const pop=$("mode-popover");
    if(!pop||pop.hidden)return;
    if(event.target.closest("#mode-popover")||event.target.closest("[data-mode-open]")||event.target.closest("[data-open-modes]"))return;
    closeModePopover(false);
  });
  document.addEventListener("click",(event)=>{
    const opt=event.target.closest(".b-mode-option");
    if(!opt||opt.disabled)return;
    const agentName=opt.dataset.modeAgent;
    const group=opt.dataset.modeGroup;
    const value=opt.dataset.modeValue;
    if(agentName!=="codex")return;
    if(opt.dataset.modeRisk==="1"){openRiskModal(group,value);return;}
    applyCodexChoice(group,value);
  });
  $$("[data-session-filter]").forEach(btn=>btn.addEventListener("click",()=>{
    state.filter=btn.dataset.sessionFilter||"all";
    renderSessionLists();
  }));
  $("import-view").addEventListener("click",()=>showView("sessions"));
  $("refresh-btn").addEventListener("click",()=>{
    load();
    loadGoalReview(state.currentReviewKey||"");
    if(state.currentSessionKey&&!$("detail").hidden)openSession(state.currentSessionKey,{keepScroll:true});
  });
  $("next").addEventListener("click",()=>{
    const kind=$("next").dataset.kind;
    if(kind==="open_session"){showView("sessions");return;}
    if(kind==="configure_native_agent"){showView("agents");loadAdd();return;}
    load();
  });
  $("start-managed").addEventListener("click",startManaged);
  $("review-retry").addEventListener("click",()=>loadGoalReview(state.currentReviewKey||""));
  $("goal-next").addEventListener("click",goalNextAction);
  $("add-next").addEventListener("click",addNext);
  $("diagnostics").addEventListener("toggle",()=>{
    if($("diagnostics").open){renderDiagnostics();loadAddDiagnostics();}
  });

  load();
  loadGoalReview("");
  loadAdd();
  // ---- SuperBot goal intake -------------------------------------------
  const superbotGlyphs={
    sparkles:"✦","check-circle":"✓",rocket:"▲","play-circle":"▶","pause-circle":"Ⅱ",
    "help-circle":"?","refresh-cw":"↻","alert-circle":"!","plug-off":"⏻",clock:"◷",
    "shield-alert":"!","file-x":"✕","message-circle":"…","alert-triangle":"⚠","repeat":"↻",
    "power-off":"⏻","shield-x":"✕","shield-off":"○",lock:"▣","map-pin-off":"◌","copy-x":"✕",
    ban:"⊘","search-x":"?","wifi-off":"⚠","server-off":"○","key-round":"⚿","shield-question":"?",
    "lock-open":"▢",history:"↺","git-branch":"⎇","git-merge":"⑂","file-warning":"!","layers":"▤",
    "file-check":"✓","clipboard-check":"✓",spinner:"◌",inbox:"▤","cloud-off":"⚠",check:"✓",alert:"!"
  };
  function superbotGlyph(name){return superbotGlyphs[name]||"ⓘ";}
  function setSuperbotStatus(node,status,icon,label){
    if(!node)return;
    node.dataset.status=status||"neutral";
    node.dataset.icon=icon||"";
    node.textContent=superbotGlyph(icon)+" "+(label||"状态未知");
  }
  function superbotFillList(node,items){
    if(!node)return;
    node.replaceChildren();
    (items||[]).forEach(text=>{
      if(text===undefined||text===null||text==="")return;
      node.appendChild(el("li","",String(text)));
    });
  }
  function superbotRoleLabel(role){
    if(role==="primary")return "主要仓库";
    if(role==="secondary")return "辅助仓库";
    return role||"";
  }

  let superbotView=null;
  let superbotBusy=false;
  let superbotTimer=null;

  function renderSuperbotReminders(list){
    const wrap=$("superbot-reminders-wrap"),ul=$("superbot-reminders");
    if(!wrap||!ul)return;
    ul.replaceChildren();
    if(!list||list.length===0){wrap.hidden=true;return;}
    wrap.hidden=false;
    list.forEach(r=>{
      const li=el("li","superbot-reminder");
      li.dataset.status=r.status||"neutral";
      li.dataset.icon=r.icon||"";
      li.dataset.kind=r.reminder_kind||"";
      const icon=el("span","superbot-icon",superbotGlyph(r.icon));
      icon.setAttribute("aria-hidden","true");
      li.appendChild(icon);
      li.appendChild(document.createTextNode(" "));
      li.appendChild(el("strong","",r.reminder_label||"提醒"));
      const detail=[];
      if(r.object_label)detail.push(r.object_label);
      if(r.state_hint)detail.push(r.state_hint);
      if(r.next_action)detail.push("下一步："+r.next_action);
      if(detail.length)li.appendChild(el("span","muted"," · "+detail.join(" · ")));
      if(r.occurred_at){
        const t=document.createElement("time");
        t.className="muted";
        const d=new Date(r.occurred_at);
        if(!isNaN(d.getTime())){t.dateTime=d.toISOString();t.textContent=" · "+d.toLocaleString();}
        li.appendChild(t);
      }
      ul.appendChild(li);
    });
  }

  function renderSuperbotError(data){
    const fb=$("superbot-feedback");
    if(!fb)return;
    const label=(data&&data.label)||"操作没有完成";
    const meaning=(data&&data.meaning)||"请稍后重试。";
    const icon=(data&&data.icon)||"alert";
    fb.hidden=false;
    fb.dataset.status=(data&&data.status)||"error";
    fb.dataset.icon=icon;
    fb.textContent=superbotGlyph(icon)+" "+label+"："+meaning;
  }

  function renderSuperbot(v){
    superbotView=v||{empty:true};
    if(superbotTimer){clearTimeout(superbotTimer);superbotTimer=null;}
    const statusEl=$("superbot-status");
    const reasonEl=$("superbot-reason");
    const messageEl=$("superbot-message");
    const draftBox=$("superbot-draft");
    const clarifyWrap=$("superbot-clarifications-wrap");
    const answerWrap=$("superbot-answer-wrap");
    const nextWrap=$("superbot-next-wrap");
    const nextBtn=$("superbot-next");
    if(!statusEl)return;
    statusEl.hidden=true;
    reasonEl.hidden=true;
    messageEl.textContent="";
    draftBox.hidden=true;
    clarifyWrap.hidden=true;
    answerWrap.hidden=true;
    nextWrap.hidden=true;
    nextBtn.disabled=true;
    nextBtn.dataset.kind="";
    const g=superbotView.goal||null;
    if(superbotView.empty||!g){
      setSuperbotStatus(statusEl,"empty","inbox","还没有目标");
      statusEl.hidden=false;
      messageEl.textContent="输入一句话描述目标，SuperBot 会整理成草案供你确认。";
      renderSuperbotReminders([]);
      return;
    }
    setSuperbotStatus(statusEl,g.state_status,g.state_icon,g.state_label);
    statusEl.hidden=false;
    if(g.reason_label){
      reasonEl.hidden=false;
      reasonEl.dataset.status=g.reason_status||"neutral";
      reasonEl.dataset.icon=g.reason_icon||"";
      reasonEl.textContent=superbotGlyph(g.reason_icon)+" "+g.reason_label+(g.reason_meaning?"："+g.reason_meaning:"");
    }
    if(g.raw_goal)messageEl.textContent="你的目标："+g.raw_goal;
    const d=g.draft;
    if(d){
      draftBox.hidden=false;
      $("superbot-draft-title").textContent=d.title||"目标草案";
      const sg=d.structured_goal||{};
      $("superbot-draft-summary").textContent=sg.summary||"";
      const extra=[];
      if((sg.constraints||[]).length)extra.push("约束："+sg.constraints.join("；"));
      if((sg.deliverables||[]).length)extra.push("交付物："+sg.deliverables.join("；"));
      $("superbot-draft-extra").textContent=extra.join(" ");
      superbotFillList($("superbot-criteria"),(d.acceptance_criteria||[]).map(c=>c&&c.text?c.text:""));
      superbotFillList($("superbot-milestones"),(d.milestones||[]).map(m=>m&&m.text?m.text:""));
      superbotFillList($("superbot-stops"),d.stop_conditions||[]);
      const roots=(d.workspace_spec&&d.workspace_spec.roots)||d.workspace_roots||[];
      const rootsWrap=$("superbot-roots-wrap");
      const rootList=$("superbot-roots");
      rootList.replaceChildren();
      if(roots.length){
        rootsWrap.hidden=false;
        roots.forEach(root=>{
          const parts=[root.repo_id||"仓库"];
          if(root.path_prefix)parts.push(root.path_prefix);
          if(root.role)parts.push(superbotRoleLabel(root.role));
          if(root.purpose)parts.push(root.purpose);
          rootList.appendChild(el("li","",parts.join(" · ")));
        });
      }else{rootsWrap.hidden=true;}
    }
    const clarifications=g.clarifications||[];
    const clarifyList=$("superbot-clarifications");
    clarifyList.replaceChildren();
    clarifications.forEach(c=>{
      if(!c)return;
      const text=(c.question||"")+(c.answer?"（已回答："+c.answer+"）":"");
      if(text)clarifyList.appendChild(el("li","",text));
    });
    const next=g.next_action||superbotView.next_action||null;
    const lastQuestion=g.clarification_question||superbotView.clarification_question||"";
    if(clarifications.length||lastQuestion){
      clarifyWrap.hidden=false;
      if(!clarifications.length&&lastQuestion)clarifyList.appendChild(el("li","",lastQuestion));
    }
    const unanswered=clarifications.filter(c=>c&&!c.answer).slice(-1)[0];
    if((next&&next.kind==="answer_clarification")||unanswered||(lastQuestion&&next&&next.kind==="answer_clarification")){
      answerWrap.hidden=false;
    }
    renderSuperbotReminders(superbotView.reminders||g.reminders||[]);
    if(next&&next.kind!=="wait"&&next.label){
      nextWrap.hidden=false;
      nextBtn.hidden=false;
      nextBtn.textContent=next.label;
      nextBtn.disabled=!next.enabled||superbotBusy;
      nextBtn.dataset.kind=next.kind;
    }else{
      nextWrap.hidden=true;
      if(next&&next.kind==="wait"){
        messageEl.textContent=g.state_label||"正在整理目标";
        superbotTimer=setTimeout(loadSuperbot,1500);
      }
    }
  }

  async function superbotPost(path,payload){
    if(superbotBusy)return false;
    superbotBusy=true;
    if(superbotTimer){clearTimeout(superbotTimer);superbotTimer=null;}
    const fb=$("superbot-feedback");
    if(fb)fb.hidden=true;
    const nextBtn=$("superbot-next");
    if(nextBtn)nextBtn.disabled=true;
    const submitBtn=$("superbot-submit");
    if(submitBtn)submitBtn.disabled=true;
    try{
      const r=await fetch(path,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(payload||{})});
      let data=null;
      try{data=await r.json();}catch(e){data=null;}
      if(!r.ok||!data){renderSuperbotError(data);return false;}
      renderSuperbot(data);
      return true;
    }catch(e){
      renderSuperbotError({label:"操作没有完成",icon:"alert",status:"error",meaning:"暂时无法连接，请稍后重试。"});
      return false;
    }finally{
      superbotBusy=false;
      if(submitBtn)submitBtn.disabled=false;
      const btn=$("superbot-next");
      if(btn&&!btn.hidden)btn.disabled=false;
    }
  }

  async function loadSuperbot(){
    try{
      const r=await fetch("/api/superbot",{cache:"no-store"});
      let data=null;
      try{data=await r.json();}catch(e){data=null;}
      if(!r.ok||!data){renderSuperbotError(data);return;}
      renderSuperbot(data);
    }catch(e){
      renderSuperbotError({label:"暂时无法读取目标",icon:"alert",status:"error",meaning:"请稍后重试。"});
    }
  }

  async function superbotNextAction(){
    if(superbotBusy||!superbotView||!superbotView.goal)return;
    const g=superbotView.goal;
    const next=g.next_action||superbotView.next_action||{};
    const kind=next.kind||"";
    const answerWrap=$("superbot-answer-wrap");
    const answerEl=$("superbot-answer");
    const answer=(answerEl&&answerWrap&&!answerWrap.hidden)?answerEl.value.trim():"";
    const fb=$("superbot-feedback");
    if(fb)fb.hidden=true;
    if(kind==="confirm_draft"){await superbotPost("/api/superbot/goals/confirm",{});return;}
    if(kind==="answer_clarification"||kind==="retry"){
      const payload=answer?{clarification_answer:answer}:{};
      const ok=await superbotPost("/api/superbot/goals/retry",payload);
      if(ok&&answer&&answerEl)answerEl.value="";
      return;
    }
    if(kind==="replace_session"){await superbotPost("/api/superbot/goals/replace",{});return;}
    if(kind==="open_session"){const nodes=$("nodes");if(nodes&&nodes.scrollIntoView)nodes.scrollIntoView({behavior:"smooth"});return;}
    if(kind==="configure_agent"||kind==="review_approval"||kind==="choose_node"||kind==="repair_pairing"){
      if(fb){
        fb.hidden=false;
        fb.dataset.status=g.reason_status||"paused";
        fb.dataset.icon=g.reason_icon||"";
        fb.textContent=superbotGlyph(g.reason_icon)+" "+g.reason_label+"："+g.reason_meaning;
      }
      return;
    }
  }

  const superbotForm=$("superbot-form");
  if(superbotForm){
    superbotForm.addEventListener("submit",async (e)=>{
      e.preventDefault();
      if(superbotBusy)return;
      const input=$("superbot-goal");
      const goal=(input&&input.value?input.value:"").trim();
      if(!goal)return;
      const statusEl=$("superbot-status");
      setSuperbotStatus(statusEl,"pending","sparkles","正在整理目标");
      statusEl.hidden=false;
      const ok=await superbotPost("/api/superbot/goals",{goal:goal});
      if(ok&&input)input.value="";
    });
  }
  const superbotNextBtn=$("superbot-next");
  if(superbotNextBtn)superbotNextBtn.addEventListener("click",superbotNextAction);
  loadSuperbot();

})();
