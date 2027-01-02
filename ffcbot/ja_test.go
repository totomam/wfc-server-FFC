package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

var boldRE = regexp.MustCompile(`\*\*([^*]+)\*\*`)

// Every Japanese text fits its English one: the same things to fill in, and the buttons it names have those names.
func TestJapaneseTexts(t *testing.T) {
	label := map[string]string{}
	for _, l := range jaLabels {
		label[l.en] = l.ja
	}
	holes := func(s string) []string {
		h := jaHole.FindAllString(s, -1)
		slices.Sort(h)
		return h
	}
	for _, list := range [][]jaText{jaLabels, jaTexts, jaCommands} {
		seen := map[string]bool{}
		for _, x := range list {
			if x.where == "" || x.en == "" || x.ja == "" || seen[x.en] {
				t.Errorf("empty or twice: %+v", x)
			}
			seen[x.en] = true
			if !slices.Equal(holes(x.en), holes(x.ja)) {
				t.Errorf("not the same to fill in: %q %q", x.en, x.ja)
			}
			if strings.ContainsAny(x.ja, "!！") || hasEmoji(x.ja) || strings.Count(x.ja, "**")%2 != 0 || strings.Count(x.ja, "`") != strings.Count(x.en, "`") {
				t.Errorf("style: %q", x.ja)
			}
			for _, m := range regexp.MustCompile("`/[^`{]+`").FindAllString(x.en, -1) {
				if !strings.Contains(x.ja, m) {
					t.Errorf("%s is missing: %q", m, x.ja)
				}
			}
			for _, m := range boldRE.FindAllStringSubmatch(x.en, -1) {
				if ja, ok := label[m[1]]; ok && m[1] != "No" && !strings.Contains(x.ja, "**"+ja) {
					t.Errorf("button %q isn't %q in %q", m[1], ja, x.ja)
				}
				if slices.Contains(jaPublicButtons, m[1]) && !strings.Contains(x.ja, "**"+m[1]+"**") {
					t.Errorf("button %q is English on its post: %q", m[1], x.ja)
				}
			}
		}
	}
	for _, l := range jaLabels {
		if n := utf8.RuneCountInString(l.ja); n > 45 || strings.Contains(l.where, "form") && n > 45 {
			t.Errorf("%d characters: %q", n, l.ja)
		}
	}
	for _, c := range jaCommands {
		if n := utf8.RuneCountInString(c.ja); n > 100 {
			t.Errorf("%d characters: %q", n, c.ja)
		}
	}
}

// sourceStrings: every string of the program, with "a" + "b" as one.
func sourceStrings(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	var fold func(e ast.Expr) (string, bool)
	fold = func(e ast.Expr) (string, bool) {
		switch v := e.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				s, err := strconv.Unquote(v.Value)
				return s, err == nil
			}
		case *ast.BinaryExpr:
			l, _ := fold(v.X)
			r, _ := fold(v.Y)
			if v.Op == token.ADD {
				return l + r, l+r != ""
			}
		}
		return "\x00", false
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "ja.go" {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if e, ok := n.(ast.Expr); ok {
				if s, ok := fold(e); ok {
					out.WriteString(s + "\x01")
				}
			}
			return true
		})
	}
	return out.String()
}

// An English text that was reworded or removed has no business in the table any more: its Japanese would never be seen.
func TestJapaneseIsNotOutdated(t *testing.T) {
	src := sourceStrings(t)
	built := []string{"You're on the board with **{name}** (`{code}`, {x} tier) for {t}.", "Someone challenged you: [answer that first]({url}) (it ends {time}).", "Someone challenged you: answer that first (it ends {time}).", // put together from small parts; TestJapaneseScreens has them all
		"**Waiting for you to add the code in the game: {n} minute left**", "**Waiting for you to add the code in the game: {n} minutes left**", "Then challenge someone.",
		"**You're Ranked now.**", "**You're Casual now.**", "**Saved. You're Ranked from your next match.**", "**Saved. You're Casual from your next match.**",
		"The game server score: {t}.", "The game score: {t}.", "Nobody around? Battle the computer: add `{code}` (Japanese game: `{other}`) as a friend and host a friend battle. It never counts for your rating.",
		"You're on the board (any tier). Pick a tier to change it, or select **Stop looking** on the board.",
		"Battle pings are **on**: you get a ping when someone starts looking, at most every {n} minutes.",
		"Battle pings are **on**: you get a ping in {channel} when someone starts looking, at most every {n} minutes.",
	}
	for _, list := range [][]jaText{jaLabels, jaTexts, jaCommands} {
		for _, x := range list {
			if slices.Contains(built, x.en) {
				continue
			}
			for _, part := range jaHole.Split(x.en, -1) {
				for _, p := range regexp.MustCompile("[.:] |\\*\\*|`").Split(part, -1) { // sentences come from several places
					if p = strings.Trim(p, " .,:()·"); len(p) < 4 {
						continue
					}
					if !strings.Contains(src, p) && !strings.Contains(src, strings.ToLower(p[:1])+p[1:]) {
						t.Errorf("not in the program any more: %q (of %q)", p, x.en)
					}
				}
			}
		}
	}
}

type jaScreen struct {
	name  string
	text  string
	comps []discordgo.MessageComponent
}

// jaScreens: what a player with a Japanese Discord meets.
func jaScreens(t *testing.T) []jaScreen {
	t.Helper()
	var out []jaScreen
	add := func(name, text string, comps []discordgo.MessageComponent) {
		out = append(out, jaScreen{name, text, comps})
	}
	b := &Bot{now: time.Now}
	b.cfgp.Store(&Config{})
	for _, modes := range []bool{false, true} {
		modesOn(b, modes)
		b.status.panelLine = "12 online · 3 battling"
		p := b.panelCopy(false)
		add("panel", p.Content, p.Components)
		for _, topic := range []string{"", HelpConnection, HelpLinking, HelpFinding, HelpBattles} {
			c := b.helpCard(&GuildConfig{GuildID: "1", BattleChannel: "5"}, member("1"), topic)
			add("help "+topic, c.Embeds[0].Title+"\n"+c.Embeds[0].Description, c.Components)
		}
		add("linked", b.modesText(LinkedText("Nate")), LinkedNextButtons(modes))
	}
	add("linked, ranked", LinkedText("レン")+"\n"+rankedNowText, nil)
	for _, s := range dnsSections {
		add("steps "+s.Value, DNSSection(s.Value, "066.042.113.101", DefaultRestoreURL, "@totomam"), []discordgo.MessageComponent{DNSSelect(s.Value)})
	}
	for _, e := range ErrorTable {
		if strings.HasPrefix(e.Src, "unverified") || e.From >= 80000 && e.From != 80430 && e.From != 80431 && e.From != 86420 || e.From == 91010 {
			continue // not common ones: English
		}
		code := strconv.Itoa(e.To)
		add("error "+code, ErrorText(code, ""), errorHelpButtons(ErrorTable, code))
	}
	add("error, unknown", ErrorText("12345", ""), nil)
	add("explain, none", ExplainText("x", nil, func(string) bool { return false }), buttonRow(errorCodeButton()))
	for _, typed := range []string{"12", "123456789012", friendCodeFor(5, gameJapanese)} {
		text, comps, _ := ReadBack(typed)
		add("read-back "+typed, text, comps)
	}
	for code, text := range linkErrors {
		add("link error "+code, text, linkErrorButtons(code, "123456789012"))
	}
	add("link, no answer", linkNoAnswerText, linkErrorButtons("", "123456789012"))
	exp := time.Now().Add(time.Hour)
	steps := LinkStepsButtons("1", 9, exp, "999100000123", "123456789012")
	add("link code", LinkStepsText("Nate", "999100000123"), steps)
	for _, d := range []time.Duration{time.Minute, 9 * time.Minute} {
		add("link code, waiting", LinkWaitingText("999100000123", d, exp), steps)
	}
	add("link code, over", LinkExpiredText, buttonRow(newCodeButton("1", "123456789012")))
	for _, then := range []string{"select **I want to battle** again", "select **My friend code** again", "use `/code` again"} {
		add("link first", LinkFirstText(then), linkFirstButtons())
	}
	add("link first", linkFirstChallenge, linkFirstButtons())
	for _, both := range []bool{true, false} {
		text, _ := CodeText([]Profile{{Name: "Ren B", FriendCode: friendCodeFor(5, gameJapanese)}, {Name: "x", FriendCode: friendCodeFor(6, gameEnglish)}}, "", both)
		add("my friend code", text, nil)
	}
	text, _ := CodeText([]Profile{{Name: "Ren B"}}, "z", false)
	add("my friend code, no such name", text, nil)
	for _, ranked := range []bool{true, false} {
		text, comps := ModeCard(ranked, "")
		add("mode", text, comps)
		now := map[bool]string{true: RankedRoleName, false: CasualRoleName}[ranked]
		text, comps = ModeCard(ranked, "**Saved. You're "+now+" from your next match.** Your role didn't change, but your choice counts. "+linkNowText)
		add("mode saved", text, append(linkFirstButtons(), comps...))
	}

	m := &Match{ID: 7, A: "1", B: "2", Report: Report{State: StateFinal, Outcome: sc(2, 1, 1), FinalBy: FinalByServer, FinalAt: t0}}
	for _, side := range []string{ClaimA, ClaimB} {
		text, comps := ContestCard(m, side, "<@2>")
		add("contest card", text, comps)
	}
	m.Report.ContestBacks, m.Report.Outcome, m.Report.FinalBy = ClaimA, ClaimWithTier(sc(2, 2, 2), "A"), FinalByModded
	text, comps := ContestCard(m, ClaimA, "<@2>")
	add("contest card, last", text, comps)
	add("contest, button", "", takeBackButton(m))
	for _, r := range []Report{{State: StateFinal, ContestState: ContestOpen}, {State: StateFinal, ContestState: ContestAgreed}, {State: StateFinal}, {State: StateDisputed}, {State: StateExpired},
		{State: StateVoid}, {State: StateFinal, FinalBy: "mod:1"}, {State: StateFinal, FinalBy: "players"}, {State: StateFinal, FinalBy: FinalByServer}} {
		add("contest refused", contestRefusedText(r, t0), nil)
		add("closed", ClosedText(r), nil)
	}
	add("not your match", NotYourMatchText(m), nil)
	add("score form", "", []discordgo.MessageComponent{})
	for _, f := range [][3]string{{"x", "", ""}, {"", "x", ""}, {"", "", "x"}, {"0", "", ""}} {
		_, _, _, msg := ParseScoreForm(f[0], f[1], f[2])
		add("score form refused", msg+" Select **"+contestLabel+"** again to fix it.", nil)
		add("score form refused", msg+" Select **Report score** again to fix it.", nil)
	}
	open := &Match{ID: 8, A: "1", B: "2", BoardTier: "A", Report: Report{State: StateWaiting, ClaimB: sc(1, 0, 0)}}
	for _, tier := range []string{"", "A", "S"} {
		text, comps := ResultPickerTier(open, tier)
		add("who won", text, comps)
		text, comps = ResultPickerFor(open, ClaimA, tier, "Tyra")
		add("who won, with their answer", text, comps)
	}
	saw := saw172("3-1-0-0-0-0")
	text, comps = ResultPickerFor(saw, ClaimA, "", "Tyra")
	add("who won, the server saw", text, comps)
	for _, claim := range []string{sc(1, 0, 0), sc(3, 1, 2), ClaimDNF, sc(2, 2, 0)} {
		for _, pick := range []string{pickWon, pickLost, pickEven, pickDNF} {
			add("saved", QuickSavedText(ClaimA, pick, claim, false, "<@2>")+" You can change it until it's final.", nil)
		}
		if claim != ClaimDNF {
			add("saved, the same", strings.TrimSuffix(QuickSavedText(ClaimA, pickAgree, claim, true, "<@2>"), ".")+", A tier. You both agree: it's final.", nil)
			add("saved, the server's", savedSaw(ClaimB, ClaimWithTier(claim, "A")), nil)
		}
		add("mismatch", MismatchText(ClaimA, claim, ClaimWithTier(sc(1, 4, 0), "A"), "<@2>", t0, true), buttonRow(discordgo.Button{Label: "Fix mine"}, discordgo.Button{Label: "Send to mods"}))
	}
	add("mismatch, tier", MismatchText(ClaimA, sc(3, 1, 0), ClaimWithTier(sc(3, 1, 0), "A"), "<@2>", t0, true), nil)
	add("mismatch, score", MismatchText(ClaimA, sc(3, 1, 0), sc(3, 2, 0), "<@2>", t0, true), nil)

	es := []LFBEntry{{DiscordID: "1", Name: "Ren", FriendCode: friendCodeFor(5, gameJapanese), Tier: "A tier", Since: t0, Ranked: true},
		{DiscordID: "2", Name: "x", FriendCode: friendCodeFor(6, gameEnglish), Tier: "Mono fire", Since: t0}, {DiscordID: "3", Name: "y", FriendCode: "999999999999", Since: t0}}
	names := map[string]string{"1": "Ren B", "2": "Nate", "3": "Lu"}
	sel := append(LFBButtons(true), lfbChallengeSelect(es, names, nil)...)
	add("board", LFBBoardText(es, names, 4), sel)
	add("board, one", LFBBoardText(es[:1], names, -1), LFBButtons(false))
	add("board, empty", LFBBoardTextBusy(nil, nil, 4, "<t:1:t>–<t:2:t>"), LFBButtons(false))
	add("board, tier", "Which tier do you want to play? A tier says how strong the vivosaurs are. Not sure? Pick **Any tier**.", LFBTierSelect(FormatTiers, 5, "", false))
	for _, x := range []string{"any tier", "A tier"} {
		add("board, on it", "You're on the board ("+x+"). Pick a tier to change it, or select **Stop looking** on the board.", LFBTierSelect(FormatTiers, 5, "A tier", true))
	}
	for _, x := range []string{"", ", A tier"} {
		for _, stay := range []string{"30 minutes", "2 hours, until <t:1:t>"} {
			add("board, joined", "You're on the board with **Nate** (`123456 789012`"+x+") for "+stay+
				".\nStay longer? Pick below. Done early? Select **Stop looking**. A battle with another linked player also takes you off.", LFBStayButtons("1", 30))
		}
	}
	add("board, stay", LFBStayText(60, t0), LFBStayButtons("1", 60))
	add("board, stay", LFBStayText(30, t0), LFBStayButtons("1", 30))
	for _, on := range []bool{true, false} {
		for _, ch := range []string{"", "5"} {
			text, comps := BattlePingsReply(on, "1", ch)
			add("pings", text, comps)
		}
	}
	text, comps = ChallengeCard("1", "2", "Tyra", "")
	for _, more := range []string{" Rated: you're both **Ranked**.", " Not rated: you're **Casual**.", " Not rated: **Tyra** is **Casual**."} {
		add("challenge card", text+more, comps)
	}
	add("challenge refused", ChallengeRefusedText("Tyra"), ChallengePickRow("1"))
	c := &Challenge{From: "1", ExpiresAt: t0, GuildID: "1", ChannelID: "2", MessageID: "3"}
	for _, l := range []ChallengeLimits{{OpenFrom: c}, {DeclinedAt: t0}, {LastSent: t0}, {OpenTo: c}, {LastGot: t0}} {
		add("challenge, wait", ChallengeLimitText(l, "1", "Tyra", t0), nil)
		add("challenge, wait", ChallengeLimitText(l, "2", "Tyra", t0), nil)
	}
	add("friend codes", FriendCodesText("Tyra", []Profile{{FriendCode: friendCodeFor(5, gameJapanese)}}, []Profile{{Name: "Toto", FriendCode: "123456789012"}, {Name: "Alt", FriendCode: "210987654321"}}), nil)
	for _, s := range []string{StaleButtonText, NotYourButtonText, BusyText, StaleCardText, ContestTooLateText, PingsBrokenText, CooldownText("code", 5*time.Second)} {
		add("general", s, nil)
	}
	return out
}

// jaLeft: the English words that are left in what a player sees, without names, codes and what stays English on purpose.
func jaLeft(s string) string {
	s = regexp.MustCompile("`[^`]*`|<[^>]*>|https?://[^\\s）)]+|@totomam|DS・DS Lite|DS Lite|3DS|2DS|DSi|DS|melonDS|melonAP|Wi-Fi|WPA2?|WEP|DNS|DHCP|IP|Wiimmfi|WiiLink|"+
		"FFC BOT|FFC|Discord|Challenge to a battle|I want to battle|Stop looking|English|XP|xxxx|/\\w+|Ranked か Casual|Ren B|Ren|Nate|Tyra|Toto|Alt|Lu|Mono fire|S\\+").ReplaceAllString(s, "")
	for _, p := range jaPublicButtons {
		s = strings.ReplaceAll(s, "**"+p+"**", "")
	}
	return regexp.MustCompile(`[A-Za-z]{2,}`).FindString(s)
}

// The cards of a new player are Japanese throughout: no line, button or menu entry is left behind.
func TestJapaneseScreens(t *testing.T) {
	for _, s := range jaScreens(t) {
		texts, _ := jaBooks()
		for _, l := range strings.Split(s.text, "\n") {
			if _, ok := texts.line(l); !ok {
				t.Errorf("%s: no Japanese for %q", s.name, l)
			}
		}
		text, comps := jaMessage(s.text, s.comps)
		if w := jaLeft(text); w != "" {
			t.Errorf("%s: %q is left in\n%s", s.name, w, text)
		}
		if again, _ := jaMessage(text, comps); again != text { // a card that is shown again under an error
			t.Errorf("%s: twice:\n%s\n%s", s.name, text, again)
		}
		raw, _ := json.Marshal(comps)
		for _, m := range regexp.MustCompile(`"(?:label|placeholder|description)":"([^"]*)"`).FindAllStringSubmatch(string(raw), -1) {
			if w := jaLeft(m[1]); w != "" {
				t.Errorf("%s: button or menu %q", s.name, m[1])
			}
		}
		if len(comps) != len(s.comps) {
			t.Errorf("%s: %d rows, %d before", s.name, len(comps), len(s.comps))
		}
	}
	for _, d := range []*discordgo.InteractionResponseData{LinkModal(""), LFBTierModal("5"), ScoreModal(5, ClaimA, ""), ScoreModalTier(5, ClaimA, "", "A"), ScoreModalTier(5, ClaimA, "", "")} {
		raw, _ := json.Marshal(jaData(d))
		for _, m := range regexp.MustCompile(`"(?:label|title|placeholder)":"([^"]*)"`).FindAllStringSubmatch(string(raw), -1) {
			if w := jaLeft(m[1]); w != "" {
				t.Errorf("form: %q", m[1])
			}
		}
	}
}

// All or nothing: with one line that isn't in the table the answer and its buttons stay English.
func TestJapaneseAllOrNothing(t *testing.T) {
	comps := linkFirstButtons()
	text, out := jaMessage("**You're Ranked now.**\nSomething nobody translated.", comps)
	if raw, _ := json.Marshal(out); text != "**You're Ranked now.**\nSomething nobody translated." || !strings.Contains(string(raw), "Link my game") {
		t.Error(text, string(raw))
	}
	if raw, _ := json.Marshal(comps); !strings.Contains(string(raw), "Link my game") {
		t.Error("the shared buttons were changed")
	}
	// A mod's own error text stays as it is.
	table := []ErrorEntry{{52100, 52100, "Joined the Wi-Fi, but no internet", "Ask Bob about this one.", false, ""}}
	if s := ErrorTextIn(table, "52100", "", ""); s == "" {
		t.Fatal("no text")
	} else if ja, _ := jaMessage(s, nil); ja != s {
		t.Error(ja)
	}
}

// TestJapaneseReview writes every text for the native speaker (FFCBOT_JA_REVIEW = the file), in the order of the table.
func TestJapaneseReview(t *testing.T) {
	path := os.Getenv("FFCBOT_JA_REVIEW")
	if path == "" {
		t.Skip("no file asked for")
	}
	type row struct {
		Where string `json:"where"`
		EN    string `json:"en"`
		JA    string `json:"ja"`
	}
	rows := []row{{"the panel's one Japanese line, for everybody", "(only Japanese) To read this in Japanese, select 日本語 below.", panelJALine},
		{"answer to the button 日本語", "The bot answers you in Japanese from now on.", langJAText},
		{"answer to the button 日本語", "You also have the role 日本語.", langJARole},
		{"answer to the button 日本語, when the role can't be given", "The role 日本語 couldn't be given, but the answers are in Japanese.", langJARoleErr}}
	l := jaPostLines
	posts := []row{{"under a match post", "Is the score wrong? Select **Contest** (the explanation is in Japanese).", l.contest},
		{"under a contested match post, and its ping", "**Agree** = agree, **No** = don't agree. Without an answer for 24 hours the mods decide.", l.asked},
		{"under a match post without a score", "No score by itself? Select **Report score** and pick who won.", l.whoWon},
		{"under a match post with one answer", "Is the other player's answer right? **Agree**. If not, **Report score**.", l.waiting},
		{"under a challenge", "Somebody challenges you to a battle. **Accept** = yes, **Not now** = not now", l.challenge},
		{"under an accepted challenge", "They accepted. **Friend codes** shows both friend codes.", l.accepted},
		{"under /code", "The upper code is for friends with the US game, the lower one for the Japanese game. Add each other.", l.code}}
	for _, x := range jaTexts {
		rows = append(rows, row{x.where, x.en, x.ja})
	}
	rows = append(rows, posts...)
	for _, x := range jaLabels {
		rows = append(rows, row{"button or menu: " + x.where, x.en, x.ja})
	}
	for _, x := range jaCommands {
		rows = append(rows, row{"command list: " + x.where, x.en, x.ja})
	}
	raw, err := json.MarshalIndent(rows, "", " ")
	if err == nil {
		err = os.WriteFile(path, append(raw, '\n'), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}
