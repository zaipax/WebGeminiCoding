// DOM interaction tests only. Does not launch or control a browser.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const { JSDOM } = require(process.env.JSDOM_MODULE || '/cache/ui/node_modules/jsdom');
const html = fs.readFileSync('internal/bridge/web/index.html','utf8');
const script = fs.readFileSync('internal/bridge/web/app.js','utf8');
const config = {listen:'127.0.0.1:8765',admin_listen:'127.0.0.1:8766',public_url:'',bash_path:'/bin/bash',timeout_seconds:60,workspaces:[],redirect_uris:[],tunnel:{provider:'ngrok',executable:'ngrok',port:7000,server:'',cert:'',key:''}};
const dom = new JSDOM(html,{url:'http://127.0.0.1:8766',runScripts:'outside-only'});
const w=dom.window, d=w.document;
const $=id=>d.getElementById(id);
let state={config,approvals:[],audit:[],tunnel:{running:false,log:''}}, calls=[], interval;
w.setInterval=fn=>{interval=fn;return 1;};
w.confirm=()=>true;
w.HTMLDialogElement.prototype.showModal=function(){this.open=true;};
w.HTMLDialogElement.prototype.close=function(){this.open=false;};
w.fetch=async(path,options)=>{
  calls.push({path,options});
  let data={},status=200;
  if(options.headers.Authorization!=='Bearer admin-test') {status=401;data={error:'invalid'};}
  else if(path==='/api/state')data=structuredClone(state);
  else if(path==='/api/config'){state.config=JSON.parse(options.body);}
  else if(path==='/api/credentials')data={owner:'owner-test',bearer:'bearer-test',client_id:'client-test',client_secret:'client-secret-test'};
  else if(path.startsWith('/api/approvals/'))state.approvals=[];
  return {ok:status===200,status,json:async()=>data};
};
const flush=()=>new Promise(resolve=>setImmediate(resolve));
async function tick(){interval();await flush();await flush();}
async function click(id){$(id).click();await flush();await flush();}
async function submit(id){$(id).dispatchEvent(new w.Event('submit',{bubbles:true,cancelable:true}));await flush();await flush();}
function input(id,value){$(id).value=value;$(id).dispatchEvent(new w.Event('input',{bubbles:true}));}
(async()=>{
  w.localStorage.setItem('webgemini-language','zh-CN');
w.eval('window.WebGeminiMessages='+fs.readFileSync('internal/bridge/web/locales.json','utf8')+';\n'+fs.readFileSync('internal/bridge/web/i18n.js','utf8'));
w.eval(script);
  input('admin-token','admin-test');await submit('login-form');assert.equal($('app').hidden,false);assert.equal($('empty-workspaces').hidden,false);
  await click('add-first');input('workspace-name','project');input('workspace-path','/work/project');$('workspace-write').checked=true;$('workspace-bash').value='approve';await submit('workspace-form');
  assert.equal($('workspace-list').children.length,1);assert.equal($('workspace-dialog').open,false);
  await tick();assert.equal($('workspace-list').children.length,1,'poll overwrote unsaved workspace');
  d.querySelector('.save-config').click();await flush();await flush();assert.equal(state.config.workspaces[0].bash,'approve');assert.equal($('notice').textContent,'设置已保存，立即生效。');
  assert.deepEqual([...$('workspace-bash').options].map(o=>o.textContent),['禁止','每次询问','始终允许']);
  const editWorkspace=async()=>{[...$('workspace-list').querySelectorAll('button')].find(b=>b.textContent==='编辑').click();await flush();};
  await editWorkspace();$('workspace-bash').value='allow';$('workspace-bash').dispatchEvent(new w.Event('change',{bubbles:true}));assert.ok($('workspace-bash-hint').textContent.includes('直接运行'));assert.ok($('workspace-bash-hint').classList.contains('policy-allow'));
  $('workspace-write').checked=false;await submit('workspace-form');assert.equal($('workspace-dialog').open,true);assert.ok($('workspace-error').textContent.includes('同时允许读取和写入'));
  $('workspace-write').checked=true;await submit('workspace-form');assert.ok($('workspace-list').textContent.includes('Bash：始终允许'));d.querySelector('.save-config').click();await flush();await flush();assert.equal(state.config.workspaces[0].bash,'allow');
  await editWorkspace();assert.equal($('workspace-bash').value,'allow');$('workspace-bash').value='disabled';$('workspace-bash').dispatchEvent(new w.Event('change',{bubbles:true}));await submit('workspace-form');assert.ok($('workspace-list').textContent.includes('Bash：禁止'));d.querySelector('.save-config').click();await flush();await flush();assert.equal(state.config.workspaces[0].bash,'disabled');
  await editWorkspace();$('workspace-bash').value='approve';$('workspace-bash').dispatchEvent(new w.Event('change',{bubbles:true}));await submit('workspace-form');d.querySelector('.save-config').click();await flush();await flush();assert.equal(state.config.workspaces[0].bash,'approve');assert.ok($('workspace-list').textContent.includes('Bash：每次询问'));
  input('public-url','https://new.example.com');await tick();assert.equal($('public-url').value,'https://new.example.com','poll overwrote typed address');
  state.approvals=[{id:'approval-1',workspace:'project',cwd:'.',command:'<img src=x onerror=alert(1)>',expires:new Date(Date.now()+60000).toISOString()}];await tick();
  assert.equal($('approval-list').querySelectorAll('img').length,0,'command rendered as markup');assert.ok($('approval-list').textContent.includes('<img'));
  $('approval-list').querySelector('button').click();await flush();await flush();assert.equal($('approval-section').hidden,true);assert.ok(calls.some(c=>c.path==='/api/approvals/approval-1'&&JSON.parse(c.options.body).allow===true));
  await click('show-credentials');assert.equal($('owner-secret').value,'owner-test');assert.equal($('owner-secret').type,'password');
  await click('rotate');assert.equal($('owner-secret').value,'');assert.equal($('credentials').hidden,true);
  state.config.workspaces.push({name:'other',path:'/work/other',read:true,write:true,bash:'disabled'},{name:'empty-root',path:'/work/empty',read:true,write:false,bash:'disabled'});
  state.audit=[
    {time:'2026-12-04T10:00:00Z',tool:'read',workspace:'project',success:true,milliseconds:1},
    {time:'2026-12-04T10:01:00Z',tool:'bash',workspace:'project',success:false,milliseconds:2,error:'node: command not found\n<img src=x onerror=alert(1)>'},
    {time:'2026-12-04T10:02:00Z',tool:'write',workspace:'other',success:true,milliseconds:3},
    {time:'2026-12-04T10:03:00Z',tool:'read',workspace:'deleted-root',success:false,milliseconds:4},
    {time:'2026-12-04T10:04:00Z',tool:'read',workspace:'',success:false,milliseconds:5,error:'workspace is required'}
  ];await tick();
  assert.equal($('audit-list').querySelectorAll('.audit-entry').length,5);
  assert.equal($('audit-list').querySelectorAll('.audit-group').length,4,'records not grouped by workspace');
  assert.equal($('audit-list').querySelectorAll('.audit-error').length,3,'failure reasons must be visible by default');
  assert.equal($('audit-list').querySelectorAll('img,script').length,0,'error message rendered as HTML');
  assert.ok($('audit-list').textContent.includes('<img'));
  assert.ok([...$('audit-workspace').options].some(o=>o.textContent.includes('deleted-root')),'historical workspace missing');
  const chooseWorkspace=async name=>{$('audit-workspace').value=name===null?'':JSON.stringify(name);$('audit-workspace').dispatchEvent(new w.Event('change',{bubbles:true}));await flush();};
  await chooseWorkspace('project');assert.equal($('audit-list').querySelectorAll('.audit-entry').length,2);assert.equal($('audit-list').querySelectorAll('.audit-error').length,1);assert.ok($('audit-summary').textContent.includes('2 条记录，1 条失败'));
  state.audit.push({time:'2026-12-04T10:05:00Z',tool:'bash',workspace:'other',success:false,milliseconds:6,error:'other workspace error'});await tick();
  assert.equal($('audit-workspace').value,JSON.stringify('project'),'poll reset the workspace filter');assert.equal($('audit-list').querySelectorAll('.audit-entry').length,2);assert.ok(!$('audit-list').textContent.includes('other workspace error'));
  const errorNode=$('audit-list').querySelector('pre');await tick();assert.equal($('audit-list').querySelector('pre'),errorNode,'unchanged polling rebuilt error details');
  await chooseWorkspace('empty-root');assert.equal($('audit-list').querySelectorAll('.audit-entry').length,0);assert.equal($('empty-audit').hidden,false);assert.ok($('empty-audit').textContent.includes('empty-root'));
  await chooseWorkspace('deleted-root');assert.ok($('audit-list').textContent.includes('旧记录没有保存失败原因'));
  state.audit=state.audit.filter(item=>item.workspace!=='deleted-root');await tick();assert.equal($('audit-workspace').value,'','removed empty historical workspace should return to all');
  assert.ok(d.querySelector('[data-page="activity"]').textContent.includes('更新或重启后仍保留'),'history retention copy still says restart clears records');
  state.audit_storage_error='调用记录保存失败，目前仅存在内存中';await tick();assert.equal($('audit-storage-warning').hidden,false);assert.equal($('audit-storage-warning').textContent,state.audit_storage_error);
  state.audit_storage_error='';await tick();assert.equal($('audit-storage-warning').hidden,true);
  state.oauth_storage_error='认证记录保存失败 <img src=x onerror=alert(1)>';await tick();assert.equal($('oauth-storage-warning').hidden,false);assert.equal($('oauth-storage-warning').textContent,state.oauth_storage_error);assert.equal($('oauth-storage-warning').querySelector('img'),null);
  state.oauth_storage_error='';await tick();assert.equal($('oauth-storage-warning').hidden,true);
  await click('logout');assert.equal($('app').hidden,true);assert.equal(w.sessionStorage.getItem('webgemini-admin'),null);
  assert.equal($('audit-list').children.length,0,'logout kept audit details in the view');
  console.log('UI PASS: workspace grouping/filtering, visible failure reasons, legacy records, polling selection, HTML escaping, login/settings/approval/rotation/logout');
  w.close();
})().catch(err=>{console.error(err);process.exitCode=1;w.close();});
