package api

import (
	"html"
	"net/http"
	"strings"

	"wwfc/common"
	"wwfc/ffcmatch"
	"wwfc/relay"
)

// US-Japan play (owner 2026-12-22: "Make the page"). A friend code is the profile id plus a check part made from the
// game's own code, so each version of the game refuses the other's codes; the converted code is the same player.
//
//	GET /ffc/crossplay        how to join and play across versions, in English and Japanese, with a code converter
//	GET /ffc/jp               the address of the retired patch page: goes to the Japanese half
//	GET /api/ffc/crosscode    ?code=<friend code>: that player's code for the other version
const (
	ffcCodeUS = "VDEE"
	ffcCodeJP = "VDEJ"
)

// crossRegionOpen: cross-region play is on for everyone (the switch is on, the relay runs, no test list). While it is
// off nobody is handed a code: such a battle would connect directly, which the two versions can't do.
var crossRegionOpen = func() bool {
	c := ffcmatch.GetConfig()
	return c.RelayCrossRegion && relay.Default() != nil && len(c.RelayTestProfiles) == 0
}

type ffcCrossCode struct {
	Code string `json:"code"` // for friends on the other version
	From string `json:"from"` // the version the given code belongs to: "us", "jp", or "both" (one code fits both)
}

// ffcOtherVersionCode: ok is false when code is not a friend code of either version. About 1 player in 128 has the same
// check part in both versions; their one code works everywhere ("both").
func ffcOtherVersionCode(code string) (ffcCrossCode, bool) {
	us, isUS := common.FriendCodePID(code, ffcCodeUS)
	jp, isJP := common.FriendCodePID(code, ffcCodeJP)
	switch {
	case isUS && isJP:
		return ffcCrossCode{common.CalcFriendCodeString(us, ffcCodeUS), "both"}, true
	case isUS:
		return ffcCrossCode{common.CalcFriendCodeString(us, ffcCodeJP), "us"}, true
	case isJP:
		return ffcCrossCode{common.CalcFriendCodeString(jp, ffcCodeUS), "jp"}, true
	}
	return ffcCrossCode{}, false
}

func HandleFFCCrossCode(w http.ResponseWriter, r *http.Request) {
	q, err := parseGet(r, w, RoleNone)
	if err != nil {
		return
	}
	if !crossRegionOpen() {
		replyError(w, http.StatusServiceUnavailable, "cross_region_off")
		return
	}
	c, ok := ffcOtherVersionCode(q.Get("code"))
	if !ok {
		replyError(w, http.StatusBadRequest, "invalid_friend_code")
		return
	}
	replyOK(w, c)
}

func HandleFFCCrossplayPage(w http.ResponseWriter, r *http.Request) {
	if !staticPageMethodOK(w, r) {
		return
	}
	page := strings.ReplaceAll(ffcCrossplayHTML, "{{OWNER}}", html.EscapeString(ownerContactName))
	writeStaticPage(w, r, withSourceFooter(page), "default-src 'none'; connect-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'")
}

func HandleFFCJapanRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/ffc/crossplay#ja", http.StatusFound)
}

// Without scripts both languages show, one after the other. The DS menu words in the Japanese half are as the DS shows
// them: 「DNS自動取得」 has 「しない」/「する」, and the box is 「プライマリDNS」. 「いいえ」 is there for the DSi (not checked).
const ffcCrossplayHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>US-Japan play - Fossil Fighters: Champions / スーパーカセキホリダー</title>
<style>` + ffcInfoCSS + `
nav{display:flex;gap:8px;margin:0 0 12px}nav a{flex:1;text-align:center;padding:11px 8px;border:1px solid var(--line);border-radius:6px;text-decoration:none}
nav a.on{background:var(--acc);color:var(--onacc,#fff);border-color:var(--acc)}
.box{border:1px solid var(--line);border-radius:8px;padding:12px;margin:12px 0}
.big{font-size:20px;font-weight:600;font-variant-numeric:tabular-nums}
.box h2{font-size:15px;margin:0 0 4px}details{border:1px solid var(--line);border-radius:6px;margin:8px 0;padding:0 12px}summary{cursor:pointer;padding:12px 0;font-weight:600;font-size:13px}ol{padding-left:20px}li{margin:4px 0}button{min-height:44px}[hidden]{display:none}
</style></head><body>
<nav><a href="#en" id="n-en" lang="en">English</a><a href="#ja" id="n-ja" lang="ja">日本語</a></nav>

<div class="box">
<h2><span data-l="en">Get a code for friends with the other game</span><span data-l="ja" lang="ja">別バージョンの友だち用コードを作成</span></h2>
<p data-l="en">You have Fossil Fighters: Champions and your friend has the Japanese game (Super Kaseki Horider), or the other way around?
Give them <b>this code instead</b> of your normal one. Your own code stays the same.</p>
<p data-l="ja" lang="ja">日本版「スーパーカセキホリダー」と海外版「Fossil Fighters: Champions」の友だちどうしで遊ぶ場合は、<b>ここで変換したコード</b>を教えてください。ご自身のコードは変わりません。</p>
<label for="fc"><span data-l="en">Your own friend code, as your game shows it</span><span data-l="ja" lang="ja">あなたの「ともだちコード」（ゲームに表示されているもの）</span></label>
<input id="fc" inputmode="numeric" placeholder="123456 789012" autocomplete="off">
<button id="go" type="button"><span data-l="en">Convert</span><span data-l="ja" lang="ja"> 変換する</span></button>
<div id="out" aria-live="polite"></div>
<p data-l="en"><b>Friend has the same game as you?</b> Give them your normal code, the one your game shows.
Error 60000? <a href="/ffc/restore_fc#en">Get your old code back</a>.</p>
<p data-l="ja" lang="ja"><b>同じバージョンの友だちには、</b>ゲームに表示される通常の「ともだちコード」を教えてください。エラー 60000 が出た場合は、<a href="/ffc/restore_fc#ja">復旧ページ</a>へ。</p>
</div>

<div data-l="en" id="en" lang="en">
<h1>Play with friends in Japan</h1>
<p>Fossil Fighters: Champions and the Japanese game (Super Kaseki Horider) can battle each other here. You don't change
your game or your name. This is new, so tell {{OWNER}} on Discord if a battle doesn't work.</p>
<h2>First time here? (how to connect)</h2>
<ol><li>Play the story until multiplayer is unlocked.</li>
<li>Check your Wi-Fi. A DS or DS Lite needs an open or WEP network. A DSi, 3DS or 2DS can also use WPA or WPA2.</li>
<li>Pick your system from the list below and set up a connection.</li>
<li>Set Auto-obtain DNS to No, and both Primary and Secondary DNS to <b>066.042.113.101</b>.</li>
<li>Save and test the connection.</li></ol>
<details><summary>DS, DS Lite</summary>
<p>In the game: Multiplayer, Settings, Yes, then the blue Nintendo Wi-Fi Connection Settings. There: Connection 1, Search for an Access Point, and pick your home network.</p></details>
<details><summary>DSi</summary>
<p>The game has no Settings button on a DSi. On the console: System Settings, Internet, Connection Settings. For WPA or WPA2 Wi-Fi, choose Advanced Setup and set up Connection 4, 5 or 6. Connections 1 to 3 only work with open or WEP Wi-Fi.</p></details>
<details><summary>3DS, 2DS</summary>
<p>On the console: System Settings, Internet Settings, Connection Settings (the big button, not Nintendo DS Connections). Set up Connection 1. Our DNS is only for the game: set Auto-obtain DNS back to Yes for other online use.</p></details>
<details><summary>melonDS (emulator)</summary>
<p>Same steps as on a DS up to Search for an Access Point, then pick melonAP. The DNS settings are the same too.</p></details>
<h2>If you get error 60000</h2>
<p>You keep your old friend code. Don't erase your save.</p>
<ol><li>Open the <a href="/ffc/restore_fc">restore page</a>. Do this within 24 hours of your first connection, before you battle anyone.</li>
<li>In the first box, enter your old friend code (12 digits).</li>
<li>In the second box, enter your in-game name just as the game shows it.</li>
<li>Press Restore my friend code. When it's done, connect from the game again.</li></ol>
<h2>Other error codes</h2>
<details><summary>20100, 20110, 23502</summary>
<p>Your DNS may be wrong. Check that Auto-obtain DNS is No and that the DNS numbers are right.</p></details>
<details><summary>Other codes starting with 23, 24 or 25</summary>
<p>The server is busy or down for maintenance. Wait a few minutes and try again. Still there? Message {{OWNER}} on Discord with the code.</p></details>
<details><summary>Codes starting with 5</summary>
<p>A Wi-Fi or router problem. Starting with 51: check the Wi-Fi password. A DS or DS Lite needs an open or WEP network; on a DSi, WPA or WPA2 works only on Connection 4, 5 or 6 (Advanced Setup). Starting with 512: the Wi-Fi is full, so disconnect another device. Starting with 52 or 53: check the DNS settings too. Starting with 54: the console lost its Wi-Fi while you were online. Connect again, play close to the router, and keep the console charged and its lid open.</p></details>
<details><summary>40755, 40455, 41155 (Team Plaza)</summary>
<p>Team Plaza lost its connection to the server. Your team is safe. Go Back until the game disconnects from Nintendo Wi-Fi Connection, connect again, and search, check or remove your team within about 2 minutes. A Plaza battle takes longer than that, so reconnect after each one.</p></details>
<details><summary>80430, 86420</summary>
<p>The game couldn't connect to your opponent. Try again. Two consoles on the same Wi-Fi: put one on a different network.</p></details>
<details><summary>80431</summary>
<p>No opponent was found for about a minute. Try again.</p></details>
<p>More about each code: <a href="/ffc/errors">error codes</a>.</p>
<h2>Friend battles with the other version</h2>
<ol><li>Both of you connect to this server once.</li>
<li>Each of you converts your own friend code in the box at the top of this page.</li>
<li>Send each other the <b>converted</b> codes. The other game refuses a normal code.</li>
<li>Both of you add the code you got, then go online.</li>
<li>Start a friend battle as usual.</li></ol>
<h2>Battle with Anyone</h2>
<p>No code needed. Players of both versions meet when they search at the same time.</p>
<h2>Team Plaza</h2>
<p>Both games share one Team Plaza: you see teams from players of both versions.</p>
<h2>Bonus Data</h2>
<p>Both games can get Bonus Data from this server.</p>
</div>

<div data-l="ja" id="ja" lang="ja">
<h1>海外のプレイヤーと対戦する</h1>
<p>「スーパーカセキホリダー」と海外版「Fossil Fighters: Champions」で対戦できます。ソフトの改造や名前の変更は必要ありません。新しい機能なので、うまくいかないときは Discord で {{OWNER}} に教えてください。</p>
<h2>はじめての方（接続方法）</h2>
<ol><li>対戦モードが使えるところまで、ストーリーを進めてください。</li>
<li>Wi-Fi を確認してください。DS・DS Lite は「セキュリティなし」か「WEP」のみ対応です。DSi・3DS・2DS は WPA・WPA2 も使えます。</li>
<li>下の一覧からお使いの機種を選び、接続先を設定します。</li>
<li>「DNS自動取得」を「しない」（または「いいえ」）にし、「プライマリDNS」と「セカンダリDNS」の両方に <b>066.042.113.101</b> を入力します。</li>
<li>保存して、接続テストをしてください。</li></ol>
<details><summary>DS・DS Lite</summary>
<p>ゲーム内の「つうしん」→「Wi-Fi せってい」→「はい」→青い「Wi-Fi接続先設定」→「接続先1」→「アクセスポイントを検索」の順に進み、ご自宅のネットワークを選びます。</p></details>
<details><summary>DSi</summary>
<p>DSi では、ゲーム内に「Wi-Fi せってい」は表示されません。本体の「本体設定」→「インターネット」→「接続設定」の順に進み、WPA・WPA2 の Wi-Fi では「上級者設定」を選び、「接続先4」～「接続先6」のどれかを設定します。「接続先1」～「接続先3」は「セキュリティなし」か「WEP」のみ対応です。</p></details>
<details><summary>3DS・2DS</summary>
<p>本体の「本体設定」→「インターネット設定」→「インターネット接続設定」の順に進み、「接続先1」を設定します（「DSソフト用設定」ではありません）。この DNS はゲーム専用です。ほかの通信をするときは、「DNS自動取得」を「する」に戻してください。</p></details>
<details><summary>melonDS（エミュレーター）</summary>
<p>DS と同じ手順で「アクセスポイントを検索」まで進み、「melonAP」を選びます。DNS の設定も同じです。</p></details>
<h2>エラー 60000 が発生したら</h2>
<p>セーブデータを消さなくても、以前の「ともだちコード」をそのまま使えます。</p>
<ol><li><a href="/ffc/restore_fc#ja">復旧ページ</a>を開きます。最初の接続から 24 時間以内に、対戦する前に行ってください。</li>
<li>上の欄に、以前の「ともだちコード」（12 けた）を入力します。</li>
<li>下の欄に、ゲーム内の名前を表示されているとおりに入力します。英字は全角でも半角でもかまいません。</li>
<li>「ともだちコードを復旧する」を押し、完了したらもう一度ゲームから接続してください。</li></ol>
<h2>その他のエラーコード</h2>
<details><summary>20100・20110・23502</summary>
<p>DNS が正しく設定されていない可能性があります。「DNS自動取得」が「しない」（または「いいえ」）になっているか、DNS の数字が合っているかを確認してください。</p></details>
<details><summary>23・24・25 で始まるコード（上記以外）</summary>
<p>サーバーが混み合っているか、メンテナンス中です。数分待ってから、もう一度お試しください。続く場合は、Discord で {{OWNER}} にコードを教えてください。</p></details>
<details><summary>5 で始まるコード</summary>
<p>Wi-Fi やルーターの問題です。51 で始まる場合は、Wi-Fi のパスワードを確認してください。DS・DS Lite は「セキュリティなし」か「WEP」のみ対応です。52・53 で始まる場合は、DNS の設定も確認してください。54 で始まる場合は、通信中に Wi-Fi が切れました。もう一度接続してください。本体を十分に充電し、ルーターの近くで、本体を閉じずに遊んでください。</p></details>
<details><summary>40755・40455・41155（みんなのチームひろば）</summary>
<p>「みんなのチームひろば」とサーバーの接続が切れました。登録したチームは消えていません。「もどる」で Wi-Fiコネクションを切断してから、もう一度接続し、約 2 分以内に検索、チームの確認、またはチームの削除をしてください。「みんなのチームひろば」でバトルをした後も、一度接続し直してください。</p></details>
<details><summary>80430・86420</summary>
<p>対戦相手と接続できませんでした。もう一度お試しください。同じ Wi-Fi を使っている 2 台で対戦する場合は、片方を別のネットワークに接続してください。</p></details>
<details><summary>80431</summary>
<p>約 1 分間、対戦相手が見つかりませんでした。もう一度お試しください。</p></details>
<p>くわしくは<a href="/ffc/errors">エラーコード一覧</a>（英語）をご覧ください。保存する情報については<a href="/ffc/privacy#ja">プライバシー</a>をご覧ください。</p>
<h2>フレンド対戦（海外版対応）</h2>
<ol><li>おたがいに、このサーバーへ一度接続します。</li>
<li>それぞれ、自分の「ともだちコード」をこのページの上の欄で変換します。</li>
<li><b>変換したコード</b>を教え合います。元のコードのままでは、相手のゲームに登録できません。</li>
<li>おたがいに、もらったコードを登録してから接続します。</li>
<li>いつもどおり「ともだちと Wi-Fi たいせん」で対戦できます。</li></ol>
<h2>だれとでも Wi-Fi たいせん</h2>
<p>コードは必要ありません。同じ時間に相手を探していれば、海外のプレイヤーともつながります。</p>
<h2>みんなのチームひろば</h2>
<p>日本版と海外版で共通です。両方のバージョンのプレイヤーのチームが表示されます。</p>
<h2>ついかデータ</h2>
<p>日本版でも海外版でも、このサーバーから受け取れます。</p>
</div>
<script>
(function(){
var T={en:{us:"Give this to friends with the Japanese game:",jp:"Give this to friends with the US game:",
both:"Your code works in both versions. Give this to everyone:",bad:"That isn't a valid friend code. Check all 12 digits.",
off:"US-Japan play is switched off right now.",err:"The server didn't answer. Try again in a minute."},
ja:{us:"日本版の友だちに教えるコード：",jp:"海外版の友だちに教えるコード：",both:"このコードは日本版・海外版の両方で使えます：",
bad:"正しい「ともだちコード」ではありません。12 けたすべてを確認してください。",off:"現在、海外版との対戦は停止しています。",
err:"サーバーから応答がありません。少し待ってから、もう一度お試しください。"}};
var fc=document.getElementById("fc"),out=document.getElementById("out"),lang="en";
function show(){
 var h=location.hash;
 lang=h==="#ja"?"ja":h==="#en"?"en":/^ja/.test(navigator.language||"")?"ja":"en";
 document.documentElement.lang=lang;
 document.querySelectorAll("[data-l]").forEach(function(e){e.hidden=e.getAttribute("data-l")!==lang});
 ["en","ja"].forEach(function(l){document.getElementById("n-"+l).className=l===lang?"on":""});
 out.textContent="";window.scrollTo(0,0);
}
function say(cls,text,code){
 out.className=cls;out.textContent=text;
 if(code){var d=document.createElement("div");d.className="big";d.textContent=code;out.appendChild(d)}
}
function go(){
 fetch("/api/ffc/crosscode?code="+encodeURIComponent(fc.value)).then(function(r){return r.json()}).then(function(d){
  var t=T[lang];
  if(d.code&&t[d.from]){var n=String(d.code).replace(/[^0-9]/g,"");say("ok",t[d.from],n.slice(0,6)+" "+n.slice(6))}
  else say("err",d.error==="cross_region_off"?t.off:d.error==="invalid_friend_code"?t.bad:t.err);
 }).catch(function(){say("err",T[lang].err)});
}
document.getElementById("go").addEventListener("click",go);
fc.addEventListener("keydown",function(e){if(e.key==="Enter")go()});
window.addEventListener("hashchange",show);show();
})();
</script></body></html>
`
