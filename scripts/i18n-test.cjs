// DOM tests only: synthetic data, no browser or account access.
const assert=require('node:assert/strict');
const fs=require('node:fs');
const {JSDOM}=require(process.env.JSDOM_MODULE||'/cache/ui/node_modules/jsdom');
const html=fs.readFileSync('internal/bridge/web/index.html','utf8');
const bundle='window.WebGeminiMessages='+fs.readFileSync('internal/bridge/web/locales.json','utf8')+';\n'+fs.readFileSync('internal/bridge/web/i18n.js','utf8');
const app=fs.readFileSync('internal/bridge/web/app.js','utf8');
const flush=()=>new Promise(resolve=>setImmediate(resolve));
async function settled(){await flush();await flush();}
function harness(saved,browser='en-US'){
  const dom=new JSDOM(html,{url:'http://127.0.0.1:8766',runScripts:'outside-only'}),w=dom.window,$=id=>w.document.getElementById(id);
  Object.defineProperty(w.navigator,'language',{value:browser});
  if(saved)w.localStorage.setItem('webgemini-language',saved);
  w.setInterval=()=>1;w.confirm=()=>true;
  w.HTMLDialogElement.prototype.showModal=function(){this.open=true;};
  w.HTMLDialogElement.prototype.close=function(){this.open=false;};
  const state={config:{listen:'127.0.0.1:8765',admin_listen:'127.0.0.1:8766',public_url:'https://example.test',bash_path:'/bin/bash',timeout_seconds:0,workspaces:[{name:'project',path:'C:/Projects/测试项目',read:true,write:true,bash:'allow'}],redirect_uris:[],tunnel:{provider:'ngrok',executable:'ngrok',port:7000,server:'',cert:'',key:''}},approvals:[{id:'approval-test',workspace:'project',cwd:'.',command:"printf '成功'",expires:'2030-01-01T10:00:00Z'}],audit:[{tool:'read',workspace:'成功',time:'2026-01-01T10:00:00Z',success:false,milliseconds:1,error:'Permission denied.\nC:/Projects/测试项目'}],tunnel:{running:false,log:"raw log 成功"}};
  const calls=[];
  w.fetch=async(path,options={})=>{
    calls.push({path,options});
    if(options.headers.Authorization!=='Bearer admin-test')return{ok:false,status:401,json:async()=>({error:'Invalid admin key'})};
    let data=structuredClone(state);
    if(path==='/api/credentials')data={owner:'owner-test',bearer:'bearer-test',client_id:'client-test',client_secret:'client-secret-test'};
    if(path==='/api/state'&&options.headers['Accept-Language']==='zh-CN')data.audit[0].error='操作权限不足。\nC:/Projects/测试项目';
    return{ok:true,status:200,json:async()=>data};
  };
  w.eval(bundle);w.eval(app);
  return{dom,w,$,calls};
}
(async()=>{
  const h=harness(),{w,$,calls}=h;
  assert.equal(w.document.documentElement.lang,'en');
  assert.equal($('login-form').querySelector('h1').textContent,'Connect your local workspace');
  assert.equal($('workspace-path').placeholder,'C:/Projects/my-project');
  $('admin-token').value='admin-test';$('login-form').dispatchEvent(new w.Event('submit',{bubbles:true,cancelable:true}));await settled();
  assert.equal($('page-title').textContent,'Workspaces');
  assert.match($('workspace-list').textContent,/Bash: Always allow/);
  assert.match($('workspace-list').textContent,/C:\/Projects\/测试项目/);
  assert.match($('approval-list').textContent,/printf '成功'/);
  assert.match($('audit-list').textContent,/成功/,'user workspace label was translated');
  assert.equal($('tunnel-log').textContent,'raw log 成功');
  assert.equal(calls[0].options.headers['Accept-Language'],'en');
  $('public-url').value='https://unsaved.example.test';$('public-url').dispatchEvent(new w.Event('input',{bubbles:true}));
  $('add-workspace').click();$('workspace-name').value='new-workspace';$('workspace-path').value='C:/Projects/未保存';$('workspace-write').checked=true;$('workspace-bash').value='approve';
  $('show-credentials').click();await settled();assert.equal($('owner-secret').value,'owner-test');
  $('audit-workspace').value=JSON.stringify('成功');$('audit-workspace').dispatchEvent(new w.Event('change'));
  const selector=w.document.querySelector('[data-language-select]');selector.value='zh-CN';selector.dispatchEvent(new w.Event('change'));await settled();
  assert.equal(w.document.documentElement.lang,'zh-CN');
  assert.equal($('page-title').textContent,'开放目录');
  assert.equal($('public-url').value,'https://unsaved.example.test');
  assert.equal($('workspace-name').value,'new-workspace');assert.equal($('workspace-path').value,'C:/Projects/未保存');
  assert.equal($('workspace-dialog').open,true);assert.equal($('workspace-write').checked,true);assert.equal($('workspace-bash').value,'approve');
  assert.equal($('owner-secret').value,'owner-test');assert.equal($('credentials').hidden,false);
  assert.equal($('audit-workspace').value,JSON.stringify('成功'));
  assert.match($('approval-list').textContent,/printf '成功'/);
  assert.equal(calls.filter(call=>call.options.method==='PUT'||call.options.method==='POST').length,0,'language switch changed server settings or approvals');
  selector.value='en';selector.dispatchEvent(new w.Event('change'));await settled();
  assert.equal($('workspace-dialog-title').textContent,'Add workspace');
  assert.match($('audit-summary').textContent,/records, 1 failed/);
  assert.match($('audit-list').textContent,/Permission denied/);
  assert.equal(w.localStorage.getItem('webgemini-language'),'en');
  assert.equal(w.sessionStorage.getItem('webgemini-admin'),'admin-test');
  $('logout').click();assert.equal(w.localStorage.getItem('webgemini-language'),'en');assert.equal(w.sessionStorage.getItem('webgemini-admin'),null);
  w.close();
  const persisted=harness('en','zh-CN');assert.equal(persisted.w.document.documentElement.lang,'en');persisted.w.close();
  const chinese=harness(undefined,'zh-CN');assert.equal(chinese.w.document.documentElement.lang,'zh-CN');chinese.w.close();
  console.log('I18N PASS: auto/manual language, persisted preference, UI and dates, user data, unsaved forms, credentials, approval and filter preservation');
})().catch(error=>{console.error(error);process.exitCode=1;});
