'use strict';
const $ = id => document.getElementById(id);
const t = (source,params) => I18n.t(source,params);
let activeTab='workspaces',lastApprovals=[],lastTunnel=null,noticeSource='',serviceConnected=true;
let token = sessionStorage.getItem('webgemini-admin') || '';
let config, editing = -1, dirty = false, saving = false, loggedIn = false;
let auditItems=[], auditWorkspaceNames=[], auditSelection=null, auditSignature='';
const titles = {workspaces:['开放目录','决定 Gemini 可以在哪些目录工作'],connection:['连接设置','使用 OAuth 或 Bearer 密钥连接客户端'],tunnel:['公网隧道','通过 ngrok 或 frp 连接到这台电脑'],activity:['调用记录','查看本机工具的最近执行情况']};
async function api(path, options = {}) {
  const res = await fetch('/api/' + path, { ...options, headers: {'Authorization':'Bearer '+token,'Content-Type':'application/json','Accept-Language':I18n.locale,...options.headers} });
  if (res.status === 401) { signOut(); throw new Error('管理密钥无效，请重新登录'); }
  if (!res.ok) { const data=await res.json().catch(()=>({})); throw new Error(data.error || '请求失败，请稍后重试'); }
  return res;
}
function notice(message, error=false) { noticeSource=message;$('notice').textContent=I18n.message(message); $('notice').classList.toggle('error',error); $('notice').hidden=false; }
async function action(fn) { try { await fn(); } catch(e) { notice(e.message,true); } }
function node(tag,text,className) { const el=document.createElement(tag); if(text!==undefined)el.textContent=text; if(className)el.className=className; return el; }
function button(text, fn, className) { const el=node('button',t(text),className); el.type='button'; el.addEventListener('click',()=>action(fn)); return el; }
function signOut() { loggedIn=false; dirty=false; config=undefined; token='';sessionStorage.removeItem('webgemini-admin');$('app').hidden=true;$('login').hidden=false;$('credentials').hidden=true;for(const id of ['owner-secret','bearer-secret','client-secret','admin-token'])$(id).value='';auditSelection=null;renderAudit([],[]);for(const id of ['audit-storage-warning','oauth-storage-warning']){$(id).hidden=true;$(id).textContent='';} }
function activate(tab) { activeTab=tab; document.querySelectorAll('[data-page]').forEach(el=>el.hidden=el.dataset.page!==tab);document.querySelectorAll('[data-tab]').forEach(el=>el.classList.toggle('active',el.dataset.tab===tab));[$('page-title').textContent,$('page-subtitle').textContent]=titles[tab].map(value=>t(value)); }
document.querySelectorAll('[data-tab]').forEach(el=>el.addEventListener('click',()=>activate(el.dataset.tab)));
$('login-form').addEventListener('submit',async e=>{e.preventDefault();token=$('admin-token').value.trim();try{await load(true);sessionStorage.setItem('webgemini-admin',token);$('admin-token').value='';$('login-error').textContent='';}catch(err){$('login-error').textContent=I18n.message(err.message);}});
$('logout').addEventListener('click',signOut);
function fillConfig(c) {
  config=c;
  const values={'public-url':c.public_url,'redirect-uris':c.redirect_uris.join('\n'),'provider':c.tunnel.provider,'tunnel-exe':c.tunnel.executable,'frp-server':c.tunnel.server,'frp-port':c.tunnel.port,'frp-cert':c.tunnel.cert,'frp-key':c.tunnel.key,'bash-path':c.bash_path};
  for(const [id,value] of Object.entries(values))$(id).value=value;
  $('mcp-url').value=c.public_url?c.public_url+'/mcp':'';$('ngrok-token').value='';$('frp-token').value='';toggleProvider();renderWorkspaces();
}
function toggleProvider() { const frp=$('provider').value==='frp';$('ngrok-fields').hidden=frp;$('frp-fields').hidden=!frp; }
$('provider').addEventListener('change',()=>{toggleProvider();const exe=$('tunnel-exe');if(['ngrok','frpc',''].includes(exe.value))exe.value=$('provider').value==='frp'?'frpc':'ngrok';});
for(const id of ['public-url','redirect-uris','provider','tunnel-exe','ngrok-token','frp-server','frp-port','frp-token','frp-cert','frp-key','bash-path'])$(id).addEventListener('input',()=>{dirty=true;});
function gatherConfig() {
  return {...config,public_url:$('public-url').value.trim().replace(/\/$/,''),redirect_uris:$('redirect-uris').value.split('\n').map(s=>s.trim()).filter(Boolean),bash_path:$('bash-path').value.trim(),timeout_seconds:0,tunnel:{provider:$('provider').value,executable:$('tunnel-exe').value.trim(),ngrok_token:$('ngrok-token').value.trim(),server:$('frp-server').value.trim(),port:Number($('frp-port').value),frp_token:$('frp-token').value.trim(),cert:$('frp-cert').value.trim(),key:$('frp-key').value.trim()}};
}
document.querySelectorAll('.save-config').forEach(el=>el.addEventListener('click',()=>action(async()=>{
  if(saving)return;saving=true;document.querySelectorAll('.save-config').forEach(b=>b.disabled=true);
  try { const next=gatherConfig();await api('config',{method:'PUT',body:JSON.stringify(next)});dirty=false;await load(true);notice('设置已保存，立即生效。'); }
  finally {saving=false;document.querySelectorAll('.save-config').forEach(b=>b.disabled=false);}
})));
function renderWorkspaces() {
  const list=$('workspace-list');list.replaceChildren();$('empty-workspaces').hidden=config.workspaces.length>0;
  config.workspaces.forEach((w,index)=>{const row=node('article',undefined,'workspace-row');row.append(node('span','▱','folder-symbol'));const info=node('div',undefined,'workspace-info');info.append(node('h3',w.name),node('p',w.path,'path'));const p=node('div',undefined,'permissions');for(const text of [t(w.read?'可读取':'禁止读取'),t(w.write?'可写入':'禁止写入')])p.append(node('span',text,'permission'));p.append(node('span',t('Bash：{mode}',{mode:t(bashPolicyLabels[w.bash]||'禁止')}),'permission'+(w.bash==='allow'?' permission-allow':'')));info.append(p);row.append(info);const actions=node('div',undefined,'workspace-actions');actions.append(button('编辑',()=>openWorkspace(index)),button('移除',()=>{if(confirm(t('从开放列表中移除 {name}？磁盘文件会保留。',{name:w.name}))){config.workspaces.splice(index,1);dirty=true;renderWorkspaces();}}));row.append(actions);list.append(row);});
}
const bashPolicyLabels={disabled:'禁止',approve:'每次询问',allow:'始终允许'};
function showBashPolicyHint(){const mode=$('workspace-bash').value;const hints={disabled:'此工作区不能执行 Bash 命令。文件读写按上方权限设置。',approve:'每条命令先在本机管理页确认。启用时需同时允许读写；Git Bash 本身没有目录隔离能力。',allow:'命令将直接运行，不再逐条询问。需同时允许读写；Git Bash 具有当前用户权限，可能访问工作区外的文件。'};$('workspace-bash-hint').textContent=t(hints[mode]||hints.disabled);$('workspace-bash-hint').classList.toggle('policy-allow',mode==='allow');}
$('workspace-bash').addEventListener('change',showBashPolicyHint);
function openWorkspace(index=-1) { editing=index;const w=config.workspaces[index]||{name:'',path:'',read:true,write:false,bash:'disabled'};$('workspace-dialog-title').textContent=t(index<0?'添加目录':'编辑目录');$('workspace-name').value=w.name;$('workspace-path').value=w.path;$('workspace-read').checked=w.read;$('workspace-write').checked=w.write;$('workspace-bash').value=w.bash;showBashPolicyHint();$('workspace-error').textContent='';$('workspace-dialog').showModal(); }
$('add-workspace').addEventListener('click',()=>openWorkspace());$('add-first').addEventListener('click',()=>openWorkspace());$('cancel-workspace').addEventListener('click',()=>$('workspace-dialog').close());
$('workspace-form').addEventListener('submit',e=>{e.preventDefault();const w={name:$('workspace-name').value.trim(),path:$('workspace-path').value.trim(),read:$('workspace-read').checked,write:$('workspace-write').checked,bash:$('workspace-bash').value};if(config.workspaces.some((v,i)=>i!==editing&&v.name===w.name)){$('workspace-error').textContent=t('目录名称已被使用，请换一个。');return;}if(w.bash!=='disabled'&&(!w.read||!w.write)){$('workspace-error').textContent=t('启用命令需要同时允许读取和写入。');return;}if(editing<0)config.workspaces.push(w);else config.workspaces[editing]=w;dirty=true;renderWorkspaces();$('workspace-dialog').close();notice('目录已加入列表，请点击“保存目录设置”使其生效。');});
let approvalsSignature='';
function renderApprovals(items) { lastApprovals=items;
  $('approval-section').hidden=items.length===0;$('pending-count').hidden=items.length===0;$('pending-count').textContent=t('{count} 条命令待确认',{count:items.length});
  const signature=JSON.stringify([I18n.locale,items]);if(signature===approvalsSignature)return;approvalsSignature=signature;
  const list=$('approval-list');list.replaceChildren();for(const item of items){const box=node('article',undefined,'approval');box.append(node('p',t('{workspace} / {cwd} · {time} 前有效',{workspace:item.workspace,cwd:item.cwd||'.',time:new Date(item.expires).toLocaleTimeString(I18n.locale)})),node('pre',item.command));const actions=node('div',undefined,'actions');for(const [text,allow,cls] of [['允许执行',true,'primary'],['拒绝',false,'']])actions.append(button(text,async()=>{await api('approvals/'+encodeURIComponent(item.id),{method:'POST',body:JSON.stringify({allow})});await load();},cls));box.append(actions);list.append(box);}
}
function auditWorkspace(item) { return typeof item.workspace==='string'?item.workspace:''; }
function workspaceLabel(name) { return name||t('未指定工作区'); }
function renderAudit(items,workspaces) {
  auditItems=items; auditWorkspaceNames=workspaces.map(w=>w.name); drawAudit();
}
function drawAudit() {
  const choices=[...new Set([...auditWorkspaceNames,...auditItems.map(auditWorkspace)])];
  if(auditSelection!==null&&!choices.includes(auditSelection))auditSelection=null;
  const signature=JSON.stringify([I18n.locale,auditItems,auditWorkspaceNames,auditSelection]);
  if(signature===auditSignature)return; auditSignature=signature;
  const counts=new Map();for(const item of auditItems){const key=auditWorkspace(item);counts.set(key,(counts.get(key)||0)+1);}
  const picker=$('audit-workspace'),all=node('option',t('全部工作区（{count} 条）',{count:auditItems.length}));all.value='';picker.replaceChildren(all);
  for(const name of choices){const option=node('option',t('{name}（{count} 条）',{name:workspaceLabel(name),count:counts.get(name)||0}));option.value=JSON.stringify(name);picker.append(option);}
  picker.value=auditSelection===null?'':JSON.stringify(auditSelection);
  const visible=auditItems.filter(item=>auditSelection===null||auditWorkspace(item)===auditSelection);
  const failures=visible.filter(item=>!item.success).length;
  $('audit-summary').textContent=t('{name}：{count} 条记录，{failures} 条失败',{name:auditSelection===null?t('全部工作区'):workspaceLabel(auditSelection),count:visible.length,failures});
  const empty=$('empty-audit');empty.hidden=visible.length>0;empty.textContent=auditSelection===null?t('还没有工具调用。连接 Gemini 后，这里会显示调用记录。'):t('工作区 {name} 还没有调用记录。',{name:workspaceLabel(auditSelection)});
  const groups=new Map();for(const item of [...visible].reverse()){const name=auditWorkspace(item);if(!groups.has(name))groups.set(name,[]);groups.get(name).push(item);}
  const list=$('audit-list');list.replaceChildren();
  for(const [name,entries] of groups){
    const heading=node('tr',undefined,'audit-group'),cell=node('th');cell.colSpan=5;
    const title=node('div',undefined,'audit-group-heading');title.append(node('span',workspaceLabel(name)),node('span',t('{count} 条记录，{failures} 条失败',{count:entries.length,failures:entries.filter(item=>!item.success).length}),'audit-group-count'));cell.append(title);heading.append(cell);list.append(heading);
    for(const item of entries){
      const row=node('tr',undefined,'audit-entry');row.dataset.workspace=name;row.dataset.failed=String(!item.success);
      for(const value of [new Date(item.time).toLocaleString(I18n.locale),item.tool,workspaceLabel(name),t(item.success?'成功':'失败'),item.milliseconds+' ms'])row.append(node('td',value));row.children[3].className=item.success?'success':'failed';list.append(row);
      if(!item.success){
        const detail=node('tr',undefined,'audit-error'),content=node('td');content.colSpan=5;
        const box=node('div',undefined,'audit-error-box');const reason=typeof item.error==='string'&&item.error.trim()?item.error:t('该旧记录没有保存失败原因。更新后的新失败记录会显示详情。');
        box.append(node('strong',t('失败原因')),node('pre',reason,'audit-error-text'));content.append(box);detail.append(content);list.append(detail);
      }
    }
  }
}
$('audit-workspace').addEventListener('change',()=>{auditSelection=$('audit-workspace').value===''?null:JSON.parse($('audit-workspace').value);drawAudit();});
async function load(force=false) {
  const data=await(await api('state')).json();loggedIn=true;$('login').hidden=true;$('app').hidden=false;$('service-status').textContent=t('本机服务已连接');serviceConnected=true;
  if(force||!config||!dirty)fillConfig(data.config);
  $('ngrok-token').placeholder=t(data.ngrok_token_saved?'已保存，留空保留原值':'从 ngrok 控制台获取');$('frp-token').placeholder=t(data.frp_token_saved?'已保存，留空保留原值':'服务器配置的 Token');
  const storageWarning=$('audit-storage-warning'),storageMessage=data.audit_storage_error||'';storageWarning.hidden=!storageMessage;if(storageWarning.textContent!==storageMessage)storageWarning.textContent=storageMessage;
  const oauthWarning=$('oauth-storage-warning'),oauthMessage=data.oauth_storage_error||'';oauthWarning.hidden=!oauthMessage;if(oauthWarning.textContent!==oauthMessage)oauthWarning.textContent=oauthMessage;
  lastTunnel=data.tunnel;renderApprovals(data.approvals);renderAudit(data.audit,data.config.workspaces);$('tunnel-status').textContent=t(data.tunnel.running?'进程运行中':'未运行');$('tunnel-log').textContent=data.tunnel.log||t('尚无日志');$('start-tunnel').disabled=data.tunnel.running;$('stop-tunnel').disabled=!data.tunnel.running;
}
$('refresh').addEventListener('click',()=>action(()=>load()));
$('copy-mcp').addEventListener('click',()=>action(async()=>{if(!$('mcp-url').value)throw new Error('请先保存公网 HTTPS 地址');await navigator.clipboard.writeText($('mcp-url').value);notice('MCP 地址已复制。');}));
$('show-credentials').addEventListener('click',()=>action(async()=>{if(!$('credentials').hidden){$('credentials').hidden=true;for(const id of ['owner-secret','bearer-secret','client-secret'])$(id).value='';$('show-credentials').textContent=t('显示凭据');return;}const s=await(await api('credentials')).json();$('owner-secret').value=s.owner;$('bearer-secret').value=s.bearer;$('client-id').value=s.client_id;$('client-secret').value=s.client_secret;$('credentials').hidden=false;$('show-credentials').textContent=t('隐藏凭据');}));
$('reveal-secrets').addEventListener('change',()=>{for(const id of ['owner-secret','bearer-secret','client-secret'])$(id).type=$('reveal-secrets').checked?'text':'password';});
$('rotate').addEventListener('click',()=>action(async()=>{if(!confirm(t('更换连接凭据并断开现有客户端？')))return;await api('rotate',{method:'POST'});$('credentials').hidden=true;for(const id of ['owner-secret','bearer-secret','client-secret'])$(id).value='';$('show-credentials').textContent=t('显示凭据');notice('连接凭据已更换。客户端需要重新连接。');}));
for(const [id,path,message] of [['start-tunnel','tunnel/start','已启动隧道进程，请查看日志确认是否连接成功。'],['stop-tunnel','tunnel/stop','隧道已停止。']])$(id).addEventListener('click',()=>action(async()=>{if(dirty&&path.endsWith('start'))throw new Error('请先保存修改后的设置');$(id).disabled=true;try{await api(path,{method:'POST'});await load();notice(message);}finally{$(id).disabled=false;}}));
$('download-tunnel').addEventListener('click',()=>action(async()=>{if(dirty)throw new Error('请先保存设置，再下载配置');const res=await api('tunnel/config');const blob=await res.blob();const link=node('a');link.href=URL.createObjectURL(blob);link.download=config.tunnel.provider==='frp'?'frpc.toml':'ngrok.yml';link.click();setTimeout(()=>URL.revokeObjectURL(link.href),1000);}));
window.addEventListener('beforeunload',e=>{if(dirty){e.preventDefault();e.returnValue='';}});
setInterval(()=>{if(loggedIn)load().catch(()=>{$('service-status').textContent=t('连接中断，请检查程序');serviceConnected=false;});},2500);
if(token)load(true).catch(e=>{signOut();$('login-error').textContent=I18n.message(e.message);});

window.addEventListener('webgemini-languagechange',()=>{
  activate(activeTab);if(config)renderWorkspaces();
  $('workspace-dialog-title').textContent=t(editing<0?'添加目录':'编辑目录');showBashPolicyHint();
  for(const id of ['workspace-error','login-error'])$(id).textContent=I18n.message($(id).textContent);
  $('show-credentials').textContent=t($('credentials').hidden?'显示凭据':'隐藏凭据');
  $('service-status').textContent=t(serviceConnected?'本机服务已连接':'连接中断，请检查程序');
  if(noticeSource)$('notice').textContent=I18n.message(noticeSource);
  renderApprovals(lastApprovals);drawAudit();
  if(lastTunnel){$('tunnel-status').textContent=t(lastTunnel.running?'进程运行中':'未运行');$('tunnel-log').textContent=lastTunnel.log||t('尚无日志');}
  if(loggedIn)load().catch(error=>notice(error.message,true));
});
