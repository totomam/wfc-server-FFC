package main

import (
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 21 unit tests: head mods, the already-decided answer, the mod-queue post of a decided dispute and the
// 24 h window (equal servers with home servers; the PostTargets and ModQueueGuilds tests are in tournament_test.go).

// Batch 54 (owner: "There are no owner and head mods, just mods"): IsHeadMod is the mod check of the server the
// action is in; a configured head_mod_role changes nothing.
func TestIsHeadMod(t *testing.T) {
	guilds := []GuildConfig{{GuildID: "s1", Main: true, ModRole: "mods1"}, {GuildID: "s2", ModRole: "mods2", HeadModRole: "heads"}}
	s1, s2 := &guilds[0], &guilds[1]
	who := func(rs ...string) *discordgo.Member {
		return &discordgo.Member{User: &discordgo.User{ID: "u"}, Roles: rs}
	}
	for _, c := range []struct {
		g    *GuildConfig
		m    *discordgo.Member
		want bool
	}{
		{s1, who("mods1"), true}, {s2, who("mods2"), true}, // every server's mods
		{s2, who("mods1"), false}, {s1, who("mods2"), false}, // the server the action is in
		{s2, who("heads"), false}, // the old head_mod_role is unused
		{s2, &discordgo.Member{User: &discordgo.User{ID: "a"}, Permissions: discordgo.PermissionAdministrator}, true},
		{s1, &discordgo.Member{User: &discordgo.User{ID: "m"}, Permissions: discordgo.PermissionManageGuild}, false},
		{nil, who("mods1"), false}, {s1, who(), false},
	} {
		if got := IsHeadMod(guilds, c.g, c.m, nil); got != c.want || got != (c.g != nil && CanModerate(c.g, c.m)) {
			t.Fatalf("%+v: %v", c, got)
		}
	}
}

func TestAlreadyDecidedAndQueuePost(t *testing.T) {
	m := &Match{ID: 9, A: "1", B: "2", StartedAt: t0, EndedAt: t0.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StateDisputed, ClaimA: sc(2, 0, 0), ClaimB: sc(0, 2, 0), DisputedAt: t0}
	if cs := ModQueueButtons(m, "A", "B"); len(cs) != 1 || buttonsDisabled(cs) {
		t.Fatal("open dispute: live buttons")
	}
	if !m.Report.ModResolve(ClaimB, "77", t0.Add(time.Hour)) {
		t.Fatal("resolve")
	}
	if s := AlreadyDecidedText(m, "**Offshoot**"); !strings.Contains(s, "Already decided by <@77> in **Offshoot**") || !strings.Contains(s, "final") {
		t.Fatal(s)
	}
	if s := ModQueueTextIn(m, "**Offshoot**"); !strings.Contains(s, "Decided by <@77> in **Offshoot**") {
		t.Fatal(s)
	}
	if cs := ModQueueButtons(m, "A", "B"); len(cs) != 1 || !buttonsDisabled(cs) {
		t.Fatal("decided: the same buttons, disabled")
	}
	v := &Match{ID: 10, A: "1", B: "2"}
	v.Report = Report{State: StateVoid, VoidedBy: "88"}
	if s := AlreadyDecidedText(v, "another server"); !strings.Contains(s, "<@88> in another server") || !strings.Contains(s, "doesn't count") {
		t.Fatal(s)
	}
	if s := AlreadyDecidedText(&Match{ID: 11, Report: Report{State: StateFinal, FinalBy: "players"}}, "x"); strings.Contains(s, "Already decided by") {
		t.Fatal("no mod decided it:", s)
	}
	if cs := ModQueueButtons(&Match{ID: 12, Report: Report{State: StateExpired}}, "A", "B"); len(cs) != 0 {
		t.Fatal("never disputed: no buttons")
	}
}

func buttonsDisabled(cs []discordgo.MessageComponent) bool {
	all := true
	for _, c := range cs {
		if row, ok := c.(discordgo.ActionsRow); ok {
			for _, x := range row.Components {
				if bt, ok := x.(discordgo.Button); ok && !bt.Disabled {
					all = false
				}
			}
		}
	}
	return all
}

// Batch 21: 24 h for everyone; Answer keeps a legacy long_window (48 h) instead of resetting it.
func TestBatch21Window(t *testing.T) {
	r := &Report{EndedAt: t0, State: StatePending}
	if r.Tick(t0.Add(ReportWindow-time.Minute)) || !r.Tick(t0.Add(ReportWindow)) || r.State != StateExpired {
		t.Fatal("new match: 24 h", r.State)
	}
	legacy := &Report{EndedAt: t0, State: StatePending, LongWindow: true}
	if !legacy.Answer(ClaimA, sc(1, 0, 0), t0.Add(30*time.Hour)) || !legacy.LongWindow || legacy.State != StateWaiting {
		t.Fatal("legacy: an answer at hour 30 is in time and keeps 48 h", legacy.State, legacy.LongWindow)
	}
	if legacy.Tick(t0.Add(77*time.Hour)) || !legacy.Tick(t0.Add(78*time.Hour)) || legacy.State != StateFinal {
		t.Fatal("legacy one-sided: 48 h after the first answer", legacy.State)
	}
}
