package api

import (
	"net/http"
	"strconv"
	"strings"
)

// Public info pages (ops 2026-12-05, research items P2, P4, A4). Small, static, no external files, phone-sized,
// same look and same rules as /ffc/restore_fc: anything that came from a request goes in with textContent.
//   GET /ffc/errors   error-code lookup with a search box (static table, filtered in the page)
//   GET /ffc/bans     ban lookup by friend code (calls the existing public /api/baninfo; shows nothing it doesn't)
//   GET /ffc/privacy  what the server stores and for how long
//
// Error meanings and their sources (keep this list in step with the page):
//   60000          save was online on another server: restore page (api/ffc_restore_fc.go, DWCi_GPConnectCallback)
//   20100 / 20110  DNS wrong or still on auto (Nintendo support pages a_id 4279 / 4522: can't reach WFC / WFC ended)
//   23502          seen here only from DNS left on auto (ops notes 2026-11-28)
//   other 23xxx    DSi manual: 023000-025999 = servers busy or under maintenance
//   51xxx/52xxx/54xxx  Wi-Fi: security key, connection test (DHCP/DNS/firewall), router (DSi manual, Nintendo WFC booklet)
//   40755/40455/41155  Team Plaza: no usable answer (55 = connection error). The game forgets its connection 119.8 s after its last
//                  use (decomp: ov000/CPSi_SslPeriodical) and Plaza can't make a new one; a login does (ops notes 2026-12-25)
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
<div class="row" data-c="20100 20110"><div class="code">20100, 20110</div>
<div>The game reached Nintendo's old servers instead of ours. Your DNS is wrong or still on Auto. Set Auto-obtain
DNS to No and both Primary and Secondary DNS to 066.042.113.101, then save and test again.</div></div>
<div class="row" data-c="23502"><div class="code">23502</div>
<div>Usually also the DNS. Recheck it first (Auto-obtain No, both DNS 066.042.113.101).</div></div>
<div class="row" data-c="23 24 25 23000 25999"><div class="code">Other codes starting with 23, 24 or 25</div>
<div>The server is busy or down for maintenance. Wait a few minutes and try again. If it keeps happening, message
us on Discord with the code.</div></div>
<div class="row" data-c="51 51000 51099"><div class="code">Codes starting with 51</div>
<div>The console couldn't join your Wi-Fi: wrong security key, or a network type DS games can't use. DS games on
every system (DS, DSi, 3DS, 2DS) need an open or WEP network. WPA and WPA2 don't work for them, even on a 3DS.</div></div>
<div class="row" data-c="52 52000 52099"><div class="code">Codes starting with 52</div>
<div>Joined the Wi-Fi, but the connection test failed: address (DHCP), DNS or a firewall. Recheck the DNS, and that
your router lets the console out.</div></div>
<div class="row" data-c="5 50 53 54 55 56 57 58 59"><div class="code">Other codes starting with 5</div>
<div>A Wi-Fi or router problem: signal, security type or router settings. Move closer to the router and check
it is open or WEP.</div></div>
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
<div class="row" data-c="91010"><div class="code">91010</div>
<div>The connection to the friend server was lost. Check your friend roster: delete your own friend code if it is in
there. Then restart the game or the emulator. Don't reset the DS Wi-Fi settings: that gives you a new friend code.</div></div>
<div class="row" data-c="003 0032002 003-2002 3ds"><div class="code">003-xxxx (3DS)</div>
<div>This comes from the 3DS's own internet settings, not from the DS game. DS games use their own settings on a
3DS: System Settings, Internet Settings, Nintendo DS Connections, Connection 1. Put the DNS there and test it there.
Set your normal 3DS connection's DNS back to Auto: our DNS only answers for the game.</div></div>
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
function norm(s){return String(s).toLowerCase().replace(/[^0-9a-z]/g,"")}
function prefixMatch(key,v){if(!v)return true;var ks=key.split(" ");for(var i=0;i<ks.length;i++){var k=norm(ks[i]);if(k.indexOf(v)===0||v.indexOf(k)===0)return true}return false}
q.addEventListener("input",function(){
 var v=norm(q.value),shown=0;
 for(var i=0;i<rows.length;i++){var ok=prefixMatch(rows[i].getAttribute("data-c"),v);rows[i].hidden=!ok;if(ok)shown++}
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

// ffcPrivacyHTML: plain-language notice. Facts it states and where they come from:
//   - retention (batch 28, owner: "I agree with your suggestions"): config.xml personalDataRetentionDays (default
//     common.DefaultRetentionDays = 365), wwfc purge (database/purge.go) clears IP addresses only: the profile's
//     last IP after that long without a login (except under an active ban), IPs in the event log, restore-request
//     IPs. Friend codes, names, raw battle reports, device ids and ownership checks are kept.
//   - country counts (ffcstats, only with a countryDB): daily totals per country, never an address or a location.
//   - network history (batch 47/49): keyed hashes of the /24 or /64 only, ffc_net_history, deleted after 30 days.
//   - battle records (batch 75/76): relay/record.go, logs/relay, deleted after 90 days (recMaxAge); relay_all relays
//     every battle; ops copies them nightly to a private GitHub repo (owner 2026-12-19: long-term storage).
//   - battle bot memory (batch 155): battlebot/memory.go, state/bot_last_fives.json; battle_bot_remember_days (30) in ffc_match.json.
//   - server log files: kept for good (owner 2026-12-25), one archive a day on the host; ops removes the IP addresses in
//     them after 30 days. The journal and /opt/wfc/logs keep about 30 days.
//   - backups: 14 days, encrypted copies at GitHub (nightly jobs, ops).
//   - webhooks: logging/webhook.go webhookDropKeys never sends IPs, device ids, friend codes.
//
// Contact: the Discord invite, same link as the restore, errors and bans pages (owner 2026-12-05).
const ffcPrivacyHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Privacy - Fossil Fighters: Champions server</title>
<style>` + ffcInfoCSS + `</style></head><body>
<h1>Privacy</h1>
<p class="mut"><a href="#ja" lang="ja">日本語</a></p>
<p>This is a small hobby server that lets Fossil Fighters: Champions play online again. Here is what it keeps
about you, and for how long.</p>
<h2>What we store</h2>
<ul>
<li>Your profile: the profile number behind your friend code, your console's Wi-Fi Connection ID, and your game's
own code.</li>
<li>Your in-game name and the last IP address you connected from.</li>
<li>Your battles: who played whom, when, the teams used and the result.</li>
<li>Team Plaza teams and game records you upload.</li>
<li>Online battles pass through this server, and it keeps a full record of each one: names, nicknames, teams,
every move, and connection timings (ping, lost packets, who disconnected first).</li>
<li>If you play a friend battle against our battle bot: the five vivosaurs you showed. The bot uses them to choose its team for
your next battle.</li>
<li>Server logs: connections, logins, errors and names the filter refused, with IP addresses.</li>
<li>How long you play each day, and when you search for an opponent.</li>
<li>If you link your game in our Discord: which Discord account belongs to your profile. What our Discord bot keeps is
in its /help, under "What the bot keeps".</li>
<li>If you use the restore page: the friend code and in-game name you entered, and your IP address.</li>
<li>When you connect and leave, a name you typed for our leaderboard, and whether your console has used the patched game.</li>
<li>If you are banned: the reason, the dates and who did it. If mods find that two profiles are one player: a note of that.</li>
<li>For the rating rules against second accounts: a scrambled code of the network you connect from (made from the
first part of your IP address, which nobody outside the server can turn back into it), so the server can tell when two profiles used
the same home connection.</li>
<li>For each console: a scrambled check value made from its login details, how many logins had the same value, when it
was first and last seen, and whether it is a console or an emulator.</li>
{{COUNTRY}}</ul>
<h2>How long</h2>
<ul>
<li>IP addresses: cleared after {{RETENTION}}. On your profile that counts from your last login (kept longer only
while a ban on that profile is still running); event records and the restore page too.</li>
<li>Scrambled network codes: deleted after 30 days.</li>
<li>A scrambled check value for each console, to see if its login details stay the same: deleted {{RETENTION}} after
its last login.</li>
<li>Full battle records: kept on the server for 90 days, and copied to a private archive that only the server
team can open, where they are kept until you ask us to remove them: ask a mod on our Discord and we delete your
battle records from the server and the archive.</li>
<li>The five vivosaurs the battle bot remembers: only those of your last friend battle against it, for up to 30 days. A mod
can have them deleted sooner.</li>
<li>Friend codes, names, battle reports, device IDs and ownership checks: kept.</li>
{{COUNTRY_KEPT}}<li>Never a precise location.</li>
<li>Playtime and searches: kept. Discord links: until you unlink.</li>
<li>Server log files: kept for good, without the IP addresses, which are removed after about 30 days. If you ask us to
delete your data, old log files can still hold your in-game name, your profile, console and Discord account numbers.</li>
<li>Logins, bans, leaderboard names and notes about second accounts: kept.</li>
<li>Backups are kept for about two weeks. GitHub may take a little longer to delete the encrypted copies.</li>
<li>Your profile and battle results stay so that friend codes, friends lists and rankings keep working.</li>
</ul>
<h2>Who sees it</h2>
<ul>
<li>Your in-game name and battle results can appear on the public leaderboard and in our Discord posts. Our public pages also
show profile numbers, match times and Team Plaza names; a friend code can be worked out from a profile number.</li>
<li>Anyone can look up whether a friend code is or was banned, with its in-game name, the reason and the dates.</li>
<li>Our Discord posts never include IP addresses or device IDs. Your friend code is shown when you use /code or the
looking-for-battle board, to your opponent when a challenge is accepted, and in the post for your tournament set.</li>
<li>Battle records, with in-game names, are also used by the server team to improve its battle simulator and to predict
tournament battles. The predictions may be shown in public; the records stay private.</li>
<li>Our Discord mods can see linked games, friend codes, matches, when a linked player last played, restore requests,
and whether two players used the same console or home Wi-Fi. Only the server admins can see the rest.</li>
<li>Encrypted backups and the private archive of battle records are stored at GitHub, and the server team uses AI tools
to run the server and to study battles. We don't sell your data.</li>
</ul>
<h2>Questions or deletion</h2>
<p>Ask in our Discord: <a href="https://discord.gg/Qrtjxj4" target="_blank" rel="noopener noreferrer">https://discord.gg/Qrtjxj4</a></p>
` + ffcPrivacyJA + `</body></html>
`

// ffcPrivacyJA is the same notice in Japanese: change both together (TestFFCPrivacyJapanese compares the lists).
const ffcPrivacyJA = `<div id="ja" lang="ja">
<h1 style="margin-top:32px">プライバシー</h1>
<p>ここは「スーパーカセキホリダー」と「Fossil Fighters: Champions」の通信をもう一度楽しむための、個人運営の小さなサーバーです。保存する情報と、その期間を説明します。内容が英語版と異なる場合は、英語版が優先されます。</p>
<h2>保存する情報</h2>
<ul>
<li>プロフィール：「ともだちコード」のもとになる番号、本体の Wi-Fiコネクション ID、ソフトごとのコード。</li>
<li>ゲーム内の名前と、最後に接続したときの IP アドレス。</li>
<li>対戦の記録：対戦した相手、日時、使ったチーム、結果。</li>
<li>「みんなのチームひろば」に登録したチームと、送信されたゲームの記録。</li>
<li>通信対戦はこのサーバーを通るため、1 戦ごとにすべての内容を記録します。名前、ニックネーム、チーム、すべての行動、通信の状態（応答時間、失われたデータ、先に切断した側）が含まれます。</li>
<li>対戦ボットとフレンド対戦をした場合：見せた 5 体のカセキの組み合わせ。ボットが次の対戦のチームを選ぶために使います。</li>
<li>サーバーのログ：接続、ログイン、エラー、使用できなかった名前。IP アドレスも含まれます。</li>
<li>1 日ごとのプレイ時間と、対戦相手を探した日時。</li>
<li>Discord でゲームを連携した場合：どの Discord アカウントがどのプロフィールのものか。Discord ボットが保存する情報は、ボットの /help の「What the bot keeps」（英語）にあります。</li>
<li>復旧ページを使った場合：入力した「ともだちコード」とゲーム内の名前、IP アドレス。</li>
<li>接続と切断の日時、ランキング用に入力した名前、本体で改造版のソフトを使ったことがあるかどうか。</li>
<li>利用停止になった場合：理由、期間、停止した担当者。2 つのプロフィールが同じ人のものだとモデレーターが判断した場合：その記録。</li>
<li>2 つ目のアカウントに関するレートのルールのため：接続元ネットワークを変換した符号。IP アドレスの一部（最後の部分を除く）から作られ、サーバーの外の人が元に戻すことはできません。2 つのプロフィールが同じ家の回線を使ったかどうかを調べるために使います。</li>
<li>本体ごと：ログイン情報から作った照合用の値、同じ値でログインした回数、最初と最後に確認した日時、実機かエミュレーターか。</li>
{{COUNTRY_JA}}</ul>
<h2>保存する期間</h2>
<ul>
<li>IP アドレス：{{IP_JA}}。プロフィールの IP アドレスは、最後のログインから数えます（利用停止中のプロフィールは、停止が終わるまで残します）。イベントの記録と復旧ページの記録も同じ期間です。</li>
<li>ネットワークの符号：30 日後に削除します。</li>
<li>ログイン情報が変わっていないかを調べる、本体ごとの照合用の値：{{CHECK_JA}}。</li>
<li>対戦の全記録：サーバーには 90 日間残します。サーバーの運営チームだけが開ける非公開の保管場所にもコピーし、削除の依頼があるまで残します。Discord でモデレーターに依頼すれば、サーバーと保管場所の両方から削除します。</li>
<li>対戦ボットが覚えている 5 体：最後のフレンド対戦のものだけを、最長 30 日間残します。モデレーターに依頼すれば、早く削除できます。</li>
<li>「ともだちコード」、名前、対戦結果の報告、本体の ID、持ち主の確認の記録：残します。</li>
{{COUNTRY_KEPT_JA}}<li>くわしい位置情報は保存しません。</li>
<li>プレイ時間と対戦相手を探した記録：残します。Discord との連携：解除するまで残します。</li>
<li>サーバーのログ：IP アドレスを約 30 日後に取り除いたうえで、期限なく残します。データの削除を依頼された場合も、古いログにゲーム内の名前と、プロフィール・本体・Discord アカウントの番号が残ることがあります。</li>
<li>接続の記録、利用停止の記録、ランキング用の名前、2 つ目のアカウントに関する記録：残します。</li>
<li>バックアップ：約 2 週間残します。GitHub にある暗号化されたコピーは、削除までもう少しかかることがあります。</li>
<li>「ともだちコード」、ともだちリスト、ランキングが使えるように、プロフィールと対戦結果は残します。</li>
</ul>
<h2>情報を見られる人</h2>
<ul>
<li>ゲーム内の名前と対戦結果は、公開ランキングや Discord の投稿に表示されることがあります。公開ページには、プロフィール番号、対戦の日時、「みんなのチームひろば」の名前も表示されます。プロフィール番号からは「ともだちコード」を計算できます。</li>
<li>「ともだちコード」が利用停止中か、過去に停止されたかは、だれでも調べられます。ゲーム内の名前、理由、期間も表示されます。</li>
<li>Discord の投稿に IP アドレスや本体の ID が載ることはありません。「ともだちコード」が表示されるのは、/code や対戦相手募集を使ったとき、対戦の申し込みが成立したとき（相手に表示）、大会の試合の投稿です。</li>
<li>対戦の記録（ゲーム内の名前を含む）は、対戦シミュレーターの改善と、大会の対戦の予想にも使います。予想は公開することがありますが、記録は公開しません。</li>
<li>Discord のモデレーターが見られるのは、連携したゲーム、「ともだちコード」、対戦、連携したプレイヤーが最後に遊んだ日時、復旧の依頼、2 人のプレイヤーが同じ本体や同じ家の Wi-Fi を使ったかどうかです。それ以外は、サーバーの管理者だけが見られます。</li>
<li>暗号化されたバックアップと、対戦の記録の非公開の保管場所は GitHub にあります。運営チームは、サーバーの運営と対戦の研究に AI ツールを使います。情報を販売することはありません。</li>
</ul>
<h2>質問・削除の依頼</h2>
<p>Discord でご連絡ください：<a href="https://discord.gg/Qrtjxj4" target="_blank" rel="noopener noreferrer">https://discord.gg/Qrtjxj4</a></p>
</div>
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

func HandleFFCPrivacyPage(w http.ResponseWriter, r *http.Request) {
	if !staticPageMethodOK(w, r) {
		return
	}
	writeStaticPage(w, r, withSourceFooter(ffcPrivacyPage(privacyRetentionDays)), "default-src 'none'; style-src 'unsafe-inline'")
}

// privacyCountryTotals: <ffcStats> with a <countryDB> keeps daily login totals per country; the notice says so only
// then (set in StartServer).
var privacyCountryTotals = false

const privacyCountryKeptLine = "<li>Country counts: daily totals only.</li>\n"

const privacyCountryLine = `<li>How many logins came from each country per day: your IP address is looked up in an offline list when you
log in and only the country's daily count is kept, never your address or your location.</li>
`

const privacyCountryKeptLineJA = "<li>国ごとの回数：1 日ごとの合計だけを残します。</li>\n"

const privacyCountryLineJA = "<li>国ごとの 1 日のログイン回数：ログイン時に、サーバー内の一覧で IP アドレスから国を調べ、その日の回数だけを残します。IP アドレスや場所は残しません。</li>\n"

// privacyRetentionDays is config.xml personalDataRetentionDays (set in StartServer; GetConfig fills the default).
var privacyRetentionDays = 365

// ffcPrivacyPage fills in the live retention period, so the notice can't drift from what wwfc purge does.
func ffcPrivacyPage(days int) string {
	period := strconv.Itoa(days) + " days"
	switch days {
	case 1:
		period = "1 day"
	case 365:
		period = "1 year"
	}
	page := ffcPrivacyHTML
	country, countryKept, countryJA, countryKeptJA := "", "", "", ""
	if privacyCountryTotals {
		country, countryKept = privacyCountryLine, privacyCountryKeptLine
		countryJA, countryKeptJA = privacyCountryLineJA, privacyCountryKeptLineJA
	}
	ipJA, checkJA := strconv.Itoa(days)+" 日後に消去します", "最後のログインから "+strconv.Itoa(days)+" 日後に削除します"
	switch {
	case days == 365:
		ipJA, checkJA = "1 年後に消去します", "最後のログインから 1 年後に削除します"
	case days <= 0:
		ipJA, checkJA = "現在、自動では消去していません", "現在、自動では削除していません"
	}
	page = strings.NewReplacer("{{COUNTRY_JA}}", countryJA, "{{COUNTRY_KEPT_JA}}", countryKeptJA, "{{IP_JA}}", ipJA, "{{CHECK_JA}}", checkJA).Replace(page)
	page = strings.ReplaceAll(page, "{{COUNTRY}}", country)
	page = strings.ReplaceAll(page, "{{COUNTRY_KEPT}}", countryKept)
	if days <= 0 {
		// purge disabled: say so plainly instead of naming a period that isn't enforced
		page = strings.ReplaceAll(page, "cleared after {{RETENTION}}", "not cleared automatically at the moment")
		page = strings.ReplaceAll(page, "deleted {{RETENTION}} after\nits last login", "not deleted automatically at the moment")
	}
	return strings.ReplaceAll(page, "{{RETENTION}}", period)
}
