package main

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSignupsClosedIsSaid(t *testing.T) {
	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	tr := &Tournament{ID: 7, Name: "Cup", Format: FormatDoubleElim, BestOf: 3, State: TStateSignup, SignupDeadline: now}
	for _, c := range []struct {
		at    time.Time
		state string
		want  bool
	}{{now.Add(-time.Minute), TStateSignup, false}, {now.Add(time.Minute), TStateSignup, true}, {now.Add(time.Minute), TStateRunning, false},
		{now.Add(-time.Minute), TStateSignup, false}} { // a later deadline opens them again
		tr.State = c.state
		tr.noteSignups(c.at)
		head, line, event := tournamentHead(tr), ProgressLine(tr, nil), EventDescription(tr, nil, "5")
		if strings.Contains(head, "sign-ups closed") != c.want || strings.Contains(line, "Sign-ups closed") != c.want ||
			strings.Contains(event, "Sign up:") == (c.want || c.state != TStateSignup) {
			t.Errorf("%s %s:\n%s\n%s\n%s", c.at.Format("15:04"), c.state, head, line, event)
		}
		if c.state == TStateSignup {
			card, _ := TCard(TCardData{T: tr, Now: c.at, Mod: "9"}, "")
			if strings.Contains(card, "sign-ups closed") != c.want || strings.Contains(card, "sign-ups open") == c.want {
				t.Errorf("card: %s", card)
			}
		}
	}
	tr.SignupDeadline = time.Time{}
	if tr.noteSignups(now); tr.SignupsOver {
		t.Error("closed without a deadline")
	}
}

func TestHighlightsFrom(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
	week := now.AddDate(0, 0, -7)
	at := func(d time.Duration) string { return strconv.FormatInt(week.Add(d).Unix(), 10) }
	for name, c := range map[string]struct {
		last string
		want time.Time
	}{
		"no last post": {"", week}, "unreadable": {"x", week}, "on time": {at(0), week}, "late by 5 hours": {at(5 * time.Hour), week.Add(5 * time.Hour)},
		"this one is late": {at(-26 * time.Hour), week.Add(-26 * time.Hour)}, "a week was skipped": {at(-7 * 24 * time.Hour), week}, "today": {at(6 * 24 * time.Hour), week},
	} {
		if got := highlightsFrom(c.last, week, now); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestNewButtonsAreCounted(t *testing.T) {
	for id, want := range map[string]string{"x17:mq:12:a:1": "x17:mq", "x57:mt": "x57:mt", "x58:w:3": "x58:w", "x59:ns:4": "x59:ns", "x60:ca:9": "x60:ca", "x61:a": "other", "9:mt": "other"} {
		if got := CustomIDKind(id); got != want {
			t.Errorf("%q: %q, want %q", id, got, want)
		}
	}
}

// A mod corrects an old match: it does not count in this week's highlights. A match of the last days that is settled now does.
func TestCorrectedOldMatchIsNotThisWeekPostgres(t *testing.T) {
	_, _, _, s := bot17b(t)
	ctx := context.Background()
	post := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	from := post.AddDate(0, 0, -7)
	finalMatch(t, s, 1, "111", "222", 2, 1, post.AddDate(0, -2, 0))
	finalMatch(t, s, 2, "111", "222", 2, 1, from.Add(-47*time.Hour)) // both reports as late as they can be
	if _, err := s.pool.Exec(ctx, `UPDATE matches SET final_at = $1`, post.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	ms, err := s.FinalizedBetween(ctx, from, post)
	if err != nil || len(ms) != 1 || ms[0].ID != 2 {
		t.Fatalf("%d matches, %v", len(ms), err)
	}
}

// Two first presses at once make one role; a role left by a player's own choice is removed when the modes go off early.
func TestOneRankedRolePostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	modesOn(b, true)
	for _, k := range []string{rankedRoleKey + testMain, rankedRoleKey + testOff, casualRoleKey + testMain, casualRoleKey + testOff, modesShownKey} {
		if err := s.SetMeta(ctx, k, ""); err != nil {
			t.Fatal(err)
		}
	}
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, `[{"id":"77","name":"Ranked"}]`)
	rd.set("POST /api/v9/guilds/"+testMain+"/roles", 200, `{"id":"77","name":"Ranked"}`)
	rd.take()
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id, err := b.modeRole(ctx, testMain, true, true); err != nil || id != "77" {
				t.Errorf("role %q, %v", id, err)
			}
		}()
	}
	wg.Wait()
	count := func(prefix string) (n int) {
		for _, r := range rd.take() {
			if strings.HasPrefix(r.Method+" "+r.Path, prefix) {
				n++
			}
		}
		return n
	}
	if n := count("POST /api/v9/guilds/" + testMain + "/roles"); n != 1 {
		t.Fatalf("%d roles made", n)
	}
	modesOn(b, false)
	b.modesTick()
	if n := count("DELETE /api/v9/guilds/" + testMain + "/roles/77"); n != 1 {
		t.Fatalf("role removed %d times", n)
	}
	if id, err := s.Meta(ctx, rankedRoleKey+testMain); err != nil || id != "" {
		t.Fatalf("still remembered: %q %v", id, err)
	}
	b.modesTick()
	if n := count("DELETE"); n != 0 {
		t.Fatal("cleaned up twice")
	}
}
