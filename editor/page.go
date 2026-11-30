package editor

import (
	"net/http"
	"strconv"
	"strings"
)

// The page: one self-contained HTML document (no external JS / CSS / fonts). Every value from the server is put in
// with textContent / value / option text only, never innerHTML. Script and style run under a per-response nonce.

func (s *Server) handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		errJSON(w, http.StatusNotFound, "not found")
		return
	}
	if !onlyMethod(w, r, http.MethodGet) {
		return
	}
	nonce := randHex(16)
	body := []byte(strings.ReplaceAll(pageHTML, "{{NONCE}}", nonce))
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+"'; "+
		"connect-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

const pageHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>Balance editor</title>
<style nonce="{{NONCE}}">
:root{--bg:#fff;--fg:#1b1b1b;--mut:#666;--line:#ddd;--acc:#2a7a3b;--err:#b3261e;--warn:#8a5a00;--card:#f6f6f6;--chg:#fff4cc}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#9a9a9a;--line:#333;--acc:#5fc46f;--err:#ff6b60;--warn:#e0b050;--card:#1f2228;--chg:#3a3320}}
*{box-sizing:border-box}
body{margin:0;padding:12px 16px 90px;background:var(--bg);color:var(--fg);font:14px/1.4 system-ui,sans-serif;max-width:900px}
h1{font-size:17px;margin:0 0 8px}h2{font-size:15px;margin:14px 0 6px}
.box{border:1px solid var(--line);border-radius:8px;padding:8px 10px;margin:8px 0;font-size:13px;background:var(--card)}
.warnbox{border-color:var(--warn)}.warnbox b{color:var(--warn)}
.mut{color:var(--mut);font-size:12px}.err{color:var(--err)}.ok{color:var(--acc)}.wtxt{color:var(--warn);font-size:12px}
input,select,button{font:inherit;color:var(--fg);background:var(--bg);border:1px solid var(--line);border-radius:6px;padding:6px 8px}
button{cursor:pointer}button.pri{background:var(--acc);color:#fff;border:0}button:disabled{opacity:.5;cursor:default}
.row{display:flex;flex-wrap:wrap;gap:8px;align-items:center;margin:6px 0}
.grow{flex:1 1 160px;min-width:0}
.tabs button{border-radius:6px 6px 0 0}.tabs button.on{background:var(--acc);color:#fff;border-color:var(--acc)}
details.rec{border:1px solid var(--line);border-radius:8px;margin:6px 0;padding:4px 8px}
details.rec>summary{cursor:pointer;padding:4px 0}
.grp{margin:6px 0 2px;font-weight:600;font-size:13px}
.fld{display:grid;grid-template-columns:1fr auto;gap:2px 8px;border-top:1px solid var(--line);padding:6px 0}
.fld .vals{font-size:12px;color:var(--mut)}
.fld.chg{background:var(--chg)}
.fld .ctl{display:flex;gap:4px;align-items:center;grid-column:1/3}
.fld .ctl input,.fld .ctl select{flex:1 1 auto;min-width:0;max-width:100%}
table{border-collapse:collapse;width:100%;font-size:12px}td,th{border-bottom:1px solid var(--line);padding:4px;text-align:left;vertical-align:top}
.bar{position:fixed;left:0;right:0;bottom:0;background:var(--bg);border-top:1px solid var(--line);padding:8px 16px;display:flex;flex-wrap:wrap;gap:8px;align-items:center}
.hide{display:none}
</style></head><body>
<h1>Balance editor</h1>
<div id="login" class="hide"><div class="box">
<div class="row"><input id="pw" type="password" class="grow" autocomplete="current-password" placeholder="Editor password"><button id="lb" class="pri">Log in</button></div>
<div id="lmsg" class="err"></div></div></div>
<div id="app" class="hide">
<div class="row"><label class="mut" for="mode">Mode</label><select id="mode"></select><span id="dirnote" class="mut grow"></span><button id="logout">Log out</button></div>
<div class="box warnbox"><b>Publishing applies to every player</b> on their next Wi-Fi visit. Two players in a modded battle need the
same overlay, or they will not be paired. Test changes with a scratch folder first when you can.</div>
<details class="box"><summary>What this page cannot change</summary><ul class="mut">
<li>New species beyond 256, new 3D models or sprites</li><li>More than 5 moves per vivosaur</li>
<li>Stats above 255 or values outside each field's range</li><li>New damage formulas or new abilities</li>
<li>Names and other text</li><li>Player save data</li></ul>
<div class="mut">Those need a new signed package (or are impossible).</div></details>
<div id="pub" class="box"></div>
<div class="tabs row" id="tabs"></div>
<div id="view"></div>
</div>
<div id="bar" class="bar hide"><span id="bstat" class="grow mut"></span><button id="save">Save draft</button><button id="publish" class="pri">Publish</button></div>
<script nonce="{{NONCE}}">
(function(){
"use strict";
var S={csrf:"",modes:[],mode:"default",d:null,draft:new Map(),dirty:false,problems:[],diff:[],tab:0,q:"",fq:"",only:false,open:new Set(),limit:40};
function $(id){return document.getElementById(id)}
function el(tag,props){var e=document.createElement(tag);props=props||{};for(var k in props){var v=props[k];
 if(k==="cls")e.className=v;else if(k.slice(0,2)==="on")e.addEventListener(k.slice(2),v);else e[k]=v}
 for(var i=2;i<arguments.length;i++){var c=arguments[i];if(c==null)continue;e.appendChild(typeof c==="string"||typeof c==="number"?document.createTextNode(String(c)):c)}return e}
function clear(e){while(e.firstChild)e.removeChild(e.firstChild);return e}
function hex(n){return "0x"+("0"+n.toString(16)).slice(-2)}
function key(f,id,fl){return f+":"+id+":"+fl}
function api(method,path,body){
 var h={"X-CSRF-Token":S.csrf};if(body!==undefined)h["Content-Type"]="application/json";
 return fetch(path,{method:method,headers:h,credentials:"same-origin",body:body===undefined?undefined:JSON.stringify(body)}).then(function(r){
  return r.json().catch(function(){return {}}).then(function(j){if(r.status===401){showLogin("Session expired: log in again.");throw new Error("login")}return {ok:r.ok,status:r.status,j:j}})})}
function showLogin(msg){$("app").className="hide";$("bar").className="bar hide";$("login").className="";$("lmsg").textContent=msg||""}
$("lb").addEventListener("click",login);$("pw").addEventListener("keydown",function(e){if(e.key==="Enter")login()});
function login(){var pw=$("pw").value;$("lb").disabled=true;
 fetch("/ed/login",{method:"POST",headers:{"Content-Type":"application/json"},credentials:"same-origin",body:JSON.stringify({password:pw})})
 .then(function(r){return r.json().catch(function(){return {}}).then(function(j){$("lb").disabled=false;$("pw").value="";
  if(!r.ok){$("lmsg").textContent=j.error||"Login failed";return}start()})}).catch(function(){$("lb").disabled=false;$("lmsg").textContent="Server unreachable"})}
$("logout").addEventListener("click",function(){api("POST","/ed/logout",{}).then(function(){S.csrf="";showLogin("Logged out.")})});
function start(){fetch("/ed/session",{credentials:"same-origin"}).then(function(r){if(!r.ok){showLogin("");return null}return r.json()}).then(function(j){
 if(!j)return;S.csrf=j.csrf;S.modes=j.modes||[];$("login").className="hide";$("app").className="";$("bar").className="bar";
 $("dirnote").textContent=j.live_dir?"Writes to the LIVE table folder (players get it).":"Writes to a scratch folder (players do not get it).";
 var m=clear($("mode"));S.modes.forEach(function(x){m.appendChild(el("option",{value:x,textContent:x}))});
 if(!S.modes.length){clear($("view")).appendChild(el("div",{cls:"box err"},"No catalog found: put VDEE.base.json (or VDEE.<mode>.base.json) in the catalog folder."));return}
 if(S.modes.indexOf(S.mode)<0)S.mode=S.modes[0];m.value=S.mode;load()})}
$("mode").addEventListener("change",function(){if(S.dirty&&!confirm("Discard unsaved draft changes?")){$("mode").value=S.mode;return}S.mode=$("mode").value;load()});
function load(){api("GET","/ed/data?mode="+encodeURIComponent(S.mode)).then(function(r){
 if(!r.ok){clear($("view")).appendChild(el("div",{cls:"box err"},r.j.error||"Load failed"));return}
 var d=r.j;S.d=d;S.draft=new Map();d.draft.rows.forEach(function(x){S.draft.set(key(x.file,x.id,x.field),x.value)});
 S.problems=d.problems;S.diff=d.diff;S.dirty=false;S.F={};S.recs=[d.records["0"]||[],d.records["1"]||[]];
 d.fields.forEach(function(f){S.F[f.file+":"+f.field]=f});S.live=new Map();d.live.rows.forEach(function(x){S.live.set(key(x.file,x.id,x.field),x.value)});
 S.std=d.standard_moves;S.stdSet=new Set(S.std);render()}).catch(function(){})}
function rec(f,id){return S.recs[f][id]}
function baseOf(f,id,fl){var r=rec(f,id);if(!r)return undefined;var v=r.base[String(fl)];return v}
function liveOf(f,id,fl){var k=key(f,id,fl);return S.live.has(k)?S.live.get(k):baseOf(f,id,fl)}
function curOf(f,id,fl){var k=key(f,id,fl);return S.draft.has(k)?S.draft.get(k):baseOf(f,id,fl)}
function fmt(v){return v===undefined||v===null?"-":String(v)}
function moveName(id){var r=S.recs[1][id];return r?r.name:"?"}
function setDraft(f,id,fl,v){var k=key(f,id,fl);if(v===null)S.draft.delete(k);else S.draft.set(k,v);S.dirty=true;updBar()}
function updBar(){var n=S.draft.size;$("bstat").textContent=n+" draft rows"+(S.dirty?" (unsaved)":"")+" - "+S.problems.length+" problem(s)";
 var p=S.d&&S.d.publish.enabled;$("publish").disabled=!p||S.dirty||n===0||S.problems.length>0}
function render(){var d=S.d,p=clear($("pub"));
 var lv=d.live;p.appendChild(el("div",null,"Live overlay: ",lv.exists?(lv.invalid?"INVALID ("+lv.invalid+")":"serial "+lv.serial+", crc "+lv.crc+", "+lv.rows.length+" rows"):"none (base values)"));
 p.appendChild(el("div",{cls:"mut"},"Package counter "+d.package.counter+", tail pool "+d.package.tail_pool_bytes+" bytes, table "+String(d.package.table_sha256).slice(0,12)+"..."));
 if(!d.publish.enabled)p.appendChild(el("div",{cls:"err"},d.publish.reason));
 if(d.draft.error)p.appendChild(el("div",{cls:"err"},d.draft.error+" - the rows shown are the live overlay; Save draft replaces the file."));
 var t=clear($("tabs"));["Species","Moves","What changes for players","History"].forEach(function(n,i){t.appendChild(el("button",{cls:S.tab===i?"on":"",textContent:n,onclick:function(){S.tab=i;render()}}))});
 updBar();var v=clear($("view"));if(S.tab<2)renderList(v,S.tab);else if(S.tab===2)renderDiff(v);else renderHist(v)}
function problemsFor(f,id,fl){return S.problems.filter(function(e){return e.file===f&&e.id===id&&(fl===undefined||e.field===fl)})}
function renderList(v,f){
 var q=el("input",{type:"search",cls:"grow",placeholder:f?"Move name or id":"Species name or id",value:S.q,oninput:function(){S.q=q.value;S.limit=40;list()}});
 var fq=el("input",{type:"search",cls:"grow",placeholder:"Field filter (e.g. lp, move, support)",value:S.fq,oninput:function(){S.fq=fq.value;list()}});
 var only=el("input",{type:"checkbox",checked:S.only,onchange:function(){S.only=only.checked;list()}});
 v.appendChild(el("div",{cls:"row"},q,fq,el("label",{cls:"mut"},only," only changed")));
 if(S.problems.length){var pb=el("div",{cls:"box err"},el("b",null,"Problems (the console would refuse the whole overlay):"));
  S.problems.slice(0,30).forEach(function(e){var r=e.file===0||e.file===1?rec(e.file,e.id):null;pb.appendChild(el("div",null,(r?r.name+" #"+e.id+": ":"")+e.reason))});v.appendChild(pb)}
 var box=el("div");v.appendChild(box);
 function list(){clear(box);var qs=S.q.trim().toLowerCase(),n=0,shown=0;
  S.recs[f].forEach(function(r){if(!r||!Object.keys(r.base).length)return;
   if(qs&&r.name.toLowerCase().indexOf(qs)<0&&String(r.id)!==qs)return;
   var edits=0;S.draft.forEach(function(_,k){if(k.indexOf(f+":"+r.id+":")===0)edits++});
   if(S.only&&!edits)return;n++;if(shown>=S.limit)return;shown++;box.appendChild(recordCard(f,r,edits))});
  if(n>shown)box.appendChild(el("button",{textContent:"Show more ("+(n-shown)+")",onclick:function(){S.limit+=40;list()}}));
  if(!n)box.appendChild(el("div",{cls:"mut"},"Nothing matches."))}
 list()}
function recordCard(f,r,edits){var k=f+":"+r.id,np=problemsFor(f,r.id).length;
 var det=el("details",{cls:"rec",open:S.open.has(k)});
 det.appendChild(el("summary",null,"#"+r.id+" "+r.name+(edits?"  ("+edits+" changed)":"")+(np?"  - "+np+" problem(s)":"")));
 var body=el("div");det.appendChild(body);
 det.addEventListener("toggle",function(){if(det.open){S.open.add(k);fields(body,f,r)}else{S.open.delete(k);clear(body)}});
 if(det.open)fields(body,f,r);return det}
function finalCount(id){var v=curOf(0,id,0x69);return v===undefined?0:v}
function visible(f,r,fl){var F=S.F[f+":"+fl];if(!F)return false;var inBase=r.base[String(fl)]!==undefined,k=key(f,r.id,fl);
 if(S.draft.has(k)||inBase&&F.kind!==12)return true;if(f!==0)return false;
 if(fl>=0x69&&fl<=0x6b)return inBase;
 var c=finalCount(r.id);if(fl>=0x20&&fl<0x28)return fl-0x20<c;if(fl>=0x28&&fl<0x30)return fl-0x28<c;if(fl>=0x64&&fl<0x69)return fl-0x64<c;
 if(fl>=0x30&&fl<0x34)return curOf(0,r.id,0x6a)===1;if(fl>=0x34&&fl<0x38)return curOf(0,r.id,0x6b)===1;return false}
function fields(body,f,r){clear(body);var fq=S.fq.trim().toLowerCase();
 S.d.groups.forEach(function(g){var list=S.d.fields.filter(function(F){return F.file===f&&F.group===g&&visible(f,r,F.field)&&(!fq||F.name.toLowerCase().indexOf(fq)>=0||g.toLowerCase().indexOf(fq)>=0)});
  if(!list.length&&!(g==="appearance"&&f===0&&!fq))return;
  body.appendChild(el("div",{cls:"grp"},g));
  if(g==="structure")body.appendChild(el("div",{cls:"wtxt"},"Move count 1..5 and support toggles. An added move slot needs a move (set its move slot below after saving)."));
  if(g==="appearance"&&f===0){body.appendChild(lookControl(r));return}
  list.forEach(function(F){body.appendChild(fieldRow(f,r,F))})})}
function lookControl(r){var lf=S.d.look_fields,cur=null;
 S.d.look_species.forEach(function(s){if(cur!==null)return;var sr=rec(0,s);if(lf.every(function(fl){return sameW(curOf(0,r.id,fl),sr.base[String(fl)],fl)}))cur=s});
 var sel=el("select",{cls:"grow"});sel.appendChild(el("option",{value:"",textContent:cur===null?"(mixed: not a valid look)":"Looks like #"+cur+" "+rec(0,cur).name}));
 S.d.look_species.forEach(function(s){sel.appendChild(el("option",{value:String(s),textContent:"#"+s+" "+rec(0,s).name}))});
 sel.addEventListener("change",function(){if(sel.value==="")return;var s=+sel.value,sr=rec(0,s);
  lf.forEach(function(fl){setDraft(0,r.id,fl,s===r.id?null:sr.base[String(fl)])});render()});
 var w=el("div",{cls:"fld"+(lf.some(function(fl){return S.draft.has(key(0,r.id,fl))})?" chg":"")},el("div",null,"Appearance (whole set)"),el("div",{cls:"vals"},""),el("div",{cls:"ctl"},sel),
  el("div",{cls:"wtxt"},S.F["0:"+0x71].warn||""));
 problemsFor(0,r.id).filter(function(e){return e.field>=0x70&&e.field<=0x87}).forEach(function(e){w.appendChild(el("div",{cls:"err"},e.reason))});return w}
function sameW(a,b,fl){var F=S.F["0:"+fl];if(a===undefined||b===undefined)return a===b;var m=F&&F.min<0?0xffffffff:(F&&F.max<=255?0xff:(F&&F.max<=0xffff?0xffff:0xffffffff));return ((a>>>0)&m)===((b>>>0)&m)}
function fieldRow(f,r,F){var fl=F.field,k=key(f,r.id,fl),b=baseOf(f,r.id,fl),lv=liveOf(f,r.id,fl),has=S.draft.has(k);
 var ctl=control(f,r,F,has?S.draft.get(k):lv);
 var reset=el("button",{textContent:"x",title:"Remove this draft row",disabled:!has,onclick:function(){setDraft(f,r.id,fl,null);render()}});
 var kind={8:"existing values only",9:"standard move or 0",6:"standard move",10:"appearance",12:"structure",11:"<= move count"}[F.kind]||"";
 var row=el("div",{cls:"fld"+(has?" chg":"")},el("div",null,F.name+" ",el("span",{cls:"mut"},hex(fl)+" "+F.min+".."+F.max+(kind?" - "+kind:""))),
  el("div",{cls:"vals"},"base "+fmt(b)+" / live "+fmt(lv)),el("div",{cls:"ctl"},ctl,reset));
 if(F.warn)row.appendChild(el("div",{cls:"wtxt"},F.warn));
 problemsFor(f,r.id,fl).forEach(function(e){row.appendChild(el("div",{cls:"err"},e.reason))});return row}
function control(f,r,F,cur){var fl=F.field;
 function sel(opts){var s=el("select");s.appendChild(el("option",{value:"",textContent:"(no change: "+fmt(baseOf(f,r.id,fl))+")"}));
  opts.forEach(function(o){s.appendChild(el("option",{value:String(o[0]),textContent:o[1]}))});
  s.value=S.draft.has(key(f,r.id,fl))?String(cur):"";if(s.value===""&&S.draft.has(key(f,r.id,fl)))s.appendChild(el("option",{value:String(cur),textContent:String(cur)+" (not allowed)",selected:true}));
  s.addEventListener("change",function(){setDraft(f,r.id,fl,s.value===""?null:+s.value);render()});return s}
 if(F.kind===6||F.kind===9){var o=F.kind===9?[[0,"0 - none"]]:[];S.std.forEach(function(id){o.push([id,id+" "+moveName(id)])});return sel(o)}
 if(F.kind===8){return sel((S.d.mem_values[String(fl)]||[]).map(function(x){return [x,String(x)]}))}
 if(F.kind===12){var o2=[];for(var i=F.min;i<=F.max;i++)o2.push([i,fl===0x69?i+" moves":(i?"yes":"no")]);return sel(o2)}
 var inp=el("input",{type:"number",min:String(F.min),max:String(F.max),step:"1",value:S.draft.has(key(f,r.id,fl))?String(cur):"",placeholder:fmt(cur)});
 inp.addEventListener("change",function(){var t=inp.value.trim();if(t===""){setDraft(f,r.id,fl,null);render();return}
  var n=Number(t);if(!Number.isInteger(n)||n<F.min||n>F.max){inp.value="";alert("Allowed: "+F.min+".."+F.max);return}setDraft(f,r.id,fl,n);render()});return inp}
function renderDiff(v){v.appendChild(el("div",{cls:"mut"},"Saved draft compared with the live overlay (each value: its row, else the base value). Save the draft to refresh."));
 if(!S.diff.length){v.appendChild(el("div",{cls:"box"},"No difference: publishing would change nothing for players."));return}
 var t=el("table");t.appendChild(el("tr",null,el("th",null,"Record"),el("th",null,"Field"),el("th",null,"Base"),el("th",null,"Live"),el("th",null,"New")));
 S.diff.forEach(function(e){t.appendChild(el("tr",null,el("td",null,(e.file?"move ":"")+"#"+e.id+" "+e.name),el("td",null,e.field_name),el("td",null,fmt(e.base)),el("td",null,fmt(e.live)),el("td",null,fmt(e.new))))});v.appendChild(t)}
function renderHist(v){var lock=S.d.live.lock;
 v.appendChild(el("div",{cls:"row"},el("button",{textContent:"Remove overlay (back to base values)",disabled:!S.d.live.exists,onclick:function(){
  if(!confirm("Remove the overlay for mode "+S.mode+"? Every player gets the base values on their next Wi-Fi visit."))return;
  api("POST","/ed/remove",{mode:S.mode,lock:lock}).then(done)}})));
 v.appendChild(el("div",{cls:"mut"},"Roll back = same rows, new serial: the entry's rows go live again under the next serial number (higher than every serial so far), so every console takes them as an update. The old serial is not reused."));
 var t=el("table");t.appendChild(el("tr",null,el("th",null,"Time (UTC)"),el("th",null,"Serial"),el("th",null,"CRC"),el("th",null,"Rows"),el("th",null,"Summary"),el("th",null,"")));
 S.d.history.forEach(function(h){var b=null;if(!h.removed&&h.valid)b=el("button",{textContent:"Roll back",onclick:function(){
   if(!confirm("Roll back: same rows as serial "+h.serial+", published under a NEW serial. It applies to every player."))return;
   api("POST","/ed/rollback",{mode:S.mode,entry:h.name,lock:lock}).then(done)}});
  t.appendChild(el("tr",null,el("td",null,String(h.time).replace("T"," ").replace("Z","")),el("td",null,h.removed?"-":String(h.serial)),el("td",null,h.crc||"-"),el("td",null,h.removed?"-":String(h.rows)),el("td",null,h.summary),el("td",null,b)))});
 v.appendChild(t)}
function done(r){if(!r.ok){alert(r.j.error||"Failed");if(r.j.problems){S.problems=r.j.problems;render()}return}
 alert("Done."+(r.j.serial?" Serial "+r.j.serial+", crc "+r.j.crc+".":"")+(r.j.warning?"\n\nWarning: "+r.j.warning:""));load()}
$("save").addEventListener("click",function(){var rows=[];S.draft.forEach(function(v,k){var p=k.split(":");rows.push({file:+p[0],id:+p[1],field:+p[2],value:v})});
 $("save").disabled=true;api("POST","/ed/draft",{mode:S.mode,rows:rows}).then(function(r){$("save").disabled=false;
  if(!r.ok){alert(r.j.error||"Save failed");return}S.dirty=false;S.problems=r.j.problems;S.diff=r.j.diff;render()}).catch(function(){$("save").disabled=false})});
$("publish").addEventListener("click",function(){var n=S.diff.length;
 if(!confirm("Publish "+S.draft.size+" rows to mode "+S.mode+"? "+n+" value(s) change for EVERY player on their next Wi-Fi visit."))return;
 api("POST","/ed/publish",{mode:S.mode,lock:S.d.live.lock}).then(done)});
window.addEventListener("beforeunload",function(e){if(S.dirty){e.preventDefault();e.returnValue=""}});
start();
})();
</script></body></html>
`
