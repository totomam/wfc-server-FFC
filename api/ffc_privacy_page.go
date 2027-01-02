package api

import (
	"html"
	"net/http"
	"strconv"
	"strings"

	"wwfc/database"
	"wwfc/ffcmatch"
)

// The privacy policy, GET /ffc/privacy (batch 171; before: a short notice). English first, then the same in Japanese: change
// both together (TestPrivacyLanguages compares their parts), and the date and version note with them.
//
// Where its facts come from:
//   - IP addresses, console checks: config.xml personalDataRetentionDays (default 365), wwfc purge (database/purge.go,
//     console_checks.go). Log files: ops removes the addresses after about 30 days; the files are kept (owner 2026-12-25).
//   - login history: database.LoginHistoryDays, wwfc purge. Network codes: database.NetHistoryDays (30).
//   - country totals: ffcstats, only with a countryDB.
//   - battle records: relay/record.go, 90 days (recMaxAge); ops copies them to a private GitHub repo.
//   - battle bot memory: battlebot/memory.go, battle_bot_remember_days (30) in ffc_match.json.
//   - backups: 14 days, the copies at GitHub encrypted (nightly jobs, ops). Discord bot: ffcbot/data_policy.go.
//   - age rule, contact, no money, keeping what helps the server and the bot: owner 2026-12-26.

const privacyCSS = `:root{--bg:#fff;--fg:#1b1b1b;--mut:#5f5f5f;--line:#ddd;--acc:#2a7a3b;--box:#f4f7f4}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#a3a3a3;--line:#333;--acc:#5fc46f;--box:#1e2320}}
body{margin:0 auto;padding:16px;background:var(--bg);color:var(--fg);font:15px/1.5 system-ui,sans-serif;max-width:680px}
h1{font-size:22px;margin:0 0 4px}h2{font-size:17px;margin:28px 0 6px;padding-top:12px;border-top:1px solid var(--line)}h3{font-size:15px;margin:16px 0 2px}
p{margin:0 0 10px}ul,ol{margin:0 0 10px;padding-left:20px}li{margin:3px 0}a{color:var(--acc)}.mut{color:var(--mut);font-size:13px}
.box{background:var(--box);border:1px solid var(--line);border-radius:8px;padding:10px 14px;margin:12px 0}
.item{border-bottom:1px solid var(--line);padding:8px 0}.item b{display:block}.item span{display:block}.item i{font-style:normal;color:var(--mut)}
#ja{margin-top:48px}`

const privacyEN = `<h1>Privacy Policy</h1>
<p><a href="#ja" lang="ja">日本語</a></p>
<p class="mut">Fossil Fighters: Champions server and FFC BOT &middot; {{VERSION}}</p>
<div class="box"><b>In short</b>
<ul><li>We keep what is needed to run the game online, keep it fair, and make the server and its battle bot better.</li>
<li>No ads, no tracking, and we never sell your data. The server makes no money.</li>
{{IP_SHORT}}
<li>You can ask to see or delete your data: {{CONTACT}}.</li></ul></div>
<p><b>Contents</b></p>
<ol><li><a href="#who">Who we are</a></li><li><a href="#what">What we collect, why, and for how long</a></li><li><a href="#from">Where it comes from</a></li><li><a href="#legal">Our legal reasons</a></li>
<li><a href="#public">What other people can see</a></li><li><a href="#share">Who we share it with</a></li><li><a href="#where">Where it is stored</a></li><li><a href="#rights">Your choices and rights</a></li>
<li><a href="#kids">Children</a></li><li><a href="#auto">Automatic decisions</a></li><li><a href="#safe">Security and cookies</a></li><li><a href="#change">Changes to this policy</a></li></ol>

<h2 id="who">1. Who we are</h2>
<p>This is a small, non-commercial fan project that lets Fossil Fighters: Champions and its Japanese version be played online again. It is run by one
person, known as <b>{{NAME}}</b>, who is responsible for your data (the "controller"), with help from volunteer moderators. It is not connected
with Nintendo or the game's makers.</p>
<p>Contact for anything in this policy: {{CONTACT}}.</p>
<p>The policy covers the game server, its web pages and our Discord bot (FFC BOT). Discord itself has its own privacy policy.</p>

<h2 id="what">2. What we collect, why, and for how long</h2>
<h3>When you connect</h3>
<div class="item"><b>Profile</b><span>Your profile number (the base of your friend code), your console's Wi-Fi Connection ID, your game's own code and your in-game name.</span><span><i>Why:</i> to log you in, make friend codes and friend lists work, and choose which battle bot you meet.</span><span><i>How long:</i> as long as the server runs, or until you ask us to delete it.</span></div>
<div class="item"><b>IP address</b><span>The address you connect from.</span><span><i>Why:</i> to connect players, stop abuse, enforce bans, and choose which battle bot you meet.</span><span><i>How long:</i> in log files about 30 days; {{IP_DB}}</span></div>
<div class="item"><b>Login history</b><span>When you connect and leave.</span><span><i>Why:</i> to fix problems, help with lost friend codes and stop abuse.</span><span><i>How long:</i> {{LOGINS}}.</span></div>
<div class="item"><b>Console check</b><span>A scrambled value made from your login details, how often and when it was seen, whether it is a console or an emulator, and whether it has used the patched game.</span><span><i>Why:</i> to notice when somebody else uses your profile.</span><span><i>How long:</i> {{CHECK}}; the note about the patched game is kept.</span></div>
<div class="item"><b>Scrambled network code</b><span>Made from part of your IP address. Nobody outside the server can turn it back.</span><span><i>Why:</i> to keep ratings fair, for example when someone battles their own second account.</span><span><i>How long:</i> 30 days.</span></div>
{{COUNTRY}}<h3>When you play</h3>
<div class="item"><b>Battle records</b><span>Who played whom and when, names and nicknames, teams, every move, the result and how good the connection was. All online battles pass through our server.</span><span><i>Why:</i> results, rankings and tournaments; finding bugs and cheating; making the battle bot and our battle simulator better.</span><span><i>How long:</i> 90 days on the server; results, and a copy of the full record in a private archive, with no end date or until you ask us to delete them.</span></div>
<div class="item"><b>Team Plaza</b><span>The teams, ratings and game records you upload.</span><span><i>Why:</i> so other players can find and battle them.</span><span><i>How long:</i> until you remove the team or ask us to.</span></div>
<div class="item"><b>Playtime and searches</b><span>How long you play each day, and when you look for an opponent.</span><span><i>Why:</i> your level, better matchmaking, and showing the best times to find a battle.</span><span><i>How long:</i> no end date, or until you ask us to delete them.</span></div>
<div class="item"><b>Battle bot memory</b><span>{{BOTMEM}}{{LADDER}}</span><span><i>Why:</i> the bot uses this to choose its team{{LADDER_WHY}} for your next battle.</span><span><i>How long:</i> up to 30 days.</span></div>
<h3>When you use our web pages or Discord</h3>
<div class="item"><b>Friend code restore</b><span>The friend code and in-game name you type, and your IP address.</span><span><i>Why:</i> to give the code back to the right person.</span><span><i>How long:</i> the request is kept as proof of who got which code; the IP address{{RESTORE_IP}}.</span></div>
<div class="item"><b>Discord link and bot</b><span>If you link your game: your Discord account number, your matches (recorded ones from before you linked, too) and reported scores, rating, levels, tournament entries and settings.</span><span><i>Why:</i> profiles, rankings and tournaments.</span><span><i>How long:</i> until you unlink or use <b>Delete my data…</b> in <code>/settings</code>. Matches stay, shown as "(deleted player)". <code>/help</code> has the details. The bot can't read your chat and never sends direct messages.</span></div>
{{VIDEO}}<div class="item"><b>Leaderboard name</b><span>A name you typed for our leaderboard.</span><span><i>Why:</i> to show it there.</span><span><i>How long:</i> until you ask us to delete it.</span></div>
<h3>Fair play and running the server</h3>
<div class="item"><b>Bans and notes</b><span>The reason, dates and moderator of a ban. A note when moderators find that two profiles are one player.</span><span><i>Why:</i> to keep the game fair.</span><span><i>How long:</i> no end date.</span></div>
<div class="item"><b>Server logs</b><span>Technical messages: connections, logins, errors and names our filter refused.</span><span><i>Why:</i> to find and fix problems.</span><span><i>How long:</i> no end date. IP addresses are removed after about 30 days; names and account numbers stay.</span></div>
<div class="item"><b>Backups</b><span>Copies of all of the above. The ones outside our server are encrypted.</span><span><i>Why:</i> to restore the server after a failure.</span><span><i>How long:</i> about 2 weeks.</span></div>
<p>"No end date" means: for as long as the server runs and the data helps to run or improve it. Once a year we check whether that is still true.</p>

<h2 id="from">3. Where it comes from</h2>
<p>Most of it is sent by your console or emulator when you play. Some of it you type yourself (restore page, Discord). Bans, notes and tournament
results are added by us. We don't buy or collect data about you anywhere else.</p>

<h2 id="legal">4. Our legal reasons</h2>
<p>Some laws, such as those in the EU and the UK, ask us to name a legal reason:</p>
<ul><li><b>Because you asked for it:</b> logging you in, connecting battles, giving a friend code back, linking Discord.</li>
<li><b>Legitimate interest:</b> keeping the server safe and fair (IP addresses, logs, bans, console and network checks), and improving the server, the battle bot and the simulator (battle records, playtime, searches; for battle bot tests also your profile and IP address). We only do this where it doesn't outweigh your own interests. You can object; see section 8.</li></ul>
<p>You don't have to give us any of this, but the game can't connect without the profile, IP address and battle data.</p>

<h2 id="public">5. What other people can see</h2>
<ul><li><b>Everybody:</b> your in-game name, profile number, battle results and times, rankings and Team Plaza teams, on our web pages and in Discord posts. A friend code can be worked out from a profile number.</li>
<li><b>Everybody:</b> whether a friend code is or was banned, with the in-game name, reason and dates.</li>
<li><b>Everybody, only if you use them:</b> your friend code through <code>/code</code>, the looking-for-battle board, accepted challenges and tournament sets.</li>
<li><b>Your opponent:</b> your name and team. Battles go through our server, which hides your IP address from the other player. In rare cases two consoles connect directly, and then the other console gets your address.</li>
{{VIDEO_SEEN}}<li><b>Moderators:</b> linked games, friend codes, matches, when a linked player last played, restore requests, and whether two players used the same console or home connection. Not your IP address.</li>
<li><b>Server administrators:</b> the rest.</li></ul>

<h2 id="share">6. Who we share it with</h2>
<p>We don't sell your data or share it for advertising. These companies process it for us:</p>
<ul><li><b>Vultr</b> hosts the server.</li>
<li><b>GitHub</b> stores the encrypted backups and the private archive of battle records.</li>
<li><b>Discord</b> shows our bot's posts and commands.</li>
<li><b>Anthropic</b> provides the AI tools (Claude) that help us run the server and study battles. They can see logs and records while they work.</li></ul>
<p>Battle records may be used to predict tournament battles. The predictions can be public; the records stay private. We would only give data to
authorities if the law requires it.</p>

<h2 id="where">7. Where it is stored</h2>
<p>The server and the companies above are mainly in the United States. If you play from another country, your data is sent there. Privacy rules
there can be different from those where you live.</p>

<h2 id="rights">8. Your choices and rights</h2>
<p>Wherever you live, you can ask us to:</p>
<ul><li><b>show</b> you the data we have about you, or send you a copy;</li><li><b>correct</b> something that is wrong;</li><li><b>delete</b> your data;</li>
<li><b>stop or limit</b> a use you object to, for example using your battles to improve the bot.</li></ul>
<p><b>How:</b> {{CONTACT_DO}}, with your friend code and in-game name. We'll check that the
profile is yours, for example by asking you to connect. We answer within 30 days, and it's free. Please don't post your friend code in public.</p>
<p><b>By yourself:</b> unlink your game or delete your bot data with <code>/settings</code> in Discord, and remove your team in Team Plaza.</p>
<p><b>What can stay after a deletion:</b> old server logs (names and account numbers, no IP address), records we need to keep a ban working, and your
opponents' results without your name. Backups run out after about 2 weeks. If your profile itself is deleted, your friend code is gone for good.</p>
<p>In the EU, the UK, Japan and some other places you can also complain to your data protection authority. We'd be glad if you wrote to us first.</p>

<h2 id="kids">9. Children</h2>
<p>Players of all ages are welcome, but <b>if you are under 13, ask a parent or guardian before you play online</b>. The game doesn't tell us your age, so we
can't check it. Please don't use your real name as your in-game name. Discord has its own minimum age.</p>
<p>Parents and guardians can write to us to see or delete a child's data, or to stop us from collecting more. If we learn that a child under 13 plays without that
permission, we delete the data.</p>

<h2 id="auto">10. Automatic decisions</h2>
<p>The server refuses some names, limits how often something can be done, and doesn't count a match for the rankings when both players seem to be on the same
console or home connection. It can also choose a different battle bot for you, for example a stronger one in a test. This only affects the game. If you think it got something wrong, ask a moderator and a person will look at it.</p>

<h2 id="safe">11. Security and cookies</h2>
<p>Access to the server is limited to its administrators, backups outside the server are encrypted, and IP addresses are removed as described above. No system is perfectly
safe. Because the game is old, the consoles use old encryption, and our web pages are not encrypted (http): don't type anything there except what the page asks for.
If a leak puts you at risk, we'll announce it in Discord and on our web pages.</p>
<p>Our web pages use no cookies, ads or tracking. They don't react to "Do Not Track" signals because there is nothing to turn off.</p>

<h2 id="change">12. Changes to this policy</h2>
<p>When something important changes, we change the date at the top and post it in our Discord before it takes effect.</p>
<p class="mut">Version 2, December 26, 2026: new structure; contact address, legal reasons, rights and children's section added; login history limited to 2 years.</p>{{VERSION_NEW}}`

const privacyJA = `<h1>プライバシーポリシー</h1>
<p class="mut">スーパーカセキホリダー／Fossil Fighters: Champions サーバー、FFC BOT &middot; {{VERSION}}</p>
<p class="mut">英語版と内容が異なる場合は、英語版が優先されます。</p>
<div class="box"><b>要点</b>
<ul><li>ゲームをオンラインで動かし、公平に保ち、サーバーと対戦ボットを改良するために必要な情報を保存します。</li>
<li>広告や追跡はありません。情報を販売することもありません。このサーバーは収益を得ていません。</li>
{{IP_SHORT}}
<li>ご自身の情報の確認や削除を依頼できます。{{CONTACT}}。</li></ul></div>
<p><b>目次</b></p>
<ol><li><a href="#ja-who">運営者</a></li><li><a href="#ja-what">保存する情報、目的、期間</a></li><li><a href="#ja-from">情報の入手元</a></li><li><a href="#ja-legal">法的な根拠</a></li>
<li><a href="#ja-public">ほかの人に見える情報</a></li><li><a href="#ja-share">情報の提供先</a></li><li><a href="#ja-where">保存場所</a></li><li><a href="#ja-rights">あなたの権利</a></li>
<li><a href="#ja-kids">お子さまについて</a></li><li><a href="#ja-auto">自動的な判断</a></li><li><a href="#ja-safe">安全対策と Cookie</a></li><li><a href="#ja-change">このポリシーの変更</a></li></ol>

<h2 id="ja-who">1. 運営者</h2>
<p>「スーパーカセキホリダー」と海外版「Fossil Fighters: Champions」をもう一度オンラインで遊べるようにする、営利を目的としない小さなファン活動です。
<b>{{NAME}}</b> という名前で活動する個人が運営し、あなたの情報に責任を持ちます（「管理者」）。ボランティアのモデレーターが手伝っています。任天堂やゲームの制作会社とは関係ありません。</p>
<p>このポリシーについてのご連絡：{{CONTACT}}。</p>
<p>対象は、ゲームサーバー、そのウェブページ、Discord ボット（FFC BOT）です。Discord そのものには、Discord のプライバシーポリシーがあります。</p>

<h2 id="ja-what">2. 保存する情報、目的、期間</h2>
<h3>接続したとき</h3>
<div class="item"><b>プロフィール</b><span>プロフィール番号（「ともだちコード」のもと）、本体の Wi-Fiコネクション ID、ソフトごとのコード、ゲーム内の名前。</span><span><i>目的：</i>ログイン、「ともだちコード」やともだちリスト、どの対戦ボットと対戦するかを決めるため。</span><span><i>期間：</i>サーバーが続く間、または削除の依頼があるまで。</span></div>
<div class="item"><b>IP アドレス</b><span>接続元のアドレス。</span><span><i>目的：</i>プレイヤーどうしの接続、不正の防止、利用停止、どの対戦ボットと対戦するかを決めるため。</span><span><i>期間：</i>ログファイルでは約 30 日。{{IP_DB}}</span></div>
<div class="item"><b>接続の履歴</b><span>接続と切断の日時。</span><span><i>目的：</i>問題の解決、「ともだちコード」の復旧の手伝い、不正の防止のため。</span><span><i>期間：</i>{{LOGINS}}。</span></div>
<div class="item"><b>本体の照合</b><span>ログイン情報から作った、元に戻せない照合用の値、その回数と日時、実機かエミュレーターか、改造版のソフトを使ったことがあるか。</span><span><i>目的：</i>ほかの人があなたのプロフィールを使っていないか確かめるため。</span><span><i>期間：</i>{{CHECK}}。改造版についての記録は残します。</span></div>
<div class="item"><b>ネットワークの符号</b><span>IP アドレスの一部から作った符号。サーバーの外の人が元に戻すことはできません。</span><span><i>目的：</i>自分の 2 つ目のアカウントと対戦した場合などに、レートを公平に保つため。</span><span><i>期間：</i>30 日。</span></div>
{{COUNTRY}}<h3>遊んだとき</h3>
<div class="item"><b>対戦の記録</b><span>対戦した相手と日時、名前とニックネーム、チーム、すべての行動、結果、通信の状態。通信対戦はすべてこのサーバーを通ります。</span><span><i>目的：</i>結果、ランキング、大会のため。不具合や不正を見つけるため。対戦ボットと対戦シミュレーターを改良するため。</span><span><i>期間：</i>サーバーでは 90 日。結果と、非公開の保管場所にある全記録のコピーは期限なし、または削除の依頼があるまで。</span></div>
<div class="item"><b>みんなのチームひろば</b><span>登録したチーム、評価、送信されたゲームの記録。</span><span><i>目的：</i>ほかのプレイヤーが見つけて対戦できるようにするため。</span><span><i>期間：</i>チームを削除するまで、または削除の依頼があるまで。</span></div>
<div class="item"><b>プレイ時間と対戦相手の検索</b><span>1 日ごとのプレイ時間と、対戦相手を探した日時。</span><span><i>目的：</i>レベルの計算、対戦相手探しの改善、対戦しやすい時間帯の案内のため。</span><span><i>期間：</i>期限なし、または削除の依頼があるまで。</span></div>
<div class="item"><b>対戦ボットの記憶</b><span>{{BOTMEM}}{{LADDER}}</span><span><i>目的：</i>ボットが次の対戦のチーム{{LADDER_WHY}}を選ぶため。</span><span><i>期間：</i>最長 30 日。</span></div>
<h3>ウェブページや Discord を使ったとき</h3>
<div class="item"><b>「ともだちコード」の復旧</b><span>入力した「ともだちコード」とゲーム内の名前、IP アドレス。</span><span><i>目的：</i>コードを正しい持ち主に戻すため。</span><span><i>期間：</i>だれにどのコードを戻したかの証拠として、依頼の記録は残します。IP アドレス{{RESTORE_IP}}。</span></div>
<div class="item"><b>Discord との連携とボット</b><span>ゲームを連携した場合：Discord アカウントの番号、対戦（連携する前に記録されたものも含みます）と報告した結果、レート、レベル、大会への参加、設定。</span><span><i>目的：</i>プロフィール、ランキング、大会のため。</span><span><i>期間：</i>連携を解除するか <code>/settings</code> の <b>Delete my data…</b> を使うまで。対戦は「(deleted player)」という表示で残ります。くわしくは <code>/help</code>（英語）をご覧ください。ボットはチャットを読めず、ダイレクトメッセージも送りません。</span></div>
{{VIDEO}}<div class="item"><b>ランキング用の名前</b><span>ランキングのために入力した名前。</span><span><i>目的：</i>ランキングに表示するため。</span><span><i>期間：</i>削除の依頼があるまで。</span></div>
<h3>公平さとサーバーの運営のため</h3>
<div class="item"><b>利用停止と記録</b><span>利用停止の理由、期間、担当したモデレーター。2 つのプロフィールが同じ人のものだとモデレーターが判断した場合は、その記録。</span><span><i>目的：</i>ゲームを公平に保つため。</span><span><i>期間：</i>期限なし。</span></div>
<div class="item"><b>サーバーのログ</b><span>接続、ログイン、エラー、使用できなかった名前などの技術的な記録。</span><span><i>目的：</i>問題を見つけて直すため。</span><span><i>期間：</i>期限なし。IP アドレスは約 30 日後に取り除きます。名前と番号は残ります。</span></div>
<div class="item"><b>バックアップ</b><span>上のすべての情報のコピー。サーバーの外にあるものは暗号化されています。</span><span><i>目的：</i>故障のあとにサーバーを元に戻すため。</span><span><i>期間：</i>約 2 週間。</span></div>
<p>「期限なし」とは、サーバーが続き、その情報が運営や改良に役立つ間という意味です。今も必要かどうかを、年に 1 回確認します。</p>

<h2 id="ja-from">3. 情報の入手元</h2>
<p>ほとんどの情報は、遊ぶときに本体やエミュレーターから送られます。復旧ページや Discord では、ご自身で入力した情報もあります。利用停止、記録、大会の結果は運営側が追加します。ほかの場所から情報を買ったり集めたりすることはありません。</p>

<h2 id="ja-legal">4. 法的な根拠</h2>
<p>EU や英国などの法律では、情報を使う根拠を示すことが求められています。</p>
<ul><li><b>あなたの希望に応えるため：</b>ログイン、対戦の接続、「ともだちコード」の復旧、Discord との連携。</li>
<li><b>正当な利益：</b>サーバーの安全と公平さを守ること（IP アドレス、ログ、利用停止、本体とネットワークの照合）、サーバー・対戦ボット・シミュレーターの改良（対戦の記録、プレイ時間、検索。対戦ボットのテストではプロフィールと IP アドレスも）。あなたの利益を上回らない範囲でのみ行います。反対することもできます（8 をご覧ください）。</li></ul>
<p>情報の提供は義務ではありませんが、プロフィール、IP アドレス、対戦のデータがないと、ゲームは接続できません。</p>

<h2 id="ja-public">5. ほかの人に見える情報</h2>
<ul><li><b>だれでも：</b>ゲーム内の名前、プロフィール番号、対戦の結果と日時、ランキング、「みんなのチームひろば」のチーム（ウェブページと Discord の投稿）。プロフィール番号からは「ともだちコード」を計算できます。</li>
<li><b>だれでも：</b>その「ともだちコード」が利用停止中か、過去に停止されたか。ゲーム内の名前、理由、期間も表示されます。</li>
<li><b>だれでも（使った場合のみ）：</b><code>/code</code>、対戦相手の募集、成立した対戦の申し込み、大会の試合での「ともだちコード」。</li>
<li><b>対戦相手：</b>名前とチーム。対戦はこのサーバーを通るため、相手に IP アドレスは見えません。まれに本体どうしが直接つながることがあり、その場合は相手の本体にアドレスが伝わります。</li>
{{VIDEO_SEEN}}<li><b>モデレーター：</b>連携したゲーム、「ともだちコード」、対戦、連携したプレイヤーが最後に遊んだ日時、復旧の依頼、2 人のプレイヤーが同じ本体や同じ家の回線を使ったかどうか。IP アドレスは見られません。</li>
<li><b>サーバーの管理者：</b>それ以外の情報。</li></ul>

<h2 id="ja-share">6. 情報の提供先</h2>
<p>情報を販売したり、広告のために提供したりすることはありません。次の会社が、私たちのために情報を扱います。</p>
<ul><li><b>Vultr</b>：サーバーを動かしています。</li>
<li><b>GitHub</b>：暗号化されたバックアップと、対戦の記録の非公開の保管場所があります。</li>
<li><b>Discord</b>：ボットの投稿とコマンドを表示します。</li>
<li><b>Anthropic</b>：サーバーの運営と対戦の研究を助ける AI ツール（Claude）を提供しています。作業中にログや記録を見ることがあります。</li></ul>
<p>対戦の記録は、大会の対戦の予想に使うことがあります。予想は公開することがありますが、記録は公開しません。法律で求められた場合にのみ、公的機関に情報を提供します。</p>

<h2 id="ja-where">7. 保存場所</h2>
<p>サーバーと上の会社は、主にアメリカ合衆国にあります。ほかの国から遊ぶと、情報はそこへ送られます。個人情報についての決まりは、お住まいの国と異なることがあります。</p>

<h2 id="ja-rights">8. あなたの権利</h2>
<p>どこにお住まいでも、次のことを依頼できます。</p>
<ul><li>保存している情報を<b>見る</b>、またはコピーを受け取る</li><li>間違っている情報を<b>直す</b></li><li>情報を<b>削除する</b></li>
<li>ある使い方を<b>やめる、または制限する</b>（例：対戦をボットの改良に使うこと）</li></ul>
<p><b>方法：</b>「ともだちコード」とゲーム内の名前を添えて、{{CONTACT_DO}}。ゲームから接続していただくなどして、ご本人のプロフィールかどうかを確認します。30 日以内にお返事します。費用はかかりません。「ともだちコード」は、だれでも見られる場所には書き込まないでください。</p>
<p><b>ご自身でできること：</b>Discord の <code>/settings</code> で連携の解除とボットの情報の削除、「みんなのチームひろば」でチームの削除。</p>
<p><b>削除後も残ることがあるもの：</b>古いサーバーのログ（名前と番号。IP アドレスはありません）、利用停止を続けるために必要な記録、対戦相手の結果（あなたの名前は消えます）。バックアップは約 2 週間でなくなります。プロフィールそのものを削除すると、「ともだちコード」は元に戻せません。</p>
<p>EU、英国、日本などでは、個人情報を担当する公的機関に苦情を申し立てることもできます。その前にご連絡いただければ幸いです。</p>

<h2 id="ja-kids">9. お子さまについて</h2>
<p>どの年齢の方でも遊べますが、<b>13 歳未満の方は、オンラインで遊ぶ前に保護者の許可をもらってください</b>。ゲームから年齢は送られないため、確認することはできません。ゲーム内の名前に本名を使わないでください。Discord には独自の年齢制限があります。</p>
<p>保護者の方は、お子さまの情報の確認や削除、今後の保存の停止を依頼できます。13 歳未満のお子さまが許可なく遊んでいるとわかった場合は、その情報を削除します。</p>

<h2 id="ja-auto">10. 自動的な判断</h2>
<p>サーバーは、一部の名前を断り、操作の回数を制限し、2 人のプレイヤーが同じ本体や同じ家の回線を使っていると思われる対戦をランキングに数えません。対戦する対戦ボットを変えること（テストでより強いボットにするなど）もあります。影響があるのはゲームの中だけです。間違いだと思う場合は、モデレーターに伝えてください。人が確認します。</p>

<h2 id="ja-safe">11. 安全対策と Cookie</h2>
<p>サーバーに入れるのは管理者だけです。サーバーの外にあるバックアップは暗号化し、IP アドレスは上のとおり取り除きます。完全に安全な仕組みはありません。古いゲームのため、本体の通信には古い暗号が使われ、ウェブページは暗号化されていません（http）。ページで求められたこと以外は入力しないでください。情報の漏えいであなたに危険が及ぶ場合は、Discord とウェブページでお知らせします。</p>
<p>ウェブページでは、Cookie、広告、追跡を使っていません。止めるものがないため、「Do Not Track」の設定には反応しません。</p>

<h2 id="ja-change">12. このポリシーの変更</h2>
<p>大切な変更があるときは、上の日付を変え、変更が始まる前に Discord でお知らせします。</p>
<p class="mut">第 2 版、2026 年 12 月 26 日：構成を新しくしました。連絡先、法的な根拠、権利、お子さまについての項目を追加し、接続の履歴を 2 年までにしました。</p>{{VERSION_NEW}}`

const privacyCountryEN = `<div class="item"><b>Country totals</b><span>One number per country and day, such as "Japan: 5 logins". It isn't linked to you or your profile, and we don't store your location.</span><span><i>Why:</i> to decide which languages and regions to support.</span><span><i>How long:</i> no end date.</span></div>
`

const privacyCountryJA = `<div class="item"><b>国ごとの合計</b><span>「日本：5 回」のような、国と日ごとの数字 1 つだけです。あなたやプロフィールとは結び付けず、場所も保存しません。</span><span><i>目的：</i>対応する言語や地域を決めるため。</span><span><i>期間：</i>期限なし。</span></div>
`

const discordLink = `<a href="https://discord.gg/Qrtjxj4" target="_blank" rel="noopener noreferrer">Discord</a>`

// Set in StartServer: privacyRetentionDays is config.xml personalDataRetentionDays, privacyCountryTotals = <ffcStats> has a
// <countryDB>, privacyEmail is config.xml privacyEmail ("" = the policy names Discord only).
var (
	privacyRetentionDays = 365
	privacyCountryTotals = false
	privacyEmail         = ""
)

// privacyVersion: the version at the top and the line about the newest change. Version 3 is the one with the battle bot's
// memory of Battle with Anyone (batch 184), version 4 the one with the choice of the battle bot (batch 201), version 5 the one with replay videos.
func privacyVersion() (en, enNew, ja, jaNew string) {
	enNew = `
<p class="mut">Version 3, December 29, 2026: the battle bot also remembers the tier of your last team from Battle with Anyone.</p>
<p class="mut">Version 4, December 31, 2026: your profile, console and internet connection can decide which battle bot you meet, for example in a test of a stronger one.</p>`
	jaNew = `
<p class="mut">第 3 版、2026 年 12 月 29 日：対戦ボットが「だれとでも Wi-Fi たいせん」で最後に使ったチームのランク帯（ティア）も記憶することを追加しました。</p>
<p class="mut">第 4 版、2026 年 12 月 31 日：プロフィール、本体、インターネット接続によって、対戦する対戦ボットが変わることがある（より強いボットのテストなど）ことを追加しました。</p>`
	if !videoStore.Settings().On {
		return "Version 4 &middot; Last updated December 31, 2026", enNew, "第 4 版 &middot; 最終更新：2026 年 12 月 31 日", jaNew
	}
	return "Version 5 &middot; Last updated December 31, 2026", enNew + `
<p class="mut">Version 5, December 31, 2026: replay videos added.</p>`, "第 5 版 &middot; 最終更新：2026 年 12 月 31 日", jaNew + `
<p class="mut">第 5 版、2026 年 12 月 31 日：対戦の動画についての説明を追加しました。</p>`
}

// privacyVideo is the part about replay videos (batch 178), empty while they are off. The policy promises to announce a change like
// this one first: replay_videos goes on after that, with the page's version and date.
func privacyVideo() (en, enSeen, ja, jaSeen string) {
	c := videoStore.Settings()
	if !c.On {
		return
	}
	e, j := strconv.Itoa(int(c.Keep.Hours()))+" hours", strconv.Itoa(int(c.Keep.Hours()))+" 時間"
	if d := int(c.Keep.Hours()); d%24 == 0 && d > 24 {
		e, j = strconv.Itoa(d/24)+" days", strconv.Itoa(d/24)+" 日間"
	}
	return `<div class="item"><b>Replay video</b><span>If one of the two players asks for a video of a battle: the video, made from its battle record, and who asked and when (Discord account number).</span><span><i>Why:</i> so the player can watch, save and share the battle.</span><span><i>How long:</i> the video ` + e + `, or less if the server needs the room; the request about 2 days longer.</span></div>
`, `<li><b>Anyone with the link of a replay video:</b> the battle, with the in-game names, vivosaur nicknames and teams of both players. Only the two players of a battle can ask for its video, but they can pass the link on.</li>
`, `<div class="item"><b>対戦の動画</b><span>対戦した 2 人のどちらかが動画を依頼した場合：対戦の記録から作った動画と、依頼した人（Discord のアカウント番号）と日時。</span><span><i>目的：</i>対戦を見たり、保存したり、共有したりできるようにするため。</span><span><i>期間：</i>動画は ` + j + `（空き容量が足りないときは、それより短くなります）。依頼の記録は、その後およそ 2 日間。</span></div>
`, `<li><b>対戦の動画のリンクを知っている人：</b>対戦の内容、2 人のゲーム内の名前、ニックネーム、チーム。動画を依頼できるのは対戦した 2 人だけですが、リンクをほかの人に渡すことはできます。</li>
`
}

func HandleFFCPrivacyPage(w http.ResponseWriter, r *http.Request) {
	if !staticPageMethodOK(w, r) {
		return
	}
	writeStaticPage(w, r, withSourceFooter(ffcPrivacyPage(privacyRetentionDays)), "default-src 'none'; style-src 'unsafe-inline'")
}

// ffcPrivacyPage fills in the live settings, so the policy can't drift from what wwfc purge does.
func ffcPrivacyPage(days int) string {
	name := html.EscapeString(strings.TrimPrefix(ownerContactName, "@"))
	years := strconv.Itoa(database.LoginHistoryDays / 365)
	en := map[string]string{"NAME": name, "COUNTRY": "", "LOGINS": years + " years",
		"CONTACT": "message me (<b>" + name + "</b>) on " + discordLink, "CONTACT_DO": "message me on Discord"}
	ja := map[string]string{"NAME": name, "COUNTRY": "", "LOGINS": years + " 年",
		"CONTACT": discordLink + " で <b>" + name + "</b> にメッセージを送ってください", "CONTACT_DO": "Discord でメッセージを送ってください"}
	if privacyEmail != "" {
		m := html.EscapeString(privacyEmail)
		mail := `<a href="mailto:` + m + `">` + m + `</a>`
		en["CONTACT"], ja["CONTACT"] = mail+", or "+en["CONTACT"], mail+" にメールを送るか、"+ja["CONTACT"]
		en["CONTACT_DO"], ja["CONTACT_DO"] = "write to "+mail+" or message me on Discord", mail+" にメールを送るか、Discord でメッセージを送ってください"
	}
	if privacyCountryTotals {
		en["COUNTRY"], ja["COUNTRY"] = privacyCountryEN, privacyCountryJA
	}
	en["VIDEO"], en["VIDEO_SEEN"], ja["VIDEO"], ja["VIDEO_SEEN"] = privacyVideo()
	en["VERSION"], en["VERSION_NEW"], ja["VERSION"], ja["VERSION_NEW"] = privacyVersion()
	en["LADDER"], en["LADDER_WHY"], ja["LADDER"], ja["LADDER_WHY"] = "", "", "", ""
	v := 4 // the page's version: one more for each part that is on
	if videoStore.Settings().On {
		v++
	}
	if ffcmatch.GetConfig().BattleBotLadder { // batch 203: battle_bot_ladder, one version more than without it
		v++
		n := v
		en["LADDER"], en["LADDER_WHY"] = " Also the level (1 to 20) you have reached against it, and whether you won or lost since it last changed.", " and its strength"
		ja["LADDER"], ja["LADDER_WHY"] = "ボットに対して到達したレベル（1 ～ 20）と、レベルが最後に変わってからの勝ち負けも含みます。", "と強さ"
		en["VERSION"] = "Version " + strconv.Itoa(n) + " &middot; Last updated December 31, 2026"
		en["VERSION_NEW"] += `
<p class="mut">Version ` + strconv.Itoa(n) + `, December 31, 2026: the battle bot also remembers the level you have reached against it.</p>`
		ja["VERSION"] = "第 " + strconv.Itoa(n) + " 版 &middot; 最終更新：2026 年 12 月 31 日"
		ja["VERSION_NEW"] += `
<p class="mut">第 ` + strconv.Itoa(n) + ` 版、2026 年 12 月 31 日：対戦ボットが、ボットに対して到達したレベルも記憶することを追加しました。</p>`
		if ffcmatch.GetConfig().BattleBotLadderTiers { // batch 204: one version more again
			v++
			en["LADDER"] = " Also the level (1 to 20) you have reached against it in each tier, and whether you won or lost since it last changed."
			ja["LADDER"] = "ボットに対してランク帯ごとに到達したレベル（1 ～ 20）と、レベルが最後に変わってからの勝ち負けも含みます。"
			en["VERSION"] = "Version " + strconv.Itoa(n+1) + " &middot; Last updated January 1, 2027"
			en["VERSION_NEW"] += `
<p class="mut">Version ` + strconv.Itoa(n+1) + `, January 1, 2027: the battle bot remembers a level for each tier.</p>`
			ja["VERSION"] = "第 " + strconv.Itoa(n+1) + " 版 &middot; 最終更新：2027 年 1 月 1 日"
			ja["VERSION_NEW"] += `
<p class="mut">第 ` + strconv.Itoa(n+1) + ` 版、2027 年 1 月 1 日：対戦ボットが、ランク帯ごとにレベルを記憶することを追加しました。</p>`
		}
	}
	en["BOTMEM"] = "The five vivosaurs you showed in your last friend battle against our bot, and the tier of the last team you used against it, in Battle with Anyone too."
	ja["BOTMEM"] = "最後にボットとフレンド対戦をしたときに見せた 5 体の組み合わせと、最後にボットに対して使ったチームのランク帯（ティア）。「だれとでも Wi-Fi たいせん」も含みます。"
	if ffcmatch.GetConfig().BattleBotTierTeams != "" { // batch 207: battle_bot_tier_teams, the five are not kept then
		v++
		en["BOTMEM"] = "The tier of the last team you used against our bot, in a friend battle or Battle with Anyone."
		ja["BOTMEM"] = "最後にボットに対して使ったチームのランク帯（ティア）。フレンド対戦と「だれとでも Wi-Fi たいせん」の両方が対象です。"
		en["VERSION"] = "Version " + strconv.Itoa(v) + " &middot; Last updated January 2, 2027"
		en["VERSION_NEW"] += `
<p class="mut">Version ` + strconv.Itoa(v) + `, January 2, 2027: the battle bot no longer remembers the five vivosaurs of your last friend battle, only their tier.</p>`
		ja["VERSION"] = "第 " + strconv.Itoa(v) + " 版 &middot; 最終更新：2027 年 1 月 2 日"
		ja["VERSION_NEW"] += `
<p class="mut">第 ` + strconv.Itoa(v) + ` 版、2027 年 1 月 2 日：対戦ボットは、最後のフレンド対戦で見せた 5 体を記憶しなくなり、ランク帯だけを記憶します。</p>`
	}
	if days > 0 {
		e, j := strconv.Itoa(days)+" days", strconv.Itoa(days)+" 日"
		switch days {
		case 1:
			e = "1 day"
		case 365:
			e, j = "1 year", "1 年"
		}
		en["IP_SHORT"] = "<li>No IP address is kept longer than " + e + ", except while a ban is running.</li>"
		en["IP_DB"] = "in our database " + e + ", and the last one on your profile until " + e + " after your last login. While a ban is running, until it ends."
		en["CHECK"], en["RESTORE_IP"] = e+" after your last login", " for "+e
		ja["IP_SHORT"] = "<li>IP アドレスを " + j + "より長く残すことはありません（利用停止中を除きます）。</li>"
		ja["IP_DB"] = "データベースでは " + j + "。プロフィールにある最後のアドレスは、最後のログインから " + j + "後まで。利用停止中は、停止が終わるまで。"
		ja["CHECK"], ja["RESTORE_IP"] = "最後のログインから "+j+"後まで", "は "+j
	} else { // purge is off: say so instead of naming a period nobody keeps
		en["IP_SHORT"], en["IP_DB"] = "<li>IP addresses in our database are not deleted automatically at the moment.</li>", "in our database not deleted automatically at the moment."
		en["CHECK"], en["RESTORE_IP"] = "not deleted automatically at the moment", " too"
		ja["IP_SHORT"], ja["IP_DB"] = "<li>データベースの IP アドレスは、現在、自動では削除していません。</li>", "データベースでは、現在、自動では削除していません。"
		ja["CHECK"], ja["RESTORE_IP"] = "現在、自動では削除していません", "も残します"
	}
	fill := func(s string, m map[string]string) string {
		for k, v := range m {
			s = strings.ReplaceAll(s, "{{"+k+"}}", v)
		}
		return s
	}
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Privacy Policy - Fossil Fighters: Champions server</title>
<style>` + privacyCSS + `</style></head><body>
` + fill(privacyEN, en) + `
<div id="ja" lang="ja">
` + fill(privacyJA, ja) + `
</div>
</body></html>
`
}
