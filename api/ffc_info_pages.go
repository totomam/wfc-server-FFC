package api

import (
	"net/http"
)

// Public info pages (ops 2026-12-05, research items P2, P4, A4). Small, static, no external files, phone-sized,
// same look and same rules as /ffc/restore_fc: anything that came from a request goes in with textContent.
//   GET /ffc/errors   error-code lookup with a search box (static table, filtered in the page)
//   GET /ffc/bans     ban lookup by friend code (calls the existing public /api/baninfo; shows nothing it doesn't)
//
// Error meanings and their sources (keep this list in step with the page):
//   60000          save was online on another server: restore page (api/ffc_restore_fc.go, DWCi_GPConnectCallback)
//   20100-20103 / 20110  DNS wrong or still on auto (Nintendo support pages a_id 4279 / 4522: can't reach WFC / WFC ended)
//   23502          seen here only from DNS left on auto (ops notes 2026-11-28)
//   other 20xxx    DSi manual: 020100-020999 = could not connect
//   other 23xxx    as in the bot's table (ffcbot/errorcodes.go); 24xxx/25xxx: DSi manual: 023000-025999 = servers busy or under maintenance
//   51xxx/52xxx/53xxx  Wi-Fi: security key, connection test (DHCP/DNS/firewall) (DSi manual, Nintendo WFC booklet; 53000/53100/53200
//                  are connection test results too, decomp: ov000/GetNotFoundInet)
//   54xxx          the Wi-Fi was lost while online (decomp: ov000/DWC_UpdateConnection; ops notes 2026-12-29: 54010 in Plaza battles)
//   40755/40455/41155  Team Plaza: no usable answer (55 = connection error). The game forgets its connection 119.8 s after its last
//                  use (decomp: ov000/CPSi_SslPeriodical) and Plaza can't make a new one; a login does (ops notes 2026-12-25)
//   other 60xxx, 86xxx, 8xxxx, 31xxx, 32xxx  as in the bot's table (ffcbot/errorcodes.go)
//   80430          no opponent could be reached; two consoles on one home network (FFC.md same-home NATNEG, ops notes)
//   80431          matchmaking gave up after 60 s (decomp: ov000/DWCi_MatchProcess.c, relayed 2026-12-05)
//   86420          connection to the opponent failed. Battle with Anyone retries itself first (5 failures in a row),
//                  a friend battle's guest sees it at once (decomp: DWCi_ProcessNNFailure / DWCi_NNCompletedCallback)
//   91010          own friend code in the roster: the friend server connection drops at login (ops notes 2026-12-15)
//   003-xxxx       3DS system error from the 3DS's own connection test, not the DS game

const ffcInfoCSS = `:root{--bg:#fff;--fg:#1b1b1b;--mut:#666;--line:#ddd;--acc:#2a7a3b;--err:#b3261e}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#9a9a9a;--line:#333;--acc:#5fc46f;--onacc:#10240f;--err:#ff6b60}}
body{margin:0;padding:16px;background:var(--bg);color:var(--fg);font:14px/1.45 system-ui,sans-serif;max-width:560px}
h1{font-size:17px;margin:0 0 8px}h2{font-size:14px;margin:18px 0 4px}
p,li{font-size:13px}.mut{color:var(--mut)}
a{color:var(--acc)}
input{width:100%;box-sizing:border-box;padding:8px;border:1px solid var(--line);border-radius:6px;background:transparent;color:var(--fg);font:inherit;font-size:16px}
button{margin-top:10px;padding:8px 16px;border:0;border-radius:6px;background:var(--acc);color:var(--onacc,#fff);font:inherit;cursor:pointer}
.row{border-bottom:1px solid var(--line);padding:8px 0}
.code{font-weight:600;font-variant-numeric:tabular-nums}
#out{margin-top:12px;font-size:13px;white-space:pre-wrap}
.err{color:var(--err)}.ok{color:var(--acc)}`

const ffcErrorsHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Error codes - Fossil Fighters: Champions server</title>
<style>` + ffcInfoCSS + `</style></head><body>
<h1>Error codes</h1>
<p class="mut">Type the number the game showed you. Codes are 5 digits (for example 60000). On a 3DS a code like
003-2002 is different: see the 003-xxxx entry. A message about a name but no code? See the last entry. <a href="/ffc/crossplay#ja" lang="ja">日本語の接続方法とエラーコード</a></p>
<input id="q" inputmode="numeric" placeholder="Error code, e.g. 60000" autocomplete="off" aria-label="Error code">
<div id="list">
<div class="row" data-c="60000"><div class="code">60000</div>
<div>Your save was online on another server before (Nintendo WFC, Wiimmfi or another one) and still remembers its
old friend code. This is expected the first time. Within 24 hours, and before you battle anyone, enter your old
friend code and in-game name on the <a href="/ffc/restore_fc">restore page</a>, then connect again. Don't erase
anything.</div></div>
<div class="row" data-c="60 60001 60999"><div class="code">Other codes starting with 60</div>
<div>A login problem, usually for the same reason as 60000. Try the <a href="/ffc/restore_fc">restore page</a>. If it doesn't
help, message us on Discord with the exact code.</div></div>
<div class="row" data-c="20100 20101 20102 20103 20110"><div class="code">20100 to 20103, 20110</div>
<div>The game reached Nintendo's old servers instead of ours. Your DNS is wrong or still on Auto. Set Auto-obtain
DNS to No and both Primary and Secondary DNS to 066.042.113.101, then save and test again.</div></div>
<div class="row" data-c="20 20000 20999"><div class="code">Other codes starting with 20</div>
<div>The game couldn't connect to the online service. Usually the DNS: check that both Primary and Secondary DNS are
066.042.113.101 (Auto-obtain DNS: No), then try again.</div></div>
<div class="row" data-c="23502"><div class="code">23502</div>
<div>Usually also the DNS. Recheck it first (Auto-obtain No, both DNS 066.042.113.101).</div></div>
<div class="row" data-c="23 23000 23999"><div class="code">Other codes starting with 23</div>
<div>A connection problem. Wait a few minutes and try again. Still there? Message us on Discord with the code.</div></div>
<div class="row" data-c="24 25 24000 25999"><div class="code">Codes starting with 24 or 25</div>
<div>The server is busy or down for maintenance. Wait a few minutes and try again. Still there? Message us on Discord
with the code.</div></div>
<div class="row" data-c="31 32 31000 32999"><div class="code">Codes starting with 31 or 32</div>
<div>We don't know yet what these mean in this game. Check your Wi-Fi and DNS settings, run the connection test and try again.
If it comes back, message us on Discord with the code and what you were doing.</div></div>
<div class="row" data-c="51 51000 51099"><div class="code">Codes starting with 51</div>
<div>The console couldn't join your Wi-Fi: wrong password, or a network type it can't use. A DS or DS Lite needs an
open or WEP network. A DSi, 3DS or 2DS can also use WPA or WPA2 (DSi: Advanced Setup, Connection 4, 5 or 6).</div></div>
<div class="row" data-c="512 51200 51299"><div class="code">51200 to 51299</div>
<div>The Wi-Fi is full. Disconnect another device from the Wi-Fi, then try again.</div></div>
<div class="row" data-c="52 530 531 532 52000 52099"><div class="code">Codes starting with 52, and 53000 to 53299</div>
<div>Joined the Wi-Fi, but the connection test failed: address (DHCP), DNS or a firewall. Recheck the DNS, and that
your router lets the console out.</div></div>
<div class="row" data-c="54 533 534 535 536 537 538 539"><div class="code">Codes starting with 54, and 53300 to 53999</div>
<div>The console lost its Wi-Fi while you were online, for example during a Team Plaza battle (54010). Connect again, play
close to the router, and keep the console charged and its lid open. On a phone hotspot, keep the phone's screen on: some
switch off when idle. If it keeps happening, try another network.</div></div>
<div class="row" data-c="50 55 56 57 58 59"><div class="code">Other codes starting with 5</div>
<div>A Wi-Fi or router problem: signal, security type or router settings. Move closer to the router. A DS or DS Lite
needs an open or WEP network. A DSi, 3DS or 2DS can also use WPA or WPA2 (DSi: Advanced Setup, Connection 4, 5 or 6).</div></div>
<div class="row" data-c="40755 40455 41155"><div class="code">40755, 40455, 41155 (Team Plaza)</div>
<div>Team Plaza lost its connection to the server. Your team is safe. The game drops that connection when you haven't
used it for about 2 minutes. Leave Nintendo Wi-Fi Connection, connect again, and search, check or remove your team
within 2 minutes. A Plaza battle takes longer than that, so reconnect after each one.</div></div>
<div class="row" data-c="80430"><div class="code">80430</div>
<div>The game couldn't reach the other player. Try again. If you and the other player are on the same home Wi-Fi,
this is common: put one console on a different network (for example a phone hotspot).</div></div>
<div class="row" data-c="80431"><div class="code">80431</div>
<div>Matchmaking gave up after about a minute without finding a match. Try again, or ask a friend to battle you.</div></div>
<div class="row" data-c="86420"><div class="code">86420</div>
<div>The connection to your opponent failed. In Battle with Anyone the game has already tried again several times
by itself. In a battle with a friend there is no second try: both of you go back and start the battle again. Two
consoles on the same home Wi-Fi: put one on a different network.</div></div>
<div class="row" data-c="86 86000 86999"><div class="code">Other codes starting with 86</div>
<div>The two consoles couldn't connect to each other. Both of you try again. If it keeps failing, one of you switches to a
different network, for example a phone hotspot.</div></div>
<div class="row" data-c="8 80000 89999"><div class="code">Other codes starting with 8</div>
<div>Something failed while finding or connecting to an opponent. Try again. If the same code keeps coming back, message us on
Discord with it.</div></div>
<div class="row" data-c="91010"><div class="code">91010</div>
<div>The connection to the friend server was lost. Check your friend roster: delete your own friend code if it is in
there. Then restart the game or the emulator. Don't reset the DS Wi-Fi settings: that gives you a new friend code.</div></div>
<div class="row" data-c="003 0032002 003-2002 3ds"><div class="code">003-xxxx (3DS)</div>
<div>This comes from the 3DS's own connection test, before the game reaches us. Go to System Settings, Internet
Settings, Connection Settings (the big button, not Nintendo DS Connections), Connection 1. Set Auto-obtain DNS to No and
both DNS to 066.042.113.101, then save and test again. Our DNS is only for the game: set Auto-obtain back to Yes for other online use.</div></div>
<div class="row" data-c="emulator melonds delta new friend code"><div class="code">A new friend code each time (emulators)</div>
<div>Your friend code belongs to your save and to the emulator's Wi-Fi settings. Keep playing on the same save, and don't
reset or replace the emulator's Wi-Fi settings or firmware. With a new friend code, your friends and your match history
stay with the old one.</div></div>
<div class="row" data-c="name player team vivosaur permitted notpermitted"><div class="code">No code, but a message about a name</div>
<div>The server doesn't accept some names. If it is your player name, talk to Ty Tull, Jr. in the game to change it, then
connect again. If the game says a team or vivosaur name is not permitted, check the names in all three of your saved
teams: one is enough to stop every battle. Is the name harmless? Tell us on Discord.</div></div>
</div>
<p id="none" class="mut" role="status"></p>
<p class="mut">Still stuck? Ask in our Discord: <a href="https://discord.gg/Qrtjxj4" target="_blank" rel="noopener noreferrer">https://discord.gg/Qrtjxj4</a></p>
<script>
(function(){
var q=document.getElementById("q"),rows=document.querySelectorAll("#list .row"),none=document.getElementById("none");
function norm(s){return String(s).normalize("NFKC").toLowerCase().replace(/[^0-9a-z]/g,"")}
function prefixMatch(key,v){if(!v)return true;var ks=key.split(" ");for(var i=0;i<ks.length;i++){var k=norm(ks[i]);if(k.indexOf(v)===0||v.indexOf(k)===0)return true}return false}
// A whole code shows only the entry that fits it best: 23502 its own, not the one for other codes starting with 23.
function fit(key,v){var n=0;key.split(" ").forEach(function(k){k=norm(k);if(v.indexOf(k)===0)n=Math.max(n,k.length)});return n}
q.addEventListener("input",function(){
 var v=norm(q.value).replace(/^0(?=[1-9][0-9]{4}$)/,""),shown=0,best=0,i;
 if(/^[0-9]{5,}$/.test(v))for(i=0;i<rows.length;i++)best=Math.max(best,fit(rows[i].getAttribute("data-c"),v));
 for(i=0;i<rows.length;i++){var c=rows[i].getAttribute("data-c"),ok=best?fit(c,v)===best:prefixMatch(c,v);rows[i].hidden=!ok;if(ok)shown++}
 var t=shown?"":"No entry for that code. Message us on Discord with the code and what you were doing.";
 if(none.textContent!==t)none.textContent=t;
});
})();
</script></body></html>
`

const ffcBansHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Ban lookup - Fossil Fighters: Champions server</title>
<style>` + ffcInfoCSS + `</style></head><body>
<h1>Ban lookup</h1>
<p class="mut">Enter a friend code (12 digits) to see whether that profile is banned on this server.</p>
<form id="f">
<input id="fc" inputmode="numeric" placeholder="123456 789012" autocomplete="off" required aria-label="Friend code">
<button id="btn" type="submit">Check</button>
</form>
<div id="out" aria-live="polite"></div>
<p class="mut">Think a ban is wrong? Ask in our Discord: <a href="https://discord.gg/Qrtjxj4" target="_blank" rel="noopener noreferrer">https://discord.gg/Qrtjxj4</a></p>
<script>
(function(){
var form=document.getElementById("f"),btn=document.getElementById("btn"),out=document.getElementById("out");
function show(cls,t){out.className=cls;out.textContent=t}
function fmtFC(fc){var d=String(fc).replace(/[^0-9]/g,"");return d.length===12?d.slice(0,6)+" "+d.slice(6):String(fc)}
function fmtDate(s){var d=new Date(s);if(isNaN(d.getTime())||d.getUTCFullYear()<2000)return "";return d.toISOString().slice(0,16).replace("T"," ")+" UTC"}
form.addEventListener("submit",function(ev){
 ev.preventDefault();
 var d=document.getElementById("fc").value.replace(/[^0-9]/g,"");
 if(d.length!==12){show("err","A friend code has 12 digits.");return}
 btn.disabled=true;show("","Checking...");
 fetch("/api/baninfo?q="+encodeURIComponent(d)).then(function(r){
  if(r.status===429)throw new Error("busy");
  return r.json();
 }).then(function(j){
  btn.disabled=false;
  if(!j||j.error==="ban_not_found"){show("ok","No ban found for "+fmtFC(d)+".");return}
  if(j.error){show("err","That doesn't look like a friend code. Check all 12 digits.");return}
  var until=fmtDate(j.expires),expired=until&&new Date(j.expires).getTime()<Date.now();
  var t=expired?"A ban on "+fmtFC(j.fc||d)+" has ended ("+until+").":"Banned: "+fmtFC(j.fc||d)+(until?"\nUntil: "+until:"");
  if(j.reason)t+="\nReason: "+j.reason;
  show(expired?"ok":"err",t);
 }).catch(function(e){
  btn.disabled=false;
  show("err",e.message==="busy"?"Too many lookups. Wait a minute and try again.":"Can't reach the server right now. Try again in a minute.");
 });
});
})();
</script></body></html>
`

func HandleFFCErrorsPage(w http.ResponseWriter, r *http.Request) {
	if !staticPageMethodOK(w, r) {
		return
	}
	writeStaticPage(w, r, withSourceFooter(ffcErrorsHTML), "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'")
}

func HandleFFCBansPage(w http.ResponseWriter, r *http.Request) {
	if !staticPageMethodOK(w, r) {
		return
	}
	writeStaticPage(w, r, withSourceFooter(ffcBansHTML), "default-src 'none'; connect-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'")
}
