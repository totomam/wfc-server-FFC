package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The first steps name connecting, linking and battling in that order, and say what Casual means.
func TestFirstStepsConnectFirst(t *testing.T) {
	b := &Bot{}
	b.cfgp.Store(&Config{Batch125: Batch125{RatingModes: true}})
	for name, s := range map[string]string{"panel": b.modesText(PanelMessage("").Embeds[0].Description), "index": b.modesText(HelpIndex(false))} {
		at := -1
		for _, w := range []string{"1. Connect", "2. ", "Battle a linked player", "**Casual**", "**Ranked**"} {
			k := strings.Index(s, w)
			if k <= at {
				t.Errorf("%s: %q is missing or too early:\n%s", name, w, s)
			}
			at = k
		}
	}
	if s := HelpTopic(nil, HelpLevels); !strings.Contains(s, "(1–6)") {
		t.Error(s)
	}
}

// /help Rating shows the configured limits.
func TestRatingHelpUsesTheConfig(t *testing.T) {
	b := &Bot{}
	b.cfgp.Store(&Config{Batch42: Batch42{EstablishedOpponents: 2, PairWeeklyRated: 9, EstablishedMinMinutes: 7}})
	if s := b.helpText(nil, HelpRating); !strings.Contains(s, "vs **2** different players") || !strings.Contains(s, "**9** a week") || !strings.Contains(s, "(7+ min)") {
		t.Error(s)
	}
}

// Picking a system on the private help card keeps the menu to the other topics; from a public post there is only the system menu.
func TestSystemStepsKeepTheHelpMenu(t *testing.T) {
	b, fd, _ := b17Bot(t)
	for _, private := range []bool{true, false} {
		b.onInteraction(b.s, selectMenu(testMain, member("1"), dnsSelectID, private, "ds"))
		out := sentText(fd.take())
		if !strings.Contains(out, "DS / DS Lite") || strings.Contains(out, helpSelectID) != private {
			t.Error(private, out)
		}
	}
}

// The transfer prompt has a way out.
func TestTransferCanBeLeft(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	press := func(user, id string) string {
		b.onInteraction(b.s, button(testMain, member(user, testModRole), id))
		return sentText(fd.take())
	}
	if out := press("9", transferPrefix+transferNo+":222:9"); !strings.Contains(out, "Nothing was moved.") {
		t.Error(out)
	}
	if out := press("8", transferPrefix+transferNo+":222:9"); !strings.Contains(out, "isn't yours") {
		t.Error(out)
	}
}

// Deleting your data takes the Battle pings role as well.
func TestForgetTakesThePingRolePostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	if err := s.SetMeta(ctx, "lfb_role:"+testMain, "777"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "DELETE FROM meta WHERE key = $1", "lfb_role:"+testMain)
	})
	fd.take()
	b.removeMemberRoles(ctx, "111")
	if n := len(callsTo(fd.take(), "DELETE", "/guilds/"+testMain+"/members/111/roles/777")); n != 1 {
		t.Fatal(n)
	}
}

// Names match without their hyphens and spaces, after the exact ones.
func TestVivoMatchesLoosely(t *testing.T) {
	cs := VivoMatches([]string{"T-Rex", "Trexo"}, nil, nil, "trex")
	if len(cs) != 2 || cs[0].Value != "Trexo" || cs[1].Value != "T-Rex" {
		t.Fatal(cs)
	}
	if cs := VivoMatches([]string{"T-Rex", "Spino"}, nil, nil, "-"); len(cs) != 1 {
		t.Fatal(cs)
	}
}

// The card explains its tier and the later skills, and names no tier when the list couldn't be read.
func TestVivoCardExplains(t *testing.T) {
	d, v, _ := VivoByName("Krypto")
	st := VivoState{Page: "stats", Row: v.Row, Rank: 20, Fossil: d.DefaultFossil}
	text := func(tier *VivoTier) string { return VivoStatsEmbed(d, v, st, tier, nil).Description }
	for tier, want := range map[string]string{"D*": "\n-# D\\*: rated without its Infection skill.", "Nigo": "\n-# Nigo: a tier of its own", "A": "\n-# Tiers go from S+"} {
		if s := text(&VivoTier{Tier: tier}); !strings.Contains(s, want) {
			t.Error(s)
		}
	}
	if s := text(&VivoTier{}); strings.Contains(strings.ToLower(s), "tier") {
		t.Error(s)
	}
	if s := text(nil); !strings.HasPrefix(s, "Not on the tier list · ") {
		t.Error(s)
	}
	last := d.Skills[len(d.Skills)-1].LearnRank
	for rank, want := range map[int]bool{1: true, last: false} {
		if e := VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: v.Row, Rank: rank, Fossil: d.DefaultFossil}); strings.HasPrefix(e.Description, "-# More skills at rank ") != want {
			t.Error(rank, e.Description)
		}
	}
}

// A match older than a mod may enter is refused before the card asks who won.
func TestOldMatchIsRefusedFirst(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	b.now = func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) }
	b.onInteraction(b.s, slash(testMain, member("9", testModRole), "match", &discordgo.ApplicationCommandInteractionDataOption{Name: "enter",
		Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandInteractionDataOption{userOpt("a", "111"), userOpt("b", "222"),
			strOpt("time", "2026-12-20 18:00")}}))
	if out := sentText(fd.take()); !strings.Contains(out, "more than 7 days ago") {
		t.Fatal(out)
	}
}
