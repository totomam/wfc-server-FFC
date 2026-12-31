package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func inLocale(i *discordgo.InteractionCreate, l discordgo.Locale) *discordgo.InteractionCreate {
	i.Locale = l
	return i
}

// The panel shows the button to everybody, with one Japanese line; off means no trace of it.
func TestJapanesePanel(t *testing.T) {
	b, fd, _ := b17Bot(t)
	for _, modes := range []bool{false, true} {
		modesOn(b, modes)
		m := b.panelMessage("3 online · 1 battling")
		raw, _ := json.Marshal(m)
		if !strings.Contains(string(raw), `"label":"日本語"`) || !strings.HasSuffix(m.Embeds[0].Description, "\n"+panelJALine) || !strings.Contains(string(raw), "Link my game") {
			t.Fatal(string(raw))
		}
		b56Limits(t, "panel", m.Components)
	}
	cfg := *b.cfg()
	cfg.JapaneseOff = true
	b.cfgp.Store(&cfg)
	if raw, _ := json.Marshal(b.panelMessage("")); strings.Contains(string(raw), "日本語") {
		t.Fatal(string(raw))
	}
	for _, c := range b.commandList() {
		if c.DescriptionLocalizations != nil {
			t.Fatal(c.Name)
		}
	}
	b.onInteraction(b.s, inLocale(button(testMain, member("1"), "ux:lang:ja"), discordgo.Japanese))
	if out := b55Calls(fd.take()); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
}

func TestJapaneseCommands(t *testing.T) {
	b, _, _ := b17Bot(t)
	seen := 0
	for _, c := range b.commandList() {
		if l := c.DescriptionLocalizations; l != nil {
			seen++
			if (*l)[discordgo.Japanese] == "" || c.NameLocalizations != nil {
				t.Error(c.Name)
			}
		}
	}
	if seen < 7 {
		t.Error("only", seen)
	}
	for _, c := range commands {
		if c.DescriptionLocalizations != nil {
			t.Error("the shared list was changed", c.Name)
		}
	}
}

// Private answers follow the player, what others see stays English.
func TestJapaneseAnswers(t *testing.T) {
	b, fd, fs := b17Bot(t)
	fs.answers["/api/ffc/online"] = answer(200, `{"cross_region":true}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1","name":"Ren","friend_code":"`+friendCodeFor(5, gameJapanese)+`"}]}`)
	send := func(i *discordgo.InteractionCreate, l discordgo.Locale) string {
		b.cool.Reset()
		b.onInteraction(b.s, inLocale(i, l))
		return b55Calls(fd.take())
	}
	for l, want := range map[discordgo.Locale][3]string{
		discordgo.Japanese:  {"ゲームに表示される自分のともだちコード", "日本版の友だち用", "これはあなたの「ともだちコード」ですか？"},
		discordgo.EnglishUS: {"Your own friend code in the game", "Japanese game: `", "Is this your friend code?"},
	} {
		if out := send(button(testMain, member("1"), "ux:p:link"), l); !strings.Contains(out, want[0]) {
			t.Error(l, out)
		}
		if out := send(button(testMain, member("1"), "ux:p:code"), l); !strings.Contains(out, want[1]) {
			t.Error(l, out)
		}
		if out := send(slash(testMain, member("1"), "link", strOpt("friend_code", friendCodeFor(5, gameJapanese))), l); !strings.Contains(out, want[2]) {
			t.Error(l, out)
		}
		if out := send(slash(testMain, member("1"), "code"), l); !strings.Contains(out, "US game: `") || !strings.Contains(out, "You must add each other.") { // for everybody
			t.Error(l, out)
		}
	}
	if len(b.langs.public) != 0 {
		t.Error("left over:", b.langs.public)
	}
	// New code under an error: the Japanese card comes back once, without the old error.
	card, _ := jaLines(LinkStepsText("Nate", "999100000123"))
	old, _ := jaLines(linkErrors["too_many_requests"])
	if s := withoutLinkError(old + "\n\n" + card); s != card {
		t.Error(s)
	}
	i := privatePress(member("1"), "card", "ux:lk:n:1:210987654321")
	i.Message.Content, i.Message.Components = old+"\n\n"+card, jaComps(LinkStepsButtons("1", 9, time.Unix(1900000000, 0), "999100000123", "210987654321"))
	fs.answers["/api/ffc/bot/link/start"] = answer(500, `{}`)
	if out := send(i, discordgo.Japanese); !strings.Contains(out, "ゲームサーバーから応答がありません") || !strings.Contains(out, "もう一度確認する") || !strings.Contains(out, "999100 000123") || strings.Contains(out, old) {
		t.Error(out)
	}
}

// The button: the choice, the role in every server, and the way back.
func TestLanguageChoicePostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DELETE FROM member_lang`); err != nil {
		t.Fatal(err)
	}
	for _, g := range b.guildList() {
		_ = s.SetMeta(ctx, jaRoleKey+g.GuildID, "")
		rd.set("POST /api/v9/guilds/"+g.GuildID+"/roles", 200, `{"id":"77`+g.GuildID+`","name":"日本語"}`)
		rd.set("GET /api/v9/guilds/"+g.GuildID+"/roles", 200, `[{"id":"77`+g.GuildID+`","name":"renamed"}]`)
	}
	send := func(id string, l discordgo.Locale) string {
		b.onInteraction(b.s, inLocale(button(testMain, member("111"), id), l))
		return b55Calls(rd.take())
	}
	row := func() memberLang {
		all, err := s.MemberLangs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return all["111"]
	}
	out := send("ux:lang:ja", discordgo.EnglishUS)
	for _, w := range []string{langJAText + langJARole, "はじめての方へ", `"label":"ゲームを連携する"`, `"label":"English"`, `"name":"日本語"`, `"permissions":"0"`, `"hoist":false`, `"mentionable":false`, `"flags":64`} {
		if !strings.Contains(out, w) {
			t.Fatalf("%s missing: %s", w, out)
		}
	}
	for _, g := range b.guildList() {
		if !strings.Contains(out, "PUT /api/v9/guilds/"+g.GuildID+"/members/111/roles/77"+g.GuildID) {
			t.Fatal(g.GuildID, out)
		}
		if !b.isBotRole(ctx, g.GuildID, "77"+g.GuildID) {
			t.Fatal("not known as the bot's role")
		}
	}
	if row() != (memberLang{langJA, true}) {
		t.Fatal(row())
	}
	if out = send("ux:old", discordgo.EnglishUS); !strings.Contains(out, "このボタンは古くなりました") {
		t.Fatal(out)
	}
	if out = send("ux:lang:ja", discordgo.EnglishUS); strings.Contains(out, "POST /api/v9/guilds/") { // the roles are there
		t.Fatal(out)
	}
	// Back in a server without the role: the sync gives it again.
	rd.set("GET /api/v9/guilds/"+testMain+"/members/111", 200, `{"user":{"id":"111"},"roles":[]}`)
	b.syncJARoles()
	if out = b55Calls(rd.take()); !strings.Contains(out, "PUT /api/v9/guilds/"+testMain+"/members/111/roles/77"+testMain) {
		t.Fatal(out)
	}
	// A moved account takes the choice along; Delete my data forgets it.
	if err := s.RewriteMember(ctx, "111", "112", false); err != nil {
		t.Fatal(err)
	}
	b.reloadLangs()
	if b.memberLangOf("112") != (memberLang{langJA, true}) || row() != (memberLang{}) {
		t.Fatal("not moved")
	}
	if err := s.RewriteMember(ctx, "112", NewTombstone(), true); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.MemberLangs(ctx); len(all) != 0 {
		t.Fatal(all)
	}
	b.reloadLangs()

	// English: the role goes; kept only for a player whose Discord is Japanese.
	send("ux:lang:ja", discordgo.EnglishUS)
	if out = send("ux:lang:en", discordgo.EnglishUS); !strings.Contains(out, "The bot answers you in English now.") || !strings.Contains(out, "DELETE /api/v9/guilds/"+testMain+"/members/111/roles/77"+testMain) || !strings.Contains(out, `"label":"日本語"`) {
		t.Fatal(out)
	}
	if row() != (memberLang{}) {
		t.Fatal(row())
	}
	// A Japanese Discord: Japanese without a press, remembered for the posts, and no role.
	if out = send("ux:old", discordgo.Japanese); !strings.Contains(out, "このボタンは古くなりました") || strings.Contains(out, "/roles/") || row() != (memberLang{langJA, false}) {
		t.Fatal(out, row())
	}
	b.syncJARoles()
	if out = b55Calls(rd.take()); out != "" {
		t.Fatal(out)
	}
	if send("ux:lang:en", discordgo.Japanese); row() != (memberLang{langEN, true}) {
		t.Fatal(row())
	}
	if out = send("ux:old", discordgo.Japanese); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
	_ = s.SetMemberLang(ctx, "111", memberLang{langJA, false})
	b.reloadLangs()
	if send("ux:old", discordgo.EnglishUS); row() != (memberLang{}) { // their Discord isn't Japanese any more
		t.Fatal(row())
	}
	// The role can't be given: said so, the choice counts.
	for _, g := range b.guildList() {
		rd.set("PUT /api/v9/guilds/"+g.GuildID+"/members/111/roles/77"+g.GuildID, 403, `{"message":"Missing Permissions","code":50013}`)
	}
	if out = send("ux:lang:ja", discordgo.EnglishUS); !strings.Contains(out, langJARoleErr) || row() != (memberLang{langJA, true}) {
		t.Fatal(out)
	}
}

// A post gets its Japanese line only when one of the two players reads Japanese; the answer to a contest follows the presser.
func TestJapaneseOnMatchPostsPostgres(t *testing.T) {
	b, fd, s, serve, _ := serverResultsBot(t)
	ctx := context.Background()
	_, _ = s.pool.Exec(ctx, `DELETE FROM member_lang`)
	finalsMode(b, "on")
	b.reloadLangs()
	if err := b.saveLang(ctx, "222", memberLang{langJA, false}); err != nil {
		t.Fatal(err)
	}
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	if out := b55Calls(fd.take()); !strings.Contains(out, "-# "+jaPostLines.contest) || !strings.Contains(out, `"label":"Contest"`) {
		t.Fatal(out)
	}
	press := func(user, id string, l discordgo.Locale) string {
		b.onInteraction(b.s, inLocale(privatePress(member(user), "card", id), l))
		return b55Calls(fd.take())
	}
	if out := press("222", "rep:9003:dispute", discordgo.Japanese); !strings.Contains(out, "のどこが違いますか？") || !strings.Contains(out, "この対戦は無効") {
		t.Fatal(out)
	}
	if out := press("111", "rep:9003:cvoid", discordgo.EnglishUS); !strings.Contains(out, "Sent. <@222> can agree") || strings.Count(out, "-# "+jaPostLines.asked) != 2 { // the post and the ping
		t.Fatal(out)
	}
	if out := press("222", "rep:9003:cyes0", discordgo.Japanese); !strings.Contains(out, "結果を変えました。") || strings.Contains(out, "-# "+jaPostLines.contest) {
		t.Fatal(out)
	}
	m := &Match{A: "111", B: "333", Report: Report{State: StatePending}}
	if l := b.matchJALine(m); l != "" {
		t.Fatal(l)
	}
	if m.B = "222"; b.matchJALine(m) == "" {
		t.Fatal("no line")
	}
	if m.Report.State = StateDisputed; b.matchJALine(m) != "" {
		t.Fatal("a line although there is nothing to do")
	}
}

// Delete my data leaves nothing of the language: the same press must not save it again.
func TestDeletedDataForgetsLanguagePostgres(t *testing.T) {
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	const user = "731900000000000202"
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	if err := b.saveLang(ctx, user, memberLang{langJA, false}); err != nil {
		t.Fatal(err)
	}
	press := func(answer string) string {
		b.onInteraction(b.s, inLocale(b31Prompt(testMain, member(user), "forget:"+user+":"+answer), discordgo.Japanese))
		return b55Calls(rd.take())
	}
	kept := func() bool {
		all, err := s.MemberLangs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := all[user]
		return ok
	}
	if press("no"); !kept() {
		t.Fatal("gone without a deletion")
	}
	if out := press("yes"); !strings.Contains(out, "your FFC BOT data is deleted") {
		t.Fatal(out)
	}
	if kept() || b.memberLangOf(user) != (memberLang{}) {
		t.Fatal("the language is still kept")
	}
}
