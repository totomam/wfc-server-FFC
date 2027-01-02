package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The card says why the server left a restore request to a mod; the cases that can be a theft say "Careful".
func TestRestoreReasonOnCard(t *testing.T) {
	for reason, want := range map[string]string{"old_profile_recently_active": "Careful", "other_network": "Careful", "profile_already_playing": "Careful",
		"device_limit": "Careful", "ambiguous_profile": "more than one new save", "something_new": "wasn't sure"} {
		r := RestoreReview{Ref: "R-12", ID: 12, InGameName: "Nate", FriendCode: "123456789012", Reason: reason, CreatedAt: t0}
		card, _ := RestoreDecide(r, nil)
		if list := RestoreReviewsText([]RestoreReview{r}); !strings.Contains(card, want) || !strings.Contains(list, want) || strings.Contains(card+list, reason) {
			t.Fatal(reason, card, list)
		}
	}
	if s := RestoreReasonLine(RestoreReview{}); s != "" { // a game server from before the field
		t.Fatal(s)
	}
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, strings.Replace(reviewsJSON, `"id":12,`, `"id":12,"reason":"other_network",`, 1))
	b.onInteraction(b.s, button(testMain, member(testMod, testModRole), "x17:rr:12:1900000001"))
	if out := sentText(fd.take()); !strings.Contains(out, "another internet connection") || !strings.Contains(out, `"custom_id":"x17:mx:`+testMod) {
		t.Fatal(out)
	}
}

// Postgres: a pair on one console stays on the dashboard, by name, until a mod allows it or marks it as one person.
func TestSameConsoleHandledPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	for _, q := range []string{`DELETE FROM rating_same_person`, `DELETE FROM rating_allowed_pairs`} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	at := b.now().Add(-time.Hour)
	if _, err := s.InsertMatch(ctx, &Match{ID: 19701, A: "971", B: "972", MType: 3, StartedAt: at, EndedAt: at.Add(20 * time.Minute), DurationS: 1200, SameOrigin: true}); err != nil {
		t.Fatal(err)
	}
	shown := func() bool {
		return strings.Contains(DashboardText(b.dashData(ctx, b.guild(testMain))), "<@971> and <@972>: 1 match from one console or home Wi-Fi")
	}
	if !shown() {
		t.Fatal(DashboardText(b.dashData(ctx, b.guild(testMain))))
	}
	if _, err := s.AllowPair(ctx, "971", "972", testMod, b.now()); err != nil || shown() {
		t.Fatal("still there after allow-pair", err)
	}
	if _, err := s.RemovePair(ctx, "971", "972"); err != nil || !shown() {
		t.Fatal("gone after remove-pair", err)
	}
	if _, err := s.MarkSamePerson(ctx, "971", "972", testMod, b.now()); err != nil || shown() {
		t.Fatal("still there after same-person", err)
	}
}

// Only a player who gave a score counts for "many scores within minutes".
func TestIntegrityBurstsCountReporters(t *testing.T) {
	var ms []*Match
	for k := int64(1); k <= 6; k++ {
		m := sess(k, "x", "y"+string(rune('0'+k)), sc(1, 0, 0), t0, t0.Add(time.Duration(k)*time.Minute))
		m.Report.ClaimA = "" // x never answered
		ms = append(ms, m)
	}
	if r := Integrity(ms, IntegritySummary{}.Thresholds()); len(r.Bursts) != 0 {
		t.Fatalf("%+v", r.Bursts)
	}
}

func view197() *serverView {
	const post = discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks
	hide := func(allow ...string) []*discordgo.PermissionOverwrite {
		out := []*discordgo.PermissionOverwrite{{ID: "g", Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionViewChannel},
			{ID: "bot", Type: discordgo.PermissionOverwriteTypeMember, Allow: discordgo.PermissionViewChannel}}
		for _, r := range allow {
			out = append(out, &discordgo.PermissionOverwrite{ID: r, Type: discordgo.PermissionOverwriteTypeRole, Allow: discordgo.PermissionViewChannel})
		}
		return out
	}
	return &serverView{guildID: "g", botID: "bot", botRoles: []string{"r"},
		roles: map[string]*discordgo.Role{"g": {ID: "g", Permissions: discordgo.PermissionViewChannel | post},
			"r": {ID: "r", Position: 5, Permissions: discordgo.PermissionManageRoles}, "mods": {ID: "mods", Position: 2, Permissions: discordgo.PermissionManageMessages}, "level": {ID: "level", Position: 3}, "high": {ID: "high", Position: 6}},
		channels: []*discordgo.Channel{{ID: "open"}, {ID: "modsee", PermissionOverwrites: hide("mods")}, {ID: "modblind", PermissionOverwrites: hide()},
			{ID: "mute", PermissionOverwrites: []*discordgo.PermissionOverwrite{{ID: "g", Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionSendMessages}}}}}
}

// The setup answer names deleted channels, channels the bot can't post in, mod channels with the wrong readers and roles it
// can't give.
func TestSetupNotes(t *testing.T) {
	v := view197()
	if n := v.channelNotes(map[string]string{"battle_channel": "open", "modqueue_channel": "modsee", "log_channel": "modsee"}, []string{"mods"}, false); len(n) != 0 {
		t.Fatal(n)
	}
	n := strings.Join(v.channelNotes(map[string]string{"battle_channel": "gone", "links_channel": "mute", "panel": "open", "modqueue_channel": "modblind", "mod_dashboard": "open"}, []string{"mods"}, false), "\n")
	for _, want := range []string{"deleted channel: match posts.", "I can't post in <#mute>: give me **Send Messages** there.", "<@&mods> can't see <#modblind>", "<#open> looks readable for everyone"} {
		if !strings.Contains(n, want) {
			t.Fatalf("%q missing:\n%s", want, n)
		}
	}
	if left, gone := v.withoutDeleted(map[string]string{"battle_channel": "gone", "panel": "open"}); left["battle_channel"] != "" || left["panel"] != "open" || len(gone) != 1 {
		t.Fatal(left, gone)
	}
	// The mod role: deleted, or one that Discord doesn't show /mod to.
	if n := v.channelNotes(nil, []string{"nobody"}, false); len(n) != 1 || !strings.Contains(n[0], "mod role was deleted") {
		t.Fatal(n)
	}
	v.roles["mods"].Permissions = 0
	if n := v.channelNotes(nil, []string{"mods"}, false); len(n) != 1 || !strings.Contains(n[0], "<@&mods> may not see `/mod`") {
		t.Fatal(n)
	}
	// What only one setting needs: threads, the ping, the name of the online count's channel. An extra is only set again.
	n = strings.Join(v.channelNotes(map[string]string{"tournament_channel": "open", "lfb_channel": "open", nameKey: "open", "status_channel": "gone"}, nil, true), "\n")
	for _, want := range []string{"I can't open set threads in <#open>: give me **Create Private Threads**, **Send Messages in Threads** there.", "battle pings don't work yet",
		"online count in <#open>'s name", "**Manage Events**", "deleted channel: server status message. Set it again with `/mod setup channels`, or turn it off with `/mod setup turn-off`."} {
		if !strings.Contains(n, want) {
			t.Fatalf("%q missing:\n%s", want, n)
		}
	}
	if strings.Contains(n, "create-channels") {
		t.Fatal(n)
	}
	// A server where @everyone sees no channel at all needs no overwrite on #mod.
	v.roles["g"].Permissions = 0
	if n := strings.Join(v.channelNotes(map[string]string{"modqueue_channel": "open"}, []string{""}, false), "\n"); strings.Contains(n, "readable for everyone") {
		t.Fatal(n)
	}
	if s := v.roleNote([]string{"level"}); s != "" {
		t.Fatal(s)
	}
	if s := v.roleNote([]string{"level", "high"}); !strings.Contains(s, "<@&high>") {
		t.Fatal(s)
	}
	v.roles["r"].Permissions = 0
	if s := v.roleNote(nil); !strings.Contains(s, "Manage Roles") {
		t.Fatal(s)
	}
}

// Postgres: create_channels makes a deleted #battles again; looking at the settings changes and logs nothing.
func TestSetupDeletedChannelPostgres(t *testing.T) {
	b, fg, _, s := bot18(t)
	fg.channels = `[{"id":"modlog","name":"log","type":0}]` // the config's battles channel is gone
	out, _ := preview18(t, b, fg, testMain, admin("9"))
	if !strings.Contains(out, "• #battles: matches, leaderboard") || strings.Contains(out, "#battles\\u003e") {
		t.Fatal(out)
	}
	before, err := s.AllGuildSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fg.take()
	b.onInteraction(b.s, slash(testMain, admin("9"), "mod", groupOpt("setup", subOpt("channels"))))
	calls := fg.take()
	if out := sentText(calls); !strings.Contains(out, "FFC BOT settings for this server") || !strings.Contains(out, "deleted channel: match posts") {
		t.Fatal(out)
	}
	if n := countCalls(calls, "POST", "/channels/modlog/messages"); n != 0 {
		t.Fatal("looking was logged")
	}
	if after, err := s.AllGuildSettings(context.Background()); err != nil || after[testMain] != before[testMain] {
		t.Fatal(after, before, err)
	}
}

// Postgres: the player card shows Ranked or Casual and casual matches.
func TestLookupCasualPostgres(t *testing.T) {
	b, _, _, s := modesBot(t)
	ctx := context.Background()
	at := b.now().Add(-time.Hour)
	m := &Match{ID: 19711, A: "981", B: "982", MType: 3, StartedAt: at, EndedAt: at.Add(20 * time.Minute), DurationS: 1200, SkipReason: SkipCasual}
	m.Report.State = StateSkipped
	if _, err := s.InsertMatch(ctx, m); err != nil {
		t.Fatal(err)
	}
	text := LookupText(b.lookupData(ctx, b.guild(testMain), "981", testMod))
	if !strings.Contains(text, " · Casual") || !strings.Contains(text, "Last matches: `#19711` vs ") || !strings.Contains(text, " · casual · ") {
		t.Fatal(text)
	}
}

// A match too old to add is refused before the mod picks who won.
func TestEnterCardTooOld(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	b.startEnterCard(slash(testMain, member(testMod, testModRole), "match", subOpt("enter")), b.guild(testMain), "1", "2", b.now().Add(-10*24*time.Hour), "")
	if out := sentText(fd.take()); !strings.Contains(out, EnterTooOldText) {
		t.Fatal(out)
	}
}

// The setup check knows the level roles the bot gives now, not only the linked and Ranked ones.
func TestGivenRolesPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	if err := s.SetRankRole(ctx, testMain, 2, "level2"); err != nil {
		t.Fatal(err)
	}
	if got := b.givenRoles(ctx, testMain); !slices.Contains(got, "level2") {
		t.Fatal(got)
	}
}
