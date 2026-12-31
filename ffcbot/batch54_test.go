package main

import (
	"context"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Batch 54 (owner 2026-12-17: "Mods should be able to do just about anything related to the discord bot"; "There
// are no owner and head mods, just mods"): the bot tools moved from /admin to /mod bot and /mod setup; who is a mod
// (mod_role) and the full export stay the owner's. Database tests (…Postgres) need FFCBOT_TEST_PG.

func roleOpt(name, id string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionRole, Value: id}
}

// b54Refused: the calls are one private refusal with text.
func b54Refused(calls []discordCall, text string) bool {
	var posts []discordCall
	for _, c := range calls {
		if c.Method != "GET" {
			posts = append(posts, c)
		}
	}
	return len(posts) == 1 && strings.Contains(posts[0].Body, text) && strings.Contains(posts[0].Body, `"flags":64`)
}

// b54Run runs f, ignoring a panic past the check (the unit bot has no database).
func b54Run(f func()) {
	defer func() { _ = recover() }()
	f()
}

// Every moved tool's check: a plain mod (of the server the action is in; not an admin, not a main-server mod) passes,
// a player is refused, through the command and through its buttons and form.
func TestBatch54MovedToolsModCheck(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	g := b.guild(testOff)
	plain := member("5454", testModRole) // a mod of the offshoot only
	refusals := []string{"Only members with the", OwnerAdminText, ModRoleOwnerText, "Only members with the"}
	for name, run := range map[string]func(m *discordgo.Member){
		"stats": func(m *discordgo.Member) {
			b.onInteraction(b.s, slash(testOff, m, "mod", groupOpt("bot", subOpt("stats"))))
		},
		"regulars": func(m *discordgo.Member) {
			b.onInteraction(b.s, slash(testOff, m, "mod", groupOpt("bot", subOpt("regulars"))))
		},
		"error-list": func(m *discordgo.Member) {
			b.onInteraction(b.s, slash(testOff, m, "mod", groupOpt("bot", subOpt("error-list"))))
		},
		"error-edit": func(m *discordgo.Member) {
			b.onInteraction(b.s, slash(testOff, m, "mod", groupOpt("bot", subOpt("error-edit", intOpt("code", 60000)))))
		},
		"error form": func(m *discordgo.Member) {
			b54Run(func() {
				b.onErrorModal(button(testOff, m, ""), g, discordgo.ModalSubmitInteractionData{CustomID: errModalPrefix + "60000:60000"})
			})
		},
		"transfer": func(m *discordgo.Member) {
			b.onInteraction(b.s, slash(testOff, m, "mod", groupOpt("bot", subOpt("transfer", userOpt("old", "1"), userOpt("new", "2")))))
		},
		"xfer button": func(m *discordgo.Member) {
			b54Run(func() { b.onTransferConfirm(button(testOff, m, ""), g, transferPrefix+"1:2:"+m.User.ID) })
		},
		"setup channels": func(m *discordgo.Member) {
			b.onInteraction(b.s, slash(testOff, m, "mod", groupOpt("setup", subOpt("channels", chanOpt("links_channel", "L")))))
		},
		"create_channels": func(m *discordgo.Member) {
			b.onInteraction(b.s, slash(testOff, m, "mod", groupOpt("setup", subOpt("create-channels"))))
		},
		"create button": func(m *discordgo.Member) {
			b.onCreateChannelsButton(button(testOff, m, ""), g, createChannelsPrefix+"go:"+m.User.ID+":1")
		},
	} {
		run(member("5455"))
		if calls := fd.take(); !b54Refused(calls, "Only members with the") {
			t.Fatalf("%s by a player: %s", name, sentText(calls))
		}
		run(plain)
		out := sentText(fd.take())
		for _, r := range refusals {
			if strings.Contains(out, r) {
				t.Fatalf("%s by a plain mod refused: %s", name, out)
			}
		}
	}
}

// A mod can't change who is a mod: mod_role (alone or with other options) and the old head_mod_role are refused
// before anything is saved (the unit bot has no database: a save would panic); the owner's /admin mod-role passes
// the check.
func TestBatch54ModRoleOwnerOnly(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	g := b.guild(testMain)
	mod := member(testMod, testModRole)
	for _, opts := range [][]*discordgo.ApplicationCommandInteractionDataOption{
		{roleOpt("mod_role", "r")},
		{chanOpt("links_channel", "L"), roleOpt("mod_role", "r")},
		{roleOpt("head_mod_role", "h")},
	} {
		b.cmdSetup(slash(testMain, mod, "setup"), g, opts)
		if calls := fd.take(); !b54Refused(calls, ModRoleOwnerText) {
			t.Fatal(sentText(calls))
		}
	}
	if ModRoleOwnerText != "Only an Administrator of this server can choose its mod role." {
		t.Fatal(ModRoleOwnerText)
	}
	// Not offered under /mod.
	for _, c := range commands {
		if c.Name != "mod" {
			continue
		}
		for _, grp := range c.Options {
			if grp.Name != "setup" {
				continue
			}
			for _, sub := range grp.Options {
				for _, o := range sub.Options {
					if o.Name == "mod_role" || o.Name == "head_mod_role" {
						t.Fatal("/mod setup", sub.Name, "offers", o.Name)
					}
				}
			}
		}
	}
	// Through /admin: a mod is refused at the gate; the owner passes every check (the save then needs the database).
	b.onInteraction(b.s, slash(testMain, mod, "admin", subOpt("mod-role", roleOpt("role", "r"))))
	if calls := fd.take(); !b54Refused(calls, ModRoleOwnerText) {
		t.Fatal(sentText(calls))
	}
	adm := member("10")
	adm.Permissions = discordgo.PermissionAdministrator
	b.onInteraction(b.s, slash(testMain, adm, "admin", subOpt("mod-role", roleOpt("role", "r"))))
	if out := sentText(fd.take()); strings.Contains(out, ModRoleOwnerText) || strings.Contains(out, OwnerAdminText) {
		t.Fatal(out)
	}
}

// The texts: players ask a mod to move a game; the mods' menu has the move topic, /mod bot and /mod setup.
func TestBatch54Texts(t *testing.T) {
	if s := linkErrors["linked_to_other_account"]; !strings.Contains(s, "ask a mod") || strings.Contains(s, "totomam") {
		t.Fatal(s)
	}
	title, ans, _, ok := modTopic("move", "")
	if !ok || !strings.Contains(title, "new Discord account") || !strings.Contains(ans, "/mod bot transfer") || !strings.Contains(ans, "select **Move it**") {
		t.Fatal(title, ans)
	}
	if ans := modAnswer("wrong"); !strings.Contains(ans, "/mod bot transfer") || strings.Contains(ans, "totomam") {
		t.Fatal(ans)
	}
	help := modMenuAll("")
	for _, want := range []string{"/mod bot transfer", "/mod setup channels", "@totomam"} {
		if !strings.Contains(help, want) {
			t.Fatal(want, help)
		}
	}
	for _, s := range []string{help, ModMenuIntro, ans, ModRoleOwnerText} {
		for _, bad := range []string{"head mod", "press", "click", " DM", "<@"} {
			if strings.Contains(strings.ReplaceAll(strings.ToLower(s), "right-click", ""), strings.ToLower(bad)) {
				t.Fatalf("%q in %q", bad, s)
			}
		}
		if e := emojiOf(s); e != "" {
			t.Fatalf("emoji %q in %q", e, s)
		}
	}
}

// Postgres: a plain mod (offshoot only, not an admin) sets this server's channels with /mod setup channels and reads
// /mod bot stats and error-list; their mod_role change is refused and saves nothing; the owner's /admin mod-role
// saves it.
func TestBatch54ModSetupPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	plain := member("5454", testModRole)
	b.onInteraction(b.s, slash(testOff, plain, "mod", groupOpt("setup", subOpt("channels", chanOpt("links_channel", "111222333444555666")))))
	out := sentText(fd.take())
	if !strings.Contains(out, "\\u003c#111222333444555666\\u003e: link posts") || strings.Contains(out, "Only") {
		t.Fatal(out)
	}
	if !strings.Contains(out, "POST /api/v9/channels/offlog/messages") || !strings.Contains(out, "changed the setup: `links_channel` → \\u003c#111222333444555666\\u003e.") {
		t.Fatal("no mod-log line:", out)
	}
	set, err := s.AllGuildSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if set[testOff].LinksChannel != "111222333444555666" {
		t.Fatalf("%+v", set[testOff])
	}
	b.onInteraction(b.s, slash(testOff, plain, "mod", groupOpt("setup", subOpt("channels", chanOpt("battle_channel", "222333444555666777"), roleOpt("mod_role", "999")))))
	if calls := fd.take(); !b54Refused(calls, ModRoleOwnerText) {
		t.Fatal(sentText(calls))
	}
	if set, _ := s.AllGuildSettings(ctx); set[testOff].ModRole != "" || set[testOff].BattleChannel != "" {
		t.Fatalf("saved: %+v", set[testOff])
	}
	for _, sub := range []string{"stats", "error-list"} {
		b.onInteraction(b.s, slash(testOff, plain, "mod", groupOpt("bot", subOpt(sub))))
		if out := sentText(fd.take()); strings.Contains(out, "Only members with the") || strings.Contains(out, "Couldn't read") || strings.Contains(out, "went wrong") {
			t.Fatal(sub, out)
		}
	}
	adm := member("10")
	adm.Permissions = discordgo.PermissionAdministrator
	b.onInteraction(b.s, slash(testMain, adm, "admin", subOpt("mod-role", roleOpt("role", "333444555666777888"))))
	if out := sentText(fd.take()); strings.Contains(out, "Only") {
		t.Fatal(out)
	}
	if set, _ := s.AllGuildSettings(ctx); set[testMain].ModRole != "333444555666777888" {
		t.Fatalf("%+v", set[testMain])
	}
	// An Administrator of another server chooses their own server's, never @everyone, and may not export.
	b.onInteraction(b.s, slash(testOff, adm, "admin", subOpt("mod-role", roleOpt("role", testOff))))
	if calls := fd.take(); !b54Refused(calls, EveryoneModText) {
		t.Fatal(sentText(calls))
	}
	b.onInteraction(b.s, slash(testOff, adm, "admin", subOpt("mod-role", roleOpt("role", "444555666777888999"))))
	if out := sent17(fd.take()); !strings.Contains(out, "changed the setup: `mod_role` → <@&444555666777888999>") {
		t.Fatal(out)
	}
	if set, _ := s.AllGuildSettings(ctx); set[testOff].ModRole != "444555666777888999" || set[testMain].ModRole != "333444555666777888" {
		t.Fatalf("%+v", set)
	}
	b.onInteraction(b.s, slash(testOff, adm, "admin", subOpt("export")))
	if calls := fd.take(); !b54Refused(calls, OwnerAdminText) {
		t.Fatal(sentText(calls))
	}
}

// A mod never moves their own account (to or from it), through the command or a made-up button; like their own match.
func TestBatch54NoOwnTransfer(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	g := b.guild(testOff)
	mod := member("5454", testModRole)
	for _, opts := range [][2]string{{"5454", "2"}, {"1", "5454"}} {
		b.cmdTransfer(slash(testOff, mod, "mod"), g, []*discordgo.ApplicationCommandInteractionDataOption{userOpt("old", opts[0]), userOpt("new", opts[1])})
		if calls := fd.take(); !b54Refused(calls, OwnTransferText) {
			t.Fatal(sentText(calls))
		}
		b.onTransferConfirm(button(testOff, mod, ""), g, transferPrefix+opts[0]+":"+opts[1]+":5454")
		if calls := fd.take(); !b54Refused(calls, OwnTransferText) {
			t.Fatal(sentText(calls))
		}
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal("the game server was asked:", r)
	}
}
