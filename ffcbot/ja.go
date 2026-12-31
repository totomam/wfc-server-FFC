package main

import (
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bwmarrin/discordgo"
)

// Every Japanese text of the bot, next to the English it stands for (batch 202; who gets them: lang.go; the words: ~/ops notes for
// the checker). An answer is translated line by line on its way to Discord, so the code that writes it knows only English.
//
//   - en is a line, or a sentence of one, without its marker ("• ", "-# ", "1. "). {name} stands for what the bot fills in: {a}, {b} and
//     {n} are numbers, {codes} are friend codes, {x} is a tier, {t…} is a text of this table again, anything else is taken as it is. ja has the same ones.
//   - All or nothing: when a line of an answer isn't here, the whole answer stays English, with English buttons. So a new or reworded
//     text is never half Japanese. TestJapanese… finds the ones that got lost: every en must still be in the code, and the cards in
//     its list must be Japanese throughout.
//   - Buttons on posts that everybody sees stay English (jaPublicButtons), so a text names them in English.
type jaText struct{ where, en, ja string }

// jaPublicButtons: named in private texts, but on posts for everybody.
var jaPublicButtons = []string{"Agree", "No", "Contest", "Report score", "Accept", "Not now", "Friend codes", "Ask for a rematch"}

// jaLabels: buttons, menu entries, and the titles, boxes and placeholders of forms and menus.
var jaLabels = []jaText{
	{"panel", "Link my game", "ゲームを連携する"},
	{"panel (the answer is in English)", "My matches", "自分の対戦（英語）"},
	{"panel", "Find a battle", "対戦相手を探す"},
	{"panel", "My friend code", "自分のともだちコード"},
	{"panel (the answer is in English)", "Leaderboard", "ランキング（英語）"},
	{"panel (the answer is in English)", "My settings", "自分の設定（英語）"},
	{"panel, help menu", "Connection help", "接続の手順"},
	{"panel", "Ranked or Casual", "ランク戦かカジュアルか"},
	{"panel", "English", "English"},

	{"help menu", "Help…", "ヘルプ…"},
	{"help menu", "How it works", "使い方"},
	{"help menu, small", "Connect, link, battle", "接続、連携、対戦"},
	{"help menu, small", "DNS, steps for each system, error codes", "DNS、機種ごとの手順、エラーコード"},
	{"help menu", "Linking and friend codes", "連携とともだちコード"},
	{"help menu, small", "/link, /code", "/link、/code"},
	{"help menu", "Finding a battle", "対戦相手の探し方"},
	{"help menu, small", "The board, battle pings, the computer", "募集ボード、お知らせ、コンピューター戦"},
	{"help menu", "Battles and scores", "対戦とスコア"},
	{"help menu, small", "Ranked or Casual, wrong scores", "ランク戦とカジュアル、スコアの間違い"},
	{"help menu (page in English)", "Rating and leaderboards", "レートとランキング（英語）"},
	{"help menu, small", "How rating works, daily limits", "レートのしくみ、1日の上限"},
	{"help menu (page in English)", "Levels and seasons", "レベルとシーズン（英語）"},
	{"help menu, small", "XP, levels, seasons, badges", "XP、レベル、シーズン、バッジ"},
	{"help menu (page in English)", "Tournaments", "大会（英語）"},
	{"help menu, small", "Join, play your sets", "参加と試合"},
	{"help menu (page in English)", "Vivosaurs and tier list", "恐竜とティア表（英語）"},
	{"help menu, small", "/vivo, /tierlist", "/vivo、/tierlist"},
	{"help menu (page in English)", "Your profile, settings and data", "プロフィール、設定、データ（英語）"},
	{"help menu, small", "/profile, /settings, what the bot keeps", "/profile、/settings、ボットが保存する情報"},

	{"connection help, menu", "Which system?", "機種を選んでください"},
	{"connection help, menu", "DS / DS Lite", "DS・DS Lite"},
	{"connection help, menu", "DSi", "DSi"},
	{"connection help, menu", "3DS / 2DS", "3DS・2DS"},
	{"connection help, menu", "melonDS", "melonDS（エミュレーター）"},
	{"connection help, menu", "Played on Wiimmfi or Nintendo WFC before?", "以前 Wiimmfi や Wi-Fiコネクションで遊んだ方"},
	{"connection help, menu", "Other errors", "その他のエラー"},
	{"error code, button and form", "I have an error code", "エラーコードを調べる"},
	{"error code, form", "The code the game shows", "ゲームに表示されたコード"},
	{"error code, form", "60000", "60000"},

	{"link form", "Your own friend code in the game (12 digits)", "ゲームに表示される自分のともだちコード（12けた）"},
	{"link form", "123456 789012", "123456 789012"},
	{"link", "Try again", "もう一度試す"},
	{"link", "Confirm", "確定する"},
	{"link", "Edit", "修正する"},
	{"link", "Check again", "もう一度確認する"},
	{"link", "New code", "新しいコード"},
	{"linked", "Challenge someone", "対戦を申し込む"},
	{"linked", "How battles work", "対戦のしくみ"},

	{"ranked or casual", "Switch to Ranked", "ランク戦に切り替える"},
	{"ranked or casual", "Switch to Casual", "カジュアルに切り替える"},

	{"contest", "The right score", "正しいスコア"},
	{"contest", "Another score…", "ほかのスコア…"},
	{"contest", "It doesn't count", "この対戦は無効"},
	{"contest", "Never mind", "やめる"},
	{"contest", "Take it back", "取り消す"},
	{"contest, menu", "You won {a}–{b}", "{a}–{b} であなたの勝ち"},
	{"contest, menu", "You won {a}–{b}, {n} draw", "{a}–{b} であなたの勝ち、引き分け {n}"},
	{"contest, menu", "You won {a}–{b}, {n} draws", "{a}–{b} であなたの勝ち、引き分け {n}"},
	{"contest, menu", "You lost {a}–{b}", "{a}–{b} であなたの負け"},
	{"contest, menu", "You lost {a}–{b}, {n} draw", "{a}–{b} であなたの負け、引き分け {n}"},
	{"contest, menu", "You lost {a}–{b}, {n} draws", "{a}–{b} であなたの負け、引き分け {n}"},
	{"contest, menu", "A draw {a}–{b}", "{a}–{b} で引き分け"},
	{"contest, menu", "A draw {a}–{b}, {n} draw", "{a}–{b} で引き分け（引き分けのバトル {n}）"},
	{"contest, menu", "A draw {a}–{b}, {n} draws", "{a}–{b} で引き分け（引き分けのバトル {n}）"},
	{"score form", "My wins", "自分の勝ち数"},
	{"score form", "Their wins", "相手の勝ち数"},
	{"score form", "Draws", "引き分けの数"},
	{"score form", "0", "0"},
	{"score form (tournament set)", "Battles won in this set", "この試合で勝ったバトル数"},
	{"score form", "Exact score", "くわしいスコア"},
	{"score form", "Exact score ({x} tier)", "くわしいスコア（{x}ティア）"},
	{"who won", "I won", "自分の勝ち"},
	{"who won", "They won", "相手の勝ち"},
	{"who won", "Draw", "引き分け"},
	{"who won", "Didn't finish", "最後までできなかった"},
	{"who won", "That's right", "これで正しい"},
	{"who won", "Server's score is right", "サーバーのスコアが正しい"},
	{"who won", "Add exact score", "くわしいスコアを入れる"},
	{"who won", "Fix mine", "自分の答えを直す"},
	{"who won", "Send to mods", "モデレーターに送る"},

	{"board", "I want to battle", "対戦したい"},
	{"board", "Stop looking", "募集をやめる"},
	{"board", "Battle pings", "対戦のお知らせ"},
	{"board, menu", "Challenge someone looking…", "募集中の人に申し込む…"},
	{"board, menu", "Pick a tier", "ティアを選んでください"},
	{"board, menu", "Any tier", "どのティアでも"},
	{"board, menu", "any tier", "どのティアでも"},
	{"board, menu", "{x} tier", "{x}ティア"},
	{"board, menu", "Other…", "その他…"},
	{"board, menu, small", "Type your own (up to 40 characters)", "自分で入力する（40文字まで）"},
	{"board, menu", "Pick a game", "ゲームを選んでください"},
	{"board, form", "What are you looking for?", "どんな対戦をしたいですか？"},
	{"board, form", "Tier or team", "ティアやチーム"},
	{"board, form", "e.g. Mono-fire teams", "例：火属性だけのチーム"},
	{"board", "{n} min", "{n}分"},
	{"board", "1 hour", "1時間"},
	{"board", "{n} hours", "{n}時間"},
	{"battle pings", "Turn on", "オンにする"},
	{"battle pings", "Turn off", "オフにする"},
	{"challenge", "Who do you want to challenge?", "だれに申し込みますか？"},
	{"challenge", "Send challenge", "申し込む"},
	{"challenge", "Don't send", "やめる"},
}

// jaTexts: lines and sentences.
var jaTexts = []jaText{
	// 1. The panel, and the first help page
	{"panel", "**{a} online · {b} battling**", "**{a}人がオンライン · {b}人が対戦中**"},
	{"panel", "**New here? Get started**", "**はじめての方へ**"},
	{"panel", "Connect the game to our server once: **Connection help**", "ゲームからこのサーバーに一度接続します。やり方：**接続の手順**"},
	{"panel", "Select **Link my game**. Add the code it gives you in the game, then go online", "**ゲームを連携する** を押します。表示されたコードをゲームに登録して、もう一度接続します"},
	{"panel", "Battle a linked player. The score shows by itself", "連携しているプレイヤーと対戦します。スコアは自動で表示されます"},
	{"panel", "Battle a linked player. You start as **Casual**: no post, no rating", "連携しているプレイヤーと対戦します。最初は **カジュアル** です（投稿なし、レートの変動なし）"},
	{"panel", "Want rated matches? Both of you select **Ranked or Casual** and switch to **Ranked**. Then the bot posts every match with its score by itself",
		"レートが変わる対戦をしたいときは、2人とも **ランク戦かカジュアルか** を押して **ランク戦** に切り替えます。対戦のたびに、ボットがスコアを自動で投稿します"},
	{"panel", "Season {n} ends {time}", "シーズン{n}の終わり：{time}"},
	{"help, first page", "**How it works**", "**使い方**"},
	{"help, first page", "How it works", "使い方"},
	{"help, first page", "Connect the game to our server once: **Connection help** in the menu below", "ゲームからこのサーバーに一度接続します。やり方：下のメニューの **接続の手順**"},
	{"help, first page", "Select **Link my game**", "**ゲームを連携する** を押します"},
	{"help, first page", "Battle a linked player online", "連携しているプレイヤーと通信対戦をします"},
	{"help, first page", "The bot posts the score by itself", "スコアはボットが自動で投稿します"},
	{"help, first page", "Battle a linked player online. You start as **Casual**: no post, no rating", "連携しているプレイヤーと通信対戦をします。最初は **カジュアル** です（投稿なし、レートの変動なし）"},
	{"help, first page", "Want rated matches? Both of you switch to **Ranked** in `/settings`. Then the bot posts every match with its score by itself",
		"レートが変わる対戦をしたいときは、2人とも `/settings`（英語）で **ランク戦** に切り替えます。対戦のたびに、ボットがスコアを自動で投稿します"},
	{"help, first page", "One **match** = every battle until one of you disconnects.", "どちらかが通信を切るまでのバトルを、まとめて1回の **対戦** と数えます。"},

	// 2. Connection help
	{"connection help", "Connection help", "接続の手順"},
	{"connection help", "Needs: Multiplayer unlocked in story. DS and DS Lite need open or WEP Wi-Fi. DSi and 3DS can use normal WPA/WPA2 Wi-Fi. melonDS uses your computer's own connection.",
		"必要なもの：対戦モードが使えるところまで、ストーリーを進めてください。DS・DS Lite の Wi-Fi は「セキュリティなし」か「WEP」のみ対応です。DSi・3DS は WPA・WPA2 も使えます。melonDS はパソコンの回線を使います。"},
	{"connection help", "DNS: `{dns}` for Primary and Secondary DNS, with Auto-obtain DNS: No.", "DNS：「DNS自動取得」を「しない」（または「いいえ」）にし、「プライマリDNS」と「セカンダリDNS」の両方に `{dns}` を入力します。"},
	{"connection help", "Select your system below for the steps.", "下のメニューで機種を選ぶと、手順が表示されます。"},
	{"connection steps", "**DS / DS Lite**", "**DS・DS Lite**"},
	{"connection steps", "In game: Multiplayer > Settings > Yes", "ゲーム内で「つうしん」→「Wi-Fi せってい」→「はい」"},
	{"connection steps", "In the game's Settings: Nintendo Wi-Fi Connection Settings > Connection 1 > Search for an Access Point (do NOT hit manual) > your network",
		"青い「Wi-Fi接続先設定」→「接続先1」→「アクセスポイントを検索」（手動の設定は選ばないでください）→ ご自宅のネットワーク"},
	{"connection steps", "Auto-obtain DNS: No", "「DNS自動取得」を「しない」（または「いいえ」）にする"},
	{"connection steps", "Primary and Secondary DNS: `{dns}`", "「プライマリDNS」と「セカンダリDNS」：`{dns}`"},
	{"connection steps", "Save > Test Connection", "保存して、接続テストをする"},
	{"connection steps", "In the game, go online once. Then select **Link my game**.", "ゲームから一度接続します。そのあと **ゲームを連携する** を押してください。"},
	{"connection steps", "**DSi**", "**DSi**"},
	{"connection steps", "Use the console's System Settings, not the game's:", "ゲームではなく、本体の「本体設定」を使います："},
	{"connection steps", "System Settings > Internet > Connection Settings > Advanced Setup > Connection 4, 5 or 6 (1-3 only work with open or WEP)",
		"「本体設定」→「インターネット」→「接続設定」→「上級者設定」→「接続先4」～「接続先6」のどれか（「接続先1」～「接続先3」は「セキュリティなし」か「WEP」のみ対応です）"},
	{"connection steps", "Set up your network", "ご自宅のネットワークを設定する"},
	{"connection steps", "**3DS / 2DS**", "**3DS・2DS**"},
	{"connection steps", "System Settings > Internet Settings > Connection Settings (the big button, NOT Nintendo DS Connections) > Connection 1",
		"「本体設定」→「インターネット設定」→「インターネット接続設定」（「DSソフト用設定」ではありません）→「接続先1」"},
	{"connection steps", "Our DNS is only for the game: set Auto-obtain DNS back to Yes for other online use.", "この DNS はゲーム専用です。ほかの通信をするときは、「DNS自動取得」を「する」に戻してください。"},
	{"connection steps", "**Emulator: melonDS**", "**melonDS（エミュレーター）**"},
	{"connection steps", "In the game's Settings: Nintendo Wi-Fi Connection Settings > Connection 1 > Search for an Access Point > melonAP",
		"青い「Wi-Fi接続先設定」→「接続先1」→「アクセスポイントを検索」→「melonAP」"},
	{"connection steps", "**Played on Wiimmfi or Nintendo WFC before?**", "**以前 Wiimmfi や Wi-Fiコネクションで遊んだ方**"},
	{"connection steps", "Don't erase anything. You keep your old friend code.", "セーブデータは消さないでください。以前の「ともだちコード」をそのまま使えます。"},
	{"connection steps, error 60000", "Connect once. You'll get error 60000, that's expected.", "一度接続します。エラー 60000 が出ますが、問題ありません。"},
	{"connection steps, error 60000", "Within 24 hours, and before battling anyone, put your friend code and in-game name here: {url}",
		"24 時間以内、だれかと対戦する前に、このページで以前の「ともだちコード」とゲーム内の名前を入力します：{url}"},
	{"connection steps, error 60000", "Connect again", "もう一度接続します"},
	{"connection steps", "If the page says it didn't work, message {owner}", "ページで「うまくいきませんでした」と表示されたら、{owner} に連絡してください"},
	{"connection help, other errors", "**Other errors**", "**その他のエラー**"},
	{"connection help, other errors", "Any other code: select **I have an error code**", "下にないコード：**エラーコードを調べる** を押してください"},
	{"connection help, other errors", "20100 / 20110: DNS wrong or still on auto. Recheck the DNS.", "20100・20110：DNS が間違っているか、「DNS自動取得」のままです。DNS を確認してください。"},
	{"connection help, other errors", "23502: Usually DNS too. Recheck it first.", "23502：これもたいてい DNS が原因です。まず DNS を確認してください。"},
	{"connection help, other errors", "52xxx, 53xxx, 003-xxxx (3DS): Recheck the DNS first.", "52・53 で始まるコード、003-xxxx（3DS）：まず DNS を確認してください。"},
	{"connection help, other errors", "50xxx, 51xxx: Wi-Fi/router problem. A DSi needs Advanced Setup, Connection 4, 5 or 6 for WPA/WPA2 Wi-Fi.",
		"50・51 で始まるコード：Wi-Fi やルーターの問題です。DSi で WPA・WPA2 の Wi-Fi を使うときは、「上級者設定」の「接続先4」～「接続先6」で設定してください。"},
	{"connection help, other errors", "54xxx: the console lost its Wi-Fi.", "54 で始まるコード：通信中に Wi-Fi が切れました。"},
	{"connection help, other errors", "Other codes starting with 23: Wait a few minutes and try again. Still there? Message {owner} with the code.",
		"23 で始まるほかのコード：数分待ってから、もう一度お試しください。続く場合は、{owner} にコードを教えてください。"},
	{"connection help", "Pick a system from the list under `/help` > **Connection help**.", "`/help` の **接続の手順** で、機種を選んでください。"},

	{"error code", "**Error {code}**", "**エラー {code}**"},
	{"error code", "No fix steps for this code yet.", "このコードの直し方は、まだありません。"},
	{"error code", "Check your DNS (select **Connection help**) and run the connection test.", "DNS を確認して（**接続の手順** を押してください）、接続テストをしてください。"},
	{"error code", "Still stuck? Ask in this Discord with the code and what you were doing ({url}).", "解決しないときは、この Discord で、コードと何をしていたかを書いて聞いてください（{url}）。"},
	{"error code", "**Error {code}: {t}**", "**エラー {code}：{t}**"},
	{"error code", "DNS: `{dns}` for Primary and Secondary DNS, with Auto-obtain DNS: No. Steps: select **Connection help**.",
		"「DNS自動取得」は「しない」（または「いいえ」）、「プライマリDNS」と「セカンダリDNS」は `{dns}` です。手順：**接続の手順** を押してください。"},
	{"error code", "This code's meaning is not confirmed.", "このコードの意味は、まだはっきりしていません。"},
	{"error code", "No error code in that message. The bot can't read pictures: select **I have an error code**.", "このメッセージにはエラーコードがありません。ボットは画像を読めないので、**エラーコードを調べる** を押してください。"},
	{"error 60000", "Your save was used on another online service", "ほかのサーバーで使ったセーブデータです"},
	{"error 60000", "Your save was online on another server before (Nintendo WFC, Wiimmfi, WiiLink or another one). That's expected. Don't erase anything: you keep your old friend code.",
		"このセーブデータは、以前ほかのサーバー（Wi-Fiコネクション、Wiimmfi、WiiLink など）で使われています。問題ありません。セーブデータは消さないでください。以前の「ともだちコード」をそのまま使えます。"},
	{"error 60000", "If the page says it didn't work, message {owner}.", "ページで「うまくいきませんでした」と表示されたら、{owner} に連絡してください。"},
	{"error 60000", "No old friend code, or more than 24 hours passed? Message {owner}: they can move your old friend code for you, or give you a new friend code.",
		"以前の「ともだちコード」がわからないときや、24 時間を過ぎたときは、{owner} に連絡してください。以前のコードを戻すか、新しいコードを用意します。"},
	{"error 60001-60999", "Login problem", "ログインの問題"},
	{"error 60001-60999", "A 60xxx code comes from the login step. The usual cause is the same as **60000**: the save was used on another online service. Try the restore page: {url} . If it doesn't help, message {owner} with the exact code.",
		"60 で始まるコードは、ログインのときに出ます。たいていの原因は **60000** と同じで、セーブデータがほかのサーバーで使われたことです。復旧ページをお試しください：{url} 。解決しないときは、{owner} にコードを教えてください。"},
	{"errors 20100-20110, 23502", "Can't reach the server (DNS)", "サーバーに接続できません（DNS）"},
	{"errors 20100-20110", "DNS wrong or still on auto. Recheck the DNS.", "DNS が間違っているか、「DNS自動取得」のままです。DNS を確認してください。"},
	{"errors 20000-20999", "Couldn't connect to the online service", "サーバーに接続できませんでした"},
	{"errors 20000-20999", "Usually the DNS. Check both Primary and Secondary DNS are our DNS (Auto-obtain DNS: No), then try again.",
		"たいてい DNS が原因です。「DNS自動取得」が「しない」（または「いいえ」）で、「プライマリDNS」と「セカンダリDNS」の両方がこのサーバーの DNS になっているか確認して、もう一度お試しください。"},
	{"error 23502", "Usually DNS too. Recheck it first.", "これもたいてい DNS が原因です。まず DNS を確認してください。"},
	{"errors 23000-23999", "Connection problem", "接続の問題"},
	{"errors 23000-23999", "Wait a few minutes and try again. Still there? Message {owner} with the code.", "数分待ってから、もう一度お試しください。続く場合は、{owner} にコードを教えてください。"},
	{"errors 24000-25999", "The server is busy", "サーバーが混み合っています"},
	{"errors 24000-25999", "The server is busy or down for maintenance. Wait a few minutes and try again; tell us here if it lasts.",
		"サーバーが混み合っているか、メンテナンス中です。数分待ってから、もう一度お試しください。続く場合は、ここで教えてください。"},
	{"errors 50000-50099", "No access point found", "アクセスポイントが見つかりません"},
	{"errors 51000-51099", "Wi-Fi network name not found", "Wi-Fi の名前が見つかりません"},
	{"errors 51000-51999", "Couldn't join the Wi-Fi", "Wi-Fi に接続できませんでした"},
	{"errors 50000-51999", "Your Wi-Fi. Check the password and stay close to the router. A DS or DS Lite needs an open or WEP network; a DSi (Advanced Setup, Connection 4, 5 or 6) or 3DS can also use WPA/WPA2.",
		"Wi-Fi の問題です。パスワードを確認し、ルーターの近くで試してください。DS・DS Lite は「セキュリティなし」か「WEP」のみ対応です。DSi（「上級者設定」の「接続先4」～「接続先6」）と 3DS は WPA・WPA2 も使えます。"},
	{"errors 51200-51299", "The Wi-Fi is full", "Wi-Fi に接続している機器が多すぎます"},
	{"errors 51200-51299", "Disconnect another device from the Wi-Fi, then try again.", "ほかの機器の Wi-Fi を切ってから、もう一度お試しください。"},
	{"errors 52000-52099", "No address from the router (DHCP)", "ルーターから IP アドレスをもらえません（DHCP）"},
	{"errors 52000-53299", "Joined the Wi-Fi, but no internet", "Wi-Fi には接続できましたが、インターネットにつながりません"},
	{"errors 52000-53299", "Recheck the DNS, then your router.", "DNS を確認し、次にルーターを確認してください。"},
	{"errors 54000-54299", "Wi-Fi connection dropped", "Wi-Fi が切れました"},
	{"errors 54000-54299", "Your console lost its Wi-Fi while you were online.", "通信中に、本体の Wi-Fi が切れました。"},
	{"errors 54000-54299", "Play close to the router", "ルーターの近くで遊びます"},
	{"errors 54000-54299", "Keep the console charged and its lid open", "本体を十分に充電し、閉じずに遊びます"},
	{"errors 54000-54299", "On a phone hotspot, keep the phone's screen on: some switch off when idle", "スマートフォンのテザリングを使うときは、画面をつけたままにします（使わないと切れる機種があります）"},
	{"errors 54000-54299", "Still happening? Try another network. If you get it there too, tell us here with the time and what you play on.",
		"続く場合は、別のネットワークで試してください。それでも出るときは、時刻と使っている機種をここで教えてください。"},
	{"errors 50000-59999", "Wi-Fi/router problem", "Wi-Fi やルーターの問題"},
	{"errors 40455, 40755, 41155", "Team Plaza lost its connection", "「みんなのチームひろば」との接続が切れました"},
	{"errors 40455, 40755, 41155", "Your team is safe. The game drops this connection when you haven't used it for about 2 minutes.", "登録したチームは消えていません。約 2 分間使わないと、この接続は切れます。"},
	{"errors 40455, 40755, 41155", "Leave Nintendo Wi-Fi Connection", "「もどる」で Wi-Fiコネクションを切断します"},
	{"errors 40455, 40755, 41155", "Search, check or remove your team within 2 minutes", "2 分以内に、検索、チームの確認、またはチームの削除をします"},
	{"errors 40455, 40755, 41155", "A Plaza battle takes longer than that, so do this after each one.", "「みんなのチームひろば」のバトルは 2 分より長いので、バトルのたびに接続し直してください。"},
	{"error 80430", "Couldn't reach the other player", "対戦相手と接続できませんでした"},
	{"error 80430", "The game couldn't connect to your opponent. Try again. If you and the other player are on the same home Wi-Fi this is common: put one console on a different network (for example a phone hotspot).",
		"対戦相手と接続できませんでした。もう一度お試しください。2 台が同じ家の Wi-Fi を使っていると、よく起こります。片方を別のネットワーク（スマートフォンのテザリングなど）に接続してください。"},
	{"error 80431", "Matchmaking gave up", "対戦相手が見つかりませんでした"},
	{"error 80431", "No match was found in about a minute. Try again, or ask someone here for a friend battle.", "約 1 分間、対戦相手が見つかりませんでした。もう一度試すか、ここでだれかを対戦にさそってください。"},
	{"error 86420", "The connection to your opponent failed", "対戦相手との接続に失敗しました"},
	{"error 86420", "In Battle with Anyone the game already retried several times by itself. In a friend battle there is no second try: both go back and start again. Two consoles on the same home Wi-Fi: put one on a different network.",
		"「だれとでも Wi-Fi たいせん」では、ゲームがすでに何度か自動でやり直しています。「ともだちと Wi-Fi たいせん」では自動でやり直さないので、2人とも戻って、最初からやり直してください。同じ家の Wi-Fi を使っている 2 台の場合は、片方を別のネットワークに接続してください。"},

	// 3. Linking
	{"link", "That isn't a valid friend code. Type your own 12 digits from the game, like 123456 789012.", "正しい「ともだちコード」ではありません。ゲームに表示される自分の 12 けたを入力してください（例：123456 789012）。"},
	{"link", "**There seems to be a typo.**", "**入力の間違いがあるようです。**"},
	{"link", "Check every digit in your game, then select **Edit**. Sure it's right? Select **Confirm**.", "ゲームの画面で数字をひとつずつ確認して、**修正する** を押してください。まちがいなく正しいときは、**確定する** を押してください。"},
	{"link", "**Is this your friend code?**", "**これはあなたの「ともだちコード」ですか？**"},
	{"link", "Check it in your game, then select **Confirm**. Wrong? Select **Edit**.", "ゲームの画面で確認して、**確定する** を押してください。違うときは **修正する** を押してください。"},
	{"link", "Starting your link…", "連携を始めています…"},
	{"link", "Getting a new code…", "新しいコードを用意しています…"},
	{"link", "Our game server hasn't seen this code yet. Is it right? Then go online in the game once and select **Try again**.",
		"このサーバーには、まだこのコードでの接続がありません。コードが正しければ、ゲームから一度接続して、**もう一度試す** を押してください。"},
	{"link", "That game is already linked to another Discord account. If it's yours, ask a mod: they can move it.", "このゲームは、すでに別の Discord アカウントと連携しています。ご自身のゲームなら、モデレーターに伝えてください。移してもらえます。"},
	{"link", "That's too many link codes for now. Add one you already have, or try again in 15 minutes. Still not working? Try tomorrow, or ask a mod.",
		"連携用のコードを何度も作ったため、今は新しく作れません。前に表示されたコードを登録するか、15 分後にもう一度お試しください。それでもできないときは、明日試すか、モデレーターに聞いてください。"},
	{"link", "Linking is down right now. Please tell @totomam.", "今は連携ができません。@totomam に知らせてください。"},
	{"general", "The game server didn't answer. Try again in a minute.", "ゲームサーバーから応答がありません。1 分ほど待ってから、もう一度お試しください。"},
	{"link code", "**Link {name}: do this within 15 minutes**", "**{name} の連携：15 分以内に、次のことをしてください**"},
	{"link code", "In the game, add this friend code to your friend roster:", "ゲームで、この「ともだちコード」を友だちとして登録します："},
	{"link code", "Go online from the Wi-Fi menu (no need to battle). This card then says you're linked. If not, select **Check again**.",
		"ゲームの Wi-Fi のメニューから接続します（対戦しなくてもかまいません）。連携できると、このメッセージに表示されます。変わらないときは、**もう一度確認する** を押してください。"},
	{"link code", "Never add a link code from somebody else: it links your game to them. You can delete this friend afterwards.",
		"ほかの人からもらった連携用のコードは、絶対に登録しないでください。あなたのゲームがその人と連携されてしまいます。この友だちは、あとで消してもかまいません。"},
	{"link code", "**Waiting for you to add the code in the game: {n} minute left**", "**ゲームにコードを登録してください：残り {n} 分**"},
	{"link code", "**Waiting for you to add the code in the game: {n} minutes left**", "**ゲームにコードを登録してください：残り {n} 分**"},
	{"link code", "Add it to your friend roster, then go online from the Wi-Fi menu. Not linked after a minute? Select **Check again**.",
		"友だちとして登録してから、ゲームの Wi-Fi のメニューから接続してください。1 分たっても連携されないときは、**もう一度確認する** を押してください。"},
	{"link code", "The code stops working {time}.", "コードの期限：{time}"},
	{"link code", "**That code ran out.** Codes last 15 minutes.", "**このコードは期限が切れました。** コードは 15 分間使えます。"},
	{"link code", "Select **New code** to get a fresh one.", "**新しいコード** を押すと、もう一度もらえます。"},
	{"linked", "**{name}** is already linked to you.", "**{name}** は、すでにあなたと連携しています。"},
	{"linked", "**{name}** is linked to you.", "**{name}** を連携しました。"},
	{"linked", "Next: find a battle or challenge someone. The score shows by itself.", "次は、対戦相手を探すか、だれかに対戦を申し込みましょう。スコアは自動で表示されます。"},
	{"linked", "You're **Casual** now. Want rated matches? Select **Ranked or Casual**.", "今は **カジュアル** です。レートが変わる対戦をしたいときは、**ランク戦かカジュアルか** を押してください。"},
	{"linked", "Then find a battle or challenge someone.", "そのあと、対戦相手を探すか、だれかに対戦を申し込みましょう。"},
	{"linked", "You're **Ranked**: matches against other Ranked players are rated.", "今は **ランク戦** です。相手もランク戦なら、レートが変わります。"},
	{"link first", "Link your game first: select **Link my game**.", "先にゲームを連携してください。**ゲームを連携する** を押してください。"},
	{"link first", "Then select **I want to battle** again.", "そのあと、もう一度 **対戦したい**（I want to battle）を押してください。"},
	{"link first", "Then select **My friend code** again.", "そのあと、もう一度 **自分のともだちコード** を押してください。"},
	{"link first", "Then use `/code` again.", "そのあと、もう一度 `/code` を使ってください。"},
	{"link first", "Then challenge someone.", "そのあと、だれかに対戦を申し込みましょう。"},
	{"my friend code", "**{name}**: `{code}`", "**{name}**：`{code}`"},
	{"my friend code", "**{name}**", "**{name}**"},
	{"my friend code", "US game: `{code}`", "海外版の友だち用：`{code}`"},
	{"my friend code", "Japanese game: `{code}`", "日本版の友だち用：`{code}`"},
	{"my friend code", "You must add each other.", "おたがいに登録してください。"},
	{"my friend code", "None of your games is called **{name}**. Yours: {names}", "**{name}** という名前のゲームはありません。あなたのゲーム：{names}"},
	{"help, linking", "Linking and friend codes", "連携とともだちコード"},
	{"help, linking", "Never been online on this server? Connect once first: `/help` → **Connection help**", "このサーバーに接続したことがない方は、先に一度接続します：`/help` → **接続の手順**"},
	{"help, linking", "Select **Link my game**, type your friend code, then **Confirm**", "**ゲームを連携する** を押し、自分の「ともだちコード」を入力して、**確定する** を押します"},
	{"help, linking", "Within 15 minutes, add the code you get to your friend roster in the game", "15 分以内に、表示されたコードをゲームで友だちとして登録します"},
	{"help, linking", "Go online from the Wi-Fi menu. You're linked within a minute", "ゲームの Wi-Fi のメニューから接続します。1 分以内に連携されます"},
	{"help, linking", "New console or friend code? Link it the same way, then unlink the old game in **My settings**. Your rating stays.",
		"本体や「ともだちコード」が変わったときは、同じ方法で連携してから、**自分の設定（英語）** で古いゲームの連携を解除します。レートはそのままです。"},
	{"help, linking", "`/code` posts your friend codes: one for friends with the US game, one for the Japanese game. **My friend code** on the Get started panel shows them only to you.",
		"`/code` は、あなたの「ともだちコード」をみんなに見える形で投稿します（海外版の友だち用と、日本版の友だち用）。**自分のともだちコード** を押すと、あなただけに表示されます。"},

	// 4. Ranked or Casual
	{"ranked or casual", "**You're Ranked now.**", "**今はランク戦です。**"},
	{"ranked or casual", "**You're Casual now.**", "**今はカジュアルです。**"},
	{"ranked or casual", "**Saved. You're Ranked from your next match.**", "**保存しました。次の対戦からランク戦です。**"},
	{"ranked or casual", "**Saved. You're Casual from your next match.**", "**保存しました。次の対戦からカジュアルです。**"},
	{"ranked or casual", "**Ranked**: when your opponent is Ranked too, the match is posted and changes your rating.", "**ランク戦**：相手もランク戦なら、対戦が投稿され、レートが変わります。"},
	{"ranked or casual", "**Casual**: no posts, no rating. See them in **My matches**. Tournament sets are posted anyway.",
		"**カジュアル**：投稿されず、レートも動きません。対戦は **自分の対戦（英語）** で見られます。大会の試合は、いつも投稿されます。"},
	{"ranked or casual", "Your choice shows as a role on your Discord profile and on `/profile`. Change it any time.",
		"選んだほうは、Discord のプロフィールのロール（Ranked か Casual）と `/profile` に表示されます。いつでも変えられます。"},
	{"ranked or casual", "Now link your game.", "次は、ゲームを連携してください。"},
	{"ranked or casual", "Your role didn't change, but your choice counts.", "ロールは変えられませんでしたが、選んだほうで対戦できます。"},

	// 5. Contest, and who won
	{"scores", "you won {a}–{b}", "{a}–{b} であなたの勝ち"},
	{"scores", "you lost {a}–{b}", "{a}–{b} であなたの負け"},
	{"scores", "a draw {a}–{b}", "{a}–{b} で引き分け"},
	{"scores", "you won", "あなたの勝ち"},
	{"scores", "you lost", "あなたの負け"},
	{"scores", "a draw", "引き分け"},
	{"scores", "it doesn't count", "この対戦は無効"},
	{"scores", "it didn't finish", "最後までできなかった"},
	{"scores", "didn't finish", "最後までできなかった"},
	{"scores", "you {a}, them {b}", "あなた {a}、相手 {b}"},
	{"scores", "{t}, {n} draw", "{t}、引き分け {n}"},
	{"scores", "{t}, {n} draws", "{t}、引き分け {n}"},
	{"scores", "{t} · {x} tier", "{t}（{x}ティア）"},
	{"scores", "{t} ({x} tier)", "{t}（{x}ティア）"},
	{"scores", "{t} (no tier)", "{t}（ティアなし）"},
	{"contest card", "**What's wrong with match `#{n}`?**", "**対戦 `#{n}` のどこが違いますか？**"},
	{"contest card", "The game server score: {t}.", "ゲームサーバーのスコア：{t}"},
	{"contest card", "The game score: {t}.", "ゲームのスコア：{t}"},
	{"contest card", "Pick what's right. {player} has to agree, or the mods decide.", "正しいものを選んでください。{player} が同意すると変わります。同意しないときは、モデレーターが決めます。"},
	{"contest card", "You can take it back once and contest again.", "1 回だけ、取り消してやり直すことができます。"},
	{"contest card", "This is your last try for this match.", "この対戦では、これが最後の 1 回です。"},
	{"contest", "Saving…", "保存しています…"},
	{"contest", "Sent. {player} can agree on the post. If not, the mods decide. Until then the result stands.",
		"送りました。{player} が投稿で同意できます。同意しないときは、モデレーターが決めます。それまでは今の結果のままです。"},
	{"contest", "Sent to the mods. Until they decide, the result stands.", "モデレーターに送りました。決まるまでは今の結果のままです。"},
	{"contest", "Nothing was sent. The result stays.", "何も送りませんでした。結果はそのままです。"},
	{"contest", "That's the score it has already. Nothing was changed.", "今のスコアと同じです。何も変えませんでした。"},
	{"contest", "You can't contest this result again.", "この結果に、もう一度 **Contest** は使えません。"},
	{"contest", "This result is contested already. Look at the post.", "この結果には、すでに **Contest** が使われています。投稿を見てください。"},
	{"contest", "The 24 hours to contest this result are over. A mod can still fix it: ask one.", "**Contest** を使える 24 時間が過ぎました。モデレーターなら直せるので、聞いてください。"},
	{"contest", "Taken back. The result stands.", "取り消しました。結果はそのままです。"},
	{"contest", "You can contest it once more. It closes {time}.", "あと 1 回、**Contest** を使えます。期限：{time}"},
	{"contest", "The result was changed.", "結果を変えました。"},
	{"contest", "The mods decide now. Until then the result stands. You'll see their decision on the post.", "モデレーターが決めます。それまでは今の結果のままです。決まったことは投稿に表示されます。"},
	{"contest", "You said that yourself. {player} has to agree.", "これはあなたが送ったものです。{player} が同意する必要があります。"},
	{"contest", "That was taken back already. The result stands.", "これはもう取り消されています。結果はそのままです。"},
	{"contest", "That was decided already. Look at the post.", "これはもう決まっています。投稿を見てください。"},
	{"contest", "This isn't your match: only {player} and {other} can do that.", "あなたの対戦ではありません。これができるのは {player} と {other} だけです。"},
	{"contest", "Select **Contest** again to fix it.", "もう一度 **Contest** を押して、直してください。"},
	{"match closed", "The mods have this match now. You'll see their decision on the post.", "この対戦は、今モデレーターが見ています。決まったことは投稿に表示されます。"},
	{"match closed", "This match was dropped: nobody answered in time. A mod can still set the score, up to 7 days later: ask one.",
		"時間内にだれも答えなかったため、この対戦の結果はありません。7 日以内ならモデレーターがスコアを入れられるので、聞いてください。"},
	{"match closed", "A mod decided that this match doesn't count.", "モデレーターが、この対戦を無効にしました。"},
	{"match closed", "A mod already decided this match.", "この対戦は、モデレーターがもう決めました。"},
	{"match closed", "This match already has its result. Is it wrong? Select **Contest** on its post, or ask a mod.", "この対戦の結果はもう出ています。違うときは、投稿の **Contest** を押すか、モデレーターに聞いてください。"},
	{"match closed", "This match is already final. Is the score wrong? Ask a mod.", "この対戦の結果はもう決まっています。スコアが違うときは、モデレーターに聞いてください。"},
	{"match", "That match can't be found.", "その対戦が見つかりません。"},
	{"who won", "**Who won?**", "**どちらが勝ちましたか？**"},
	{"who won", "Tier: **{x} tier** (from the teams)", "ティア：**{x}ティア**（チームから判定）"},
	{"who won", "Tier: **No tier** (from the teams)", "ティア：**なし**（チームから判定）"},
	{"who won", "Tier: **{x}** (from the board)", "ティア：**{x}**（募集ボードから）"},
	{"who won", "Tier: **{x}**", "ティア：**{x}**"},
	{"who won", "Optional: add the exact battle score after.", "くわしいスコアは、あとで入れることもできます。"},
	{"who won", "**{name} says: {t}.**", "**{name} の答え：{t}**"},
	{"who won", "**The game server saw: {t}.**", "**ゲームサーバーの記録：{t}**"},
	{"who won", "The game server saw: {t}.", "ゲームサーバーの記録：{t}"},
	{"who won", "Right? Select **That's right**. If not, pick who won.", "合っていれば **これで正しい** を押してください。違うときは、勝ったほうを選んでください。"},
	{"who won", "Saved: {t}.", "保存しました：{t}。"},
	{"who won", "Saved: {t} (the same as {player}'s answer).", "保存しました：{t}（{player} の答えと同じです）。"},
	{"who won", "Saved: {t} (the exact score, from the game server).", "保存しました：{t}（ゲームサーバーのくわしいスコアです）。"},
	{"who won", "Saved: {t} (the same as {player}'s answer), {x} tier.", "保存しました：{t}、{x}ティア（{player} の答えと同じです）。"},
	{"who won", "they won", "相手の勝ち"},
	{"who won", "draw", "引き分け"},
	{"who won", "{t}, {x} tier", "{t}（{x}ティア）"},
	{"who won", "You can change it until it's final.", "結果が決まるまでは変えられます。"},
	{"who won", "You both agree: it's final.", "2人の答えが同じなので、これで決まりです。"},
	{"who won", "It's final now.", "結果が決まりました。"},
	{"who won", "Your scores still differ, so a mod decides. You'll see it on the post.", "2人のスコアがまだ違うので、モデレーターが決めます。決まったことは投稿に表示されます。"},
	{"who won", "**Your answer doesn't match {player}'s.**", "**あなたの答えが {player} の答えと違います。**"},
	{"who won", "**Your tier doesn't match {player}'s.**", "**ティアが {player} の答えと違います。**"},
	{"who won", "**Same winner, but your exact score differs from {player}'s.**", "**勝ったほうは同じですが、くわしいスコアが {player} の答えと違います。**"},
	{"who won", "Yours: {t1} · {player}: {t2}", "あなた：{t1} · {player}：{t2}"},
	{"who won", "Yours is wrong? Select **Fix mine**.", "あなたの答えが違うときは、**自分の答えを直す** を押してください。"},
	{"who won", "Theirs is right? Select {icon}**Agree** on the post.", "相手の答えが正しいときは、投稿の {icon}**Agree** を押してください。"},
	{"who won", "Theirs is right? Select **Agree** on the post.", "相手の答えが正しいときは、投稿の **Agree** を押してください。"},
	{"who won", "Sure you're right? Select **Send to mods**.", "あなたの答えがまちがいなく正しいときは、**モデレーターに送る** を押してください。"},
	{"who won", "If nothing changes, a mod decides {time}.", "このままのときは、モデレーターが決めます：{time}"},
	{"who won", "Sending it to the mods…", "モデレーターに送っています…"},
	{"who won", "Sent to the mods. You'll see their decision on the post.", "モデレーターに送りました。決まったことは投稿に表示されます。"},
	{"who won", "Nothing to send: the answers match now, or it's already decided.", "送るものはありません。2人の答えが同じになったか、もう決まっています。"},
	{"who won", "Couldn't send that. Try again.", "送れませんでした。もう一度お試しください。"},
	{"who won", "That's your own answer. To change it, select **Report score**.", "これはあなたの答えです。変えるときは、**Report score** を押してください。"},
	{"who won", "There's nothing to agree with any more.", "同意する答えは、もうありません。"},
	{"who won", "Their answer changed in the meantime. Nothing was saved for you.", "その間に相手の答えが変わりました。あなたの答えは保存していません。"},
	{"who won", "Look at the post again.", "もう一度、投稿を見てください。"},
	{"who won", "This card is out of date. Select **Report score** again.", "この画面は古くなりました。もう一度 **Report score** を押してください。"},
	{"who won", "Select **Report score** again to fix it.", "もう一度 **Report score** を押して、直してください。"},
	{"score form", "**My wins** must be a whole number from 0 to {n}.", "**自分の勝ち数** は、0 から {n} までの数字で入力してください。"},
	{"score form", "**Their wins** must be a whole number from 0 to {n}.", "**相手の勝ち数** は、0 から {n} までの数字で入力してください。"},
	{"score form", "**Draws** must be a whole number from 0 to {n}.", "**引き分けの数** は、0 から {n} までの数字で入力してください。"},
	{"score form", "That's 0 battles. Didn't finish? Select **Didn't finish** instead.", "バトルの数が 0 です。最後までできなかったときは、**最後までできなかった** を選んでください。"},
	{"help, battles", "Battles and scores", "対戦とスコア"},
	{"help, battles", "Only **2+ minute** battles between **linked** players count.", "**2 分以上**の、**連携した**プレイヤーどうしの対戦だけが数えられます。"},
	{"help, battles", "Everybody starts as **Casual**: no post, no rating (tournament sets are always posted).", "最初はみんな **カジュアル** です。投稿されず、レートも動きません（大会の試合は、いつも投稿されます）。"},
	{"help, battles", "Rated matches: both of you **linked** and **Ranked** (`/settings`) when the match starts, **2+ minutes**.",
		"レートが変わる対戦：始まるときに 2 人とも**連携**していて **ランク戦**（`/settings`、英語）で、**2 分以上**の対戦。"},
	{"help, battles", "One **match** = every battle until one of you disconnects. Then a post appears in {channel}. It pings you only in your **home server** (where you linked; change it: `/settings`).",
		"どちらかが通信を切るまでのバトルを、まとめて1回の **対戦** と数えます。終わると {channel} に投稿されます。お知らせが届くのは、あなたの **ホームサーバー**（連携したサーバー。`/settings` で変えられます）だけです。"},
	{"help, battles", "The game server decides the score, also if someone gives up or leaves.", "スコアはゲームサーバーが決めます。だれかが降参したり、通信を切ったりしたときも同じです。"},
	{"help, battles", "Wrong, or it shouldn't count? Select **Contest** on the post within **24 h** (later: ask a mod). The other player selects **Agree** or **No**.",
		"スコアが違うときや、無効にしたいときは、**24 時間以内**に投稿の **Contest**（結果が違うとき）を押してください（そのあとは、モデレーターに聞いてください）。相手は **Agree**（同意する）か **No**（同意しない）を押します。"},
	{"help, battles", "**No** or no answer in **24 h**: mods decide. Until then the score stands.", "**No** のときや、**24 時間**答えがないときは、モデレーターが決めます。それまでは今のスコアのままです。"},
	{"help, battles", "No score from the server? The post asks who won. After **24 h** one answer counts; none: it's dropped.",
		"サーバーにスコアがないときは、投稿でどちらが勝ったかを聞きます。**24 時間**たつと、1人分の答えで決まります。だれも答えないと、結果はなしになります。"},
	{"help, battles", "**My matches** (Get started panel or `/profile`) lists what waits for you.", "**自分の対戦（英語）**（最初のメニューか `/profile`）で、あなたの答えを待っている対戦を見られます。"},

	// 6. Finding a battle
	{"board", "## Looking for a battle", "## 対戦相手の募集"},
	{"board", "**{n} online** in the game right now", "今、ゲームで **{n}人がオンライン** です"},
	{"board", "Online count unavailable right now", "今は、オンラインの人数がわかりません"},
	{"board", "Nobody is looking. Select **I want to battle** to be the first.", "今、募集している人はいません。最初の1人になるには、**対戦したい** を押してください。"},
	{"board, help", "Nobody around? Battle the computer: add `{code}` (Japanese game: `{other}`) as a friend and host a friend battle. It never counts for your rating.",
		"だれもいないときは、コンピューターと対戦できます。`{other}`（海外版では `{code}`）を友だちとして登録し、「ともだちと Wi-Fi たいせん」で自分が部屋を作ってください。レートは変わりません。"},
	{"board", "Most players are usually on {when}.", "人が多い時間：{when}"},
	{"board", "**{n} player looking:**", "**{n}人が募集中：**"},
	{"board", "**{n} players looking:**", "**{n}人が募集中：**"},
	{"board", "…and {n} more", "…ほか {n}人"},
	{"board, a player", "**{name}** · {t}", "**{name}** · {t}"},
	{"board, a player", "`{code}` (US game; Japanese game: `{other}`)", "`{code}`（海外版。日本版の人は `{other}`）"},
	{"board, a player", "`{code}` (Japanese game; US game: `{other}`)", "`{code}`（日本版。海外版の人は `{other}`）"},
	{"board, a player", "wants: {x} tier", "希望：{x}ティア"},
	{"board, a player", "wants: {what}", "希望：{what}"},
	{"board, a player", "Ranked", "ランク戦"},
	{"board, a player", "since {time}", "{time}から"},
	{"board", "You must both add each other's friend code. Easiest: **Challenge someone looking…** gives you both the codes. More: `/help` → **Finding a battle**",
		"「ともだちコード」は、おたがいに登録する必要があります。**募集中の人に申し込む…** を使うと、2人ともコードを見られるので簡単です。くわしくは `/help` → **対戦相手の探し方**"},
	{"board", "You can't use the board while your game is banned.", "あなたのゲームは利用停止中のため、募集ボードを使えません。"},
	{"board", "Couldn't read the board. Try again in a minute.", "募集ボードを読み込めませんでした。1 分ほど待ってから、もう一度お試しください。"},
	{"board", "Which game do you want to battle with? Its friend code goes on the board.", "どのゲームで対戦しますか？ その「ともだちコード」が募集ボードに表示されます。"},
	{"board", "The game server didn't answer. Select **I want to battle** again in a minute.", "ゲームサーバーから応答がありません。1 分ほど待ってから、もう一度 **対戦したい**（I want to battle）を押してください。"},
	{"board", "That game isn't linked to you any more.", "そのゲームは、もうあなたと連携していません。"},
	{"board", "Which tier do you want to play? A tier says how strong the vivosaurs are. Not sure? Pick **Any tier**.",
		"どのティアで対戦しますか？ ティアは恐竜の強さのランクです。わからないときは **どのティアでも** を選んでください。"},
	{"board", "You're on the board (any tier). Pick a tier to change it, or select **Stop looking** on the board.",
		"募集ボードに載っています（どのティアでも）。変えるときはティアを選んでください。やめるときは、募集ボードの **募集をやめる**（Stop looking）を押してください。"},
	{"board", "You're on the board ({x} tier). Pick a tier to change it, or select **Stop looking** on the board.",
		"募集ボードに載っています（{x}ティア）。変えるときはティアを選んでください。やめるときは、募集ボードの **募集をやめる**（Stop looking）を押してください。"},
	{"board", "You're on the board ({what}). Pick a tier to change it, or select **Stop looking** on the board.",
		"募集ボードに載っています（{what}）。変えるときはティアを選んでください。やめるときは、募集ボードの **募集をやめる**（Stop looking）を押してください。"},
	{"board", "That tier isn't offered any more. Select **I want to battle** again.", "そのティアは、もう選べません。もう一度 **対戦したい**（I want to battle）を押してください。"},
	{"board", "Type what you're looking for (up to 40 characters), or pick a tier.", "どんな対戦をしたいかを 40 文字までで入力するか、ティアを選んでください。"},
	{"board", "You're on the board with **{name}** (`{code}`, {x} tier) for {t}.", "**{name}**（`{code}`、{x}ティア）で募集ボードに載りました。時間：{t}"},
	{"board", "You're on the board with **{name}** (`{code}`{what}) for {t}.", "**{name}**（`{code}`{what}）で募集ボードに載りました。時間：{t}"},
	{"board", "You're on the board with **{name}** (`{code}`) for {t}.", "**{name}**（`{code}`）で募集ボードに載りました。時間：{t}"},
	{"board", "{n} minutes", "{n}分"},
	{"board", "1 hour", "1時間"},
	{"board", "{n} hours", "{n}時間"},
	{"board", "{t}, until {time}", "{t}（{time} まで）"},
	{"board", "Stay longer? Pick below. Done early? Select **Stop looking**. A battle with another linked player also takes you off.",
		"もっと長く載せるときは、下から選んでください。早く終わるときは **募集をやめる** を押してください。連携しているほかのプレイヤーと対戦したときも、募集は終わります。"},
	{"board", "You're on the board for {t}, until {time}.", "募集ボードに載っています。時間：{t}（{time} まで）"},
	{"board", "Done early? Select **Stop looking**. A battle with another linked player also takes you off.",
		"早く終わるときは **募集をやめる** を押してください。連携しているほかのプレイヤーと対戦したときも、募集は終わります。"},
	{"board", "You're not on the board any more. Select **I want to battle** to come back.", "募集ボードには、もう載っていません。もう一度載せるには、**対戦したい**（I want to battle）を押してください。"},
	{"board", "You weren't on the board.", "募集ボードには載っていませんでした。"},
	{"board", "You're off the board.", "募集をやめました。"},
	{"battle pings", "Battle pings are **on**: you get a ping when someone starts looking, at most every {n} minutes.", "対戦のお知らせは **オン** です。だれかが募集を始めると、お知らせが届きます（多くても {n} 分に 1 回）。"},
	{"battle pings", "Battle pings are **on**: you get a ping in {channel} when someone starts looking, at most every {n} minutes.",
		"対戦のお知らせは **オン** です。だれかが募集を始めると、{channel} でお知らせが届きます（多くても {n} 分に 1 回）。"},
	{"battle pings", "Battle pings are **off**.", "対戦のお知らせは **オフ** です。"},
	{"battle pings", "This server doesn't use battle pings.", "このサーバーでは、対戦のお知らせを使っていません。"},
	{"battle pings", "Battle pings aren't working right now. The mods have been told.", "今は、対戦のお知らせが使えません。モデレーターには伝えてあります。"},
	{"challenge", "Who do you want to challenge? Pick a player who is on the Looking for a battle board or has battle pings on.",
		"だれに対戦を申し込みますか？ 募集ボードに載っている人か、対戦のお知らせがオンの人を選んでください。"},
	{"challenge", "**Challenge {name} to a battle?**", "**{name} に対戦を申し込みますか？**"},
	{"challenge", "They get one ping with **Accept** and **Not now**. Pick a tier, then select **Send challenge**.",
		"相手に 1 回お知らせが届き、**Accept**（受ける）か **Not now**（今はやめる）を選べます。ティアを選んでから、**申し込む** を押してください。"},
	{"challenge", "They have 15 minutes to answer. If they accept, you both see each other's friend codes.", "相手は 15 分以内に答えます。受けてくれると、2人ともおたがいの「ともだちコード」を見られます。"},
	{"challenge", "Rated: you're both **Ranked**.", "レートが変わります（2人とも **ランク戦** です）。"},
	{"challenge", "Not rated: you're **Casual**.", "レートは変わりません（あなたは **カジュアル** です）。"},
	{"challenge", "Not rated: **{name}** is **Casual**.", "レートは変わりません（**{name}** は **カジュアル** です）。"},
	{"challenge", "Challenge sent to **{name}** in {channel}. If they accept, you get one ping there. It ends {time}.",
		"{channel} で **{name}** に対戦を申し込みました。受けてくれると、そこで 1 回お知らせが届きます。期限：{time}"},
	{"challenge", "Not sent.", "申し込みませんでした。"},
	{"challenge", "You can't challenge yourself. Select **I want to battle** on the board instead.", "自分には申し込めません。募集ボードの **対戦したい**（I want to battle）を押してください。"},
	{"challenge", "You can't challenge anyone while your game is banned.", "あなたのゲームは利用停止中のため、対戦を申し込めません。"},
	{"challenge", "You can't challenge **{name}** right now: only players on the Looking for a battle board or with battle pings on. Ask them in the chat.",
		"今は **{name}** に申し込めません。申し込めるのは、募集ボードに載っている人か、対戦のお知らせがオンの人だけです。チャットで聞いてみてください。"},
	{"challenge", "**{name}** hasn't linked a game yet.", "**{name}** は、まだゲームを連携していません。"},
	{"challenge", "You and **{name}** aren't in the same FFC server, so the bot can't post the challenge where they'd see it.",
		"あなたと **{name}** は同じ FFC のサーバーにいないので、相手に見える場所に申し込みを投稿できません。"},
	{"challenge", "Your challenge is still waiting for an answer (it ends {time}). One at a time.", "前の申し込みの答えを待っています（期限：{time}）。申し込みは 1 回に 1 つだけです。"},
	{"challenge", "Someone challenged you: [answer that first]({url}) (it ends {time}).", "あなたに対戦の申し込みが来ています。[先に答えてください]({url})（期限：{time}）"},
	{"challenge", "Someone challenged you: answer that first (it ends {time}).", "あなたに対戦の申し込みが来ています。先に答えてください（期限：{time}）"},
	{"challenge", "**{name}** said not now. You can challenge them again {time}.", "**{name}** は「今はやめる」と答えました。次に申し込めるのは {time} です。"},
	{"challenge", "You can send another challenge {time}.", "次に申し込めるのは {time} です。"},
	{"challenge", "**{name}** already has a challenge waiting. Try again {time}.", "**{name}** には、もうほかの申し込みが来ています。次に試せるのは {time} です。"},
	{"challenge", "**{name}** already has a challenge waiting. Try again in a few minutes.", "**{name}** には、もうほかの申し込みが来ています。数分待ってから、もう一度お試しください。"},
	{"challenge", "**{name}** was just challenged. Try again {time}.", "**{name}** は、さっき申し込みを受けたばかりです。次に試せるのは {time} です。"},
	{"challenge", "The bot couldn't post the challenge. Try again in a minute.", "申し込みを投稿できませんでした。1 分ほど待ってから、もう一度お試しください。"},
	{"challenge", "Bots don't battle. Pick a player.", "ボットとは対戦できません。プレイヤーを選んでください。"},
	{"challenge, answer", "Only **{name}** can answer this challenge.", "この申し込みに答えられるのは **{name}** だけです。"},
	{"challenge, answer", "This challenge is already answered or ran out.", "この申し込みは、もう答えが出たか、期限が切れています。"},
	{"challenge, answer", "This challenge ran out.", "この申し込みは期限が切れました。"},
	{"challenge, answer", "Okay. **{name}** isn't pinged.", "わかりました。**{name}** にお知らせは届きません。"},
	{"challenge, answer", "You can't battle while your game is banned.", "あなたのゲームは利用停止中のため、対戦できません。"},
	{"challenge, answer", "The game server didn't answer. Select **Accept** again in a minute.", "ゲームサーバーから応答がありません。1 分ほど待ってから、もう一度 **Accept** を押してください。"},
	{"challenge, answer", "**{name}** can't battle right now (no linked game). Nothing was sent.", "**{name}** は今、対戦できません（連携したゲームがありません）。何も送りませんでした。"},
	{"friend codes", "**Friend codes.** Add theirs in the game, then battle online.", "**「ともだちコード」です。** 相手のコードをゲームに登録して、通信対戦をしてください。"},
	{"friend codes", "**You**: {codes}", "**あなた**：{codes}"},
	{"friend codes", "**{name}**: {codes}", "**{name}**：{codes}"},
	{"friend codes", "Only **{name}** and **{other}** can see these friend codes.", "この「ともだちコード」を見られるのは **{name}** と **{other}** だけです。"},
	{"rematch", "Only the two players can ask for a rematch.", "もう一度の対戦を申し込めるのは、対戦した 2 人だけです。"},
	{"rematch", "Too old for the rematch button. Ask in the chat.", "時間がたったので、このボタンは使えません。チャットで聞いてみてください。"},
	{"rematch", "Someone already asked for a rematch on this post.", "この投稿では、もうだれかが申し込んでいます。"},
	{"rematch", "**{name}** gets no ping here. Ask them in the chat too.", "ここでは **{name}** にお知らせが届きません。チャットでも声をかけてください。"},
	{"help, finding", "Finding a battle", "対戦相手の探し方"},
	{"help, finding", "No friend code needed: search in **Battle with Anyone** in the game.", "「ともだちコード」がなくても、ゲームの「だれとでも Wi-Fi たいせん」で相手を探せます。"},
	{"help, finding", "**Find a battle** on the Get started panel, then **I want to battle**: your code goes on the board for 30 minutes to 2 hours, or until you battle a linked player.",
		"**対戦相手を探す** を押し、次に **対戦したい** を押します。あなたのコードが、30 分から 2 時間、または連携しているプレイヤーと対戦するまで、募集ボードに載ります。"},
	{"help, finding", "Then pick a tier (or **Other…** to type one).", "そのあと、ティアを選びます（**その他…** で自分で入力できます）。"},
	{"help, finding", "**Battle pings**: get pinged when someone starts looking (at most every 15 minutes, where the server uses them).",
		"**対戦のお知らせ**：だれかが募集を始めると、お知らせが届きます（多くても 15 分に 1 回。使っているサーバーだけです）。"},
	{"help, finding", "**Challenge** someone who is on the board or has battle pings on: hold their name (computer: right-click) → **Apps → Challenge to a battle**. You both get the codes and must add each other's. After a match: **Ask for a rematch**.",
		"**申し込む**：募集ボードに載っている人か、お知らせがオンの人の名前を長押しし（パソコンでは右クリック）、**アプリ → Challenge to a battle** を選びます。2人ともコードを見られるので、おたがいに登録してください。対戦のあとは、投稿の **Ask for a rematch** でもう一度申し込めます。"},

	// 7. What can come up anywhere
	{"general", "This button is too old. Use a newer post, or open it again.", "このボタンは古くなりました。新しい投稿のボタンを使うか、もう一度開いてください。"},
	{"general", "That button isn't yours.", "これは、ほかの人のボタンです。"},
	{"general", "Something went wrong. Try again.", "うまくいきませんでした。もう一度試してみてください。"},
	{"general", "Couldn't save that. Try again.", "保存できませんでした。もう一度お試しください。"},
	{"general", "Couldn't read that. Try again.", "読み込めませんでした。もう一度お試しください。"},
	{"general", "Couldn't read your settings. Try again.", "設定を読み込めませんでした。もう一度お試しください。"},
	{"general", "The bot is busy. Try again in a moment.", "今、ボットが少し混み合っています。少し待ってから、もう一度試してみてください。"},
	{"general", "You just used /{command}. Try again in {n} s.", "/{command} は、さっき使ったばかりです。{n} 秒後にもう一度お試しください。"},
	{"general", "FFC BOT isn't set up in this server.", "このサーバーでは、FFC BOT の設定がまだ終わっていません。"},
}

// jaPostLines: the short Japanese line under a post that others see too, when one of its players reads Japanese (jaLine).
var jaPostLines = struct{ contest, asked, whoWon, waiting, challenge, accepted, code string }{
	contest:   "スコアが違うときは、**Contest** を押してください（説明は日本語で表示されます）。",
	asked:     "**Agree** = 同意する、**No** = 同意しない。24 時間答えがないと、モデレーターが決めます。",
	whoWon:    "スコアが自動で出ないときは、**Report score** を押して、どちらが勝ったかを選んでください。",
	waiting:   "相手の答えが合っていれば **Agree**、違えば **Report score** を押してください。",
	challenge: "対戦の申し込みです。**Accept** = 受ける、**Not now** = 今はやめる",
	accepted:  "申し込みを受けてくれました。**Friend codes** を押すと、2人の「ともだちコード」が表示されます。",
	code:      "上は海外版、下は日本版の友だち用です。おたがいに登録してください。",
}

// jaCommands: Discord shows these instead of the English descriptions when its language is Japanese. The names stay English, as in all texts.
var jaCommands = []jaText{
	{"/link", "Link your game to Discord (asks for your friend code)", "ゲームを Discord と連携します（ともだちコードが必要です）"},
	{"/link friend_code", "Your in-game friend code (12 digits), e.g. 123456 789012", "ゲームに表示される自分のともだちコード（12けた）。例：123456 789012"},
	{"/code", "Show your friend code, for friends with the US and the Japanese game", "自分のともだちコードを投稿します（海外版の友だち用と日本版の友だち用）"},
	{"/code name", "Which in-game name (if you linked more than one)", "ゲーム内の名前（2つ以上連携しているとき）"},
	{"/profile", "Your card, or a player's (with your record vs them)", "自分やほかのプレイヤーの成績を表示します（英語）"},
	{"/profile player", "A player: their card and your record against them", "プレイヤー（その人の成績と、あなたとの対戦成績）"},
	{"/profile versus", "Compare the first player with this one instead of you", "あなたの代わりに、最初のプレイヤーと比べる相手"},
	{"/leaderboard", "The rating leaderboard", "レートのランキングを表示します（英語）"},
	{"/leaderboard scope", "Everyone (default) or only this server's members", "全員（指定なしのとき）か、このサーバーのメンバーだけ"},
	{"/leaderboard tier", "All tiers, or only one", "すべてのティアか、1つだけ"},
	{"/help", "How FFC BOT works, how to connect, and error codes", "FFC BOT の使い方、接続の手順、エラーコード"},
	{"/help topic", "Which part", "見たいページ"},
	{"/help error", "An error code the game shows, e.g. 60000", "ゲームに表示されたエラーコード（例：60000）"},
	{"/settings", "Ranked or Casual, leaderboards, home server; unlink a game or delete your data", "ランク戦かカジュアルか、ランキング、連携の解除、データの削除など（英語）"},
	{"/tierlist", "The mods' vivosaur tier list picture (one vivosaur: /vivo)", "モデレーターが作った恐竜のティア表（英語。1体だけなら /vivo）"},
	{"/vivo", "Stats, skills and tier for any vivosaur", "恐竜の能力、技、ティアを表示します（英語）"},
	{"/vivo name", "The vivosaur (short or long name)", "恐竜の英語名（短い名前でも長い名前でもかまいません）"},
	{"/video", "Get a video of one of your last online battles", "最近の通信対戦を動画にします（英語）"},
}

func init() {
	describe := func(en string) *map[discordgo.Locale]string {
		for _, c := range jaCommands {
			if c.en == en {
				return &map[discordgo.Locale]string{discordgo.Japanese: c.ja}
			}
		}
		return nil
	}
	jaDescribe = func(cs []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand {
		out := make([]*discordgo.ApplicationCommand, 0, len(cs))
		for _, c := range cs {
			cp := *c
			cp.DescriptionLocalizations = describe(c.Description)
			cp.Options = slices.Clone(c.Options)
			for k, o := range cp.Options {
				if l := describe(o.Description); l != nil {
					oc := *o
					oc.DescriptionLocalizations = *l
					cp.Options[k] = &oc
				}
			}
			out = append(out, &cp)
		}
		return out
	}
}

// jaDescribe: the commands with their Japanese descriptions (copies).
var jaDescribe func(cs []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand

// ---------------------------------------------------------------- how it is done

// jaRule: a text with something to fill in.
type jaRule struct {
	re    *regexp.Regexp
	names []string
	ja    string
	fixed int // characters that are not filled in: the longest first
}

type jaBook struct {
	exact map[string]string
	rules []jaRule
	done  []*regexp.Regexp // what the ja texts look like: a line that is Japanese already
}

var jaHole = regexp.MustCompile(`\{(\w+)\}`)

func jaPattern(s string) (*regexp.Regexp, []string, int) {
	var names []string
	var re strings.Builder
	at, fixed := 0, 0
	for _, m := range jaHole.FindAllStringSubmatchIndex(s, -1) {
		name := s[m[2]:m[3]]
		names = append(names, name)
		re.WriteString(regexp.QuoteMeta(s[at:m[0]]))
		fixed += m[0] - at
		switch name {
		case "a", "b", "n":
			re.WriteString(`(\d+)`)
		case "codes": // one or more friend codes, with the games' names
			re.WriteString("([^`]*`\\d{6} \\d{6}`.*)")
		case "x": // a tier's letter
			re.WriteString(`([^ ,]+)`)
		case "what":
			re.WriteString(`([^·]+)`)
		default:
			re.WriteString(`(.+?)`)
		}
		at = m[1]
	}
	re.WriteString(regexp.QuoteMeta(s[at:]))
	return regexp.MustCompile(`^` + re.String() + `$`), names, fixed + len(s) - at
}

func newJABook(list []jaText) *jaBook {
	b := &jaBook{exact: map[string]string{}}
	for _, t := range list {
		re, names, fixed := jaPattern(t.en)
		if len(names) == 0 {
			b.exact[t.en] = t.ja
		} else {
			b.rules = append(b.rules, jaRule{re, names, t.ja, fixed})
		}
		if back, _, n := jaPattern(t.ja); n > 0 && jaKana.MatchString(jaHole.ReplaceAllString(t.ja, "")) {
			b.done = append(b.done, back)
		}
	}
	slices.SortStableFunc(b.rules, func(x, y jaRule) int { return y.fixed - x.fixed })
	return b
}

var (
	jaBooks = sync.OnceValues(func() (texts, labels *jaBook) { return newJABook(jaTexts), newJABook(jaLabels) })
	jaKana  = regexp.MustCompile(`[\p{Hiragana}\p{Katakana}\p{Han}]`)
	// jaMark: a line's marker, and the bot's icons.
	jaMark = regexp.MustCompile(`^(?:\s+|-# |• |\d+\. |# |✓ |<a?:\w+:\d+> )`)
	jaWord = regexp.MustCompile(`[A-Za-z]`)
	jaCut  = regexp.MustCompile(`[.?!:](?:\*\*)? `)
)

// find: s in Japanese; ok = false when it isn't in the book.
func (b *jaBook) find(s string) (string, bool) {
	if t, ok := b.exact[s]; ok {
		return t, true
	}
	for _, r := range b.rules {
		m := r.re.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		fill := map[string]string{}
		ok := true
		for k, name := range r.names {
			v := m[k+1]
			if name[0] == 't' && name != "time" {
				if v, ok = b.line(v); !ok {
					break
				}
			}
			fill[name] = v
		}
		if ok {
			return jaHole.ReplaceAllStringFunc(r.ja, func(h string) string { return fill[h[1:len(h)-1]] }), true
		}
	}
	return "", false
}

// line: one line, or a part of one, in Japanese.
func (b *jaBook) line(s string) (string, bool) {
	if t, ok := b.find(s); ok {
		return t, true
	}
	if !jaWord.MatchString(s) || jaOnlyData.MatchString(s) {
		return s, true
	}
	if m := jaMark.FindString(s); m != "" {
		t, ok := b.line(s[len(m):])
		return m + t, ok
	}
	// A line of several sentences, or of parts between dots.
	for _, m := range jaCut.FindAllStringIndex(s, -1) {
		if left, ok := b.find(s[:m[1]-1]); ok {
			if right, ok := b.line(s[m[1]:]); ok {
				return left + right, true
			}
		}
	}
	if left, right, found := strings.Cut(s, " · "); found {
		if l, ok := b.line(left); ok {
			if r, ok := b.line(right); ok {
				return l + " · " + r, true
			}
		}
	}
	if jaKana.MatchString(s) && slices.ContainsFunc(b.done, func(re *regexp.Regexp) bool { return re.MatchString(s) }) {
		return s, true
	}
	return "", false
}

// jaOnlyData: mentions, channels and Discord times, and codes in backquotes, without a word of the bot.
var jaOnlyData = regexp.MustCompile("^(?:<[@#t][^>]*>|`[^`]*`|[^A-Za-z])*$")

// jaLines: a whole text; ok = false when a line of it has no Japanese.
func jaLines(s string) (string, bool) {
	texts, _ := jaBooks()
	lines := strings.Split(s, "\n")
	for k, l := range lines {
		t, ok := texts.line(l)
		if !ok {
			return s, false
		}
		lines[k] = t
	}
	return strings.Join(lines, "\n"), true
}

// jaLabel: a button's, menu's or form's words; as they are when there is no Japanese.
func jaLabel(s string, limit int) string {
	_, labels := jaBooks()
	if t, ok := labels.find(s); ok && len([]rune(t)) <= limit {
		return t
	}
	return s
}

// jaMessage: text and its buttons, both in Japanese or both as they are.
func jaMessage(text string, comps []discordgo.MessageComponent) (string, []discordgo.MessageComponent) {
	t, ok := jaLines(text)
	if !ok || len([]rune(t)) > 2000 {
		return text, comps
	}
	return t, jaComps(comps)
}

// jaData: the same for a whole answer (with embeds) or a form (Title).
func jaData(d *discordgo.InteractionResponseData) *discordgo.InteractionResponseData {
	cp := *d
	ok := true
	if cp.Content, ok = jaLines(d.Content); !ok || len([]rune(cp.Content)) > 2000 {
		return d
	}
	if d.Title != "" {
		cp.Title = jaLabel(d.Title, 45)
	}
	if d.Embeds != nil {
		cp.Embeds = make([]*discordgo.MessageEmbed, 0, len(d.Embeds))
	}
	for _, e := range d.Embeds {
		ec := *e
		var titled bool
		if ec.Title, titled = jaLines(e.Title); !titled {
			return d
		}
		if ec.Description, ok = jaLines(e.Description); !ok {
			return d
		}
		cp.Embeds = append(cp.Embeds, &ec)
	}
	cp.Components = jaComps(d.Components)
	return &cp
}

// jaComps: copies of comps with Japanese words. nil stays nil: no buttons to change.
func jaComps(comps []discordgo.MessageComponent) []discordgo.MessageComponent {
	if comps == nil {
		return nil
	}
	out := make([]discordgo.MessageComponent, 0, len(comps))
	for _, c := range comps {
		switch v := c.(type) {
		case *discordgo.ActionsRow:
			c = discordgo.ActionsRow{Components: jaComps(v.Components)}
		case discordgo.ActionsRow:
			c = discordgo.ActionsRow{Components: jaComps(v.Components)}
		case *discordgo.Button:
			b := *v
			b.Label = jaLabel(b.Label, 80)
			c = b
		case discordgo.Button:
			v.Label = jaLabel(v.Label, 80)
			c = v
		case *discordgo.SelectMenu:
			c = jaMenu(*v)
		case discordgo.SelectMenu:
			c = jaMenu(v)
		case *discordgo.TextInput:
			t := *v
			t.Label, t.Placeholder = jaLabel(t.Label, 45), jaLabel(t.Placeholder, 100)
			c = t
		case discordgo.TextInput:
			v.Label, v.Placeholder = jaLabel(v.Label, 45), jaLabel(v.Placeholder, 100)
			c = v
		}
		out = append(out, c)
	}
	return out
}

func jaMenu(m discordgo.SelectMenu) discordgo.SelectMenu {
	m.Placeholder = jaLabel(m.Placeholder, 150)
	m.Options = slices.Clone(m.Options)
	for k := range m.Options {
		m.Options[k].Label, m.Options[k].Description = jaLabel(m.Options[k].Label, 100), jaLabel(m.Options[k].Description, 100)
	}
	return m
}
