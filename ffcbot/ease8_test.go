package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Tournament cards, posts and texts after the ease-of-use pass (batch 198).

func TestNextRoundOnlyWhenRoundIsDone(t *testing.T) {
	now := time.Unix(2000000000, 0)
	sw := b59Tour(TStateRunning)
	sw.Format, sw.Round = FormatSwiss, 1
	ms := []*TMatch{{Key: 0, Bracket: BracketSwiss, Round: 1, A: "1", B: "2", State: TMDone, Winner: "1"}}
	d := TCardData{T: sw, Sets: ms, Mod: "9", Now: now}
	if _, comps := TCard(d, ""); !strings.Contains(fmt.Sprint(b59Rows(t, comps)), "Next round…=x59:nr:7:9") {
		t.Fatal("the round is done: Next round is the way on")
	}
	ms[0].State = TMPlayable
	if _, comps := TCard(d, ""); strings.Contains(fmt.Sprint(b59Rows(t, comps)), "Next round") {
		t.Fatal("Next round with an open set")
	}
}

// More than 25 players or sets: every one of them is on a page of the menu.
func TestLongMenusHavePages(t *testing.T) {
	name := func(id string) string { return "P" + id }
	menu := func(comps []discordgo.MessageComponent, id string) discordgo.SelectMenu {
		b59Rows(t, comps)
		for _, c := range comps {
			if m, ok := c.(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); ok && strings.HasPrefix(m.CustomID, id) {
				return m
			}
		}
		t.Fatal("no menu ", id)
		return discordgo.SelectMenu{}
	}
	all := func(what string, want int, page func(p int) discordgo.SelectMenu) {
		t.Helper()
		seen := map[string]bool{}
		for p := 0; ; {
			next := -1
			for _, o := range page(p).Options {
				if n, ok := pageOf(o.Value); !ok {
					seen[o.Value] = true
				} else if n > p {
					next = n
				}
			}
			if next < 0 {
				break
			}
			p = next
		}
		if len(seen) != want {
			t.Fatalf("%s: %d of %d", what, len(seen), want)
		}
	}
	for _, n := range []int{25, 26, 64} {
		var ps []TPlayer
		var ms []*TMatch
		for k := 0; k < n; k++ {
			ps = append(ps, TPlayer{ID: fmt.Sprint(k + 1), Seed: k + 1})
			ms = append(ms, &TMatch{Key: k, Bracket: BracketRoundRobin, Round: 1, A: "a", B: "b", State: TMPlayable},
				&TMatch{Key: n + k, Bracket: BracketRoundRobin, Round: 1, A: "a", B: "b", State: TMDone, Winner: "a", DecidedBy: "play"})
		}
		all("remove", n, func(p int) discordgo.SelectMenu {
			_, comps := PlayersCard(b59Tour(TStateCheckIn), ps, name, "9", "", p)
			return menu(comps, "x59:pd:")
		})
		all("check in", n, func(p int) discordgo.SelectMenu {
			_, comps := PlayersCard(b59Tour(TStateCheckIn), ps, name, "9", "", 0, p)
			return menu(comps, "x59:pc:")
		})
		all("remove after the start", n, func(p int) discordgo.SelectMenu {
			_, comps := PlayersCard(b59Tour(TStateRunning), ps, name, "9", "", p)
			return menu(comps, "x59:fp:")
		})
		for _, state := range []string{TStateSignup, TStateRunning} {
			all("seeds", n, func(p int) discordgo.SelectMenu {
				_, comps := SeedsCard(b59Tour(state), ps, name, "9", "", "", p)
				return menu(comps, "x59:sm:")
			})
			all("places", n-1, func(p int) discordgo.SelectMenu {
				_, comps := SeedsCard(b59Tour(state), ps, name, "9", "3", "", p)
				return menu(comps, "x59:sq:")
			})
		}
		for _, id := range []string{"x59:sp:", "x59:sd:"} {
			all("sets "+id, n, func(p int) discordgo.SelectMenu {
				_, comps := TCard(TCardData{T: b59Tour(TStateRunning), Players: ps, Sets: ms, Mod: "9", Now: time.Now(), Name: name, Page: p, OpenPage: p}, "")
				return menu(comps, id)
			})
		}
	}
}

func TestWithUndoKeepsRowsShort(t *testing.T) {
	btn := func(n int) discordgo.MessageComponent {
		return discordgo.ActionsRow{Components: make([]discordgo.MessageComponent, n)}
	}
	for _, c := range []struct {
		rows []int
		id   int64
		want string
	}{{[]int{1}, 5, "[2]"}, {[]int{1}, 0, "[1]"}, {[]int{1, 3}, 5, "[1 3 1]"}, {[]int{1, 1, 1, 1, 3}, 5, "[1 1 1 1 3]"}, {[]int{1, 1, 1, 1, 2}, 5, "[1 1 1 1 3]"}} {
		var in []discordgo.MessageComponent
		for _, n := range c.rows {
			in = append(in, btn(n))
		}
		var got []int
		for _, r := range withUndo(in, c.id) {
			got = append(got, len(r.(discordgo.ActionsRow).Components))
		}
		if fmt.Sprint(got) != c.want {
			t.Error(c, got)
		}
	}
}

func TestPairingPostEase(t *testing.T) {
	tr := &Tournament{ID: 7, Name: "Cup", Format: FormatDoubleElim, BestOf: 3, State: TStateRunning, NoShowMinutes: 15, TierLimit: "B"}
	m := &TMatch{Key: 2, Bracket: BracketWinners, Round: 1, A: "1", B: "2", State: TMPlayable, PlayableAt: t0, ReadyA: true}
	limit := "best of 3 · " + tierLimitText("B")
	if txt := PairingText(tr, m, nil); !strings.Contains(txt, "Select **Ready**, then battle.") || !strings.Contains(txt, limit) || len(PairingButtons(tr, m)) != 1 {
		t.Fatal(txt)
	}
	m.ReadyB = true
	if txt := PairingText(tr, m, nil); !strings.Contains(txt, "Battle now.") || strings.Contains(txt, "Select **Ready**") || len(PairingButtons(tr, m)) != 0 {
		t.Fatal(txt)
	}
	if txt := NextSetText(tr, m, "1", "Tyra", ""); !strings.Contains(txt, limit) {
		t.Fatal(txt)
	}
	tr.TierLimit = ""
	if txt := PairingText(tr, m, nil) + NextSetText(tr, m, "1", "Tyra", ""); strings.Contains(txt, "tier limit") {
		t.Fatal(txt)
	}
	if s := SetDoneLineIn(tr, m, "c"); !strings.Contains(s, "**My next set** in <#c>") {
		t.Fatal(s)
	}
	tr.State = TStateFinished // the post has no My next set any more
	if s := SetDoneLineIn(tr, m, "c"); strings.Contains(s, "My next set") {
		t.Fatal(s)
	}
}

func TestStartTimeSaysWhoStarts(t *testing.T) {
	c := DefaultConf("Cup")
	if l1, l2 := ConfLines(c); !strings.HasSuffix(l1, "no sign-up deadline (you start it)") || strings.Contains(l2, "tarts") {
		t.Fatal(l1, l2)
	}
	c.StartsAt = time.Unix(2000000000, 0)
	if l1, l2 := ConfLines(c); !strings.HasSuffix(l1, "no sign-up deadline") || !strings.HasPrefix(l2, "Starts <t:2000000000:f> (you start it)") {
		t.Fatal(l1, l2)
	}
}
