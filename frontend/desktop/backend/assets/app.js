(function(){
  "use strict";
  const $=(id)=>document.getElementById(id);
  const statusLabels={loading:"正在加载",empty:"暂无内容",offline:"连接中断",in_progress:"正在处理",success:"已完成",failure:"未完成",stale:"信息可能过期",unsupported:"暂不支持"};
  const icons={loading:"◌",empty:"▤",offline:"⚠",in_progress:"◷",success:"✓",failure:"!",stale:"↺",unsupported:"ⓘ"};
  const el=(tag,cls,text)=>{const n=document.createElement(tag);if(cls)n.className=cls;if(text!==undefined)n.textContent=text;return n;};
  function setStatus(node,s){if(!node)return;node.dataset.status=s;const label=statusLabels[s]||s;node.textContent=(icons[s]||"")+" "+label;}
  function unsupported(container,text){container.appendChild(el("p","status unsupported",(icons.unsupported||"")+" "+statusLabels.unsupported+" · "+text));}

  let workbenchView=null;
  let activeSession=null;
  const pending=new Map();

  function render(v){
    workbenchView=v;
    setStatus($("freshness"),v.status&&v.status.status?v.status.status:v.freshness);
    $("last-seen").textContent=v.last_observed_at?("最后更新 "+v.last_observed_at):"尚无权威更新时间";
    $("goal").textContent=v.goal||"—";
    $("progress").textContent=v.progress||"—";
    $("risk").textContent=v.risk||"—";
    const next=$("next");
    next.textContent=v.next_action?((v.next_action.enabled?"":"(不可用) ")+v.next_action.label):"暂无可用操作";
    next.disabled=!(v.next_action&&v.next_action.enabled);
    next.dataset.kind=v.next_action?v.next_action.kind:"";
    const nodes=$("nodes");nodes.replaceChildren();
    if(!v.nodes||v.nodes.length===0){nodes.appendChild(el("p","empty","暂无机器或会话，先在设备上打开 Agent CLI 配置模型。"));}
    (v.nodes||[]).forEach(n=>{
      const card=el("section","node");
      card.appendChild(el("h3","",n.display_name||"设备"));
      card.appendChild(el("span","badge",n.connection==="lan"?"局域网":n.connection==="relay"?"经中继":"离线"));
      (n.agents||[]).forEach(a=>{
        const row=el("div","status");row.dataset.status=a.status;
        row.textContent=(a.status==="unsupported"?"ⓘ ":"✓ ")+a.name+" · "+((a.model_labels||[]).join("、")||"未配置模型");
        card.appendChild(row);
      });
      (n.sessions||[]).forEach(s=>{
        const row=el("div","session-row");
        const btn=el("button","session-link",(s.is_observed?"只读会话 · ":"会话 · ")+(s.model_label||s.adapter||"未命名"));
        btn.type="button";
        btn.dataset.sessionId=s.session_id;
        btn.addEventListener("click",()=>openDetail(s));
        row.appendChild(btn);
        card.appendChild(row);
      });
      nodes.appendChild(card);
    });
    const d=v.diagnostics||{};
    $("diag-body").textContent=[d.connection_path,d.protocol_status,d.reason_code,d.key_fingerprint].filter(Boolean).join(" · ")||"暂无诊断信息";
  }

  function showFailure(){setStatus($("freshness"),"offline");$("next").textContent="重试读取";$("next").dataset.kind="retry";$("nodes").replaceChildren(el("p","empty","暂时无法连接，已保留上次内容。"));}

  async function load(){
    try{
      const r=await fetch("/api/workbench",{cache:"no-store"});
      if(!r.ok)throw new Error(String(r.status));
      render(await r.json());
    }catch(e){showFailure();}
  }

  function section(container,title){
    const s=el("section","detail-section");s.appendChild(el("h3","",title));container.appendChild(s);return s;
  }

  function renderDetail(d){
    const body=$("detail-body");body.replaceChildren();
    $("detail-title").textContent=(d.session&&d.session.model_label)||"会话详情";
    const caps=new Set(d.capabilities||[]);

    const term=section(body,"终端");
    if(d.terminal&&d.terminal.status){unsupported(term,d.terminal.note||"当前不提供终端流");}
    else if(d.terminal&&d.terminal.lines&&d.terminal.lines.length){
      const pre=el("pre","terminal");pre.textContent=d.terminal.lines.map(l=>l.text).join("\n");term.appendChild(pre);
    }else{unsupported(term,"暂不支持实时终端流");}

    const files=section(body,"文件");
    if(d.file_tree_status||!d.file_tree||d.file_tree.length===0){unsupported(files,d.file_tree_note||"暂不支持浏览文件树");}
    else{d.file_tree.forEach(f=>files.appendChild(el("div","badge",(f.is_dir?"目录 · ":"文件 · ")+f.path)));}

    const diff=section(body,"变更预览");
    if(!d.diff_preview||d.diff_preview.status!=="success"||!d.diff_preview.hunks||d.diff_preview.hunks.length===0){unsupported(diff,"暂不支持预览，本机 Agent CLI 可查看变更");}
    else{d.diff_preview.hunks.forEach(h=>diff.appendChild(el("div","badge",h.path+" · "+h.summary)));}

    const ap=section(body,"审批");
    (d.approvals||[]).forEach(a=>{
      const row=el("div","approval");
      row.appendChild(el("span","",a.action_summary||"待处理操作"));
      if(caps.has("resolve_approval")){
        ["approve","reject"].forEach(kind=>{
          const b=el("button","",kind==="approve"?"批准":"拒绝");b.type="button";
          b.addEventListener("click",()=>submit(kind,{approval_id:a.approval_id}));row.appendChild(b);
        });
      }else{row.appendChild(el("span","status unsupported","ⓘ 暂不支持审批"));}
      ap.appendChild(row);
    });
    if(!(d.approvals||[]).length)ap.appendChild(el("p","empty","暂无待处理审批。"));

    const ctrl=$("session-controls");ctrl.replaceChildren();
    if(d.session&&d.session.is_observed){
      unsupported(ctrl,"只读会话，不能发送指令或审批。");
      $("prompt-form").hidden=true;
    }else{
      $("prompt-form").hidden=!caps.has("send_prompt");
      if(caps.has("pause")||caps.has("resume")){
        if(caps.has("pause")){const b=el("button","","暂停");b.type="button";b.addEventListener("click",()=>submit("pause",{}));ctrl.appendChild(b);}
        if(caps.has("resume")){const b=el("button","","恢复");b.type="button";b.addEventListener("click",()=>submit("resume",{}));ctrl.appendChild(b);}
      }
      if(!caps.size)unsupported(ctrl,"当前会话没有可用操作");
    }
    $("prompt-state").textContent="";
  }

  async function openDetail(s){
    activeSession=s;
    $("detail").hidden=false;
    const body=$("detail-body");body.replaceChildren(el("p","status","正在加载会话详情"));
    try{
      const r=await fetch("/api/session-detail?session_id="+encodeURIComponent(s.session_id),{cache:"no-store"});
      if(!r.ok)throw new Error(String(r.status));
      renderDetail(await r.json());
    }catch(e){
      body.replaceChildren();unsupported(body,"暂无法读取会话详情");
    }
  }

  async function submit(kind,extra){
    if(!activeSession)return;
    const payload=Object.assign({kind:kind,session_id:activeSession.session_id},extra);
    const stateEl=$("prompt-state");
    try{
      const r=await fetch("/api/commands",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(payload)});
      if(!r.ok)throw new Error(String(r.status));
      const res=await r.json();
      pending.set(res.command_id,res);
      stateEl.textContent=(res.message||"已提交")+"（正在等待设备确认）";
      stateEl.dataset.status="in_progress";
      pollResult(res.command_id,stateEl);
    }catch(e){stateEl.textContent="提交失败，请重试";stateEl.dataset.status="failure";}
  }

  async function pollResult(commandId,stateEl){
    for(let i=0;i<24;i++){
      await new Promise(res=>setTimeout(res,500));
      try{
        const r=await fetch("/api/command-result?command_id="+encodeURIComponent(commandId),{cache:"no-store"});
        if(!r.ok)continue;
        const res=await r.json();
        if(res.status==="success"||res.status==="failure"){
          stateEl.textContent=(res.message||(res.status==="success"?"设备已确认完成":"操作未完成"));
          stateEl.dataset.status=res.status;
          return;
        }
      }catch(e){/* keep polling; a stale read never becomes success */}
    }
    stateEl.textContent="仍在进行中，请稍后查看权威状态";
  }

  $("prompt-form").addEventListener("submit",(e)=>{
    e.preventDefault();
    const text=$("prompt-text").value.trim();
    if(!text)return;
    submit("send_prompt",{text:text});
    $("prompt-text").value="";
  });
  $("detail-close").addEventListener("click",()=>{$("detail").hidden=true;activeSession=null;});
  $("next").addEventListener("click",()=>{load();});
  load();
  loadAdd();
  // ---- Add machine flow -------------------------------------------------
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
    progress.dataset.status=v.status&&v.status.status?v.status.status:"empty";
    progress.textContent=(v.status&&v.status.label?v.status.label+" · ":"")+(v.progress||"");
    $("add-risk").textContent=v.risk||"";
    const aliasErr=v.alias_list_error;
    if(aliasErr){
      $("add-progress").textContent="无法读取本机配置，可手工输入机器地址。";
    }
    const select=$("add-alias");
    const current=select.value;
    select.replaceChildren();
    const manualOpt=document.createElement("option");manualOpt.value="";manualOpt.textContent="手动输入";select.appendChild(manualOpt);
    (v.machines||[]).forEach(m=>{const o=document.createElement("option");o.value=m;o.textContent=m;select.appendChild(o);});
    if(current)select.value=current;
    const plan=$("add-plan");
    if(v.plan){
      plan.hidden=false;
      const list=$("add-plan-list");list.replaceChildren();
      planItems(v.plan).forEach(([k,val])=>{const li=document.createElement("li");li.textContent=k+"："+val;list.appendChild(li);});
    }else{plan.hidden=true;}
    const err=$("add-error");
    if(v.error){
      err.hidden=false;
      err.replaceChildren();
      const h=document.createElement("h3");h.textContent=v.error.title||"操作没有完成";err.appendChild(h);
      const p=document.createElement("p");p.textContent=(v.error.what_happened||"")+" "+(v.error.kept||"");err.appendChild(p);
    }else{err.hidden=true;err.replaceChildren();}
    const next=$("add-next");
    const action=v.next_action||{label:"下一步",enabled:false,kind:""};
    next.textContent=action.label||"下一步";
    next.disabled=!action.enabled||addBusy;
    next.dataset.kind=action.kind||"";
    if(v.step==="confirm_plan"){$("add-target").hidden=true;}else{$("add-target").hidden=false;}
    if(v.step==="done"){$("add-target").hidden=true;}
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
    const next=$("add-next");if(next)next.disabled=true;
    try{
      const r=await fetch(path,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(payload)});
      const data=await r.json();
      addBusy=false;
      renderAdd(data);
      if(data.step==="confirm_plan"||data.error)loadAddDiagnostics();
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
      const alias=$("add-alias").value;
      const manual=$("add-manual").value.trim();
      if(alias){postAdd("/api/add-machine/target",{alias:alias});}
      else if(manual){postAdd("/api/add-machine/target",{target:manual});}
      else{const err=$("add-error");err.hidden=false;err.replaceChildren();const p=document.createElement("p");p.textContent="请选择一台机器，或输入机器地址。";err.appendChild(p);}
      return;
    }
    if(action.kind==="view_diagnostics"){$("diagnostics").open=true;loadAddDiagnostics();return;}
    if(action.kind==="open_terminal"){$("add-progress").textContent="请在本机终端按系统提示处理，然后重试。";return;}
    if(action.kind==="adopt_existing"){$("add-progress").textContent="将采用已有机器继续。";return;}
    if(action.kind==="retry_health"){postAdd("/api/add-machine/confirm",{plan_digest:(addView.plan||{}).plan_digest||""});return;}
  }
  async function loadAddDiagnostics(){
    try{
      const r=await fetch("/api/add-machine/diagnostics",{cache:"no-store"});
      if(!r.ok)return;
      const d=await r.json();
      const parts=[d.connection_path,d.protocol_status,d.reason_code,d.key_fingerprint].filter(Boolean);
      $("add-diag-wrap").hidden=false;
      $("add-diag").textContent=parts.join(" · ")||"暂无诊断信息";
    }catch(e){/* diagnostics stay collapsed and empty */}
  }
  $("add-next").addEventListener("click",addNext);
  $("diagnostics").addEventListener("toggle",()=>{if($("diagnostics").open)loadAddDiagnostics();});

  function renderGoalReview(v){
    const box=$("goal-review");if(!box)return;
    box.hidden=false;
    $("goal-concept").textContent=v.concept||"";
    $("goal-goal").textContent=v.goal||"—";
    $("goal-progress").textContent=v.progress||"—";
    $("goal-risk").textContent=v.risk||"—";
    const steps=$("goal-steps");steps.replaceChildren();
    (v.steps||[]).forEach(s=>{const li=document.createElement("li");li.textContent=(s.done?"✓ ":"○ ")+s.label;steps.appendChild(li);});
    const evidence=$("goal-evidence");evidence.replaceChildren();
    const groups=[["提交",v.evidence&&v.evidence.commits],["变更",v.evidence&&v.evidence.diffs],["测试",v.evidence&&v.evidence.tests],["风险",v.evidence&&v.evidence.risks],["遗留",v.evidence&&v.evidence.open]];
    groups.forEach(([label,rows])=>{
      const sec=document.createElement("section");sec.className="detail-section";
      const h=document.createElement("h3");h.textContent=label;sec.appendChild(h);
      if(!rows||rows.length===0){sec.appendChild(el("p","muted","暂无"+label));}
      (rows||[]).forEach(row=>{const line=document.createElement("p");line.textContent=row.label+" · "+row.source+" · "+row.result;line.dataset.result=row.result;sec.appendChild(line);});
      evidence.appendChild(sec);
    });
    const next=$("goal-next");
    next.textContent=v.next_action&&v.next_action.label?v.next_action.label:"暂无可用操作";
    next.disabled=!(v.next_action&&v.next_action.enabled);
    next.dataset.kind=v.next_action&&v.next_action.kind||"";
  }
  async function loadGoalReview(){
    try{const r=await fetch("/api/goal-review",{cache:"no-store"});if(!r.ok)return;renderGoalReview(await r.json());}catch(e){/* keep last view */}
  }
  async function goalNextAction(){
    const kind=$("goal-next")&&$("goal-next").dataset.kind;
    if(!kind||kind==="wait")return;
    let payload={action:kind};
    if(kind.indexOf("new")===0){
      const goal=window.prompt("请输入目标描述","");
      if(!goal||!goal.trim())return;
      payload.goal=goal.trim();
    }
    try{
      const r=await fetch("/api/goal-review",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(payload)});
      if(!r.ok)return;
    }catch(e){/* keep last view */}
    await loadGoalReview();
  }
  $("goal-next").addEventListener("click",goalNextAction);
  loadGoalReview();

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
