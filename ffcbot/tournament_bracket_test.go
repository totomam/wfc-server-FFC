package main

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

func embedSize(e *discordgo.MessageEmbed) int {
	n := utf8.RuneCountInString(e.Title) + utf8.RuneCountInString(e.Description)
	for _, f := range e.Fields {
		n += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
	}
	if e.Footer != nil {
		n += utf8.RuneCountInString(e.Footer.Text)
	}
	return n
}

func checkEmbedLimits(t *testing.T, e *discordgo.MessageEmbed) {
	t.Helper()
	if len(e.Fields) > 25 || embedSize(e) > 6000 || utf8.RuneCountInString(e.Description) > 4096 {
		t.Fatalf("embed over Discord's limits: %d fields, %d characters", len(e.Fields), embedSize(e))
	}
	for _, f := range e.Fields {
		if f.Name == "" || f.Value == "" || utf8.RuneCountInString(f.Value) > 1024 || utf8.RuneCountInString(f.Name) > 256 {
			t.Fatalf("bad field %q (%d)", f.Name, utf8.RuneCountInString(f.Value))
		}
	}
}

// The /tournament bracket embed: one field per round, the winner bold, byes, forfeits and no-shows marked, names
// escaped, standings for Swiss and round robin, and always within Discord's embed limits (64 players, long names).
func TestTournamentEmbed(t *testing.T) {
	names := map[string]string{"p01": "Ann_*", "p02": "Bob", "p03": "Cy", "p04": "Di", "p05": "Eve"}
	tr := &Tournament{Name: "Cup", Format: FormatDoubleElim, BestOf: 3, State: TStateRunning}
	ms := NewDoubleElim(5, false)
	ResolveDoubleElim(ms, players(5), nil)
	SetResult(ms[1], 2, 1, "play") // p04 vs p05
	ResolveDoubleElim(ms, players(5), nil)
	e := TournamentEmbed(tr, ms, nil, names, nil)
	checkEmbedLimits(t, e)
	all := e.Description
	for _, f := range e.Fields {
		all += "\n[" + f.Name + "]\n" + f.Value
	}
	for _, want := range []string{"Double elimination · best of 3 · running", "[Winners R1]", "**Ann\\_\\*** · no opponent, goes on", "**Di** 2–1 Eve",
		"[Losers R2]", "[Grand final]", " vs ?"} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, "<@") {
		t.Fatal("mentions in the embed", all)
	}
	// Big field, long names, everything played: still within the limits, oldest rounds cut with a footer.
	long := map[string]string{}
	for _, id := range players(64) {
		long[id] = strings.Repeat("Ω", 40) + id
	}
	ms = NewDoubleElim(64, true)
	rnd := rand.New(rand.NewSource(4))
	playDE(t, ms, players(64), nil, func(m *TMatch) string {
		if rnd.Intn(2) == 0 {
			return m.A
		}
		return m.B
	})
	tr.State, tr.Champion = TStateFinished, DoubleElimChampion(ms)
	e = TournamentEmbed(tr, ms, nil, long, nil)
	checkEmbedLimits(t, e)
	if e.Footer == nil || !strings.Contains(e.Description, "Champion") {
		t.Fatal("cut rounds must be noted", e.Footer)
	}
	if last := e.Fields[len(e.Fields)-1]; last.Name != RoundLabel(ms[len(ms)-1]) && last.Name != "Grand final" {
		t.Fatal("the newest rounds stay", last.Name)
	}
	// Round robin: open rounds and the standings field; sign-ups list the players.
	ids := players(5)
	rr := NewRoundRobin(ids)
	tr = &Tournament{Name: "League", Format: FormatRoundRobin, BestOf: 1, State: TStateRunning, Round: 1}
	var open []*TMatch
	for _, m := range rr {
		if m.Round == 1 && m.B != ByeID {
			open = append(open, m)
		}
	}
	SetResult(open[0], 1, 0, "play")
	open[1].State, open[1].Winner, open[1].Loser, open[1].Forfeit, open[1].DecidedBy = TMDone, open[1].A, open[1].B, true, DecidedNoShow
	e = TournamentEmbed(tr, rr, RoundRobinStandings(ids, nil, rr), names, nil)
	checkEmbedLimits(t, e)
	if len(e.Fields) != 2 || e.Fields[0].Name != "Round 1" || e.Fields[1].Name != "Standings" ||
		!strings.Contains(e.Fields[1].Value, "1 pts · battles +1") || !strings.Contains(e.Fields[0].Value, "(no-show)") {
		for _, f := range e.Fields {
			t.Log(f.Name, f.Value)
		}
		t.Fatal("round robin embed")
	}
	tr.State = TStateSignup
	e = TournamentEmbed(tr, nil, nil, names, ids)
	if !strings.Contains(e.Description, "Signed up (5): Ann") || len(e.Fields) != 0 {
		t.Fatal(e.Description)
	}
	// A Swiss field of 40 over many rounds.
	var ps []TPlayer
	for i, id := range players(40) {
		ps = append(ps, TPlayer{ID: id, Seed: i + 1})
	}
	var sw []*TMatch
	for r := 1; r <= 12; r++ {
		sw = SwissRoundMatches(sw, ps, r)
		playRound(sw, r, rnd)
	}
	tr = &Tournament{Name: strings.Repeat("x", 60), Format: FormatSwiss, BestOf: 5, State: TStateRunning, Round: 12}
	e = TournamentEmbed(tr, sw, standingsOf(ps, sw), long, nil)
	checkEmbedLimits(t, e)
	if e.Fields[len(e.Fields)-1].Name != "Standings" || !strings.Contains(e.Fields[len(e.Fields)-1].Value, "battles won") {
		t.Fatal(fmt.Sprint(e.Fields[len(e.Fields)-1]))
	}
}
