(function(){
  "use strict";
  const $=(id)=>document.getElementById(id);
  const statusLabels={loading:"正在加载",empty:"暂无内容",offline:"连接中断",in_progress:"正在处理",success:"已完成",failure:"未完成",stale:"信息可能过期",unsupported:"暂不支持"};
  const icons={loading:"◌",empty:"▤",offline:"⚠",in_progress:"◷",success:"✓",failure:"!",stale:"↺",unsupported:"ⓘ"};
  const el=(tag,cls,text)=>{const n=document.createElement(tag);if(cls)n.className=cls;if(text!==undefined)n.textContent=text;return n;};
  function setStatus(node,s){if(!node)return;node.dataset.status=s;const label=statusLabels[s]||s;node.textContent=(icons[s]||"")+" "+label;}
  function render(v){
    setStatus($("freshness"),v.status&&v.status.status?v.status.status:v.freshness);
    $("goal").textContent=v.goal||"—";
    $("progress").textContent=v.progress||"—";
    $("risk").textContent=v.risk||"—";
    const next=$("next");
    next.textContent=v.next_action?((v.next_action.enabled?"":"(不可用) ")+v.next_action.label):"暂无可用操作";
    next.disabled=!(v.next_action&&v.next_action.enabled);
    next.dataset.kind=v.next_action?v.next_action.kind:"";
    const nodes=$("nodes");nodes.replaceChildren();
    if(!v.nodes||v.nodes.length===0){nodes.appendChild(el("p","empty","暂无机器或会话，先在设备上打开 Agent CLI 配置模型。"));}
    v.nodes&&v.nodes.forEach(n=>{
      const card=el("section","node");
      card.appendChild(el("h3","",n.display_name||"设备"));
      const conn=el("span","badge",n.connection==="lan"?"局域网":n.connection==="relay"?"经中继":"离线");
      card.appendChild(conn);
      (n.agents||[]).forEach(a=>{
        const row=el("div","status");row.dataset.status=a.status;
        row.textContent=(a.status==="unsupported"?"ⓘ ":"✓ ")+a.name+" · "+((a.model_labels||[]).join("、")||"未配置模型");
        card.appendChild(row);
      });
      (n.sessions||[]).forEach(s=>{
        const row=el("div","badge");
        row.textContent=(s.is_observed?"只读会话 · ":"")+(s.model_label||s.adapter||"会话");
        card.appendChild(row);
      });
      nodes.appendChild(card);
    });
    const d=v.diagnostics||{};
    $("diag-body").textContent=[d.connection_path,d.protocol_status,d.reason_code].filter(Boolean).join(" · ")||"暂无诊断信息";
  }
  function showFailure(){setStatus($("freshness"),"offline");$("next").textContent="重试读取";$("next").dataset.kind="retry";}
  async function load(){
    try{
      const r=await fetch("/api/workbench",{cache:"no-store"});
      if(!r.ok)throw new Error(String(r.status));
      render(await r.json());
    }catch(e){showFailure();}
  }
  $("next").addEventListener("click",()=>{load();});
  load();
})();
