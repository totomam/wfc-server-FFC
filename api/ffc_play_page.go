package api

// The page of batch 173 (ffc_play.go). One file, nothing from outside. Everything from the server goes in with textContent only. The
// key comes from the page's own address, the token stays in this tab (sessionStorage).
const ffcPlayHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Play in the browser - Fossil Fighters: Champions</title>
<style>
:root{--bg:#fff;--fg:#1b1b1b;--mut:#666;--line:#ddd;--acc:#2a7a3b;--onacc:#fff;--err:#b3261e;--card:#f5f5f5}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#a0a0a0;--line:#3a3d44;--acc:#5fc46f;--onacc:#10240f;--err:#ff6b60;--card:#1f2228}}
*{box-sizing:border-box}
body{margin:0 auto;padding:14px;background:var(--bg);color:var(--fg);font:16px/1.4 system-ui,sans-serif;max-width:560px}
h1{font-size:19px;margin:0 0 8px}h2{font-size:15px;margin:16px 0 6px}
p{margin:8px 0}.mut{color:var(--mut);font-size:14px}.err{color:var(--err)}
label{display:block;margin:12px 0 4px;font-size:14px;color:var(--mut)}
input,select{width:100%;padding:12px;border:1px solid var(--line);border-radius:8px;background:var(--bg);color:var(--fg);font:inherit}
button{display:block;width:100%;min-height:48px;margin:8px 0 0;padding:10px 14px;border:1px solid var(--line);border-radius:8px;background:var(--card);color:var(--fg);font:inherit;text-align:left;cursor:pointer}
button.go{background:var(--acc);color:var(--onacc);border-color:var(--acc);text-align:center;font-weight:600}
button.on{outline:3px solid var(--acc)}button:disabled{opacity:.55}
button small{display:block;color:var(--mut)}
.row{display:flex;gap:8px}.row>*{flex:1;min-width:0}
.code{font-size:26px;font-weight:700;letter-spacing:1px}
.mon{padding:8px;border:1px solid var(--line);border-radius:8px;margin:6px 0;background:var(--card)}
.mon.ko{opacity:.45}.bar{height:8px;border-radius:4px;background:var(--line);margin-top:5px;overflow:hidden}.bar i{display:block;height:100%;background:var(--acc)}
.top{display:flex;justify-content:space-between;gap:8px}
#say{position:sticky;top:0;background:var(--bg);padding:8px 0;font-weight:600;border-bottom:1px solid var(--line);z-index:1}
#log{font-size:14px;padding-left:18px;margin:6px 0}
[hidden]{display:none!important}
</style></head><body>
<h1>Play in the browser</h1>
<div id="say" role="status" aria-live="polite">Loading...</div>
<section id="start" hidden>
<p class="mut">Battle a player on a DS from here. No account.</p>
<label for="name">Your name (up to 8 letters; the other player sees it)</label>
<input id="name" maxlength="8" autocomplete="off" autocapitalize="words" spellcheck="false">
<div id="roombox"><label for="room">Room</label><select id="room"></select></div>
<label for="team">Your team</label><select id="team"></select>
<button class="go" id="join">Start</button>
</section>
<section id="wait" hidden>
<p>On the DS: add this friend code, then host a friend battle.</p>
<p class="code" id="code"></p><p class="mut" id="codejp"></p>
<p class="mut">Keep this page open. The battle starts here by itself.</p>
</section>
<section id="game" hidden></section>
<button id="leave" hidden>Leave</button>
<script>
(function(){
"use strict";
var $=function(i){return document.getElementById(i)},key=new URLSearchParams(location.search).get("key")||"";
var me=null,view=null,have=0,left=0,leftAt=0,busy=false,timer=0,info=null,actor=0,move=null,three=[],shown=-1,sure=false,fails=0;
try{me=JSON.parse(sessionStorage.getItem("ffcplay")||"null")}catch(e){}
var words={busy:"The server is busy now. Try again in a few minutes.",taken:"Somebody else plays in this room now. Try again later.",bad_name:"Please choose another name: up to 8 letters or digits.",bad_team:"Please choose another team.",rate_limited:"Too fast. Wait a moment.",too_late:"Too late: that choice is over.",not_allowed:"That is not possible now.",not_here:"Your place is gone. Start again."};
function el(t,c,x){var e=document.createElement(t);if(c)e.className=c;if(x!==undefined)e.textContent=x;return e}
function say(t,bad){$("say").textContent=t;$("say").className=bad?"err":""}
function show(i){["start","wait","game"].forEach(function(s){$(s).hidden=s!==i});$("leave").hidden=!me}
function call(o){o.key=key;if(me)o.token=me.token;
 return fetch("/api/ffc/play",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(o)}).then(function(r){return r.json().catch(function(){return{error:"server"}})})}
function keep(m){me=m;try{m?sessionStorage.setItem("ffcplay",JSON.stringify(m)):sessionStorage.removeItem("ffcplay")}catch(e){}}
function start(t,bad){keep(null);view=null;have=0;clearTimeout(timer);show("start");say(t||"Choose a name and a team.",bad);
 call({op:"info"}).then(function(d){if(!d.teams){say("This page is not open now.",true);$("join").disabled=true;return}
  info=d;fill();});}
function fill(){var s=$("team"),old=s.value;s.textContent="";info.teams.forEach(function(t,i){var o=el("option","",(i+1)+". "+t.five.join(", "));o.value=t.id;s.appendChild(o)});if(old)s.value=old;
 s=$("room");s.textContent="";info.rooms.forEach(function(r){var o=el("option","","Room "+r.room+" - "+r.code+(r.free?"":" (taken)"));o.value=r.room;s.appendChild(o)});
 var f=info.rooms.filter(function(r){return r.free})[0];if(f)s.value=f.room;$("roombox").hidden=info.rooms.length<2;if(!f)say(words.taken,true)}
$("join").onclick=function(){var b=this;b.disabled=true;call({op:"join",name:$("name").value.trim(),team:+$("team").value,room:+$("room").value}).then(function(d){b.disabled=false;
 if(d.error){say(words[d.error]||"That did not work. Try again.",true);return}keep({token:d.token,code:d.code,jp:d.code_jp});have=0;poll()},function(){b.disabled=false;say("No connection. Try again.",true)})};
$("leave").onclick=function(){if(view&&view.phase!=="waiting"&&!sure){sure=true;this.textContent="Leave the battle and give up? Tap again.";return}
 sure=false;this.textContent="Leave";call({op:"leave"}).then(function(){start("You left.")},function(){say("No connection.",true)})};
function poll(){clearTimeout(timer);if(!me)return;var mine=me;
 call({op:"poll",have:have}).then(function(d){if(me===mine)take(d)},function(){fails++;if(fails>2)say("No connection. Trying again...",true)}).then(function(){clearTimeout(timer);if(me)timer=setTimeout(poll,Math.min(1000*(1+fails),5000))})}
function take(d){if(d.error){if(d.error==="not_here"||d.error==="server"){start(words.not_here,true)}else{fails++;say(words[d.error]||"Please wait...",true)}return}
 fails=0;left=d.left;leftAt=Date.now();if(d.view){have=d.v;view=d.view;draw()}clock()}
function send(o){if(busy)return;busy=true;o.op="answer";o.ask=view.ask_id;o.have=have;
 call(o).then(function(d){busy=false;if(d.error){say(words[d.error]||"Try again.",true);have=0;poll()}else take(d)},function(){busy=false;say("No connection. Try again.",true)})}
function clock(){if(!view)return;var s=view.ask&&left?Math.max(0,left-Math.floor((Date.now()-leftAt)/1000)):0,t;
 if(view.phase==="waiting")t="Waiting for the DS...";else if(view.phase==="joining")t="A DS was found. Connecting...";else if(view.phase==="lobby")t="Connected. The other player gets ready...";
 else if(view.ask==="pick")t="Choose your three";else if(view.phase==="pick")t="Waiting for the other player...";
 else if(view.ask==="move")t="Your turn";else if(view.phase==="battle")t=view.my_turn?"Sending your move...":"Their turn";
 else t={won:"You won!",lost:"You lost.",draw:"A draw."}[view.result]||"The battle is over.";
 say(t+(s?" - "+s+" s":""))}
setInterval(clock,1000);
function btn(p,t,sub,f,c){var b=el("button",c||"",t);if(sub)b.appendChild(el("small","",sub));b.onclick=f;p.appendChild(b);return b}
function front(z){return z===0||z===3||z===4}
var ring=[0,3,1,5,2,4];
function after(z,s){return ring[(ring.indexOf(z)-s+12)%6]}
function mons(p,t,list,fp){p.appendChild(el("h2","",t+" - FP "+fp));(list||[]).slice().sort(function(a,b){return(a.lp?0:2)+(front(a.zone)?0:1)-(b.lp?0:2)-(front(b.zone)?0:1)}).forEach(function(m){
 var d=el("div","mon"+(m.lp?"":" ko")),h=el("div","top");h.appendChild(el("b","",m.name));h.appendChild(el("span","",m.lp+" / "+m.max+" LP"));d.appendChild(h);
 d.appendChild(el("div","mut",m.lp?(front(m.zone)?"Attack zone":"Support zone")+(m.status?" - "+m.status:""):"Knocked out"));
 var b=el("div","bar"),i=el("i");i.style.width=(m.max>0?100*m.lp/m.max:0)+"%";b.appendChild(i);d.appendChild(b);p.appendChild(d)})}
function draw(){
 if(view.ask_id!==shown){shown=view.ask_id;actor=0;move=null;three=[]}
 if(view.phase==="waiting"&&!view.result){$("code").textContent=me.code;$("codejp").textContent="Japanese game: "+me.jp;show("wait");
  if(view.note){$("codejp").textContent+="\n";$("codejp").appendChild(el("p","",view.note))}return}
 show("game");var g=$("game");g.textContent="";
 if(view.note)g.appendChild(el("p","",view.note));
 if(view.phase==="waiting"){g.appendChild(el("p","","For another battle, host again on the DS: "+me.code))}
 if(view.preview&&view.phase==="pick"){g.appendChild(el("h2","",(view.them||"The other player")+" shows"));g.appendChild(el("p","",view.preview.join(", ")))}
 if(view.ask==="pick")pick(g);
 if(view.ask==="move")moves(g);
 if(view.ask==="rematch"){btn(g,"Play again","",function(){send({kind:"rematch",yes:true})},"go");btn(g,"Stop","",function(){send({kind:"rematch",yes:false})})}
 if(view.ask==="rematch"||view.phase==="waiting")teams(g);
 if(view.mine){mons(g,(view.them||"The other player"),view.theirs,view.fp[1]);mons(g,view.me+" (you)",view.mine,view.fp[0])}
 if(view.log){g.appendChild(el("h2","","What happened"));var u=el("ul");u.id="log";view.log.slice().reverse().forEach(function(t){u.appendChild(el("li","",t))});g.appendChild(u)}}
function teams(g){if(!info){call({op:"info"}).then(function(d){if(d.teams){info=d;if(view)draw()}});return}
 g.appendChild(el("h2","","Team for the next battle"));var s=el("select");info.teams.forEach(function(t,i){var o=el("option","",(i+1)+". "+t.five.join(", "));o.value=t.id;s.appendChild(o)});s.value=view.team;
 s.setAttribute("aria-label","Team for the next battle");s.onchange=function(){call({op:"team",team:+s.value,have:have}).then(take)};g.appendChild(s)}
function pick(g){g.appendChild(el("p","mut","Tap three. The first one starts in the attack zone."));view.five.forEach(function(n,i){var k=three.indexOf(i);
 btn(g,(k>=0?(k+1)+". ":"")+n,"",function(){k>=0?three.splice(k,1):three.length<3&&three.push(i);draw()},k>=0?"on":"")});
 btn(g,"These three","",function(){send({kind:"pick",three:three})},"go").disabled=three.length!==3}
function moves(g){var ms=view.moves||[],mine={},by=[];view.mine.forEach(function(m){mine[m.slot]=m.name});ms.forEach(function(m){if(by.indexOf(m.by)<0)by.push(m.by)});
 if(by.indexOf(actor)<0)actor=by[0]||0;
 if(by.length){g.appendChild(el("h2","","Attack"));var r=el("div","row");by.forEach(function(a){btn(r,mine[a],"",function(){actor=a;move=null;draw()},a===actor?"on":"")});g.appendChild(r)}
 var seen=[];ms.forEach(function(m){if(m.by!==actor||seen.indexOf(m.slot)>=0)return;seen.push(m.slot);
  btn(g,m.name+" - "+m.fp+" FP",m.info,function(){move=move===m.slot?null:m.slot;draw()},move===m.slot?"on":"");
  if(move===m.slot){g.appendChild(el("p","mut","At whom?"));ms.forEach(function(t,i){if(t.by!==actor||t.slot!==m.slot)return;var l=t.side===1?view.mine:view.theirs,x=l.filter(function(q){return q.slot===t.at})[0];
   btn(g,(t.side===1?"Your ":"")+(x?x.name+" ("+x.lp+" LP)":"target "+t.at),"",function(){send({kind:"attack",move:i})},"go")})}});
 if(view.turns&&view.turns.length){g.appendChild(el("h2","","Rotate"));view.turns.forEach(function(t){var f=view.mine.filter(function(m){return m.lp&&front(after(m.zone,t.shift))}).map(function(m){return m.name});
  btn(g,"Attack zone: "+(f.join(" and ")||"nobody"),(t.fp<0?-t.fp+" FP":"free")+", "+Math.abs(t.shift)+(t.shift<0?" to one side":" to the other side"),function(){send({kind:"rotate",shift:t.shift})})})}
 g.appendChild(el("h2","","Turn"));btn(g,"End my turn","",function(){send({kind:"end"})},"go");
 btn(g,"Give up","",function(){if(this.dataset.sure)send({kind:"give_up"});else{this.dataset.sure=1;this.textContent="Really give up? Tap again."}})}
document.addEventListener("visibilitychange",function(){if(!document.hidden&&me)poll()});
if(me){show("wait");$("code").textContent=me.code;$("codejp").textContent="Japanese game: "+me.jp;poll()}else start();
})();
</script>
</body></html>`
