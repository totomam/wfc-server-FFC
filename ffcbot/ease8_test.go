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

func TestPlayersCardOver25(t *testing.T) {
	name := func(id string) string { return id }
	kind := func(n int) (discordgo.SelectMenu, discordgo.SelectMenu) {
		var ps []TPlayer
		for k := 0; k < n; k++ {
			ps = append(ps, TPlayer{ID: fmt.Sprint(k + 1)})
		}
		_, comps := PlayersCard(b59Tour(TStateCheckIn), ps, name, "9", "")
		b59Rows(t, comps)
		return comps[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu), comps[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	}
	if rm, in := kind(25); rm.MenuType != discordgo.StringSelectMenu || len(rm.Options) != 25 || len(in.Options) != 25 {
		t.Fatal(rm, in)
	}
	if rm, in := kind(26); rm.MenuType != discordgo.UserSelectMenu || in.MenuType != discordgo.UserSelectMenu || rm.CustomID != "x59:pd:7:9" || len(rm.Options) != 0 {
		t.Fatal(rm, in)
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
