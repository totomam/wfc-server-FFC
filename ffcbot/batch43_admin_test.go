package main

import (
	"bytes"
	"log"
	"strings"
	"sync"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Batch 43 (owner @totomam: "Let's overhaul the mod section ... Ease of use and understanding is key"; "Leave server
// stuff here between you and me, mods are only for moderation and basic troubleshooting").

// /admin: Administrator only in Discord. Batch 54 (owner: "Mods should be able to do just about anything related to
// the discord bot"): only export and mod-role are left; the bot tools are /mod bot and /mod setup.
func TestBatch43AdminCommand(t *testing.T) {
	var admin, mod *discordgo.ApplicationCommand
	for _, c := range commands {
		switch c.Name {
		case "admin":
			admin = c
		case "mod":
			mod = c
		}
	}
	if admin == nil || admin.DefaultMemberPermissions == nil || *admin.DefaultMemberPermissions != discordgo.PermissionAdministrator {
		t.Fatal("/admin missing or not Administrator-only")
	}
	names := func(os []*discordgo.ApplicationCommandOption) map[string]*discordgo.ApplicationCommandOption {
		out := map[string]*discordgo.ApplicationCommandOption{}
		for _, o := range os {
			out[o.Name] = o
		}
		return out
	}
	a, m := names(admin.Options), names(mod.Options)
	if len(a) != 2 || a["export"] == nil || a["mod-role"] == nil {
		t.Fatal("/admin:", len(a))
	}
	for _, n := range []string{"match", "restore", "tournament", "rating", "tier-set", "tier-remove", "tier-image", "bot", "setup"} {
		if m[n] == nil {
			t.Errorf("/mod lacks %s", n)
		}
	}
	if s := m["setup"]; s == nil || s.Type != discordgo.ApplicationCommandOptionSubCommandGroup || len(s.Options) != 3 {
		t.Fatal("setup group")
	}
	if s := m["bot"]; s == nil || s.Type != discordgo.ApplicationCommandOptionSubCommandGroup || len(s.Options) != 3 {
		t.Fatal("bot group")
	}
	if len(admin.Options) > 25 || len(mod.Options) > 25 {
		t.Fatal("over 25")
	}
	// The match subcommands say what they do.
	for _, s := range m["match"].Options {
		// Batch 57 (U25): the situation first, then what it does.
		if want := map[string]string{"fix-score": "Score or tier is wrong: fix a match's score", "cancel": "Match shouldn't count: take it out",
			"enter": "Match missing: add a match the server missed"}[s.Name]; !strings.HasPrefix(s.Description, want) {
			t.Errorf("/mod match %s: %q", s.Name, s.Description)
		}
	}
}

// Who may use /admin: Administrator in the main server, or its owner. Mods, players and other servers' admins can't.
func TestBatch43IsOwnerAdmin(t *testing.T) {
	b, _, _ := restoreTestBot(t)
	g, off := b.guild(testMain), b.guild(testOff)
	adm := member("10")
	adm.Permissions = discordgo.PermissionAdministrator
	if !b.isOwnerAdmin(g, adm) {
		t.Fatal("main-server Administrator refused")
	}
	if b.isOwnerAdmin(off, adm) { // Administrator of the other server only (the fake Discord knows no roles of theirs)
		t.Fatal("another server's admin allowed")
	}
	mgr := member("11")
	mgr.Permissions = discordgo.PermissionManageGuild
	for _, x := range []*discordgo.Member{member(testMod, testModRole), member("1"), mgr} {
		if b.isOwnerAdmin(g, x) {
			t.Fatal("allowed:", x.User.ID)
		}
	}
	if err := b.s.State.GuildAdd(&discordgo.Guild{ID: testMain, OwnerID: "999"}); err != nil {
		t.Fatal(err)
	}
	if !b.isOwnerAdmin(off, member("999")) || !b.isOwnerAdmin(g, member("999")) {
		t.Fatal("the main server's owner refused")
	}
}

// Batch 54: export stays the owner's, even when reached without /admin (an old /mod registration); /admin is refused
// before anything reads it, autocomplete included.
func TestBatch43AdminHandlersRefuseMods(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	g := b.guild(testMain)
	for _, m := range []*discordgo.Member{member(testMod, testModRole), member("1")} {
		b.cmdExport(slash(testMain, m, "mod"), g)
		calls := fd.take()
		if len(calls) != 1 || !strings.Contains(calls[0].Body, OwnerAdminText) || !strings.Contains(calls[0].Body, `"flags":64`) {
			t.Fatalf("export by %s: %s", m.User.ID, sentText(calls))
		}
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal("the game server was asked:", r)
	}
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, slash(testMain, mod, "admin", subOpt("export")))
	if out := sentText(fd.take()); !strings.Contains(out, OwnerAdminText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, mod, "admin", subOpt("mod-role", &discordgo.ApplicationCommandInteractionDataOption{Name: "role",
		Type: discordgo.ApplicationCommandOptionRole, Value: "r"})))
	if out := sentText(fd.take()); !strings.Contains(out, ModRoleOwnerText) {
		t.Fatal(out)
	}
	ac := slash(testMain, mod, "admin", subOpt("error-edit", focused(intOpt("code", 6))))
	ac.Type = discordgo.InteractionApplicationCommandAutocomplete
	b.onInteraction(b.s, ac)
	if cs := choicesOf(t, fd.take()); len(cs) != 0 {
		t.Fatal(cs)
	}
}

// /admin reaches the old handlers (batch 54: export, and mod-role as the old /setup mod_role); the moved ones answer
// where they are now.
func TestBatch43AdminRoutes(t *testing.T) {
	for _, c := range []struct {
		in   discordgo.ApplicationCommandInteractionData
		name string
		sub  string
	}{
		{discordgo.ApplicationCommandInteractionData{Name: "admin", Options: []*discordgo.ApplicationCommandInteractionDataOption{subOpt("export")}}, "mod", "export"},
		{discordgo.ApplicationCommandInteractionData{Name: "admin", Options: []*discordgo.ApplicationCommandInteractionDataOption{subOpt("mod-role",
			&discordgo.ApplicationCommandInteractionDataOption{Name: "role", Type: discordgo.ApplicationCommandOptionRole, Value: "r"})}}, "setup", "mod_role"},
	} {
		d, ok := unwrapAdmin(c.in)
		if !ok || d.Name != c.name || len(d.Options) == 0 || d.Options[0].Name != c.sub {
			t.Fatalf("%+v -> %+v %v", c.in, d, ok)
		}
	}
	for _, sub := range []string{"tier-set", "stats", "transfer", "regulars", "error-edit", "error-list"} {
		if _, ok := unwrapAdmin(discordgo.ApplicationCommandInteractionData{Name: "admin", Options: []*discordgo.ApplicationCommandInteractionDataOption{subOpt(sub)}}); ok {
			t.Fatalf("/admin %s is not an /admin subcommand", sub)
		}
	}
	for in, want := range map[*discordgo.ApplicationCommandInteractionDataOption]string{
		subOpt("stats"):                          "This is in **Mod tools** now, under `/help`.",
		subOpt("transfer"):                       "This is in **Mod tools** now, under `/help`.",
		subOpt("error-edit"):                     "This moved to `/mod bot error-edit`.",
		groupOpt("setup", subOpt("consolidate")): "This moved to `/mod setup channels`. The mod role: `/admin mod-role`.",
		groupOpt("setup", subOpt("channels")):    "This moved to `/mod setup channels`. The mod role: `/admin mod-role`.",
		subOpt("export"):                         "",
	} {
		if got := adminMovedText(discordgo.ApplicationCommandInteractionData{Name: "admin", Options: []*discordgo.ApplicationCommandInteractionDataOption{in}}); got != want {
			t.Fatalf("%s: %q", in.Name, got)
		}
	}
}

// journal: what the bot logs (log.Printf) while a test runs (owner actions go there, batch 43).
type journal struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (j *journal) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.buf.Write(p)
}

func (j *journal) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.buf.String()
}

func captureJournal(t *testing.T) *journal {
	t.Helper()
	j := &journal{}
	old, flags := log.Writer(), log.Flags()
	log.SetOutput(j)
	t.Cleanup(func() { log.SetOutput(old); log.SetFlags(flags) })
	return j
}
