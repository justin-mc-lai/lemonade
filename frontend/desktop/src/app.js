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
})();
