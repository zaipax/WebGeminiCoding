// Isolated test Chromium only. Never attaches to a user's browser/account.
const fs = require('node:fs');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/opt/coztest/node_modules/playwright');
const input = JSON.parse(fs.readFileSync(0,'utf8'));
(async()=>{
  const browser = await chromium.launch({headless:true,args:['--no-sandbox','--disable-dev-shm-usage']});
  try {
    const page = await browser.newPage({ignoreHTTPSErrors:true});
    const errors=[];
    page.on('console',message=>{if(message.type()==='error')errors.push(message.text().replace(/https?:\/\/[^\s"']+/g, value=>value.split('?')[0]));});
    const response=await page.goto(input.authorizeURL);
    if(response.status()!==200)throw new Error('Authorization page returned '+response.status());
    await page.locator('#secret').fill(input.ownerSecret);
    await page.getByRole('button',{name:'允许连接',exact:true}).click();
    try { await page.waitForURL(url=>url.origin+url.pathname===input.expectedURL,{timeout:8000}); }
    catch(error) { throw new Error('Stayed on '+new URL(page.url()).pathname+'; browser errors: '+errors.join(' | ')); }
    await page.getByText('Connection complete',{exact:true}).waitFor();
    console.log('PASS: consent click completed callback navigation');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error.message);process.exitCode=1;});
