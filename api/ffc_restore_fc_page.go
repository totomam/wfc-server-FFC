package api

import (
	"net/http"
	"strconv"
)

// Self-service friend-code restore page (audit 2026-11-30, companion to HandleFFCSelfRestoreFC).
//   GET /ffc/restore_fc   small static HTML page (no external JS/CSS/fonts) that POSTs to /api/ffc/restore_fc.
// Values the player types are inserted with textContent only (never innerHTML), same rule as /ffc/widget.

const ffcRestoreFCHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Restore friend code</title>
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
</style></head><body>
<h1>Restore your old friend code</h1>
<p>If your save was online on another server before, your first login here may have made a brand new profile
instead of recognizing your old one. If that profile hasn't played a match yet, you can restore your old friend
code onto it here.</p>
<form id="f">
<label for="fc">Your old friend code</label>
<input id="fc" name="fc" placeholder="1234-5678-9012" autocomplete="off" required>
<label for="sn">Your current in-game name</label>
<input id="sn" name="sn" autocomplete="off" required>
<button id="btn" type="submit">Restore</button>
</form>
<div id="out"></div>
<script>
(function(){
var form=document.getElementById("f"),btn=document.getElementById("btn"),out=document.getElementById("out");
function show(cls,text){out.className=cls;out.textContent=text}
form.addEventListener("submit",function(ev){
 ev.preventDefault();
 btn.disabled=true;
 show("","working...");
 fetch("/api/ffc/restore_fc",{
  method:"POST",
  headers:{"Content-Type":"application/json"},
  body:JSON.stringify({friend_code:document.getElementById("fc").value,ingame_name:document.getElementById("sn").value})
 }).then(function(r){return r.json().then(function(d){return {ok:r.ok,d:d}})}).then(function(res){
  btn.disabled=false;
  if(!res.ok){show("err","Could not restore: "+(res.d&&res.d.error?res.d.error:"unknown error"));return}
  show("ok","Restored! Your friend code is now "+res.d.friend_code+". You can connect again now.");
 }).catch(function(e){btn.disabled=false;show("err","Server unreachable ("+e.message+")")});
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
	body := []byte(ffcRestoreFCHTML)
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
