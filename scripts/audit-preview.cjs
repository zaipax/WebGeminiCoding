// Isolated visual fixture: no user account, credentials, or workspace files.
const fs=require('node:fs');const http=require('node:http');const path=require('node:path');
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'/opt/browser/node_modules/playwright');
const config={listen:'127.0.0.1:8765',admin_listen:'127.0.0.1:8766',public_url:'',bash_path:'C:/Program Files/Git/bin/bash.exe',timeout_seconds:0,redirect_uris:[],workspaces:[{name:'test',path:'C:/Projects/Test',read:true,write:true,bash:'approve'},{name:'docs',path:'C:/Projects/Docs',read:true,write:false,bash:'disabled'}],tunnel:{provider:'ngrok',executable:'ngrok',server:'',port:7000,cert:'',key:''}};
const audit=[
{time:'2026-12-04T09:41:06Z',tool:'bash',workspace:'test',success:true,milliseconds:4431},
{time:'2026-12-04T09:41:14Z',tool:'read',workspace:'docs',success:true,milliseconds:1},
{time:'2026-12-04T09:51:04Z',tool:'write',workspace:'test',success:true,milliseconds:12},
{time:'2026-12-04T09:51:28Z',tool:'bash',workspace:'test',success:false,milliseconds:5231,error:'命令执行失败（退出码 127）。找不到所需命令，请检查安装和 PATH。\nbash: line 1: missing-helper: command not found'},
{time:'2026-12-04T09:51:48Z',tool:'bash',workspace:'test',success:true,milliseconds:4363},
{time:'2026-12-04T09:52:00Z',tool:'read',workspace:'docs',success:false,milliseconds:1,error:'文件或目录不存在。\nopen docs/guide.md: The system cannot find the file specified.'}
];
const server=http.createServer((req,res)=>{
 if(req.url==='/api/state'){res.setHeader('Content-Type','application/json');res.end(JSON.stringify({config,audit,approvals:[],tunnel:{running:false,log:''}}));return;}
 const name={'/':'index.html','/app.js':'app.js','/style.css':'style.css'}[req.url];if(!name){res.writeHead(404);res.end();return;}
 res.setHeader('Content-Type',name.endsWith('.js')?'text/javascript':name.endsWith('.css')?'text/css':'text/html');res.end(fs.readFileSync(path.join('internal/bridge/web',name)));
});
(async()=>{
 await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));const browser=await chromium.launch({headless:true,args:['--no-sandbox','--disable-dev-shm-usage']});
 try{
  fs.mkdirSync('dist',{recursive:true});const page=await browser.newPage({viewport:{width:1365,height:1050},locale:'zh-CN',timezoneId:'Asia/Shanghai'});await page.addInitScript(()=>sessionStorage.setItem('webgemini-admin','synthetic-preview-token'));await page.goto('http://127.0.0.1:'+server.address().port);await page.getByRole('button',{name:'调用记录',exact:true}).click();await page.locator('.audit-error-text').first().waitFor();await page.screenshot({path:'dist/audit-desktop.png',fullPage:true});
  await page.setViewportSize({width:390,height:844});await page.locator('#audit-workspace').selectOption(JSON.stringify('test'));await page.screenshot({path:'dist/audit-mobile.png',fullPage:true});
  const overflow=await page.evaluate(()=>document.documentElement.scrollWidth>window.innerWidth);if(overflow)throw Error('Mobile page overflows outside its table container');
  console.log('Visual preview saved: desktop and mobile; no page overflow');
 }finally{await browser.close();await new Promise(resolve=>server.close(resolve));}
})().catch(err=>{console.error(err);server.close();process.exitCode=1;});
