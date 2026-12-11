package api

import (
	"net/http"
	"strconv"
	"wwfc/ffccollect"
)

// Self-service friend-code restore page (audit 2026-11-30, companion to HandleFFCSelfRestoreFC).
//   GET /ffc/restore_fc   small static HTML page (no external JS/CSS/fonts) that POSTs to /api/ffc/restore_fc.
// Values the player types are inserted with textContent only (never innerHTML), same rule as /ffc/widget.

// Second independent review (page-wording follow-up): the text below is player-facing copy only, chosen by the
// owner - no change to the request/response logic, the CSP, or the kill switch. The failure message is shown for
// ANY non-OK response regardless of the server's actual rejection reason (R5's generic-rejection principle
// extends to this page too: the raw error code must never reach the player) and its Discord link is built as a
// real <a> via DOM calls (never innerHTML), per the same "values go in with textContent only" rule as the rest
// of this page.
//
// Code audit of release 2dcfbc3, tier 3 item 8: "no profile matches" is one of several rejection reasons the
// server can return (database.SelfServiceRestoreResult.Reason, never sent to the client - see HandleFFCSelfRestoreFC),
// and the most common one is simply that the player hasn't connected to the game yet, so there's no throwaway
// profile for this page to find. The line below is added to the one generic failure message, same for every
// reason, rather than made reason-specific: a reason-specific message here ("no profile found for that name")
// would let a visitor learn whether a given in-game name/friend code exists by trying it, which is exactly what
// R5's single generic rejection response exists to prevent.
//
// Ops 2026-12-04 (no_matching_profile was 3 of 10 attempts that week): the failure message now lists what to
// check (old friend code, all 12 digits; exact in-game name; one login here first; a minute's wait after it).
// Same generic-rejection rule: the list is shown for EVERY rejection, never keyed to the reason, and echoes no
// player data back (no friend code or name from the form or the response). Plain text; #out is pre-wrap, so the
// \n line breaks show.
//
// Ops 2026-12-05 (owner approved): the API now returns a category with each rejection (not_found / check_code /
// needs_admin, see HandleFFCSelfRestoreFC for why that grouping keeps the anti-enumeration property) and, for the
// last two, a reference code R-<n>. Each category gets its own short message with the one next step that fits it,
// so a player whose case needs an admin (e.g. two fresh profiles under one name) is told so at once instead of
// retrying for hours. A response without a known category (rate limiting, older server, 500) still gets the
// generic checklist above. The reference code is only shown if it matches R-<digits>; everything goes in with
// textContent / createTextNode, never innerHTML.
//
// Batch 12 (audit item A): needs_admin now says what to do with the code instead of just "message us" - an ambiguous
// attempt is saved as a pending mod review under that code, and players were retrying instead (16 rejections from 4
// players). Same text for every needs_admin reason (the category still mustn't reveal which), and it points to the
// Discord server and its mods, never to a DM.
const ffcRestoreFCHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Fix error 60000 - restore your friend code</title>
<style>
:root{--bg:#fff;--fg:#1b1b1b;--mut:#666;--line:#ddd;--acc:#2a7a3b;--err:#b3261e}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#9a9a9a;--line:#333;--acc:#5fc46f;--err:#ff6b60}}
body{margin:0;padding:16px;background:var(--bg);color:var(--fg);font:14px/1.4 system-ui,sans-serif;max-width:420px}
h1{font-size:16px;margin:0 0 8px}
p{color:var(--mut);font-size:12px}
label{display:block;margin:12px 0 4px;font-size:12px;color:var(--mut)}
input{width:100%;box-sizing:border-box;padding:8px;border:1px solid var(--line);border-radius:6px;background:transparent;color:var(--fg);font:inherit}
button{margin-top:14px;padding:8px 16px;border:0;border-radius:6px;background:var(--acc);color:#fff;font:inherit;cursor:pointer}
button:disabled{opacity:.6;cursor:default}
#out{margin-top:14px;font-size:13px;white-space:pre-wrap}
#out.err{color:var(--err)}
#out.ok{color:var(--acc)}
#out a{color:inherit}
</style></head><body>
<h1>Getting error 60000?</h1>
<p>That happens when your game save was used on another server before. Our server made you a new profile, but
your save still remembers the old one. Enter your old friend code below and we'll switch your new profile to it.
You keep your friend code and your friends.</p>
<form id="f">
<label for="fc">Your old friend code (12 digits, two groups of 6, for example 123456 789012. Dashes and spaces are optional.)</label>
<input id="fc" name="fc" placeholder="123456 789012" autocomplete="off" required>
<label for="sn">Your in-game name (exactly as it appears in the game, capital letters included)</label>
<input id="sn" name="sn" autocomplete="off" required>
<button id="btn" type="submit">Restore my friend code</button>
</form>
<div id="out"></div>
<script>
(function(){
var DISCORD_URL="https://discord.gg/Qrtjxj4";
var form=document.getElementById("f"),btn=document.getElementById("btn"),out=document.getElementById("out");
function showText(cls,text){out.className=cls;out.textContent=text}
// The API returns the code as 1234-5678-9012 (kept for the admin endpoints and logs); players see it in-game as
// two groups of 6, so show it that way. Anything that isn't exactly 12 digits is shown unchanged.
function fmtFC(fc){var d=String(fc).replace(/[^0-9]/g,"");return d.length===12?d.slice(0,6)+" "+d.slice(6):String(fc)}
function showFailure(){
 out.className="err";
 out.textContent="";
 out.appendChild(document.createTextNode(
  "That didn't work. Please check:\n"+
  "- the friend code is the one from your OLD server, all 12 digits;\n"+
  "- your in-game name is exactly as it is on your save;\n"+
  "- you have logged in on this server once before restoring;\n"+
  "- you waited a minute after logging in, then tried again.\n"+
  "This only works within 24 hours of your first connection here, and before you've played a match. If you've "+
  "tried several times, wait a while and try again. Still stuck? Ask for help in our Discord: "
 ));
 out.appendChild(discordLink());
}
function discordLink(){
 var a=document.createElement("a");
 a.href=DISCORD_URL;
 a.textContent=DISCORD_URL;
 a.target="_blank";
 a.rel="noopener noreferrer";
 return a;
}
function showCategory(cat,ref){
 var r=(typeof ref==="string"&&/^R-[0-9]+$/.test(ref))?ref:"";
 var t;
 if(cat==="not_found"){
  t="We couldn't find a recent connection with that in-game name. Connect from the game first (you'll get error "+
   "60000), then come back within 24 hours. Check the name's spelling and capital letters.\n"+
   "Already played a match or already restored? Ask for help in our Discord: ";
 }else if(cat==="check_code"){
  t="That friend code doesn't look right. Check all 12 digits of your OLD friend code as shown in the game."+
   (r?"\nStill stuck? Message us on Discord with this code: "+r+"\n":"\nStill stuck? Ask for help in our Discord: ");
 }else if(cat==="needs_admin"){
  t=r?"This one needs a mod to finish it. Your request is saved as "+r+". Post that code in our Discord or ask a mod "+
   "there; the code is all they need, so don't post your friend code. Trying again won't change this.\n":
   "This one needs a mod to finish it. Ask a mod in our Discord: ";
 }else{
  return false;
 }
 out.className="err";
 out.textContent="";
 out.appendChild(document.createTextNode(t));
 out.appendChild(discordLink());
 return true;
}
form.addEventListener("submit",function(ev){
 ev.preventDefault();
 btn.disabled=true;
 btn.textContent="Working...";
 showText("","");
 fetch("/api/ffc/restore_fc",{
  method:"POST",
  headers:{"Content-Type":"application/json"},
  body:JSON.stringify({friend_code:document.getElementById("fc").value,ingame_name:document.getElementById("sn").value})
 }).then(function(r){return r.json().then(function(d){return {ok:r.ok,d:d}})}).then(function(res){
  btn.disabled=false;
  btn.textContent="Restore my friend code";
  if(!res.ok){if(!(res.d&&showCategory(res.d.category,res.d.ref))){showFailure()}return}
  showText("ok","Done! Your friend code is now "+fmtFC(res.d.friend_code)+". Go back to the game and connect again.");
 }).catch(function(e){
  btn.disabled=false;
  btn.textContent="Restore my friend code";
  showText("err","Can't reach the server right now. Please try again in a minute.");
 });
});
})();
</script></body></html>
`

const ffcRestoreFCCSP = "default-src 'none'; connect-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'"

func HandleFFCRestoreFCPage(w http.ResponseWriter, r *http.Request) {
	if !selfRestoreEnabled {
		http.NotFound(w, r)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Method == http.MethodGet {
		ffccollect.RestorePageView()
	}
	body := []byte(withSourceFooter(ffcRestoreFCHTML))
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", ffcRestoreFCCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY") // unlike the widget, this page takes input - never embed it
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}
