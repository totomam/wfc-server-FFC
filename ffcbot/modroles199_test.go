package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Members of every mod role are mods; the file's list, the saved list and an older saved single role.
func TestSeveralModRoles(t *testing.T) {
	g := &GuildConfig{GuildID: "1", ModRole: "10", ModRoles: []string{"11", "10", ""}}
	if got := g.AllModRoles(); !slices.Equal(got, []string{"10", "11"}) {
		t.Fatal(got)
	}
	for role, want := range map[string]bool{"10": true, "11": true, "12": false, "": false} {
		if IsMod(g, &discordgo.Member{Roles: []string{role}}) != want {
			t.Error(role)
		}
	}
	for _, c := range []struct {
		s    GuildSettings
		want []string
	}{{GuildSettings{}, []string{"10", "11"}}, {GuildSettings{ModRole: "20"}, []string{"20"}}, {GuildSettings{ModRole: "20", ModRoles: "20,21"}, []string{"20", "21"}}} {
		m := Merge(*g, c.s)
		if got := m.AllModRoles(); !slices.Equal(got, c.want) {
			t.Error(c.s, got)
		}
	}
	if s := onlyModsText(g); !strings.Contains(s, "<@&10> or <@&11> role") {
		t.Error(s)
	}
	if roles, no := changedModRoles(g, "12", ""); no != "" || !slices.Equal(roles, []string{"10", "11", "12"}) {
		t.Error(roles, no)
	}
	if _, no := changedModRoles(g, "", "12"); !strings.Contains(no, "isn't a mod role") {
		t.Error(no)
	}
	if _, no := changedModRoles(&GuildConfig{ModRole: "10"}, "", "10"); no != OnlyModRoleText {
		t.Error(no)
	}
	many := &GuildConfig{}
	for k := 0; k < maxModRoles; k++ {
		many.ModRoles = append(many.ModRoles, "3"+strings.Repeat("0", k))
	}
	if _, no := changedModRoles(many, "9", ""); no == "" {
		t.Error("no limit")
	}
}

// /admin mod-role shows, adds and removes; the saved list wins over the file, and the first one stays in the old column.
func TestModRoleCommandPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "UPDATE guild_settings SET mod_role = '', mod_roles = '' WHERE guild_id = $1", testMain)
		b.reloadGuilds(context.Background())
	})
	run := func(m *discordgo.Member, opts ...*discordgo.ApplicationCommandInteractionDataOption) string {
		t.Helper()
		rd.take()
		b.onInteraction(b.s, slash(testMain, m, "admin", subOpt("mod-role", opts...)))
		return strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(sentText(rd.take()))
	}
	role := func(name, id string) *discordgo.ApplicationCommandInteractionDataOption {
		return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionRole, Value: id}
	}
	first := b.guild(testMain).ModRole
	if out := run(admin("9")); !strings.Contains(out, "Mods here: <@&"+first+">, and Administrators.") {
		t.Fatal(out)
	}
	if out := run(member("8", testModRole), role("add", "555")); strings.Contains(out, "are mods now") {
		t.Fatal("a mod without Administrator: ", out)
	}
	if out := run(admin("9"), role("add", "555")); !strings.Contains(out, "are mods now") || !strings.Contains(out, "<@&"+first+"> and <@&555>, and Administrators") {
		t.Fatal(out)
	}
	if g := b.guild(testMain); !IsMod(g, member("7", "555")) || !IsMod(g, member("7", first)) {
		t.Fatal(g.AllModRoles())
	}
	set, err := s.AllGuildSettings(ctx)
	if err != nil || set[testMain].ModRole != first || set[testMain].ModRoles != first+",555" {
		t.Fatal(set[testMain], err)
	}
	if out := run(admin("9"), role("remove", first)); !strings.Contains(out, "isn't a mod role any more") {
		t.Fatal(out)
	}
	if g := b.guild(testMain); IsMod(g, member("7", first)) || !IsMod(g, member("7", "555")) {
		t.Fatal(g.AllModRoles())
	}
	if out := run(admin("9"), role("remove", "555")); !strings.Contains(out, OnlyModRoleText) {
		t.Fatal(out)
	}
	if out := run(admin("9"), role("role", "556")); !strings.Contains(out, "are mods now") || len(b.guild(testMain).AllModRoles()) != 2 { // a cached older command adds
		t.Fatal(out)
	}
}
