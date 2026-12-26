package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"wwfc/common"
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
// retrying for hours. A response without a known category (older server, 500) still gets the
// generic checklist above. The reference code is only shown if it matches R-<digits>; everything goes in with
// textContent / createTextNode, never innerHTML.
//
// Batch 12 (audit item A): needs_admin now says what to do with the code instead of just "message us" - an ambiguous
// attempt is saved as a pending mod review under that code, and players were retrying instead (16 rejections from 4
// players). Same text for every needs_admin reason (the category still mustn't reveal which), and it points to the
// Discord server and its mods, never to a DM.
//
// Batch 24 (owner): one restore per save, not per console, so the intro says each save is restored on its own; and a
// fourth category, already_restored_save, for a save (matched by the typed name) that already has its old friend
// code, with the owner's text and the R-code. The R-code check and textContent-only rule are unchanged.
//
// Batch 28 (owner: "Instead of a mod it has to be specifically me"; "My username is @totomam not @toto"): every
// "ask a mod" / "ask for help in our Discord" now says "message @totomam in our Discord" (config.xml
// ownerContactName, default common.DefaultOwnerContactName), still followed by the invite link. Text only.
const ffcRestoreFCHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Fix error 60000 - restore your friend code</title>
<style>
:root{--bg:#fff;--fg:#1b1b1b;--mut:#666;--line:#ddd;--acc:#2a7a3b;--err:#b3261e}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#9a9a9a;--line:#333;--acc:#5fc46f;--onacc:#10240f;--err:#ff6b60}}
body{margin:0;padding:16px;background:var(--bg);color:var(--fg);font:14px/1.4 system-ui,sans-serif;max-width:420px}
h1{font-size:16px;margin:0 0 8px}
p{color:var(--mut);font-size:12px}
label{display:block;margin:12px 0 4px;font-size:12px;color:var(--mut)}
input{width:100%;box-sizing:border-box;padding:8px;border:1px solid var(--line);border-radius:6px;background:transparent;color:var(--fg);font:inherit}
button{margin-top:14px;padding:8px 16px;border:0;border-radius:6px;background:var(--acc);color:var(--onacc,#fff);font:inherit;cursor:pointer}
button:disabled{opacity:.6;cursor:default}
#out{margin-top:14px;font-size:13px;white-space:pre-wrap}
#out.err{color:var(--err)}
#out.ok{color:var(--acc)}
#out a{color:inherit}
p a{color:var(--acc)}
nav{display:flex;gap:8px;margin:0 0 14px}nav a{flex:1;text-align:center;padding:11px 8px;border:1px solid var(--line);border-radius:6px;text-decoration:none;color:var(--acc)}
nav a.on{background:var(--acc);color:var(--onacc,#fff);border-color:var(--acc)}button{min-height:44px}input{font-size:16px}[hidden]{display:none}
.box{border:1px solid var(--line);border-radius:8px;padding:12px;margin:0 0 18px}h2{font-size:15px;margin:0 0 4px}
#cout{margin-top:12px;font-size:13px}#cout.err{color:var(--err)}#cout.ok{color:var(--acc)}.big{font-size:20px;font-weight:600}
</style></head><body>
<nav><a href="#en" id="n-en" lang="en">English</a><a href="#ja" id="n-ja" lang="ja">日本語</a></nav>
<div data-l="en" lang="en">
<h1>Getting error 60000?</h1>
<p>That happens when your game save was used on another server before. Our server made you a new profile, but
your save still remembers the old one. Enter your old friend code below and we'll switch your new profile to it.
You keep your friend code and your friends.</p>
<p>Each save is restored once. Have more than one old save? Connect with each one and restore it with its own old
friend code and in-game name.</p>
<p>Connect from the game once first. Then do this within 24 hours, before you battle anyone. Don't erase your save.</p>
<p><b>Open this page on the same home internet as your console</b> (turn off mobile data on a phone). From another connection it also
works, but then we have to check it by hand first.</p>
</div>
<div data-l="ja" lang="ja">
<h1>エラー 60000 が発生しましたか？</h1>
<p>以前、別のサーバーで使ったセーブデータではこのエラーが出ます。このサーバーでは新しいプロフィールが作られますが、セーブデータには以前のものが残っているためです。下に以前の「ともだちコード」を入力すると、同じコードと友だちリストのまま遊べます。</p>
<p>先にゲームから一度接続し、24 時間以内、対戦する前に行ってください。復旧はセーブデータごとに 1 回です。複数ある場合は、それぞれ接続して、そのデータの「ともだちコード」と名前で復旧してください。セーブデータは消さないでください。</p>
<p><b>ゲーム機と同じ自宅のインターネット回線でこのページを開いてください</b>（スマートフォンではモバイルデータ通信をオフにします）。別の回線からでも送信できますが、その場合は担当者が確認してからの復旧になります。</p>
</div>
<form id="f" class="box" method="post">
<h2><span data-l="en">1. Get your old friend code back</span><span data-l="ja" lang="ja">1. 以前の「ともだちコード」を復旧する</span></h2>
<p data-l="en">Only for error 60000. This is your normal code, the one your game shows. Give it to friends who have the <b>same game</b> as you.</p>
<p data-l="ja" lang="ja">エラー 60000 が発生した場合のみご利用ください。ゲームに表示される通常のコードです。<b>同じバージョンのソフト</b>を持つ友だちには、このコードを教えてください。</p>
<label for="fc"><span data-l="en">Your old friend code (12 digits, two groups of 6, for example 123456 789012. Dashes and spaces are optional.)</span><span data-l="ja" lang="ja"> 以前の「ともだちコード」（12 けた。例：123456 789012。スペースやハイフンはなくてもかまいません）</span></label>
<input id="fc" name="fc" placeholder="123456 789012" autocomplete="off" required>
<label for="sn"><span data-l="en">Your in-game name, just as the game shows it. Leave out symbols you can't type.</span><span data-l="ja" lang="ja"> ゲーム内の名前（ゲームに表示されているとおり。入力できない記号は省いてかまいません）</span></label>
<input id="sn" name="sn" autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" required>
<button id="btn" type="submit">Restore my friend code</button>
<div id="out" aria-live="polite"></div>
<noscript><p class="err">This page needs JavaScript. このページには JavaScript が必要です。</p></noscript>
</form>
<div class="box">
<h2><span data-l="en">2. Get a code for friends with the other game</span><span data-l="ja" lang="ja">2. 別バージョンの友だち用コードを作成</span></h2>
<p data-l="en">You have Fossil Fighters: Champions and your friend has the Japanese game (Super Kaseki Horider), or the other way around?
Give them <b>this code instead</b>. Your own code stays the same. <a href="/ffc/crossplay#en">How US-Japan play works</a></p>
<p data-l="ja" lang="ja">日本版「スーパーカセキホリダー」と海外版「Fossil Fighters: Champions」の友だちどうしで遊ぶ場合は、<b>ここで変換したコード</b>を教えてください。ご自身のコードは変わりません。<a href="/ffc/crossplay#ja">くわしい説明</a></p>
<label for="cc"><span data-l="en">Your own friend code, as your game shows it</span><span data-l="ja" lang="ja">あなたの「ともだちコード」（ゲームに表示されているもの）</span></label>
<input id="cc" inputmode="numeric" placeholder="123456 789012" autocomplete="off">
<button id="cgo" type="button">Convert</button>
<div id="cout" aria-live="polite"></div>
</div>
<script>
(function(){
var DISCORD_URL="https://discord.gg/Qrtjxj4";
var OWNER={{OWNER_CONTACT}};
var lang="en";
var JA={btn:"ともだちコードを復旧する",busy:"処理中…",done:"完了しました。あなたのともだちコードは ",done2:" です。ゲームに戻って、もう一度接続してください。",
 net:"サーバーに接続できません。少し待ってから、もう一度お試しください。",
 fail:"うまくいきませんでした。次の点を確認してください。\n- 以前のサーバーで使っていた「ともだちコード」を 12 けたすべて入力しましたか？\n- ゲーム内の名前は合っていますか？\n- 先にゲームから一度接続しましたか？\n最初の接続から 24 時間以内で、まだ対戦していない場合に使えます。何度も試したときは、しばらく待ってください。解決しないときは、Discord で "+OWNER+" までご連絡ください：",
 not_found:"その名前の最近の接続が見つかりません。先にゲームから接続し（エラー 60000 が出ます）、24 時間以内にもう一度お試しください。名前も確認してください。\nすでに対戦した、または復旧済みの場合は、Discord で "+OWNER+" までご連絡ください：",
 check_code:"「ともだちコード」が正しくないようです。以前のコードを 12 けたすべて確認してください。",
 needs_admin:"この復旧は "+OWNER+" が確認します。もう一度送信しても変わりません。Discord でご連絡ください。「ともだちコード」は書き込まないでください。",
 go_online:"復旧したいセーブデータで接続し、接続したままで、もう一度送信してください。",
 rate_limited:"短い時間に何度も送信されたため、今は受け付けできません。入力内容が間違っているとは限りません。20分ほど待ってから、もう一度お試しください。1日に5回を超えると、5時間ほどお待ちいただきます。お急ぎの方は Discord で "+OWNER+" までご連絡ください。",
 already_restored_save:"このセーブデータは復旧済みです。まだエラー 60000 が出る場合は、Discord で "+OWNER+" までご連絡ください。",ref:"受付番号："};
function show(){
 var h=location.hash;
 lang=h==="#ja"?"ja":h==="#en"?"en":/^ja/.test(navigator.language||"")?"ja":"en";
 document.documentElement.lang=lang;
 document.querySelectorAll("[data-l]").forEach(function(e){e.hidden=e.getAttribute("data-l")!==lang});
 ["en","ja"].forEach(function(l){document.getElementById("n-"+l).className=l===lang?"on":""});
 btn.textContent=lang==="ja"?JA.btn:"Restore my friend code";
 cgo.textContent=lang==="ja"?"変換する":"Convert";
}
// The friend code converter (the same one as on /ffc/crossplay).
var CC={en:{us:"Give this to friends with the Japanese game:",jp:"Give this to friends with the US game:",
 both:"Your code works in both versions. Give this to everyone:",bad:"That isn't a valid friend code. Check all 12 digits.",
 off:"US-Japan play is switched off right now.",err:"The server didn't answer. Try again in a minute."},
ja:{us:"日本版の友だちに教えるコード：",jp:"海外版の友だちに教えるコード：",both:"このコードは日本版・海外版の両方で使えます：",
 bad:"正しい「ともだちコード」ではありません。12 けたすべてを確認してください。",off:"現在、海外版との対戦は停止しています。",
 err:"サーバーから応答がありません。少し待ってから、もう一度お試しください。"}};
var cc=document.getElementById("cc"),cgo=document.getElementById("cgo"),cout=document.getElementById("cout");
function convSay(cls,text,code){
 cout.className=cls;cout.textContent=text;
 if(code){var d=document.createElement("div");d.className="big";d.textContent=fmtFC(code);cout.appendChild(d)}
}
function convert(){
 fetch("/api/ffc/crosscode?code="+encodeURIComponent(cc.value)).then(function(r){return r.json()}).then(function(d){
  var t=CC[lang];
  if(d.code&&t[d.from]){convSay("ok",t[d.from],d.code)}
  else{convSay("err",d.error==="cross_region_off"?t.off:d.error==="invalid_friend_code"?t.bad:t.err)}
 }).catch(function(){convSay("err",CC[lang].err)});
}
cgo.addEventListener("click",convert);
cc.addEventListener("keydown",function(e){if(e.key==="Enter")convert()});
var form=document.getElementById("f"),btn=document.getElementById("btn"),out=document.getElementById("out");
function showText(cls,text){out.className=cls;out.textContent=text}
// The API returns the code as 1234-5678-9012 (kept for the admin endpoints and logs); players see it in-game as
// two groups of 6, so show it that way. Anything that isn't exactly 12 digits is shown unchanged.
function fmtFC(fc){var d=String(fc).replace(/[^0-9]/g,"");return d.length===12?d.slice(0,6)+" "+d.slice(6):String(fc)}
function showFailure(){
 out.className="err";
 out.textContent="";
 if(lang==="ja"){out.appendChild(document.createTextNode(JA.fail));out.appendChild(discordLink());return}
 out.appendChild(document.createTextNode(
  "That didn't work. Please check:\n"+
  "- the friend code is the one from your OLD server, all 12 digits;\n"+
  "- your in-game name is exactly as it is on your save;\n"+
  "- you have logged in on this server once before restoring;\n"+
  "- you waited a minute after logging in, then tried again.\n"+
  "This only works within 24 hours of your first connection here, and before you've played a match. If you've "+
  "tried several times, wait a while and try again. Still stuck? Message "+OWNER+" in our Discord: "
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
   "60000), then come back within 24 hours. Check that the name is just as the game shows it.\n"+
   "Already played a match or already restored? Message "+OWNER+" in our Discord: ";
 }else if(cat==="check_code"){
  t="That friend code doesn't look right. Check all 12 digits of your OLD friend code as shown in the game."+
   (r?"\nStill stuck? Message "+OWNER+" in our Discord with this code: "+r+"\n":"\nStill stuck? Message "+OWNER+" in our Discord: ");
 }else if(cat==="needs_admin"){
  t=r?"This one needs "+OWNER+" to finish it. Your request is saved as "+r+". Message "+OWNER+" in our Discord with that "+
   "code; it is all they need, so don't post your friend code. Trying again won't change this.\n":
   "This one needs "+OWNER+" to finish it. Message "+OWNER+" in our Discord: ";
 }else if(cat==="go_online"){
  t="Go online with your new save (Nintendo WFC settings \u2192 connect), keep it connected, then submit again."+
   (r?"\nStill stuck? Message "+OWNER+" in our Discord with this code: "+r+"\n":"\nStill stuck? Message "+OWNER+" in our Discord: ");
 }else if(cat==="already_restored_save"){
  t="This save already has its old friend code. If the game still shows error 60000, message "+OWNER+" in our Discord with your R-code"+
   (r?": "+r+"\n":". ");
 }else if(cat==="rate_limited"){
  t="Too many tries for now. That doesn't mean your details are wrong. Wait 20 minutes, then try once more. After 5 tries "+
   "in a day the wait is about 5 hours. Can't wait? Message "+OWNER+" in our Discord: ";
 }else{
  return false;
 }
 if(lang==="ja"){t=JA[cat]+(r?"\n"+JA.ref+r:"")+"\n"}
 out.className="err";
 out.textContent="";
 out.appendChild(document.createTextNode(t));
 out.appendChild(discordLink());
 return true;
}
form.addEventListener("submit",function(ev){
 ev.preventDefault();
 btn.disabled=true;
 btn.textContent=lang==="ja"?JA.busy:"Working...";
 showText("","");
 fetch("/api/ffc/restore_fc",{
  method:"POST",
  headers:{"Content-Type":"application/json"},
  body:JSON.stringify({friend_code:document.getElementById("fc").value,ingame_name:document.getElementById("sn").value})
 }).then(function(r){return r.json().then(function(d){return {ok:r.ok,d:d}})}).then(function(res){
  btn.disabled=false;
  show();
  if(!res.ok){if(!(res.d&&showCategory(res.d.category,res.d.ref))){showFailure()}return}
  if(lang==="ja"){showText("ok",JA.done+fmtFC(res.d.friend_code)+JA.done2);return}
  showText("ok","Done! Your friend code is now "+fmtFC(res.d.friend_code)+". Go back to the game and connect again.");
 }).catch(function(e){
  btn.disabled=false;
  show();
  showText("err",lang==="ja"?JA.net:"Can't reach the server right now. Please try again in a minute.");
 });
});
window.addEventListener("hashchange",function(){showText("","");convSay("","");show()});
show();
})();
</script></body></html>
`

// ownerContactName: config.xml ownerContactName (set in StartServer; default common.DefaultOwnerContactName).
var ownerContactName = common.DefaultOwnerContactName

// restoreFCPageHTML: the page with the owner's contact name as a JS string literal (json-quoted; it is only ever
// put in with createTextNode, never as HTML).
func restoreFCPageHTML(owner string) string {
	if strings.TrimSpace(owner) == "" {
		owner = common.DefaultOwnerContactName
	}
	q, _ := json.Marshal(owner) // escapes quotes, backslashes and <, >, & as \u003c etc.
	return strings.Replace(ffcRestoreFCHTML, "{{OWNER_CONTACT}}", string(q), 1)
}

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
	body := []byte(withSourceFooter(restoreFCPageHTML(ownerContactName)))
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
