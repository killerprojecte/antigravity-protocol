package gateway

const dashboard = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Antigravity Protocol</title>
<style>
:root{color-scheme:dark;--bg:#0c111a;--panel:#141d2b;--border:#2a3a50;--text:#e4edf8;--muted:#a4b4c8;--accent:#93c5fd;--good:#86efac;--warn:#fbbf24;--error:#fca5a5}*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:15px/1.6 system-ui,sans-serif}main{max-width:1140px;margin:48px auto;padding:0 24px}h1{font-size:32px;letter-spacing:-1px;margin:0}h2{font-size:20px;margin:0 0 16px}.eyebrow{color:var(--accent);font-size:12px;letter-spacing:2px;text-transform:uppercase}.muted{color:var(--muted)}section{background:var(--panel);border:1px solid var(--border);border-radius:14px;padding:24px;margin-top:20px}input,textarea,button{font:inherit;border-radius:7px;border:1px solid var(--border);padding:9px 12px}input,textarea{background:var(--bg);color:var(--text);max-width:100%}textarea{width:100%;min-height:90px}button{background:var(--accent);color:#0c1726;cursor:pointer;font-weight:600}button.secondary{background:transparent;color:var(--text)}button:disabled{opacity:.45;cursor:default}button:focus-visible,input:focus-visible,textarea:focus-visible,a:focus-visible{outline:2px solid var(--accent);outline-offset:3px}.row{display:flex;gap:12px;align-items:center;flex-wrap:wrap}.fill{flex:1;min-width:180px}.section-heading{margin-bottom:14px}.section-heading h2{margin:0}code{color:var(--accent);overflow-wrap:anywhere}a{color:var(--accent)}pre{white-space:pre-wrap;overflow-wrap:anywhere}table{width:100%;border-collapse:collapse}td,th{padding:14px 10px;text-align:left;border-bottom:1px solid var(--border);vertical-align:top}th{font-size:12px;color:var(--muted);font-weight:600}td:first-child,th:first-child{padding-left:0}.account-name{font-weight:600;overflow-wrap:anywhere}.account-meta{font-size:12px;color:var(--muted)}.account-actions{display:flex;gap:8px;flex-wrap:wrap}.account-actions button{font-size:13px;padding:5px 9px}small{color:var(--muted)}#message{white-space:pre-wrap;color:var(--error)}label{display:block;margin:12px 0 6px}details{margin-top:14px}.quota-cell{min-width:280px}.quota-group+.quota-group{border-top:1px solid var(--border);margin-top:12px;padding-top:10px}.quota-group-name{font-size:13px;font-weight:650;margin-bottom:6px}.quota-bucket{margin-top:8px}.quota-line{display:flex;justify-content:space-between;gap:14px;align-items:baseline}.quota-label{display:flex;gap:7px;align-items:center;flex-wrap:wrap;font-size:12px;color:var(--muted)}.quota-period{display:inline-block;border:1px solid var(--border);border-radius:5px;padding:1px 7px;background:var(--bg);color:var(--accent);font-size:12px;font-weight:700;white-space:nowrap}.quota-value{font-weight:650;white-space:nowrap;font-variant-numeric:tabular-nums}.quota-value.low{color:var(--warn)}.quota-value.empty{color:var(--error)}.quota-value.unknown{color:var(--muted);font-size:13px}.quota-meter{display:block;width:100%;height:8px;border:0;border-radius:4px;overflow:hidden;background:var(--border);accent-color:var(--accent);margin:8px 0}.quota-meter::-webkit-progress-bar{background:var(--border);border-radius:4px}.quota-meter::-webkit-progress-value{background:var(--accent);border-radius:4px}.quota-meter::-moz-progress-bar{background:var(--accent);border-radius:4px}.quota-detail{font-size:11px;color:var(--muted);overflow-wrap:anywhere}.quota-reset{display:flex;gap:4px 12px;align-items:baseline;flex-wrap:wrap;margin-top:5px}.quota-countdown{font-size:12px;color:var(--muted);font-variant-numeric:tabular-nums}.quota-countdown.expired{color:var(--warn)}.quota-error{color:var(--error);font-size:13px}.quota-updated{font-size:11px;color:var(--muted);margin-top:10px}.badge{display:inline-flex;gap:7px;align-items:center;border:1px solid var(--border);border-radius:999px;padding:3px 10px;font-size:12px;font-weight:650}.badge::before{content:'';height:6px;width:6px;border-radius:50%;background:var(--muted)}.badge.recording{color:var(--good);border-color:#35604a}.badge.recording::before{background:var(--good)}.badge.draining{color:var(--warn);border-color:#625529}.badge.draining::before{background:var(--warn)}#traceStatus,#traceArchive,#traceError{overflow-wrap:anywhere}#traceError{color:var(--error)}#traceArchive{font-size:13px}#quotaStatus{font-size:12px;margin:0 0 12px}.trace-note{font-size:12px;margin-bottom:0}@media(max-width:700px){main{margin-top:24px;padding:0 14px}section{padding:18px}.table{overflow:auto}.quota-cell{min-width:240px}td,th{padding:12px 8px}.section-heading{align-items:flex-start}h1{font-size:28px}}
</style></head><body><main>
<p class="eyebrow">OpenCode · Pi · Responses API</p><h1>Antigravity Protocol</h1><p class="muted">Connect your Google account, then point your agent to this gateway. Native protocol profile: CLI ` + NativeVersion + `.</p>
<section><h2>Gateway connection</h2><div class="row"><input class="fill" id="key" type="password" autocomplete="off" aria-label="Gateway API key" placeholder="Gateway API key (if configured)"><button id="refresh">Connect / refresh</button></div><p>API base URL: <code id="base"></code></p><div id="status" class="muted" role="status">Enter your gateway key to load accounts. Local gateways without a key can connect directly.</div></section>
<section><div class="row section-heading"><h2 class="fill">Concurrency window</h2><span id="concurrencyValue" class="badge">— / —</span></div><p id="concurrencyStatus" class="muted" role="status">Connect to inspect active and queued model requests.</p><progress id="concurrencyMeter" max="8" value="0" style="width:100%;height:10px;margin:8px 0 14px"></progress><div class="row"><label for="concurrencyLimit" style="margin:0">Max concurrent requests</label><input id="concurrencyLimit" type="number" min="1" max="1024" step="1" style="width:120px" disabled><button id="concurrencySave" disabled>Update limit</button></div></section>
<section><h2>Google login</h2><p class="muted">Open the authorization page, sign in, then paste the final callback URL below. The CLI also supports automatic localhost callbacks.</p><div class="row"><button id="login" disabled>Start Google login</button><label><input type="checkbox" id="unified"> Unified login</label><label><input type="checkbox" id="default" checked> Set as default</label></div><p id="authorize" hidden><a id="authlink" target="_blank" rel="noopener noreferrer">Open Google authorization</a></p><div id="paste" hidden><label for="callback">Callback URL or authorization code</label><textarea id="callback" autocomplete="off" spellcheck="false"></textarea><div class="row"><button id="complete">Complete login</button><button class="secondary" id="cancel">Cancel login</button></div></div></section>
<section><div class="row section-heading"><h2 class="fill">Accounts</h2><button class="secondary" id="quotaRefresh" disabled>Refresh quotas</button><button class="secondary" id="models" disabled>Load models</button></div><p id="quotaStatus" class="muted">Quota is reported by Antigravity for each signed-in account.</p><div class="table"><table><thead><tr><th>Account</th><th>Quota remaining</th><th>Actions</th></tr></thead><tbody id="accounts"><tr><td colspan="3" class="muted">Connect to load accounts.</td></tr></tbody></table></div><details id="modeldetails"><summary>Model catalog</summary><pre id="modellist"></pre></details></section>
<section><div class="row section-heading"><h2 class="fill">Connection tracing</h2><span id="traceBadge" class="badge">Off</span></div><p class="muted">Capture a temporary interval of Responses ↔ Gemini traffic. Each connection has one file, numbered from 0 in connection order. Stop the capture to download a ZIP.</p><div class="row"><button id="traceStart" disabled>Start trace</button><button id="traceStop" class="secondary" disabled>Stop trace</button><button id="traceDownload" class="secondary" disabled>Download ZIP</button></div><p id="traceStatus" class="muted" role="status">Connect to check trace status.</p><p id="traceArchive" class="muted" hidden></p><p id="traceError" role="status" hidden></p><p class="muted trace-note">Includes request and response bodies, prompts, tool arguments, and model output.</p></section>
<section><h2>Connection example</h2><pre id="example"></pre><p class="muted">Use the CLI <code>client-config</code> command to generate OpenCode or Pi configuration from your account's model catalog.</p></section><p id="message" role="status" aria-live="polite"></p>
</main><script>
const $=id=>document.getElementById(id);
let loginID='',connected=false,connectionVersion=0,quotaVersion=0,quotaController=null,quotaLoading=false;
let accountList=[],quotaByAccount=new Map(),quotaCells=new Map();
let traceState={},traceBusy=false,downloadBusy=false,tracePollTimer=null,traceRequestVersion=0;
let concurrencyPollTimer=null,concurrencyRequestVersion=0,concurrencyBusy=false;
$('base').textContent=location.origin+'/v1';
$('example').textContent='curl '+location.origin+'/v1/responses \\\n  -H "Authorization: Bearer $AGP_API_KEY" \\\n  -H "Content-Type: application/json" \\\n  -d \'{"model":"MODEL_FROM_CATALOG","input":"Hello","stream":true}\'';

function headers(){const result={'X-Agp-Admin':'1'};if($('key').value)result.Authorization='Bearer '+$('key').value;return result}
async function api(path,method='GET',body,signal){const h=headers();if(body!==undefined)h['Content-Type']='application/json';const response=await fetch(path,{method,headers:h,body:body===undefined?undefined:JSON.stringify(body),signal});let data;try{data=await response.json()}catch{throw new Error('The gateway returned an invalid response ('+response.status+').')}if(!response.ok)throw new Error(data.error?.message||'Request failed ('+response.status+').');return data}
async function action(fn){$('message').textContent='';try{await fn()}catch(e){if(e.name!=='AbortError')$('message').textContent=e.message}}
function element(tag,text,className){const e=document.createElement(tag);if(text!==undefined)e.textContent=text;if(className)e.className=className;return e}
function dateText(value){const date=new Date(value);return Number.isNaN(date.getTime())?String(value):date.toLocaleString()}
function accountText(text){const cell=element('td',text,'muted');cell.colSpan=3;$('accounts').replaceChildren(element('tr'));$('accounts').firstChild.appendChild(cell)}
function quotaPeriod(label){const raw=String(label||'').trim();const aliases={'5h':'5h','5 hours':'5h','5 hour':'5h','weekly':'7d','week':'7d','7 days':'7d','7d':'7d','daily':'1d','day':'1d','1 day':'1d','24 hours':'1d','24h':'1d','1d':'1d','hourly':'1h'};const key=raw.toLowerCase();return Object.hasOwn(aliases,key)?aliases[key]:raw}
function quotaResetText(resetAt,now){const remaining=resetAt-now;if(remaining<=0)return 'Awaiting quota refresh';const minutes=Math.floor(remaining/60000),days=Math.floor(minutes/1440),hours=Math.floor(minutes%1440/60);return 'Resets in '+(days?days+'d'+hours+'h':hours?hours+'h'+minutes%60+'m':minutes?minutes+'m':'<1m')}
function updateQuotaCountdowns(){const now=Date.now();for(const clock of document.querySelectorAll('.quota-countdown')){const resetAt=Number(clock.dataset.resetAt),text=quotaResetText(resetAt,now);if(clock.textContent!==text)clock.textContent=text;clock.classList.toggle('expired',resetAt<=now)}}

function renderQuota(accountID){
  const cell=quotaCells.get(accountID);if(!cell)return;cell.replaceChildren();
  const quota=quotaByAccount.get(accountID);
  if(!quota){cell.appendChild(element('span',quotaLoading?'Loading quota…':'Quota unavailable','muted'));return}
  if(quota.error){cell.appendChild(element('div',quota.error,'quota-error'));return}
  if(quota.description)cell.appendChild(element('div',quota.description,'quota-detail'));
  if(!quota.groups?.length){if(!quota.description)cell.appendChild(element('span','No quota data reported','muted'));return}
  for(const group of quota.groups){
    const block=element('div',undefined,'quota-group');block.appendChild(element('div',group.display_name||'Quota','quota-group-name'));
    if(group.description)block.appendChild(element('div',group.description,'quota-detail'));
    if(!group.buckets?.length&&!group.description)block.appendChild(element('div','No quota buckets reported','quota-detail'));
    for(const bucket of group.buckets||[]){
      const item=element('div',undefined,'quota-bucket');
      const period=quotaPeriod(bucket.window),label=[bucket.display_name,bucket.window].filter(Boolean).join(' · ')||bucket.id||'Quota';
      const line=element('div',undefined,'quota-line'),labels=element('span',undefined,'quota-label');
      if(period){const badge=element('span',period,'quota-period');badge.title=String(bucket.window);labels.appendChild(badge)}
      if(bucket.display_name&&bucket.display_name!==bucket.window&&bucket.display_name!==period)labels.appendChild(element('span',bucket.display_name));
      if(!labels.childNodes.length)labels.textContent=bucket.id||'Quota';line.appendChild(labels);
      const hasPercent=typeof bucket.remaining_percent==='number'&&Number.isFinite(bucket.remaining_percent);
      const hasAmount=bucket.remaining_amount!==null&&bucket.remaining_amount!==undefined&&String(bucket.remaining_amount).trim()!=='';
      let value,style='quota-value',percent=null;
      if(bucket.disabled){value='Disabled';style+=' unknown'}
      else if(hasPercent){percent=bucket.remaining_percent;value=(bucket.remaining_percent_display??percent.toFixed(2))+'% remaining';if(percent<=0)style+=' empty';else if(percent<=20)style+=' low'}
      else if(hasAmount){value=String(bucket.remaining_amount)+' remaining'}
      else{value='Quota info unavailable';style+=' unknown'}
      line.appendChild(element('span',value,style));item.appendChild(line);
      if(percent!==null){const meter=element('progress',undefined,'quota-meter');meter.max=100;meter.value=Math.max(0,Math.min(100,percent));meter.setAttribute('aria-label',(group.display_name||'Quota')+' '+label+' remaining');meter.setAttribute('aria-valuetext',value);item.appendChild(meter)}
      if(bucket.reset_time){const resetAt=Date.parse(bucket.reset_time),reset=element('div',undefined,'quota-reset');if(Number.isFinite(resetAt)){const clock=element('span',undefined,'quota-countdown');clock.dataset.resetAt=String(resetAt);reset.appendChild(clock);const absolute=element('time',dateText(bucket.reset_time),'quota-detail');absolute.dateTime=bucket.reset_time;absolute.title='Quota reset time';reset.appendChild(absolute)}else reset.appendChild(element('span','Reset time: '+String(bucket.reset_time),'quota-detail'));item.appendChild(reset)}
      else item.appendChild(element('div','Reset time not reported','quota-detail'));
      if(bucket.description)item.appendChild(element('div',bucket.description,'quota-detail'));
      block.appendChild(item);
    }
    cell.appendChild(block);
  }
  if(quota.fetched_at)cell.appendChild(element('div','Updated '+dateText(quota.fetched_at),'quota-updated'));
  updateQuotaCountdowns();
}

function renderAccounts(accounts){
  accountList=accounts;quotaCells=new Map();$('accounts').replaceChildren();
  if(!accounts.length){accountText('No accounts yet. Sign in with Google above.');return}
  for(const account of accounts){
    const tr=element('tr');const name=element('td');name.appendChild(element('div',account.email||account.id,'account-name'));
    const meta=[account.track,account.unified?'Unified':null,account.default?'Default account':null].filter(Boolean).join(' · ');name.appendChild(element('div',meta,'account-meta'));tr.appendChild(name);
    const cell=element('td',undefined,'quota-cell');quotaCells.set(account.id,cell);tr.appendChild(cell);
    const actions=element('td');const row=element('div',undefined,'account-actions');
    if(!account.default){const use=element('button','Use','secondary');use.onclick=()=>action(async()=>{use.disabled=true;try{await api('/admin/accounts/'+encodeURIComponent(account.id)+'/default','POST',{});await refresh()}finally{use.disabled=false}});row.appendChild(use)}
    const remove=element('button','Remove','secondary');remove.onclick=()=>action(async()=>{if(!confirm('Remove this account from the gateway?'))return;remove.disabled=true;try{await api('/admin/accounts/'+encodeURIComponent(account.id),'DELETE');quotaByAccount.delete(account.id);await refresh()}finally{remove.disabled=false}});row.appendChild(remove);actions.appendChild(row);tr.appendChild(actions);$('accounts').appendChild(tr);renderQuota(account.id);
  }
}

async function loadQuotas(force=false){
  if(!connected)return;
  if(quotaController)quotaController.abort();const controller=new AbortController();quotaController=controller;
  const version=++quotaVersion,connection=connectionVersion;quotaLoading=true;$('quotaRefresh').disabled=true;$('quotaStatus').textContent='Refreshing account quotas…';
  for(const account of accountList)renderQuota(account.id);
  try{
    const result=await api(force?'/admin/quotas/refresh':'/admin/quotas',force?'POST':'GET',force?{}:undefined,controller.signal);
    if(version!==quotaVersion||connection!==connectionVersion)return;
    quotaByAccount=new Map((result.accounts||[]).map(q=>[q.account_id,q]));
    const failures=(result.accounts||[]).filter(q=>q.error).length;
    $('quotaStatus').textContent=failures?'Some accounts could not refresh. Details are shown with each account.':'Quota groups, remaining balances, and reset times are reported by Antigravity.';
  }catch(e){
    if(e.name==='AbortError'||version!==quotaVersion||connection!==connectionVersion)return;
    $('quotaStatus').textContent='Quota refresh failed: '+e.message;
    for(const account of accountList)if(!quotaByAccount.has(account.id))quotaByAccount.set(account.id,{error:e.message});
  }finally{
    if(version===quotaVersion&&connection===connectionVersion){quotaLoading=false;quotaController=null;$('quotaRefresh').disabled=!connected||!accountList.length;for(const account of accountList)renderQuota(account.id)}
  }
}

function stoppedTrace(){return traceState.last_stopped||(!traceState.enabled&&traceState.session_id?traceState:null)}
function renderTrace(state){
  if(state)traceState=state;
  const t=traceState,stopped=stoppedTrace(),draining=stopped&&stopped.active_connections>0;
  $('traceStart').disabled=!connected||traceBusy||!!t.enabled;
  $('traceStop').disabled=!connected||traceBusy||!t.enabled;
  $('traceDownload').disabled=!connected||downloadBusy||!stopped?.ready;
  $('traceDownload').textContent=downloadBusy?'Downloading…':'Download ZIP';
  $('traceBadge').textContent=t.enabled?'Recording':draining?'Finishing':'Off';$('traceBadge').className='badge'+(t.enabled?' recording':draining?' draining':'');
  if(!connected){$('traceStatus').textContent='Connect to check trace status.'}
  else if(t.enabled){$('traceStatus').textContent='Recording · '+t.connections+' connections · '+(t.active_connections||0)+' active'+(t.started_at?' · started '+dateText(t.started_at):'')}
  else if(draining){$('traceStatus').textContent='Capture stopped. Finishing '+stopped.active_connections+' existing connection'+(stopped.active_connections===1?'':'s')+' before the ZIP is ready.'}
  else if(stopped?.ready){$('traceStatus').textContent='Capture stopped · '+stopped.connections+' connections · ZIP ready to download.'}
  else{$('traceStatus').textContent='Trace is off. Start a capture before reproducing the request.'}
  $('traceArchive').hidden=!stopped;
  if(stopped)$('traceArchive').textContent='Latest stopped capture: '+stopped.session_id+' · '+stopped.connections+' connections'+(stopped.ready?' · ready':' · finishing '+(stopped.active_connections||0)+' connections');
  const errors=[t.error,stopped?.error].filter((v,i,a)=>v&&a.indexOf(v)===i);$('traceError').hidden=!errors.length;$('traceError').textContent=errors.join('\n');
}

function scheduleTracePoll(delay){clearTimeout(tracePollTimer);if(connected)tracePollTimer=setTimeout(pollTrace,delay)}
async function pollTrace(){
  if(!connected||traceBusy)return;const connection=connectionVersion,version=++traceRequestVersion;
  try{const state=await api('/admin/trace/status');if(connection!==connectionVersion||version!==traceRequestVersion)return;renderTrace(state)}
  catch(e){if(connection===connectionVersion&&version===traceRequestVersion){$('traceStatus').textContent='Could not refresh trace status: '+e.message;$('traceStart').disabled=true;$('traceStop').disabled=true;$('traceDownload').disabled=true}}
  finally{if(connection===connectionVersion&&version===traceRequestVersion)scheduleTracePoll(traceState.enabled||stoppedTrace()?.active_connections>0?2000:10000)}
}
async function changeTrace(operation){
  if(traceBusy||!connected)return;clearTimeout(tracePollTimer);++traceRequestVersion;const connection=connectionVersion;traceBusy=true;renderTrace();
  try{const state=await api('/admin/trace/'+operation,'POST',{});if(connection===connectionVersion)renderTrace(state)}
  finally{traceBusy=false;if(connected){renderTrace();scheduleTracePoll(0)}}
}

function renderConcurrency(stats,syncInput=false){
  if(!connected||!stats){$('concurrencyValue').textContent='— / —';$('concurrencyStatus').textContent='Connect to inspect active and queued model requests.';$('concurrencyMeter').value=0;$('concurrencyLimit').disabled=true;$('concurrencySave').disabled=true;return}
  const inUse=Number(stats.in_use)||0,limit=Math.max(1,Number(stats.limit)||8),queued=Number(stats.queued)||0;
  $('concurrencyValue').textContent=inUse+' / '+limit;
  $('concurrencyStatus').textContent=inUse+' / '+limit+' slots in use'+(queued?' · '+queued+' queued':' · 0 queued');
  $('concurrencyMeter').max=limit;$('concurrencyMeter').value=Math.min(inUse,limit);
  $('concurrencyLimit').disabled=concurrencyBusy;$('concurrencySave').disabled=concurrencyBusy;
  if(syncInput||document.activeElement!==$('concurrencyLimit'))$('concurrencyLimit').value=String(limit);
}
function scheduleConcurrencyPoll(delay){clearTimeout(concurrencyPollTimer);if(connected)concurrencyPollTimer=setTimeout(pollConcurrency,delay)}
async function pollConcurrency(){
  if(!connected||concurrencyBusy)return;const connection=connectionVersion,version=++concurrencyRequestVersion;
  try{const stats=await api('/admin/concurrency');if(connection!==connectionVersion||version!==concurrencyRequestVersion)return;renderConcurrency(stats)}
  catch(e){if(connection===connectionVersion&&version===concurrencyRequestVersion)$('concurrencyStatus').textContent='Could not refresh concurrency status: '+e.message}
  finally{if(connection===connectionVersion&&version===concurrencyRequestVersion)scheduleConcurrencyPoll(2000)}
}
async function saveConcurrency(){
  if(!connected||concurrencyBusy)return;
  const value=Number($('concurrencyLimit').value);
  if(!Number.isInteger(value)||value<1||value>1024){$('message').textContent='Max concurrent requests must be an integer between 1 and 1024.';return}
  clearTimeout(concurrencyPollTimer);++concurrencyRequestVersion;const connection=connectionVersion;concurrencyBusy=true;$('concurrencyLimit').disabled=true;$('concurrencySave').disabled=true;
  try{const stats=await api('/admin/concurrency','POST',{max_concurrency:value});if(connection===connectionVersion){renderConcurrency(stats,true);$('message').textContent='Saved max concurrency '+stats.limit+' (persisted across restarts).'}}
  finally{concurrencyBusy=false;if(connected){$('concurrencyLimit').disabled=false;$('concurrencySave').disabled=false;scheduleConcurrencyPoll(2000)}}
}

async function refresh(){
  const version=++connectionVersion;++quotaVersion;++traceRequestVersion;++concurrencyRequestVersion;clearTimeout(tracePollTimer);clearTimeout(concurrencyPollTimer);if(quotaController)quotaController.abort();quotaLoading=false;quotaByAccount=new Map();traceState={};
  connected=false;$('refresh').disabled=true;$('status').textContent='Connecting…';$('login').disabled=true;$('models').disabled=true;$('quotaRefresh').disabled=true;renderTrace();renderConcurrency();
  try{
    const [status,accounts]=await Promise.all([api('/admin/status'),api('/admin/accounts')]);
    if(version!==connectionVersion)return;
    connected=true;$('status').textContent='Connected · '+String(status.route||'').toUpperCase()+' · '+status.active_responses+' active responses';$('login').disabled=false;$('models').disabled=!accounts.accounts?.length;
    renderConcurrency(status.concurrency||{in_use:0,limit:status.max_concurrency||8,queued:0},true);
    quotaLoading=!!accounts.accounts?.length;renderAccounts(accounts.accounts||[]);
    if(accountList.length)void loadQuotas();else $('quotaStatus').textContent='Quota will appear after an account is added.';
    void pollTrace();
    scheduleConcurrencyPoll(2000);
  }catch(e){if(version===connectionVersion){$('status').textContent='Connection failed: '+e.message;accountText('Connect to load accounts.');throw e}}
  finally{if(version===connectionVersion)$('refresh').disabled=false}
}

$('key').addEventListener('input',()=>{connected=false;++connectionVersion;++quotaVersion;++traceRequestVersion;++concurrencyRequestVersion;clearTimeout(tracePollTimer);clearTimeout(concurrencyPollTimer);if(quotaController)quotaController.abort();quotaLoading=false;quotaByAccount=new Map();accountList=[];quotaCells=new Map();traceState={};renderTrace();renderConcurrency();$('login').disabled=true;$('models').disabled=true;$('quotaRefresh').disabled=true;$('refresh').disabled=false;accountText('Connect to load accounts.');$('status').textContent='Key changed. Connect to load this gateway.';loginID='';$('callback').value='';$('paste').hidden=true;$('authorize').hidden=true;$('modellist').textContent='';$('modeldetails').open=false});
$('key').addEventListener('keydown',e=>{if(e.key==='Enter'&&!$('refresh').disabled)void action(refresh)});
$('refresh').onclick=()=>action(refresh);
$('quotaRefresh').onclick=()=>action(()=>loadQuotas(true));
$('login').onclick=()=>action(async()=>{const version=connectionVersion;$('login').disabled=true;try{if(loginID)await api('/admin/login/'+encodeURIComponent(loginID),'DELETE');const v=await api('/admin/login','POST',{unified:$('unified').checked,make_default:$('default').checked});if(version!==connectionVersion)return;loginID=v.login_id;$('authlink').href=v.authorization_url;$('authorize').hidden=false;$('paste').hidden=false;$('callback').value='';$('message').textContent='Authorization link ready. Open it to continue.'}finally{if(version===connectionVersion)$('login').disabled=!connected}});
$('complete').onclick=()=>action(async()=>{$('complete').disabled=true;try{const v=await api('/admin/login/'+encodeURIComponent(loginID)+'/complete','POST',{callback:$('callback').value.trim()});$('callback').value='';loginID='';$('paste').hidden=true;$('authorize').hidden=true;await refresh();$('message').textContent='Signed in as '+(v.account.email||v.account.id)}finally{$('complete').disabled=false}});
$('cancel').onclick=()=>action(async()=>{if(loginID)await api('/admin/login/'+encodeURIComponent(loginID),'DELETE');loginID='';$('callback').value='';$('paste').hidden=true;$('authorize').hidden=true});
$('models').onclick=()=>action(async()=>{$('models').disabled=true;try{const result=await api('/admin/models');$('modellist').textContent=result.models.map(m=>m.id+'  '+(m.name||'')).join('\n');$('modeldetails').open=true}finally{$('models').disabled=!connected||!accountList.length}});
$('traceStart').onclick=()=>action(()=>changeTrace('start'));
$('traceStop').onclick=()=>action(()=>changeTrace('stop'));
$('concurrencySave').onclick=()=>action(saveConcurrency);
$('concurrencyLimit').addEventListener('keydown',e=>{if(e.key==='Enter'&&!$('concurrencySave').disabled)void action(saveConcurrency)});
$('traceDownload').onclick=()=>action(async()=>{
  const stopped=stoppedTrace();if(downloadBusy||!stopped?.ready)return;const id=stopped.session_id,connection=connectionVersion;downloadBusy=true;renderTrace();
  try{const response=await fetch('/admin/trace/download/'+encodeURIComponent(id),{headers:headers()});if(!response.ok){let data;try{data=await response.json()}catch{}throw new Error(data?.error?.message||'Trace download failed ('+response.status+').')}
    const blob=await response.blob();if(connection!==connectionVersion)return;const url=URL.createObjectURL(blob),link=element('a');link.href=url;link.download='antigravity-trace-'+id+'.zip';document.body.appendChild(link);link.click();link.remove();setTimeout(()=>URL.revokeObjectURL(url),1000);
  }finally{downloadBusy=false;renderTrace();scheduleTracePoll(0)}
});
setInterval(()=>{if(connected&&!document.hidden)updateQuotaCountdowns()},1000);
document.addEventListener('visibilitychange',()=>{if(!document.hidden&&connected){updateQuotaCountdowns();if(!traceBusy)scheduleTracePoll(0);if(!concurrencyBusy)scheduleConcurrencyPoll(0)}});
</script></body></html>`
