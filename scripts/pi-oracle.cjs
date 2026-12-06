// Generate expected results by executing the pinned, unmodified Pi tool bodies.
// Test-only adapter replaces UI/schema/agent plumbing; never used by the Go app.
const fs=require('node:fs');const path=require('node:path');const {pathToFileURL}=require('node:url');const {stripTypeScriptTypes}=require('node:module');
const root=process.cwd(),dir=process.env.PI_ORACLE_DIR||'/cache/oracle';fs.mkdirSync(dir,{recursive:true});
const manifest=JSON.parse(fs.readFileSync('third_party/pi/reference.json','utf8').replace(/^\uFEFF/,''));
const {createHash}=require('node:crypto');
for(const entry of manifest.files){const data=fs.readFileSync(path.join('third_party/pi/upstream',entry.file));if(createHash('sha256').update(data).digest('hex')!==entry.sha256)throw Error('Upstream checksum mismatch: '+entry.file);}
function adapt(name){
  const source=fs.readFileSync(path.join('third_party/pi/upstream',name+'.ts'),'utf8');
  let code=stripTypeScriptTypes(source,{mode:'strip'});
  code=code.replace(/^import[\s\S]*?from\s+["']([^"']+)["'];/gm,(statement,spec)=>{
    if(['fs','fs/promises','path','util','diff'].includes(spec))return statement;
    if(spec.endsWith('/truncate.ts')||spec==='./truncate.ts')return statement.replace(spec,'./truncate.mjs');
    if(spec.endsWith('/edit-diff.ts')||spec==='./edit-diff.ts')return statement.replace(spec,'./edit-diff.mjs');
    if(spec.endsWith('/text.ts'))return statement.replace(spec,'./text.mjs');
    if(spec==='typebox')return 'const Type=new Proxy({}, {get:()=>()=>({})});';
    if(spec.endsWith('/path-utils.ts'))return 'const resolveToCwd=(p,cwd)=>p.startsWith("/")?p:cwd+"/"+p;const resolveReadPathAsync=async(p,cwd)=>resolveToCwd(p,cwd);';
    if(spec.endsWith('/file-mutation-queue.ts'))return 'const withFileMutationQueue=async(p,f)=>f();';
    if(spec.endsWith('/mime.ts'))return 'const detectSupportedImageMimeTypeFromFile=async()=>undefined;';
    if(spec.endsWith('/image-process.ts'))return 'const processImage=async()=>{throw Error("Oracle image adapter is intentionally disabled")};';
    if(spec.includes('/renderers/'))return 'const readRenderers={},writeRenderers={},editRenderers={};';
    if(spec.endsWith('/tool-definition-wrapper.ts'))return 'const wrapToolDefinition=x=>x;';
    throw Error('Unreviewed upstream dependency '+spec);
  });fs.writeFileSync(path.join(dir,name+'.mjs'),code);
}
for(const name of ['truncate','text','edit-diff','read','write','edit'])adapt(name);
(async()=>{
  const trunc=await import(pathToFileURL(path.join(dir,'truncate.mjs')));
  const read=await import(pathToFileURL(path.join(dir,'read.mjs')));
  const edit=await import(pathToFileURL(path.join(dir,'edit.mjs')));
  const write=await import(pathToFileURL(path.join(dir,'write.mjs')));
  const cases=[];
  function record(kind,name,input,result,error){cases.push({kind,name,input,...(error?{error}:{result})});}
  const truncInputs=['','hello\n','a\nb\n',Array.from({length:2002},(_,i)=>'line '+i).join('\n'),'x'.repeat(51201),'中'.repeat(18000)+'\n\n','prefix\n'+'😀'.repeat(14000)+'\n','a'.repeat(51200)+'\n'];
  for(const [i,text] of truncInputs.entries())for(const tail of [false,true])record('truncate',i+'-'+tail,{text,tail},tail?trunc.truncateTail(text):trunc.truncateHead(text));
  const readInputs=[{text:''},{text:'hello\nworld\n'},{text:'hello\nworld\n',offset:2,limit:1},{text:'hello\nworld\n',limit:0},{text:'a\nb\nc',limit:-1},{text:'a\nb\nc',limit:-.5},{text:'a\nb\nc\nd',offset:1.5,limit:1.7},{text:'a\n',offset:4},{text:'\uFEFF中文\r\nnext\n',limit:1},{text:Array.from({length:2100},(_,i)=>'L'+i).join('\n')},{text:'x'.repeat(51201)},{text:'x'.repeat(51200)+'\n'},{text:'中'.repeat(18000)+'\nnext'},{text:'a\n'.repeat(2000)},{text:'a\n'.repeat(2001)}];
  readInputs.push({text:'',bytes:[255,255,226,130]},{text:'',bytes:[239,187,191,255,255,10],limit:-.5});
  for(const [i,input] of readInputs.entries()){
    const bytes=Buffer.from(input.bytes||input.text);const ops={access:async()=>{},readFile:async()=>bytes,async *createReadStream(){for(let p=0;p<bytes.length;p+=4093)yield bytes.subarray(p,p+4093);}};
    const def=read.createReadToolDefinition('/fixture',{operations:ops});const args={path:'file.txt'};if('offset'in input)args.offset=input.offset;if('limit'in input)args.limit=input.limit;
    try{const r=await def.execute('test',args);record('read',String(i),input,{text:r.content[0].text,...(r.details?{details:r.details}:{})});}catch(e){record('read',String(i),input,null,e.message);}
  }
  const editInputs=[
    {text:'hello\nworld\n',edits:[{oldText:'world',newText:'Gemini'}]},
    {text:'alpha\nbeta\ngamma\n',edits:[{oldText:'gamma',newText:'third'},{oldText:'alpha',newText:'first'}]},
    {text:'abc def',edits:[{oldText:'abc',newText:'def'},{oldText:'def',newText:'XYZ'}]},
    {text:'abc def',edits:[{oldText:'abc',newText:'x'},{oldText:'bc',newText:'y'}]},
    {text:'same same',edits:[{oldText:'same',newText:'x'}]},
    {text:'hello',edits:[{oldText:'missing',newText:'x'}]},
    {text:'hello',edits:[{oldText:'hello',newText:'hello'}]},
    {text:'hello',edits:[{oldText:'',newText:'hello'}]},
    {text:'\uFEFFone\r\ntwo\r\nthree\r\n',edits:[{oldText:'two\n',newText:'changed\nextra\n'}]},
    {text:'one\r\ntwo\nthree\rfour',edits:[{oldText:'two\n',newText:'changed\nextra\n'}]},
    {text:'one\rtwo\rthree',edits:[{oldText:'two',newText:'changed\nextra'}]},
    {text:'keep “quotes”  \nchange “word”  \nlast — line   \n',edits:[{oldText:'change "word"',newText:'new "word"'}]},
    {text:'Ｆｕｌｌ width\nuntouched\n',edits:[{oldText:'Full width',newText:'normal'}]},
    {text:'a\nb\nc',edits:[{oldText:'b\n',newText:''}]},
    {text:'中文第一行\n第二行\n第三行\n',edits:[{oldText:'第二行',newText:'新的第二行'}]},
    {text:'first\n'+Array.from({length:100},(_,i)=>'unchanged '+i).join('\n')+'\nlast\n',edits:[{oldText:'first',newText:'start'},{oldText:'last',newText:'end'}]},
    {text:'a',edits:[{oldText:'a',newText:'b\n'}]},
    {text:'a\n',edits:[{oldText:'a\n',newText:''}]},
    {text:' hi ',edits:[{oldText:' ',newText:'x'}]},
    {text:'a\nb ',edits:[{oldText:'b ',newText:'B'},{oldText:'missing',newText:'x'}]},
  ];
  for(let i=0;i<16;i++){
    const text=Array.from({length:90},(_,j)=>'line '+j+' 中文 '+i).join(i%2?'\r\n':'\n')+'\n';
    editInputs.push({text,edits:[{oldText:'line '+(10+i)+' 中文 '+i,newText:'changed '+i+'\nextra'},{oldText:'line '+(70-i)+' 中文 '+i,newText:'last '+i}]});
  }
  for(const [i,input] of editInputs.entries()){
    let written;const ops={access:async()=>{},readFile:async()=>Buffer.from(input.text),writeFile:async(p,s)=>{written=s}};
    const def=edit.createEditToolDefinition('/fixture',{operations:ops});
    try{const r=await def.execute('test',{path:'file.txt',edits:input.edits});record('edit',String(i),input,{text:r.content[0].text,details:r.details,written});}catch(e){record('edit',String(i),input,null,e.message);}
  }
  let written;const w=write.createWriteToolDefinition('/fixture',{operations:{mkdir:async()=>{},writeFile:async(p,s)=>{written=s}}});const result=await w.execute('test',{path:'nested/file.txt',content:'中文\n'});record('write','0',{content:'中文\n'},{text:result.content[0].text,written});
  fs.mkdirSync('internal/bridge/testdata',{recursive:true});fs.writeFileSync('internal/bridge/testdata/pi-fixtures.json',JSON.stringify({commit:manifest.commit,cases},null,2)+'\n');
  console.log('Generated '+cases.length+' cases from Pi '+manifest.commit);
})().catch(error=>{console.error(error);process.exitCode=1;});
