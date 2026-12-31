package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Every text that changes with the switch exists as it is replaced, and the changed help topics keep to the size rules.
func TestModeTextsMatchTheHelp(t *testing.T) {
	b := &Bot{}
	set := func(on bool) { b.cfgp.Store(&Config{Batch125: Batch125{RatingModes: on}}) }
	sources := map[string]string{"battles": HelpTopic(nil, HelpBattles), "rating": HelpTopic(nil, HelpRating), "linked": LinkedText("Nate"), "index": HelpIndex(false),
		"panel": PanelMessage("").Embeds[0].Description}
	sources["data"] = HelpTopic(nil, HelpData)
	for k := 0; k < len(modeTexts); k += 2 {
		n := 0
		for _, s := range sources {
			n += strings.Count(s, modeTexts[k])
		}
		if n != 1 {
			t.Errorf("%q is in %d texts", modeTexts[k], n)
		}
	}
	changed := 0
	for name, s := range sources {
		set(false)
		if b.modesText(s) != s {
			t.Errorf("%s changes while off", name)
		}
		set(true)
		on := b.modesText(s)
		if on != s {
			changed++
			if !strings.Contains(on, "Ranked") {
				t.Errorf("%s: %s", name, on)
			}
		}
		if n := len([]rune(on)); (name == "battles" || name == "rating") && (n > 900 || strings.Count(on, "\n") > 8) {
			t.Errorf("%s: %d characters, %d lines", name, n, strings.Count(on, "\n")+1)
		}
	}
	if changed != len(modeTexts)/2 {
		t.Errorf("%d texts change, want %d", changed, len(modeTexts)/2)
	}
	if n := len(LinkedNextButtons(true)[0].(discordgo.ActionsRow).Components); n != 4 {
		t.Errorf("%d buttons after linking", n)
	}
}

func modesOn(b *Bot, on bool) {
	cfg := *b.cfg()
	cfg.RatingModes = on
	b.cfgp.Store(&cfg)
}

// The Ranked role follows the choice in every server; the bot's restart, switching off and forget_me clean it up.
func TestRankedRolesPostgres(t *testing.T) {
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DELETE FROM member_modes`); err != nil {
		t.Fatal(err)
	}
	modesOn(b, true)
	var servers []string
	for _, g := range b.guildList() {
		servers = append(servers, g.GuildID)
		rd.set("GET /api/v9/guilds/"+g.GuildID+"/roles", 200, `[{"id":"1","name":"Ranked"},{"id":"2","name":"Casual"}]`)
		rd.set("POST /api/v9/guilds/"+g.GuildID+"/roles", 200, `{"id":"1","name":"Ranked"}`)
	}
	if len(servers) < 2 {
		t.Fatalf("the test needs two servers: %v", servers)
	}
	each := func(what, out string) {
		t.Helper()
		for _, g := range servers {
			if want := strings.ReplaceAll(what, "G", g); strings.Count(out, want) != 1 {
				t.Fatalf("%q %d times in:\n%s", want, strings.Count(out, want), out)
			}
		}
	}
	rd.take()
	if head := b.setMode(ctx, member("111"), true); strings.Contains(head, "couldn't") {
		t.Fatal(head)
	}
	out := sentText(rd.take())
	each("POST /api/v9/guilds/G/roles ", out)
	each("PUT /api/v9/guilds/G/members/111/roles/1 ", out)
	for _, g := range servers { // batch 198: Casual has a role too
		rd.set("POST /api/v9/guilds/"+g+"/roles", 200, `{"id":"2","name":"Casual"}`)
	}
	b.setMode(ctx, member("111"), false)
	out = sentText(rd.take())
	each("DELETE /api/v9/guilds/G/members/111/roles/1 ", out)
	each("PUT /api/v9/guilds/G/members/111/roles/2 ", out)
	b.setMode(ctx, member("111"), true)
	out = sentText(rd.take())
	each("PUT /api/v9/guilds/G/members/111/roles/1 ", out)
	each("DELETE /api/v9/guilds/G/members/111/roles/2 ", out)
	b.setMode(ctx, member("111"), false)
	rd.take()

	// The sync: a linked player who never chose is Casual; one with the wrong role gets the right one; nothing to do = no calls.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":1,"discord_id":"444"}]}`)
	mem := func(roles string) {
		for _, g := range servers {
			rd.set("GET /api/v9/guilds/"+g+"/members/444", 200, `{"user":{"id":"444"},"roles":[`+roles+`]}`)
		}
	}
	mem(`"1"`)
	b.syncModeRoles()
	out = sentText(rd.take())
	each("PUT /api/v9/guilds/G/members/444/roles/2 ", out)
	each("DELETE /api/v9/guilds/G/members/444/roles/1 ", out)
	mem(`"2"`)
	b.syncModeRoles()
	if out := sentText(rd.take()); strings.Contains(out, "PUT ") || strings.Contains(out, "DELETE ") {
		t.Fatal(out)
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b.dropModeRoles(ctx, "444")
	rd.take()

	// First tick with the modes on: everybody who is Ranked has the role; the next tick does nothing.
	if err := s.SetMode(ctx, "222", true, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMode(ctx, "333", true, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMode(ctx, "333", false, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.RankedPlayers(ctx); err != nil || !slices.Equal(ids, []string{"222"}) {
		t.Fatalf("ranked: %v %v", ids, err)
	}
	b.modesTick()
	each("PUT /api/v9/guilds/G/members/222/roles/1 ", sentText(rd.take()))
	b.modesTick()
	if out := sentText(rd.take()); out != "" {
		t.Fatalf("second tick: %s", out)
	}

	// forget_me takes the role away.
	b.removeMemberRoles(ctx, "222")
	each("DELETE /api/v9/guilds/G/members/222/roles/1 ", sentText(rd.take()))

	// Switched off: the role goes, the choice stays; a failure is tried again.
	modesOn(b, false)
	rd.set("DELETE /api/v9/guilds/"+servers[1]+"/roles/1", 403, `{"code":50013,"message":"Missing Permissions"}`)
	b.modesTick()
	out = sentText(rd.take())
	each("DELETE /api/v9/guilds/G/roles/1 ", out)
	each("DELETE /api/v9/guilds/G/roles/2 ", out)
	rd.set("DELETE /api/v9/guilds/"+servers[1]+"/roles/1", 204, ``)
	b.modesTick()
	if out := sentText(rd.take()); strings.Count(out, "DELETE") != 1 || !strings.Contains(out, "DELETE /api/v9/guilds/"+servers[1]+"/roles/1 ") {
		t.Fatalf("retry: %s", out)
	}
	b.modesTick()
	if out := sentText(rd.take()); out != "" {
		t.Fatalf("done, but: %s", out)
	}
	if r, err := s.RankedAt(ctx, "222", time.Now()); err != nil || !r {
		t.Fatalf("the choice went with the role: %v %v", r, err)
	}
}

// A role that can't be made or given: the choice is saved, and the player is told.
func TestRankedRoleFailsPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DELETE FROM member_modes`); err != nil {
		t.Fatal(err)
	}
	modesOn(b, true)
	const denied = `{"code":50013,"message":"Missing Permissions"}`
	for _, step := range []string{"create", "give"} {
		for _, g := range b.guildList() {
			if step == "create" {
				rd.set("POST /api/v9/guilds/"+g.GuildID+"/roles", 403, denied)
			} else {
				rd.set("POST /api/v9/guilds/"+g.GuildID+"/roles", 200, `{"id":"1"}`)
				rd.set("PUT /api/v9/guilds/"+g.GuildID+"/members/111/roles/1", 403, denied)
			}
		}
		if err := s.SetMode(ctx, "111", false, b.now()); err != nil {
			t.Fatal(err)
		}
		head := b.setMode(ctx, member("111"), true)
		if !strings.Contains(head, "**Saved.**") || !strings.Contains(head, "your choice counts anyway") {
			t.Errorf("%s: %s", step, head)
		}
		if r, err := s.RankedAt(ctx, "111", b.now()); err != nil || !r {
			t.Errorf("%s: not saved: %v %v", step, r, err)
		}
	}
}

// The panel's Ranked or Casual button: only while the modes are on; its card says the choice and has both buttons.
func TestModeCardAndPanel(t *testing.T) {
	b := &Bot{now: time.Now}
	b.cfgp.Store(&Config{})
	for _, on := range []bool{false, true} {
		modesOn(b, on)
		raw, _ := json.Marshal(b.panelMessage(""))
		if strings.Contains(string(raw), `"custom_id":"ux:p:mode"`) != on {
			t.Error(on, string(raw))
		}
		if m := b.panelMessage(""); len(m.Components) > 5 || m.Components[len(m.Components)-1].(discordgo.ActionsRow).Components[0].Type() != discordgo.SelectMenuComponent {
			t.Error("the help menu isn't last")
		}
	}
	for _, ranked := range []bool{true, false} {
		text, comps := ModeCard(ranked, "5")
		raw, _ := json.Marshal(comps)
		if now := map[bool]string{true: "Ranked", false: "Casual"}[ranked]; !strings.HasPrefix(text, "**You're "+now+" now.**") ||
			!strings.Contains(string(raw), "Stay "+now) || !strings.Contains(string(raw), settingsID("ranked", "5")) || !strings.Contains(string(raw), settingsID("casual", "5")) {
			t.Error(text, string(raw))
		}
	}
}
