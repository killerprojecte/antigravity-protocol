// Optional DOM and HTTP regression check for the embedded panel.
// Requires Node.js and jsdom 31.2.0 (resolve via NODE_PATH if installed outside this repository).
// Uses a local fixture server; no Google account or external API is contacted.
import {createRequire} from 'node:module';
const require=createRequire(import.meta.url);
const fs=require('node:fs'),http=require('node:http'),assert=require('node:assert/strict');
const {JSDOM,VirtualConsole}=require('jsdom');
const source=fs.readFileSync(new URL('../internal/gateway/dashboard.go',import.meta.url),'utf8');
const html=source.slice(source.indexOf('`')+1,source.lastIndexOf('`'));
let trace={enabled:false,connections:0,active_connections:0,ready:false};
let now=Date.parse('2026-12-12T07:42:00Z');
let holdQuota=true,pendingQuotas=[],quotaGets=0,quotaPosts=0,startCalls=0,stopCalls=0,downloads=0,downloadNames=[];
const quotaResult={accounts:[{account_id:'a',email:'alpha@example.test',fetched_at:'2026-12-12T08:30:00Z',groups:[{display_name:'Gemini',description:'Shared model quota',buckets:[{display_name:'Gemini',window:'5 hours',remaining_percent:97.98725843429565,remaining_percent_display:'97.99',reset_time:'2026-12-12T10:00:00Z'},{window:'Weekly',remaining_percent:0,reset_time:'2026-12-15T13:42:00Z'},{display_name:'Quota A',window:'Daily',remaining_percent:40,reset_time:'2026-12-12T07:41:00Z'},{display_name:'Quota B',window:'Daily',remaining_percent:60}]},{display_name:'Count-based quota',buckets:[{window:'Daily',remaining_amount:'29'},{window:'Monthly',remaining_amount:0}]},{display_name:'Unknown and disabled',buckets:[{window:'Unknown'},{window:'Disabled',disabled:true,remaining_percent:20}]},{display_name:'Plan information',description:'Upgrade information from the service',buckets:[]}]},{account_id:'b',email:'beta@example.test',error:'Please sign in again.'}]};
function send(res,data,status=200){res.writeHead(status,{'Content-Type':'application/json'});res.end(JSON.stringify(data))}
const server=http.createServer(async(req,res)=>{
if(req.headers.authorization!=='Bearer fixture-key'){send(res,{error:{message:'Invalid key'}},401);return}
if(req.url==='/admin/status'){send(res,{route:'ccpa',active_responses:2});return}
if(req.url==='/admin/accounts'){send(res,{accounts:[{id:'a',email:'alpha@example.test',track:'consumer',default:true},{id:'b',email:'beta@example.test',track:'consumer',default:false}]});return}
if(req.url==='/admin/quotas'||req.url==='/admin/quotas/refresh'){if(req.method==='POST')quotaPosts++;else quotaGets++;if(holdQuota)pendingQuotas.push(res);else send(res,quotaResult);return}
if(req.url==='/admin/trace/status'){send(res,trace);return}
if(req.url==='/admin/trace/start'){startCalls++;const last=trace.session_id?{...trace}:undefined;trace={enabled:true,session_id:'capture-'+startCalls,started_at:'2026-12-12T08:00:00Z',connections:0,active_connections:0,ready:false,...(last?{last_stopped:last}:{})};await new Promise(r=>setTimeout(r,80));send(res,trace);return}
if(req.url==='/admin/trace/stop'){stopCalls++;trace={...trace,enabled:false,stopped_at:'2026-12-12T08:45:00Z',ready:trace.active_connections===0};delete trace.last_stopped;send(res,trace);return}
if(req.url.startsWith('/admin/trace/download/')){downloads++;res.writeHead(200,{'Content-Type':'application/zip'});res.end(Buffer.from('UEsFBgAAAAAAAAAAAAAAAAAAAAAAAA==','base64'));return}
send(res,{error:{message:'Not found'}},404);
});
let dom;
const delay=ms=>new Promise(r=>setTimeout(r,ms));
async function until(condition,label){for(let i=0;i<600;i++){if(condition())return;await delay(10)}throw new Error('Timed out: '+label)}
(async()=>{
await new Promise(r=>server.listen(0,'127.0.0.1',r));const origin='http://127.0.0.1:'+server.address().port;
const errors=[];const virtualConsole=new VirtualConsole();virtualConsole.on('jsdomError',e=>errors.push(e.message));
function open(){return new JSDOM(html,{url:origin,runScripts:'dangerously',pretendToBeVisual:true,virtualConsole,beforeParse(window){window.Date.now=()=>now;window.fetch=(path,options)=>fetch(new URL(path,origin),options);window.AbortController=AbortController;window.URL.createObjectURL=()=> 'blob:fixture';window.URL.revokeObjectURL=()=>{};window.HTMLAnchorElement.prototype.click=function(){downloadNames.push(this.download)};window.confirm=()=>true}})}
dom=open();let window=dom.window,$=id=>window.document.getElementById(id);
function setKey(value){$('key').value=value;$('key').dispatchEvent(new window.Event('input'))}
setKey('fixture-key');$('refresh').click();
await until(()=>$('accounts').textContent.includes('alpha@example.test')&&!$('traceStart').disabled,'accounts before quota');
assert.ok($('accounts').textContent.includes('Loading quota…'));
assert.ok([...window.document.querySelectorAll('#accounts button')].find(x=>x.textContent==='Use'&&!x.disabled));
await until(()=>pendingQuotas.length>0,'quota request');holdQuota=false;pendingQuotas.splice(0).forEach(r=>send(r,quotaResult));
await until(()=>$('accounts').textContent.includes('97.99%'),'quota result');
for(const value of ['0.00%','40.00%','60.00%','29 remaining','0 remaining','Quota info unavailable','Upgrade information from the service','Please sign in again.'])assert.ok($('accounts').textContent.includes(value),value);
assert.equal(window.document.querySelectorAll('progress').length,4);
assert.ok(!$('accounts').textContent.includes('20.00%'));
assert.equal(quotaGets,1);
const periods=[...window.document.querySelectorAll('.quota-period')];
assert.deepEqual(periods.slice(0,4).map(x=>x.textContent),['5h','7d','1d','1d']);
assert.equal(periods[0].title,'5 hours');assert.equal(periods[1].title,'Weekly');
assert.ok(periods.some(x=>x.textContent==='Monthly'&&x.title==='Monthly'),'variable-length periods are kept as reported');
assert.ok(periods.some(x=>x.textContent==='Unknown'),'unknown periods are not inferred');
const clocks=[...window.document.querySelectorAll('.quota-countdown')];
assert.equal(clocks[0].textContent,'Resets in 2h18m');assert.equal(clocks[1].textContent,'Resets in 3d6h');
assert.equal(clocks[2].textContent,'Awaiting quota refresh');
assert.equal(window.document.querySelector('.quota-reset time').dateTime,'2026-12-12T10:00:00Z');
const meter=window.document.querySelector('progress'),reportedValue=meter.value;
assert.equal(window.getComputedStyle(meter).height,'8px','quota progress is visible');
assert.ok(meter.getAttribute('aria-valuetext').includes('remaining'));
now+=19*60*1000;await until(()=>clocks[0].textContent==='Resets in 1h59m','local countdown tick');
assert.equal(quotaGets,1,'clock ticks do not fetch quota');assert.equal(quotaPosts,0);
now=Date.parse('2026-12-12T10:00:00Z');await until(()=>clocks[0].textContent==='Awaiting quota refresh','quota reset boundary');
assert.equal(meter.value,reportedValue,'expired quota does not become 100 percent');
assert.ok($('accounts').textContent.includes('97.99% remaining'));
assert.equal(quotaGets,1);assert.equal(quotaPosts,0);
$('traceStart').click();$('traceStart').click();await until(()=>$('traceBadge').textContent==='Recording','start');assert.equal(startCalls,1);
trace.connections=2;trace.active_connections=1;
await until(()=>$('traceStatus').textContent.includes('2 connections'),'poll');
$('traceStop').click();await until(()=>$('traceStatus').textContent.includes('Finishing 1 existing connection'),'drain');assert.equal($('traceDownload').disabled,true);
trace.active_connections=0;trace.ready=true;await until(()=>!$('traceDownload').disabled,'ready');
assert.equal(quotaGets,1,'trace does not refetch quotas');
$('traceDownload').click();await until(()=>downloadNames.length===1,'download');assert.equal(downloadNames[0],'antigravity-trace-capture-1.zip');assert.equal(downloads,1);
window.close();dom=open();window=dom.window;$=id=>window.document.getElementById(id);setKey('fixture-key');$('refresh').click();
await until(()=>!$('traceDownload').disabled,'reload recovery');assert.ok($('traceArchive').textContent.includes('capture-1'));
$('traceStart').click();await until(()=>$('traceBadge').textContent==='Recording','new trace');assert.equal($('traceDownload').disabled,false);assert.ok($('traceArchive').textContent.includes('capture-1'));
holdQuota=true;await until(()=>!$('quotaRefresh').disabled,'quota button');$('quotaRefresh').click();await until(()=>pendingQuotas.length>0,'force refresh');
setKey('different-key');assert.ok(!$('accounts').textContent.includes('alpha@example.test'));
holdQuota=false;pendingQuotas.splice(0).forEach(r=>send(r,quotaResult));await delay(100);
assert.ok(!$('accounts').textContent.includes('alpha@example.test'),'stale old quota discarded');assert.equal($('traceStart').disabled,true);
assert.ok(!$('example').textContent.includes('\n+'),'curl example is valid');assert.deepEqual(errors,[]);
console.log(JSON.stringify({passed:true,quotaGets,quotaPosts,startCalls,stopCalls,downloads,scenarios:['slow quota leaves accounts and trace responsive','percent,zero,count,missing,disabled,duplicate windows and information groups','cycle badges preserve original labels','remaining bars and absolute reset times','local countdown and reset expiry without quota requests','trace start double click','stop waits for active connections','authenticated ZIP download','reload restores stopped session','new capture retains previous ZIP','key change rejects stale quota response','curl example']},null,2));
window.close();server.close();
})().catch(e=>{console.error(e);dom?.window.close();server.closeAllConnections();server.close();process.exitCode=1});
