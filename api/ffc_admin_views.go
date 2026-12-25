package api

import (
	"net/http"
	"strconv"
	"wwfc/database"
	"wwfc/ffclockdown"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Admin views (ops 2026-12-05, research items A6, A7, A8). All are admin routes (adminGuard + secret).
//   GET  /api/ffc/admin/alts       profiles sharing a console (NAS user id) or a last-seen IP; the IP is never sent
//   GET  /api/ffc/admin/bans       bans that have not expired
//   GET  /api/ffc/admin/lockdown   {"enabled": bool}
//   POST /api/ffc/admin/lockdown   {"secret","enabled": bool}  emergency known-consoles-only switch (ffclockdown)
//   GET  /api/ffc/admin/ui         read-only HTML dashboard over the routes above (no data in the page itself)
//
// Alt groups, read them with care: a console group is several saves on one console, usually one person, but a
// shared emulator firmware image would also put strangers together (shared_firmware_possible flags a console
// group seen from 3+ addresses). An IP group is often a household, a school or carrier-grade NAT. Neither is
// proof of anything on its own. On the live data of 2026-12-05 no melonDS user id was seen from more than 3
// addresses (41 melonDS user ids), so melonDS does not appear to hand every player one default id.

const ffcAdminBansMax = 500

var (
	ffcListAlts = func() ([]database.AltGroup, error) { return db.ListAltGroups() }
	ffcListBans = func(limit int) ([]database.ActiveBan, error) { return db.ListActiveBans(limit) }
)

func HandleFFCAlts(w http.ResponseWriter, r *http.Request) {
	if _, err := parseGet(r, w, RoleModerator); err != nil {
		return
	}
	groups, err := ffcListAlts()
	if err != nil {
		logging.Error("API", "Failed to list alt groups:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, map[string]any{"groups": groups})
}

func HandleFFCAdminBans(w http.ResponseWriter, r *http.Request) {
	q, err := parseGet(r, w, RoleModerator)
	if err != nil {
		return
	}
	limit := 200
	if v := q.Get("limit"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil && n > 0 {
			limit = n
		}
	}
	if limit > ffcAdminBansMax {
		limit = ffcAdminBansMax
	}
	bans, err := ffcListBans(limit)
	if err != nil {
		logging.Error("API", "Failed to list bans:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, map[string]any{"bans": bans})
}

type ffcLockdownRequest struct {
	AuthInfo
	Enabled *bool `json:"enabled"`
}

func HandleFFCLockdown(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var req ffcLockdownRequest
		if err := parsePost(r, w, &req, RoleAdmin); err != nil {
			return
		}
		if req.Enabled == nil {
			replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
			return
		}
		ffclockdown.Set(*req.Enabled)
		logging.Warn("API", "Lockdown (known consoles only) set to", aurora.Cyan(*req.Enabled), "- lasts until the next backend start")
		replyOK(w, map[string]any{"enabled": ffclockdown.Enabled()})
		return
	}
	if _, err := parseGet(r, w, RoleModerator); err != nil {
		return
	}
	replyOK(w, map[string]any{"enabled": ffclockdown.Enabled()})
}

// Read-only admin page. It holds no data: it asks for the API secret, keeps it in a JS variable only (never the
// URL, never storage) and sends it as the X-API-Secret header to the admin JSON routes on this same origin, which
// is how it works through the SSH tunnel (ssh -L 8080:127.0.0.1:80 host, then http://127.0.0.1:8080/api/ffc/admin/ui).
// Every value goes in with textContent.
const ffcAdminUIHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>FFC admin</title>
<style>
:root{--bg:#fff;--fg:#1b1b1b;--mut:#666;--line:#ddd;--acc:#2a7a3b;--err:#b3261e}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#9a9a9a;--line:#333;--acc:#5fc46f;--onacc:#10240f;--err:#ff6b60}}
body{margin:0;padding:16px;background:var(--bg);color:var(--fg);font:14px/1.4 system-ui,sans-serif}
h1{font-size:17px;margin:0 0 8px}h2{font-size:14px;margin:20px 0 6px}
.mut{color:var(--mut);font-size:12px}
input{padding:7px;border:1px solid var(--line);border-radius:6px;background:transparent;color:var(--fg);font:inherit}
button{padding:7px 14px;border:0;border-radius:6px;background:var(--acc);color:var(--onacc,#fff);font:inherit;cursor:pointer}
.wrap{overflow-x:auto}
table{border-collapse:collapse;font-size:12px;min-width:100%}
th,td{border-bottom:1px solid var(--line);padding:4px 8px;text-align:left;white-space:nowrap}
.err{color:var(--err)}
.k{display:inline-block;margin-right:16px}
</style></head><body>
<h1>FFC admin (read-only)</h1>
<form id="f"><input id="s" type="password" placeholder="API secret" autocomplete="off"> <button>Load</button></form>
<p class="mut">The secret stays in this tab only; reload the page to forget it.</p>
<div id="out"></div>
<script>
(function(){
var secret="",out=document.getElementById("out");
function el(t,txt){var e=document.createElement(t);if(txt!==undefined&&txt!==null)e.textContent=String(txt);return e}
function get(path){return fetch(path,{headers:{"X-API-Secret":secret}}).then(function(r){if(!r.ok)throw new Error(path+": HTTP "+r.status);return r.json()})}
function table(cols,rows){var w=el("div");w.className="wrap";var t=el("table"),h=el("tr");cols.forEach(function(c){h.appendChild(el("th",c[0]))});t.appendChild(h);
 rows.forEach(function(r){var tr=el("tr");cols.forEach(function(c){var v=c[1](r);tr.appendChild(el("td",v===undefined?"":v))});t.appendChild(tr)});
 if(!rows.length){var tr=el("tr"),td=el("td","none");td.colSpan=cols.length;tr.appendChild(td);t.appendChild(tr)}w.appendChild(t);return w}
function sec(title,node){out.appendChild(el("h2",title));out.appendChild(node)}
function d(s){return s?String(s).replace("T"," ").slice(0,16):""}
function load(){
 out.textContent="Loading...";
 Promise.all([get("/api/ffc/admin/dashboard"),get("/api/ffc/admin/restore_fc/requests?limit=30"),get("/api/ffc/admin/flagged?status=both&days=30&limit=50"),
  get("/api/ffc/admin/bans"),get("/api/ffc/admin/alts"),get("/api/ffc/admin/lockdown")]).then(function(a){
  out.textContent="";
  var dash=a[0],o=dash.online||{},p=el("p");
  [["Online",o.online],["Matchmaking",o.matchmaking],["In battle",o.in_battle],["Matches 24h",dash.matches_24h],["Lockdown",a[5].enabled?"ON":"off"]].forEach(function(k){var s=el("span",k[0]+": "+k[1]);s.className="k";p.appendChild(s)});
  sec("Now",p);
  sec("Online players",table([["pid",function(r){return r.pid}],["name",function(r){return r.name}]],dash.players||[]));
  sec("Restore requests (latest 30)",table([["ref",function(r){return "R-"+r.id}],["when",function(r){return d(r.created_at)}],["status",function(r){return r.status}],["reason",function(r){return r.reason}],["review",function(r){return r.review_ref||""}],["name",function(r){return r.ingame_name}],["throwaway",function(r){return r.throwaway_profile_id}],["restored",function(r){return r.restored_profile_id}],["undone",function(r){return r.undone?"yes":""}]],a[1].requests||[]));
  var fl=a[2].rows||[];
  sec("Flagged matches (30 days)",table([["id",function(r){return r.id}],["when",function(r){return d(r.created_at)}],["status",function(r){return r.status}],["a",function(r){return r.pid_a+" "+(r.name_a||"")}],["b",function(r){return r.pid_b+" "+(r.name_b||"")}],["field",function(r){return r.mismatch}]],fl));
  sec("Active bans",table([["pid",function(r){return r.pid}],["name",function(r){return r.name}],["reason",function(r){return r.reason}],["hidden reason",function(r){return r.reason_hidden}],["by",function(r){return r.moderator}],["until",function(r){return d(r.expires)}]],a[3].bans||[]));
  var rows=[];(a[4].groups||[]).forEach(function(g){(g.profiles||[]).forEach(function(pr,i){rows.push({g:g,p:pr,first:i===0})})});
  sec("Shared console / IP",table([["basis",function(r){return r.first?r.g.basis:""}],["group",function(r){return r.first?r.g.key:""}],["note",function(r){return r.first&&r.g.shared_firmware_possible?"seen from "+r.g.distinct_ips+" IPs: maybe shared firmware":""}],["pid",function(r){return r.p.pid}],["name",function(r){return r.p.name}],["created",function(r){return d(r.p.created_at)}],["banned",function(r){return r.p.banned?"yes":""}]],rows));
 }).catch(function(e){out.textContent="";var p=el("p",e.message);p.className="err";out.appendChild(p)});
}
document.getElementById("f").addEventListener("submit",function(ev){ev.preventDefault();var i=document.getElementById("s");secret=i.value;i.value="";load()});
})();
</script></body></html>
`

const ffcAdminUICSP = "default-src 'none'; connect-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'"

func HandleFFCAdminUI(w http.ResponseWriter, r *http.Request) {
	if !staticPageMethodOK(w, r) {
		return
	}
	writeStaticPage(w, r, withSourceFooter(ffcAdminUIHTML), ffcAdminUICSP)
}
