package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 51 (bot audit 2026-12-17, medium findings): the tests that need no database. The database ones are in
// batch51_db_test.go.

// T2: a double elimination with more than 16 players keeps every set of the round being played in the bracket post
// (was: the winners rounds were cut first), stays under Discord's 2000 characters, and the code block stays closed.
func TestBatch51BracketKeepsActiveRound(t *testing.T) {
	for _, n := range []int{24, 32, 64, 128} {
		tr := &Tournament{ID: 51, Name: "Big Cup", Format: FormatDoubleElim, BestOf: 3, Rated: true, State: TStateRunning}
		seeds := players(n)
		ms := NewDoubleElim(n, false)
		names := map[string]string{}
		for _, s := range seeds {
			names[s] = "Player_With_A_Long_Name_" + s
		}
		ResolveDoubleElim(ms, seeds, nil)
		playable := 0
		for _, m := range ms {
			if m.State == TMPlayable {
				playable++
			}
		}
		if playable == 0 {
			t.Fatal(n, "no playable set")
		}
		// Batch 59 (U21): the bracket post is plain lines; the same rules hold for it (below) and for the grid.
		plain := withProgress(TournamentText(tr, ms, nil, names), ProgressLine(tr, ms))
		if len([]rune(plain)) > 2000 || strings.Contains(plain, "```") || !strings.Contains(plain, "**Winners round 1**") {
			t.Fatal(n, len(plain), plain)
		}
		shownPlain := 0
		for _, m := range ms {
			if m.State == TMPlayable && strings.Contains(plain, fmt.Sprintf("`%d` ", m.Key+1)) {
				shownPlain++
			}
		}
		if (n <= 32 && shownPlain != playable) || (n > 32 && (shownPlain == 0 || !strings.Contains(plain, "more"))) {
			t.Fatalf("%d players: %d of %d playable sets in the plain lines:\n%s", n, shownPlain, playable, plain)
		}
		txt := withProgress(TournamentGrid(tr, ms, nil, names, 1890-len(tournamentHead(tr))), ProgressLine(tr, ms))
		if len([]rune(txt)) > 2000 || strings.Count(txt, "```") != 2 || !strings.HasSuffix(txt, "```") {
			t.Fatal(n, len(txt), txt)
		}
		if !strings.Contains(txt, "Winners R1") {
			t.Fatal(n, "the round being played is cut:", txt)
		}
		shown := 0
		for _, m := range ms {
			if m.State == TMPlayable && strings.Contains(txt, fmt.Sprintf("\n%-3d ", m.Key+1)) {
				shown++
			}
		}
		if n <= 64 && shown != playable {
			t.Fatalf("%d players: %d of %d playable sets shown:\n%s", n, shown, playable, txt)
		}
		if n > 64 && (shown == 0 || !strings.Contains(txt, "more")) { // too many for one post: the first ones and "… N more"
			t.Fatalf("%d players: %d shown:\n%s", n, shown, txt)
		}
	}
	// The finished bracket still keeps the grand final (the oldest rounds go first).
	tr := &Tournament{ID: 52, Name: "Done Cup", Format: FormatDoubleElim, BestOf: 3, State: TStateFinished}
	seeds := players(32)
	ms := NewDoubleElim(32, false)
	playDE(t, ms, seeds, nil, func(m *TMatch) string { return m.A })
	if txt := TournamentGrid(tr, ms, nil, nil, 1890-len(tournamentHead(tr))); !strings.Contains(txt, "Grand final") || !strings.Contains(txt, "(earlier rounds cut)") {
		t.Fatal(txt)
	}
	if txt := TournamentText(tr, ms, nil, nil); !strings.Contains(txt, "**Grand final**") || !strings.Contains(txt, "(earlier rounds cut)") || len(txt) > 2000 {
		t.Fatal(txt) // batch 59 (U21): the plain lines too
	}
}

// T2: fitBlocks cuts finished rounds (oldest first) and waiting rounds (furthest first) before the active one, and
// withProgress leaves the progress line out rather than cutting the closing fence.
func TestBatch51FitBlocks(t *testing.T) {
	line := strings.Repeat("x", 40)
	mk := func(label string, n int, active, done bool) textBlock {
		ls := []string{label}
		for k := 0; k < n; k++ {
			ls = append(ls, line)
		}
		return textBlock{lines: ls, active: active, done: done}
	}
	bs := []textBlock{mk("D1", 5, false, true), mk("D2", 5, false, true), mk("A", 5, true, false), mk("W1", 5, false, false), mk("W2", 5, false, false)}
	got := fitBlocks(bs, 2*(6*41)+40)
	if !strings.Contains(got, "A\n") || strings.Contains(got, "D1") || strings.Contains(got, "W2") || !strings.Contains(got, "W1") || !strings.Contains(got, "(other rounds cut)") {
		t.Fatal(got)
	}
	if got := fitBlocks(bs, 10000); strings.Contains(got, "cut") || strings.Count(got, "\n\n") != 4 {
		t.Fatal(got)
	}
	got = fitBlocks([]textBlock{mk("A", 40, true, false)}, 500)
	if len(got) > 500 || !strings.HasPrefix(got, "A\n") || !strings.Contains(got, "more") {
		t.Fatal(len(got), got)
	}
	text := "head\n```\n" + strings.Repeat("y", 1960) + "\n```"
	if out := withProgress(text, strings.Repeat("p", 50)); !strings.HasSuffix(out, "```") || strings.Contains(out, "ppp") {
		t.Fatal(out[len(out)-20:])
	}
	if out := withProgress("head\n```\nx\n```", "p"); out != "head\np\n```\nx\n```" {
		t.Fatal(out)
	}
}

// M6: fix-score can settle an expired session only within VoidWindow (7 days) of its expiry, like a void.
func TestBatch51SetScoreExpiredWindow(t *testing.T) {
	r := Report{EndedAt: t0, State: StatePending}
	r.Tick(t0.Add(25 * time.Hour))
	if r.State != StateExpired {
		t.Fatal(r.State)
	}
	recent := r
	if !recent.SetScore(sc(2, 1, 0), "mod", r.FinalAt.Add(6*24*time.Hour)) || recent.State != StateFinal {
		t.Fatal("a recent expired session can't be set", recent.State)
	}
	old := r
	if old.SetScore(sc(2, 1, 0), "mod", r.FinalAt.Add(VoidWindow+time.Hour)) || old.State != StateExpired {
		t.Fatal("an expired session older than 7 days was set")
	}
	noAt := Report{EndedAt: t0, State: StateExpired} // FinalAt not stored: from the expiry time
	if noAt.SetScore(sc(1, 0, 0), "mod", t0.Add(30*24*time.Hour)) {
		t.Fatal("old expired session without FinalAt was set")
	}
	if !strings.Contains(SetScoreRefusedText, "dropped over 7 days ago") {
		t.Fatal(SetScoreRefusedText)
	}
}

// interactionType: the type of an interaction callback body.
func interactionType(t *testing.T, body string) (discordgo.InteractionResponseType, discordgo.MessageFlags) {
	t.Helper()
	var r struct {
		Type discordgo.InteractionResponseType `json:"type"`
		Data struct {
			Flags discordgo.MessageFlags `json:"flags"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	return r.Type, r.Data.Flags
}

// R2: /error and /help error defer publicly first, then answer by editing it.
func TestBatch51ErrorDefersFirst(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	for _, in := range []*discordgo.InteractionCreate{
		slash(testMain, member("1"), "error", strOpt("code", "60000")),
		slash(testMain, member("2"), "help", strOpt("error", "60000")),
	} {
		b.cool.Reset()
		b.onInteraction(b.s, in)
		calls := fd.take()
		if len(calls) != 2 || !strings.HasPrefix(calls[0].Path, "/api/v9/interactions/") || calls[1].Method != "PATCH" {
			t.Fatal(sentText(calls))
		}
		if typ, flags := interactionType(t, calls[0].Body); typ != discordgo.InteractionResponseDeferredChannelMessageWithSource ||
			flags&discordgo.MessageFlagsEphemeral == 0 {
			t.Fatal(calls[0].Body)
		}
		if !strings.Contains(calls[1].Body, "Error 60000") {
			t.Fatal(calls[1].Body)
		}
	}
}

// M2: /mod rating subcommands defer privately before anything else (the mod-log posts and re-renders come after).
func TestBatch51ModRatingDefersFirst(t *testing.T) {
	b, fd, _ := restoreTestBot(t) // no store: the command answers "Couldn't save that."
	for _, sub := range []string{ratingAllowSub, ratingSameSub} {
		b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "mod",
			groupOpt("rating", subOpt(sub, userOpt("a", "111"), userOpt("b", "222")))))
		calls := fd.take()
		if len(calls) != 2 || !strings.HasPrefix(calls[0].Path, "/api/v9/interactions/") || calls[1].Method != "PATCH" {
			t.Fatal(sub, sentText(calls))
		}
		if typ, flags := interactionType(t, calls[0].Body); typ != discordgo.InteractionResponseDeferredChannelMessageWithSource ||
			flags&discordgo.MessageFlagsEphemeral == 0 {
			t.Fatal(sub, calls[0].Body)
		}
		if !strings.Contains(calls[1].Body, "Couldn't save that. Try again.") {
			t.Fatal(sub, calls[1].Body)
		}
	}
	// The quick refusals still answer at once.
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "mod",
		groupOpt("rating", subOpt(ratingAllowSub, userOpt("a", testMod), userOpt("b", "222")))))
	if calls := fd.take(); len(calls) != 1 || !strings.Contains(calls[0].Body, "That's your own pair") {
		t.Fatal(sentText(calls))
	}
}
