'use strict';
(() => {
  const catalog=window.WebGeminiMessages, storageKey='webgemini-language';
  const messages={...catalog.ui,...catalog.server}, reverse=new Map(Object.entries(messages).map(([zh,en])=>[en,zh]));
  const normalize=value=>value==='zh-CN'||String(value).toLowerCase().startsWith('zh')?'zh-CN':'en';
  let saved;try{saved=localStorage.getItem(storageKey);}catch{}
  let locale=normalize(saved||navigator.language||'en');
  const original=source=>reverse.get(source)||source;
  function t(source,params={}){
    const zh=original(source),template=locale==='en'?(messages[zh]||zh):zh;
    return template.replace(/\{(\w+)\}/g,(match,key)=>Object.hasOwn(params,key)?String(params[key]):match);
  }
  function message(source){
    return String(source||'').split('\n').map(line=>{
      const zh=original(line);if(messages[zh])return t(zh);
      if(locale==='en')for(const rule of catalog.serverPatterns){const pattern=new RegExp(rule.pattern);if(pattern.test(line))return line.replace(pattern,rule.replacement);}
      return line;
    }).join('\n');
  }
  // Capture only initial static DOM nodes. Never walk or translate runtime user
  // names, paths, commands, secrets, or file/error details inserted by the app.
  const staticText=[],staticAttributes=[];
  const walker=document.createTreeWalker(document.documentElement,NodeFilter.SHOW_TEXT);
  while(walker.nextNode()){
    const node=walker.currentNode,raw=node.nodeValue,source=original(raw.trim());
    if(messages[source])staticText.push({node,raw,source});
  }
  for(const node of document.querySelectorAll('[placeholder],[aria-label],[title]')){
    for(const name of ['placeholder','aria-label','title']){
      const value=node.getAttribute(name);if(value&&messages[original(value)])staticAttributes.push({node,name,source:original(value)});
    }
  }
  function apply(){
    document.documentElement.lang=locale;
    for(const item of staticText)if(item.node.isConnected)item.node.nodeValue=item.raw.replace(item.raw.trim(),t(item.source));
    for(const item of staticAttributes)if(item.node.isConnected)item.node.setAttribute(item.name,t(item.source));
    for(const select of document.querySelectorAll('[data-language-select]'))select.value=locale;
  }
  function setLocale(value){
    locale=normalize(value);try{localStorage.setItem(storageKey,locale);}catch{}
    apply();window.dispatchEvent(new CustomEvent('webgemini-languagechange',{detail:{locale}}));
  }
  window.I18n={t,message,get locale(){return locale;},setLocale};
  for(const select of document.querySelectorAll('[data-language-select]'))select.addEventListener('change',()=>setLocale(select.value));
  apply();
})();
