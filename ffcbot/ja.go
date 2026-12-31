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
	{"panel (the answer is in English)", "My settings", "設定（英語）"},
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
		"レートをかけて対戦したいときは、2人とも **ランク戦かカジュアルか** を押して **ランク戦** に切り替えます。対戦のたびに、ボットがスコアを自動で投稿します"},
	{"panel", "Season {n} ends {time}", "シーズン{n}の終わり：{time}"},
	{"help, first page", "**How it works**", "**使い方**"},
	{"help, first page", "How it works", "使い方"},
	{"help, first page", "Connect the game to our server once: **Connection help** in the menu below", "ゲームからこのサーバーに一度接続します。やり方：下のメニューの **接続の手順**"},
	{"help, first page", "Select **Link my game**", "**ゲームを連携する** を押します"},
	{"help, first page", "Battle a linked player online", "連携しているプレイヤーと通信対戦をします"},
	{"help, first page", "The bot posts the score by itself", "スコアはボットが自動で投稿します"},
	{"help, first page", "Battle a linked player online. You start as **Casual**: no post, no rating", "連携しているプレイヤーと通信対戦をします。最初は **カジュアル** です（投稿なし、レートの変動なし）"},
	{"help, first page", "Want rated matches? Both of you switch to **Ranked** in `/settings`. Then the bot posts every match with its score by itself",
		"レートをかけて対戦したいときは、2人とも `/settings`（英語）で **ランク戦** に切り替えます。対戦のたびに、ボットがスコアを自動で投稿します"},
	{"help, first page", "One **match** = every battle until one of you disconnects.", "どちらかが通信を切るまでのバトルを、まとめて1回の **対戦** と数えます。"},

	// 7. What can come up anywhere
	{"general", "This button is too old. Use a newer post, or open it again.", "このボタンは古くなりました。新しい投稿のボタンを使うか、もう一度開いてください。"},
	{"general", "That button isn't yours.", "これは、ほかの人のボタンです。"},
	{"general", "Something went wrong. Try again.", "エラーが起きました。もう一度お試しください。"},
	{"general", "Couldn't save that. Try again.", "保存できませんでした。もう一度お試しください。"},
	{"general", "Couldn't read that. Try again.", "読み込めませんでした。もう一度お試しください。"},
	{"general", "Couldn't read your settings. Try again.", "設定を読み込めませんでした。もう一度お試しください。"},
	{"general", "The bot is busy. Try again in a moment.", "ボットが混み合っています。少し待ってから、もう一度お試しください。"},
	{"general", "You just used /{command}. Try again in {n} s.", "/{command} は、さっき使ったばかりです。{n} 秒後にもう一度お試しください。"},
	{"general", "FFC BOT isn't set up in this server.", "このサーバーでは、FFC BOT を使えません。"},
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
