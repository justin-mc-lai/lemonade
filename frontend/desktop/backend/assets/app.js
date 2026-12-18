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

})();
