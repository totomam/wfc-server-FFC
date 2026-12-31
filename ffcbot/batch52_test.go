package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Batch 52: the low bugs of the 2026-12-17 bot audit (pure functions and the fake Discord of restore_test.go).

// statusDiscord answers member lookups with status (and records every call); everything else 200.
type statusDiscord struct {
	mu     sync.Mutex
	status int
	calls  []discordCall
}

func (d *statusDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	d.mu.Lock()
	d.calls = append(d.calls, discordCall{r.Method, r.URL.Path, string(body)})
	st := d.status
	d.mu.Unlock()
	if r.Method == "GET" && (strings.Contains(r.URL.Path, "/members/") || strings.HasPrefix(r.URL.Path, "/api/v9/users/")) {
		msg := `{"message":"Server Error","code":0}`
		if st == 404 {
			msg = `{"message":"Unknown Member","code":10007}`
		}
		return &http.Response{StatusCode: st, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(msg)), Request: r}, nil
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"id":"1","channel_id":"c"}`)), Request: r}, nil
}

func (d *statusDiscord) count(sub string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, c := range d.calls {
		if strings.Contains(c.Path, sub) {
			n++
		}
	}
	return n
}

func statusBot(t *testing.T, status int) (*Bot, *statusDiscord) {
	t.Helper()
	b, _, _ := restoreTestBot(t)
	d := &statusDiscord{status: status}
	b.s.Client = &http.Client{Transport: d}
	b.s.MaxRestRetries = 0
	return b, d
}

// M12 / UX-5: a failed member lookup (5xx) is not cached as "not a member"; Discord's 404 is.
func TestBatch52IsMemberCachesOnlyNotFound(t *testing.T) {
	b, d := statusBot(t, 500)
	if b.isMember(testMain, "111") || b.isMember(testMain, "111") {
		t.Fatal("member on a 500")
	}
	if n := d.count("/members/111"); n != 2 {
		t.Fatalf("a 500 was cached: %d lookups", n)
	}
	d.status = 404
	b.isMember(testMain, "222")
	b.isMember(testMain, "222")
	if n := d.count("/members/222"); n != 1 {
		t.Fatalf("a 404 wasn't cached: %d lookups", n)
	}
}

// B15: a name from a failed lookup is kept for nameRetry only.
func TestBatch52DisplayNameRetriesSoon(t *testing.T) {
	b, d := statusBot(t, 500)
	now := time.Now()
	b.now = func() time.Time { return now }
	b.displayName(testMain, "111")
	b.now = func() time.Time { return now.Add(nameRetry + time.Second) }
	b.displayName(testMain, "111")
	if n := d.count("/members/111"); n != 2 {
		t.Fatalf("a failed lookup was cached for long: %d lookups", n)
	}
	d.status = 404
	b.displayName(testMain, "222")
	b.now = func() time.Time { return now.Add(2*nameRetry + 2*time.Second) }
	b.displayName(testMain, "222")
	if n := d.count("/members/222"); n != 1 {
		t.Fatalf("a 404 wasn't cached for nameTTL: %d lookups", n)
	}
}

// B16: an autocomplete answer with no matches sends "choices": [].
func TestBatch52EmptyAutocompleteSendsChoices(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	b.respondChoices(autocomplete(testMain, member("1"), "vivo"), nil)
	calls := fd.take()
	if len(calls) != 1 || !strings.Contains(calls[0].Body, `"choices":[]`) || !strings.Contains(calls[0].Body, `"type":8`) {
		t.Fatal(sentText(calls))
	}
}

// B13: an interaction from a server that isn't approved gets an answer; B14: a panic is answered.
func TestBatch52UnknownServerAndPanicAnswered(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	b.onInteraction(b.s, slash("elsewhere", member("1"), "profile"))
	if out := sentText(fd.take()); !strings.Contains(out, "isn't set up in this server") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.answerAfterPanic(button(testMain, member("1"), "rep:1:score"))
	if out := sentText(fd.take()); !strings.Contains(out, "Something went wrong. Try again.") {
		t.Fatal(out)
	}
}

// B13 / M14: forged or stale ids get a private answer instead of none.
func TestBatch52StaleIDsAnswered(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	for _, id := range []string{"rep:12:nonsense", "mod:12:x", "hist:", "hist:1:x", "rrv:x", "x17:cf:junk", "ux:q:x:won", "ccx:bad",
		"rematch:x", "xfer:1"} {
		b.onInteraction(b.s, button(testMain, member(testMod, testModRole), id))
		calls := fd.take()
		if out := sentText(calls); len(calls) == 0 || !strings.Contains(out, `"flags":64`) {
			t.Errorf("%s: %s", id, out)
		}
	}
}

func TestBatch52MatchReadText(t *testing.T) {
	if matchReadText(pgx.ErrNoRows) != "That match can't be found." {
		t.Fatal("not found")
	}
	if matchReadText(errors.New("timeout")) != BusyText {
		t.Fatal("busy")
	}
}

// UX-6: buttons only for shown lines, and every section keeps buttons when one section is busy.
func TestBatch52DashboardButtonsShared(t *testing.T) {
	now := time.Now()
	d := DashData{Now: now, Names: map[string]string{"1": "Nate", "2": "Tyra"}}
	for k := 0; k < 40; k++ {
		d.Disputes = append(d.Disputes, &Match{ID: int64(100 + k), A: "1", B: "2", Report: Report{State: StateDisputed, DisputedAt: now}})
	}
	tr := &Tournament{ID: 4, Name: "Cup"}
	var sets []*TMatch
	for k := 0; k < 12; k++ {
		sets = append(sets, &TMatch{Key: k, State: TMPlayable, Flagged: true, A: "1", B: "2"})
	}
	d.Sets = DashSets(tr, sets)
	for k := 0; k < 12; k++ {
		d.Reviews = append(d.Reviews, RestoreReview{ID: int64(k + 1), CreatedAt: now})
	}
	n, dd, dt, dr := 0, 0, 0, 0
	for _, r := range DashboardButtons(d) {
		for _, c := range r.(discordgo.ActionsRow).Components {
			n++
			id := c.(discordgo.Button).CustomID
			switch {
			case strings.HasPrefix(id, b17Prefix+"dd:"):
				dd++
			case strings.HasPrefix(id, b17Prefix+"dt:"):
				dt++
			case strings.HasPrefix(id, b17Prefix+"dr:"):
				dr++
			}
		}
	}
	if n != dashButtons || dd != 7 || dt != 6 || dr != 6 { // batch 57: 20 places (the 5th row is the Mod tools menu)
		t.Fatalf("%d buttons: %d disputes, %d sets, %d reviews", n, dd, dt, dr)
	}
}

// M17: the usage lines stay and the cut says how many reviews are left out.
func TestBatch52RestoreListCut(t *testing.T) {
	var many []RestoreReview
	for k := 0; k < restoreReviewsShown; k++ {
		many = append(many, RestoreReview{Ref: fmt.Sprintf("R-%d", k+1), InGameName: strings.Repeat("N", 40), FriendCode: "1234-5678-9012",
			Candidates: []RestoreCandidate{{ThrowawayProfileID: 1}, {ThrowawayProfileID: 2}, {ThrowawayProfileID: 3}}})
	}
	s := RestoreReviewsText(many)
	if utf8.RuneCountInString(s) > 1900 || !strings.Contains(s, "• Give the code back:") || !strings.Contains(s, "more (decide the newest first)") ||
		!strings.Contains(s, "**R-1**") || strings.Contains(s, "**R-25**") {
		t.Fatal(utf8.RuneCountInString(s), s)
	}
	if s := RestoreReviewsText(many[:1]); strings.Contains(s, "more (") || !strings.Contains(s, "**R-1**") {
		t.Fatal(s)
	}
}

// R9: the next reset follows the configured hour and zone, across a DST change.
func TestBatch52NextReset(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	for _, c := range []struct {
		now  time.Time
		hour int
		want time.Time
	}{
		{time.Date(2026, 12, 17, 5, 0, 0, 0, ny), 6, time.Date(2026, 12, 17, 6, 0, 0, 0, ny)},
		{time.Date(2026, 12, 17, 6, 0, 0, 0, ny), 6, time.Date(2026, 12, 18, 6, 0, 0, 0, ny)},
		{time.Date(2026, 3, 7, 23, 0, 0, 0, ny), 4, time.Date(2026, 3, 8, 4, 0, 0, 0, ny)}, // the DST night
	} {
		if got := NextReset(c.now, "America/New_York", c.hour); !got.Equal(c.want) {
			t.Errorf("%v %d: %v, want %v", c.now, c.hour, got, c.want)
		}
	}
	reset := time.Date(2026, 12, 18, 6, 0, 0, 0, ny)
	if s := CapsLeftTextReset(DayCount{Total: PlayerDailyRated}, nil, reset); !strings.Contains(s, fmt.Sprintf("resets <t:%d:t>, <t:%d:R>", reset.Unix(), reset.Unix())) {
		t.Fatal(s)
	}
	if s := CapsLeftText(DayCount{Total: PlayerDailyRated}, nil); !strings.Contains(s, "(new day at <t:") || strings.Contains(s, "Eastern") { // batch 55 (U22)
		t.Fatal(s)
	}
}

// UX-10, T10: which Discord errors mean "gone" or "refused for good".
func TestBatch52DiscordErrorKinds(t *testing.T) {
	rest := func(status, code int) error {
		return &discordgo.RESTError{Response: &http.Response{StatusCode: status}, Message: &discordgo.APIErrorMessage{Code: code}}
	}
	if !goneChannel(rest(404, discordgo.ErrCodeUnknownChannel)) || goneChannel(rest(404, discordgo.ErrCodeUnknownMessage)) || goneChannel(errors.New("x")) {
		t.Fatal("goneChannel")
	}
	if !permanentRefusal(rest(403, 50001)) || !permanentRefusal(rest(400, 50035)) || !permanentRefusal(rest(0, discordgo.ErrCodeMissingPermissions)) ||
		permanentRefusal(rest(502, 0)) || permanentRefusal(errors.New("timeout")) {
		t.Fatal("permanentRefusal")
	}
}

// UX-11: a reused #mod must deny View Channel to @everyone.
func TestBatch52HiddenFromEveryone(t *testing.T) {
	open := &discordgo.Channel{}
	shut := &discordgo.Channel{PermissionOverwrites: []*discordgo.PermissionOverwrite{
		{ID: "g", Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionViewChannel}}}
	other := &discordgo.Channel{PermissionOverwrites: []*discordgo.PermissionOverwrite{
		{ID: "someone", Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionViewChannel}}}
	if hiddenFromEveryone(open, "g") || !hiddenFromEveryone(shut, "g") || hiddenFromEveryone(other, "g") {
		t.Fatal("hiddenFromEveryone")
	}
}

// R6: the board's owner comes from Discord's data on the message, not from the custom_id.
func TestBatch52MessageOwner(t *testing.T) {
	i := button(testMain, member("2"), "ux:lb")
	if messageOwner(i, "2") != "2" {
		t.Fatal("no message: the id's owner")
	}
	i.Message = &discordgo.Message{InteractionMetadata: &discordgo.MessageInteractionMetadata{User: &discordgo.User{ID: "1"}}}
	if messageOwner(i, "2") != "1" {
		t.Fatal("metadata")
	}
	i.Message = &discordgo.Message{}
	if messageOwner(i, "2") != "" {
		t.Fatal("a bot post has no owner")
	}
}

// T7: a forfeited round-robin set counts 0–0 for game difference.
func TestBatch52RoundRobinForfeitGameDiff(t *testing.T) {
	ms := []*TMatch{{Bracket: BracketRoundRobin, Round: 1, A: "a", B: "b", State: TMDone, Winner: "b", Loser: "a", AWins: 2, Forfeit: true, DecidedBy: "forfeit"}}
	for _, s := range RoundRobinStandings([]string{"a", "b"}, nil, ms) {
		if s.GameDiff != 0 {
			t.Fatalf("%s: %d", s.ID, s.GameDiff)
		}
	}
}

// T5: the bracket post names the check-in state.
func TestBatch52BracketCheckInState(t *testing.T) {
	if s := TournamentText(&Tournament{Name: "Cup", State: TStateCheckIn, Format: FormatSwiss}, nil, nil, nil); !strings.Contains(s, "check-in") {
		t.Fatal(s)
	}
}

// Void-pair names the matches it skipped.
func TestBatch52SkippedLine(t *testing.T) {
	if skippedLine(nil) != "" || !strings.Contains(skippedLine([]string{"`#1`", "`#2`"}), "`#1` `#2`") {
		t.Fatal(skippedLine([]string{"`#1`"}))
	}
}

// R10: only routed prefixes are counted by name.
func TestBatch52UsageKindKnownOnly(t *testing.T) {
	for id, want := range map[string]string{"junk:abc:def": "other", "zz": "other", "ux:lb": "ux:lb", "trn:5:1": "trn", "tl:x": "tl:x"} {
		if got := CustomIDKind(id); got != want {
			t.Errorf("%q: %q, want %q", id, got, want)
		}
	}
}
