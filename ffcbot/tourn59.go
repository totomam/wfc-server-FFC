package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Batch 59 (owner-approved "Do now" items of the 2026-12-17 audit: U11, U13, M43, M44, M40, M41, M46, U21, P34, P2):
// tournaments, step by step.
//
//   - U11: `/mod tournament create name:` alone (or Mod tools → Tournament → New tournament) opens a short private
//     create card: Format, Best of and Sign-ups close menus, [Create], [Name and times…] (a form: name, sign-ups
//     close, start) and [More options…] (a form: hours per set, check-in, Ready time, Swiss rounds). The typed options keep working: with format and best_of given it is created at once, as before.
//   - M40: [Edit] on the tournament card reopens the same card; the players stay. Batch 198: after the start too (not the
//     format and the sign-up times). Saved with Undo.
//   - M41 + M46: [Players] on the tournament card: add a player (member pick: a linked game, not banned), take one
//     off, and during check-in check one in by hand. Batch 198: after the start too, and [Seeds…]. Each with Undo.
//   - U13 + M43 + M44: the set card (Mod tools → Tournament → a set, or the Mod dashboard's Decide set): one button per
//     score the set can end on ([Nate 2–0] [Nate 2–1] / [Tyra 2–0] [Tyra 2–1]), asks first, then the bracket moves on;
//     [+24 hours] (with Undo); [Send a reminder] (asks first, then a reminder in the set's thread that pings only the two
//     players); [Remove a player…] (the batch 55 forfeit confirm).
//   - The running card: the open sets, "Change a result…" (batch 198: every decided set, also in a finished tournament),
//     [Next round…] (Swiss and round robin; asks first) and [Cancel tournament…]; before the start: [Start…], [Edit], [Players], [Cancel tournament…].
//   - P34: [My next set] on the bracket post and `/tournament next-set`: who, friend code, deadline, a link to the set
//     post. Private.
//   - P2: one opt-in "Tournament news" role per server: [Tournament news] on the bracket post and in My settings
//     turns it on or off for the player (privately); when sign-ups open, the bot pings only that role. Never DMs.
//
// Every mod component carries the mod who opened it (re-checked: "That button isn't yours.") and is for this
// server's tournament mods (CanRunTournament, on every press). Since batch 198 that includes
// the tournaments and sets they play in: the mod log names them. Tournaments stay not rated
// (owner 2026-12-09).
//
//	x59:c:<mod>                     the tournament card       x59:new:<mod> → the name form x59:nm:<mod>
//	x59:df|db|dd:<draft>:<mod>      the create / edit card's Format, Best of, Sign-ups close menus
//	x59:dt|dm:<draft>:<mod>         its forms (x59:dtm, x59:dmm)   x59:dc:<draft>:<mod>  Create / Save changes
//	x59:ed|pl|pa|pd|pc|st|cx|nr|sp|fp:<tournament>:<mod>   Edit, Players, add, remove, check in, Start…,
//	                                Cancel…, Next round…, a set picked, a player to remove (running)
//	x59:ny:<tournament>:<round>:<mod>                      Yes, next round
//	x59:sx|sn|sny|sf:<tournament>:<set>:<mod>              +24 hours, Send a reminder, its Yes, Remove a player…
//	x59:sr|sy:<tournament>:<set>:<a wins>:<b wins>:<mod>   a score picked, Yes
//	x59:sz:<tournament>:<set>:<a wins>:<b wins>:<hash>:<mod>  Yes, with the other changes the prompt listed (planHash)
//	x59:sg:<tournament>:<set>:<hash>:<mod>  Play it again… (hash 1: asks), Yes
//	x59:pb:<tournament>:<player>:<hash>:<mod>              Yes, add or put back after the start
//	x59:sm|so|sq|sw:<tournament>:…:<mod>                   Seeds: a player picked, by rating (0) or random (1), the place, Yes swap
//	x59:ct|sd|sl:<tournament>:<mod>  this tournament's card, a decided set picked, Seeds…     x59:ot:<mod>  another tournament
//	x59:kt:<tournament>:<mod>       Not now / Don't change it / Keep it (x59:k:<mod>: older prompts)
//	x59:ns:<tournament>             My next set (players)    x59:tn, x59:tnon|tnoff:<player>  Tournament news

const b59Prefix = "x59:"

// NewsRoleName: the opt-in ping role (P2).
const NewsRoleName = "Tournament news"

// draftTTL: how long a create / edit card can be used (kept in memory only).
const draftTTL = 30 * time.Minute

// nudgeGap: one nudge per set in this time.
const nudgeGap = 30 * time.Minute

// moreTime: what [+24 hours] adds.
const moreTime = 24 * time.Hour

// Batch 59 mod action kinds (undoable).
const (
	ActTEdit     = "t_edit"      // a tournament's settings edited before the start (M40)
	ActTAdd      = "t_add"       // a player added by a mod (M41)
	ActTRemove   = "t_remove"    // a player taken off before the start (M41)
	ActTCheckIn  = "t_checkin"   // a player checked in by a mod (M46)
	ActTMoreTime = "t_more_time" // a set given 24 more hours (M43)
)

// schema59: M43's hours added to a set. Additive and idempotent.
const schema59 = `
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS more_time int NOT NULL DEFAULT 0;
`

// StaleDraftText: a create / edit card that is too old (or from before a restart).
const StaleDraftText = "This card is out of date. Open it again (Mod tools → **Tournament**, or `/mod tournament create`)."

// ---------------------------------------------------------------- snapshots (Undo)

// TConfSnap: a tournament's editable settings (M40).
type TConfSnap struct {
	TID         int64     `json:"tid"`
	Name        string    `json:"name"`
	Format      string    `json:"format"`
	BestOf      int       `json:"best_of"`
	Deadline    time.Time `json:"deadline"`
	StartsAt    time.Time `json:"starts_at"`
	RoundHours  int       `json:"round_hours"`
	CheckIn     int       `json:"check_in"`
	NoShow      int       `json:"noshow"`
	SwissRounds int       `json:"swiss_rounds"`
	Reset       bool      `json:"reset"` // always true since batch 198
	Seeding     string    `json:"seeding"`
	TierLimit   string    `json:"tier_limit,omitempty"`
}

// TPlayerSnap: one player of a tournament, in it or not (M41, M46).
type TPlayerSnap struct {
	TID    int64   `json:"tid"`
	Player TPlayer `json:"player"`
	In     bool    `json:"in"`
}

// TSetSnap: a set's time (M43).
type TSetSnap struct {
	TID                                int64     `json:"tid"`
	Key                                int       `json:"key"`
	Deadline                           time.Time `json:"deadline"`
	Flagged, NoShowFlagged, TieFlagged bool
	RemindHalf, RemindHour             bool
	MoreTime                           int `json:"more_time"`
}

// sameTime: two stored times are the same (the database keeps microseconds).
func sameTime(a, b time.Time) bool {
	if a.IsZero() || b.IsZero() {
		return a.IsZero() == b.IsZero()
	}
	d := a.Sub(b)
	return d < time.Second && d > -time.Second
}

// SameConf: two settings are the same.
func SameConf(a, b TConfSnap) bool {
	return a.Name == b.Name && a.Format == b.Format && a.BestOf == b.BestOf && sameTime(a.Deadline, b.Deadline) &&
		sameTime(a.StartsAt, b.StartsAt) && a.RoundHours == b.RoundHours && a.CheckIn == b.CheckIn && a.NoShow == b.NoShow &&
		a.SwissRounds == b.SwissRounds && a.Seeding == b.Seeding && a.TierLimit == b.TierLimit
}

func confOf(t *Tournament, startsAt time.Time) TConfSnap {
	return TConfSnap{TID: t.ID, Name: t.Name, Format: t.Format, BestOf: t.BestOf, Deadline: t.SignupDeadline, StartsAt: startsAt,
		RoundHours: t.RoundHours, CheckIn: t.CheckInMinutes, NoShow: t.NoShowMinutes, SwissRounds: t.SwissRounds, Reset: t.BracketReset,
		Seeding: t.Seeding, TierLimit: t.TierLimit}
}

func (c TConfSnap) apply(t *Tournament) {
	if t.State == TStateCheckIn && !t.CheckInEnds.IsZero() { // batch 100: a check-in that is running ends earlier or later too
		t.CheckInEnds = t.CheckInEnds.Add(time.Duration(c.CheckIn-t.CheckInMinutes) * time.Minute)
	}
	t.Name, t.Format, t.BestOf, t.SignupDeadline = c.Name, c.Format, c.BestOf, c.Deadline
	t.RoundHours, t.CheckInMinutes, t.NoShowMinutes, t.SwissRounds = c.RoundHours, c.CheckIn, c.NoShow, c.SwissRounds
	t.BracketReset, t.Seeding, t.TierLimit = c.Reset, c.Seeding, c.TierLimit
}

func setSnapOf(tid int64, m *TMatch) *TSetSnap {
	return &TSetSnap{TID: tid, Key: m.Key, Deadline: m.Deadline, Flagged: m.Flagged, NoShowFlagged: m.NoShowFlagged, TieFlagged: m.TieFlagged,
		RemindHalf: m.RemindHalf, RemindHour: m.RemindHour, MoreTime: m.MoreTime}
}

// ---------------------------------------------------------------- the store

// UpdateTournamentSettings writes t's editable settings.
func (s *Store) UpdateTournamentSettings(ctx context.Context, t *Tournament) error {
	_, err := s.pool.Exec(ctx, `UPDATE tournaments SET name = $2, format = $3, best_of = $4, bracket_reset = $5, seeding = $6,
		signup_deadline = $7, round_hours = $8, swiss_rounds = $9, check_in_minutes = $10, noshow_minutes = $11, checkin_ends = $12, tier_limit = $13
		WHERE id = $1`, t.ID, t.Name, t.Format, t.BestOf, t.BracketReset, t.Seeding,
		nullTime(t.SignupDeadline), t.RoundHours, t.SwissRounds, t.CheckInMinutes, t.NoShowMinutes, nullTime(t.CheckInEnds), t.TierLimit)
	return err
}

// AddPlayerChecked: AddPlayer with the checked-in flag (a mod's add during check-in, an undo). ok=false: already in.
func (s *Store) AddPlayerChecked(ctx context.Context, tid int64, id string, rating float64, checkedIn bool) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO tournament_players (tournament_id, discord_id, rating, checked_in) VALUES ($1, $2, $3, $4)
		ON CONFLICT DO NOTHING`, tid, id, rating, checkedIn)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SetCheckedIn sets one player's check-in (ok=false: not in the tournament).
func (s *Store) SetCheckedIn(ctx context.Context, tid int64, id string, in bool) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE tournament_players SET checked_in = $3 WHERE tournament_id = $1 AND discord_id = $2`, tid, id, in)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ---------------------------------------------------------------- the create / edit card (U11, M40)

// tDraft: a create or edit card's values (TID 0 = a new tournament).
type tDraft struct {
	Mod, Guild string
	TID        int64
	Conf       TConfSnap
	Players    int    // edit: signed up
	Started    bool   // edit after the start: not the format, the sign-up times and the check-in
	Agreed     string // edit after the start: the other changes the card has shown (planHash)
	Made       time.Time
}

// b59State: the waiting create / edit cards and the last nudge of each set (memory only).
type b59State struct {
	mu     sync.Mutex
	seq    int64
	drafts map[int64]*tDraft
	nudged map[string]time.Time
}

func (s *b59State) add(d tDraft, now time.Time) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.drafts == nil {
		s.drafts = map[int64]*tDraft{}
	}
	for k, e := range s.drafts {
		if now.Sub(e.Made) > draftTTL {
			delete(s.drafts, k)
		}
	}
	s.seq++
	d.Made = now
	s.drafts[s.seq] = &d
	return s.seq
}

// get: a copy of draft key of mod (ok=false: unknown, someone else's or too old).
func (s *b59State) get(key int64, mod string, now time.Time) (tDraft, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.drafts[key]
	if d == nil || d.Mod != mod || now.Sub(d.Made) > draftTTL {
		return tDraft{}, false
	}
	return *d, true
}

func (s *b59State) put(key int64, d tDraft) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.drafts != nil && s.drafts[key] != nil {
		d.Made = s.drafts[key].Made
		s.drafts[key] = &d
	}
}

func (s *b59State) drop(key int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, key)
}

// nudge: claims a nudge of set k (ok=false: one was sent within nudgeGap; at = when).
func (s *b59State) nudge(k string, now time.Time) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nudged == nil {
		s.nudged = map[string]time.Time{}
	}
	if at, ok := s.nudged[k]; ok && now.Sub(at) < nudgeGap {
		return at, false
	}
	s.nudged[k] = now
	return now, true
}

// DefaultConf: the create card's defaults: double elimination, best of 3, no sign-up deadline (the mod starts it), no
// time limit, no check-in, Ready time off, seeded by rating, the grand final played twice when needed (WORDING_UX U11).
func DefaultConf(name string) TConfSnap {
	return TConfSnap{Name: name, Format: FormatDoubleElim, BestOf: 3, Seeding: "elo", Reset: true}
}

func minutesText(n int, none string) string {
	if n <= 0 {
		return none
	}
	return plural(n, "minute", "minutes")
}

// ConfLines: a tournament's settings in two lines (the create card, the tournament card).
func ConfLines(c TConfSnap) (string, string) {
	l1 := fmt.Sprintf("%s · best of %d · ", FormatLabel(c.Format), c.BestOf)
	if c.Deadline.IsZero() {
		l1 += "no sign-up deadline"
		if c.StartsAt.IsZero() {
			l1 += " (you start it)"
		}
	} else {
		l1 += "sign-ups close " + ts(c.Deadline, "f")
	}
	var parts []string
	if !c.StartsAt.IsZero() {
		parts = append(parts, "starts "+ts(c.StartsAt, "f")+" (you start it)")
	}
	if c.RoundHours > 0 {
		parts = append(parts, fmt.Sprintf("sets: %s each", plural(c.RoundHours, "hour", "hours")))
	} else {
		parts = append(parts, "sets: no time limit")
	}
	parts = append(parts, "check-in: "+minutesText(c.CheckIn, "none"), "Ready time: "+minutesText(c.NoShow, "off"))
	if c.TierLimit != "" {
		parts = append(parts, tierLimitText(c.TierLimit))
	}
	l2 := strings.Join(parts, " · ")
	return l1, strings.ToUpper(l2[:1]) + l2[1:]
}

// confExtra: the third line: seeding, the grand final rule or Swiss rounds, not rated.
func confExtra(c TConfSnap) string {
	parts := []string{"Seeded by rating (ties: drawn)"}
	switch c.Seeding {
	case "random":
		parts[0] = "Random seeds"
	case "manual":
		parts[0] = "Seeds set by the mods"
	}
	switch c.Format {
	case FormatDoubleElim:
		parts = append(parts, "the final is played again if the player who lost a set before wins it")
	case FormatSwiss:
		if c.SwissRounds > 0 {
			parts = append(parts, plural(c.SwissRounds, "Swiss round", "Swiss rounds"))
		} else {
			parts = append(parts, "Swiss rounds: chosen by the number of players")
		}
	}
	return "-# " + strings.Join(append(parts, "not rated"), " · ") + "."
}

func draftID(kind string, key int64, mod string) string {
	return fmt.Sprintf("%s%s:%d:%s", b59Prefix, kind, key, mod)
}

// DraftCard: the create (TID 0) or edit card (U11, M40), at most 5 lines; note is an extra last line ("" = none).
func DraftCard(d tDraft, key int64, now time.Time, loc *time.Location, note string) (string, []discordgo.MessageComponent) {
	c := d.Conf
	head := "**New tournament: " + escapeName(c.Name) + "**"
	yes := "Create"
	if d.TID != 0 {
		head = "**Edit tournament: " + escapeName(c.Name) + "** (" + plural(d.Players, "player stays", "players stay") + " signed up)"
		if d.Started {
			head = "**Edit tournament: " + escapeName(c.Name) + "** (it has started: the format stays)"
		}
		yes = "Save changes"
	}
	l1, l2 := ConfLines(c)
	lines := []string{head, l1, l2, confExtra(c)}
	if note != "" {
		lines = append(lines, note)
	}
	var fo []discordgo.SelectMenuOption
	for _, f := range []struct{ v, desc string }{{FormatDoubleElim, "Lose 2 sets and you're out"},
		{FormatSwiss, "A few rounds against players with similar results, nobody is out"}, {FormatRoundRobin, "Everybody plays everybody once"}} {
		fo = append(fo, discordgo.SelectMenuOption{Label: FormatLabel(f.v), Value: f.v, Description: f.desc, Default: f.v == c.Format})
	}
	var bo []discordgo.SelectMenuOption
	for _, n := range []int{1, 3, 5} {
		bo = append(bo, discordgo.SelectMenuOption{Label: fmt.Sprintf("Best of %d", n), Value: strconv.Itoa(n), Default: n == c.BestOf,
			Description: "First to " + plural(Need(n), "battle win", "battle wins") + " takes a set"})
	}
	do := []discordgo.SelectMenuOption{{Label: "No deadline (you start it)", Value: "none", Default: c.Deadline.IsZero()}}
	for _, p := range WhenPresets(now, loc) {
		do = append(do, discordgo.SelectMenuOption{Label: "Sign-ups close " + strings.TrimSuffix(p.Label, " ET"),
			Description: whenShort(p.At, loc), Value: "p:" + strconv.FormatInt(p.At.Unix(), 10), Default: sameTime(p.At, c.Deadline)})
	}
	do = append(do, discordgo.SelectMenuOption{Label: "Type a time…", Value: "type", Description: "Name and times form"})
	if !c.Deadline.IsZero() {
		known := false
		for _, o := range do {
			known = known || o.Default
		}
		if !known {
			do = append(do[:1], append([]discordgo.SelectMenuOption{{Label: "Sign-ups close " + whenShort(c.Deadline, loc),
				Value: "p:" + strconv.FormatInt(c.Deadline.Unix(), 10), Default: true}}, do[1:]...)...)
		}
	}
	sel := func(kind, ph string, opts []discordgo.SelectMenuOption) discordgo.MessageComponent {
		return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
			CustomID: draftID(kind, key, d.Mod), Placeholder: ph, Options: opts}}}
	}
	comps := []discordgo.MessageComponent{
		sel("df", "Format", fo), sel("db", "Best of", bo), sel("dd", "Sign-ups close…", do), sel("dl", "Tier limit", tierLimitOptions(c.TierLimit)),
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: yes, Style: discordgo.SuccessButton, CustomID: draftID("dc", key, d.Mod)},
			discordgo.Button{Label: "Name and times…", Style: discordgo.SecondaryButton, CustomID: draftID("dt", key, d.Mod)},
			discordgo.Button{Label: "More options…", Style: discordgo.SecondaryButton, CustomID: draftID("dm", key, d.Mod)},
		}},
	}
	if d.Started {
		row := comps[4].(discordgo.ActionsRow)
		bt := row.Components[1].(discordgo.Button)
		bt.Label = "Name…"
		row.Components[1] = bt
		comps = []discordgo.MessageComponent{comps[1], comps[3], row}
	}
	return strings.Join(lines, "\n"), comps
}

func textField(id, lbl, value, placeholder string, required bool, max int) discordgo.MessageComponent {
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{CustomID: id, Label: truncRunes(lbl, 45),
		Style: discordgo.TextInputShort, Required: required, MaxLength: max, Value: value, Placeholder: truncRunes(placeholder, 100)}}}
}

// TimesForm: the "Name and times" form of draft key.
func TimesForm(d tDraft, key int64, loc *time.Location) *discordgo.InteractionResponseData {
	at := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return whenValue(t, loc)
	}
	if d.Started {
		return &discordgo.InteractionResponseData{CustomID: draftID("dtm", key, d.Mod), Title: "Name",
			Components: []discordgo.MessageComponent{textField("n", "Name", d.Conf.Name, "Winter Cup", true, 60)}}
	}
	return &discordgo.InteractionResponseData{CustomID: draftID("dtm", key, d.Mod), Title: "Name and times",
		Components: []discordgo.MessageComponent{
			textField("n", "Name", d.Conf.Name, "Winter Cup", true, 60),
			textField("c", "Sign-ups close (empty = no deadline)", at(d.Conf.Deadline), "saturday 8pm, or tomorrow 9pm (Eastern)", false, 40),
			textField("s", "Starts, for the Discord event (optional)", at(d.Conf.StartsAt), "empty = when sign-ups close", false, 40),
		}}
}

// MoreForm: the "More options" form of draft key.
func MoreForm(d tDraft, key int64) *discordgo.InteractionResponseData {
	c := d.Conf
	sw := ""
	if c.SwissRounds > 0 {
		sw = strconv.Itoa(c.SwissRounds)
	}
	form := &discordgo.InteractionResponseData{CustomID: draftID("dmm", key, d.Mod), Title: "More options",
		Components: []discordgo.MessageComponent{
			textField("h", "Hours to play each set (0 = no limit)", strconv.Itoa(c.RoundHours), "0 to 720", true, 3),
			textField("c", "Check-in before the start, min (0 = none)", strconv.Itoa(c.CheckIn), "0 to 1440: players select Check in", true, 4),
			textField("r", "Minutes to select Ready (0 = off)", strconv.Itoa(c.NoShow), "0 to 1440: a no-show loses to a ready opponent", true, 4),
			textField("w", "Swiss rounds (empty = by number of players)", sw, "1 to 15, Swiss only", false, 2),
		}}
	if d.Started { // no check-in any more
		form.Components = append(form.Components[:1:1], form.Components[2:]...)
	}
	return form
}

// ParseMoreForm: the More options form's values into c; msg != "" is what's wrong (c unchanged then).
func ParseMoreForm(c TConfSnap, h, ci, r, w string) (TConfSnap, string) {
	num := func(s string, lo, hi int, empty bool) (int, bool) {
		s = strings.TrimSpace(s)
		if s == "" && empty {
			return 0, true
		}
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= lo && n <= hi
	}
	out := c
	var ok bool
	if out.RoundHours, ok = num(h, 0, 720, true); !ok {
		return c, "Hours to play each set: a number from 0 to 720."
	}
	if out.CheckIn, ok = num(ci, 0, 1440, true); !ok {
		return c, "Check-in: a number of minutes from 0 to 1440."
	}
	if out.NoShow, ok = num(r, 0, 1440, true); !ok {
		return c, "Minutes to select Ready: a number from 0 to 1440."
	}
	if out.SwissRounds, ok = num(w, 1, 15, true); !ok {
		return c, "Swiss rounds: a number from 1 to 15, or empty."
	}
	return out, ""
}

// ParseTimesForm: the Name and times form's values into c; msg != "" is what's wrong (c unchanged then).
func ParseTimesForm(c TConfSnap, name, closeAt, starts string, now time.Time, loc *time.Location) (TConfSnap, string) {
	out := c
	out.Name = strings.TrimSpace(name)
	if out.Name == "" {
		return c, "The name can't be empty."
	}
	if len([]rune(out.Name)) > 60 {
		return c, "The name can be 60 characters at most."
	}
	read := func(raw string, cur time.Time, what string) (time.Time, string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return time.Time{}, ""
		}
		if !cur.IsZero() && raw == whenValue(cur, loc) {
			return cur, "" // unchanged (it may have passed: an edit keeps it)
		}
		at, ok := ParseWhen(raw, now, loc)
		if !ok || !at.After(now) {
			return cur, what + " must be a future time, e.g. `saturday 8pm` or `" + whenExample(now, loc) + "` (Eastern)."
		}
		return at, ""
	}
	var msg string
	if out.Deadline, msg = read(closeAt, c.Deadline, "Sign-ups close"); msg != "" {
		return c, msg
	}
	if out.StartsAt, msg = read(starts, c.StartsAt, "The start"); msg != "" {
		return c, msg
	}
	return out, ""
}

// createCardFromCommand: /mod tournament create name: without format or best_of: the create card with the typed
// options filled in (U11).
func (b *Bot) createCardFromCommand(i *discordgo.InteractionCreate, g *GuildConfig, t *Tournament, rawDeadline, rawStarts string) {
	b.deferPrivate(i)
	c := DefaultConf(t.Name)
	if t.Format != "" {
		c.Format = t.Format
	}
	if ValidBestOf(t.BestOf) {
		c.BestOf = t.BestOf
	}
	c.Seeding, c.RoundHours, c.SwissRounds, c.CheckIn, c.NoShow = t.Seeding, t.RoundHours, t.SwissRounds, t.CheckInMinutes, t.NoShowMinutes
	c.TierLimit = t.TierLimit
	note := ""
	for _, x := range []struct {
		raw string
		dst *time.Time
	}{{rawDeadline, &c.Deadline}, {rawStarts, &c.StartsAt}} {
		if x.raw == "" {
			continue
		}
		if at, ok := ParseWhen(x.raw, b.now(), b.zone()); ok && at.After(b.now()) {
			*x.dst = at
		} else {
			note = "-# A time you typed can't be read or has passed: set it with **Name and times…**."
		}
	}
	b.openDraft(i, g, tDraft{Mod: i.Member.User.ID, Guild: g.GuildID, Conf: c}, note)
}

// openDraft: a new draft shown as its card (deferred answer); refused when the server can't have one now.
func (b *Bot) openDraft(i *discordgo.InteractionCreate, g *GuildConfig, d tDraft, note string) {
	if d.TID == 0 && g.TournamentChannel == "" && g.BattleChannel == "" {
		b.editReplyComps(i, NoTournamentChannelText, setupRow(CreateChannelsLabel))
		return
	}
	if d.TID == 0 && b.store != nil {
		ctx, cancel := b.ctx()
		cur, err := b.store.ActiveTournament(ctx, g.GuildID)
		cancel()
		if err == nil && cur != nil {
			b.editReplyComps(i, "This server already has a tournament in sign-ups or running: **"+escapeName(cur.Name)+"**. Finish or cancel it first.",
				tcardRow(d.Mod))
			return
		}
	}
	key := b.b59.add(d, b.now())
	text, comps := DraftCard(d, key, b.now(), b.zone(), note)
	b.editReplyComps(i, text, comps)
}

func tcardRow(mod string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Tournament card", Style: discordgo.SecondaryButton, CustomID: b59Prefix + "c:" + mod}}}}
}

// tcardRowT is tcardRow for tournament tid (it may not be the server's current one).
func tcardRowT(tid int64, mod string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Tournament card", Style: discordgo.SecondaryButton, CustomID: tid59("ct", tid, mod)}}}}
}

// keepT: the custom id of a prompt's "no" button about tournament tid: "Nothing changed." with its card.
func keepT(tid int64, mod string) string { return tid59("kt", tid, mod) }

// withUndo: comps with [Undo] for mod action id as the last button, 3 in a row (phones) (id 0 = nothing to undo).
func withUndo(comps []discordgo.MessageComponent, id int64) []discordgo.MessageComponent {
	if id <= 0 || len(comps) == 0 {
		return comps
	}
	row, ok := comps[len(comps)-1].(discordgo.ActionsRow)
	if !ok || len(row.Components) >= 3 {
		if len(comps) == 5 {
			return comps // the mod log line has it
		}
		return append(comps[:len(comps):len(comps)], UndoRow(id)...)
	}
	row.Components = append(row.Components[:len(row.Components):len(row.Components)], undoButton("Undo", id))
	return append(comps[:len(comps)-1:len(comps)-1], row)
}

// draftPick: a Format / Best of / Sign-ups close pick, or a form sent: the card again (in place).
func (b *Bot) draftPick(i *discordgo.InteractionCreate, kind string, key int64, mod string) {
	d, ok := b.b59.get(key, mod, b.now())
	if !ok {
		b.replyEphemeral(i, StaleDraftText)
		return
	}
	note := ""
	switch kind {
	case "df":
		if v := pickedValue(i); v == FormatDoubleElim || v == FormatSwiss || v == FormatRoundRobin {
			d.Conf.Format = v
		}
	case "db":
		if n, err := strconv.Atoi(pickedValue(i)); err == nil && ValidBestOf(n) {
			d.Conf.BestOf = n
		}
	case "dl": // batch 177
		if t, ok := parseTierCode(pickedValue(i)); ok {
			d.Conf.TierLimit = t
		}
	case "dd":
		v := pickedValue(i)
		switch {
		case v == "type":
			if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal,
				Data: TimesForm(d, key, b.zone())}); err != nil {
				log.Printf("tournament times form: %v", err)
			}
			return
		case v == "none":
			d.Conf.Deadline = time.Time{}
		case strings.HasPrefix(v, "p:"):
			n, err := strconv.ParseInt(strings.TrimPrefix(v, "p:"), 10, 64)
			if at := time.Unix(n, 0); err == nil && at.After(b.now()) {
				d.Conf.Deadline = at
			} else if err == nil && sameTime(at, d.Conf.Deadline) {
				// the time it had (an edit of a deadline that passed): kept
			} else {
				note = "-# That time has passed. Pick another."
			}
		}
	case "dtm":
		if i.Type != discordgo.InteractionModalSubmit {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		f := i.ModalSubmitData()
		closeAt, starts := formValue(f, "c"), formValue(f, "s")
		if d.Started { // only the name is on that form
			closeAt, starts = "", ""
		}
		if c, msg := ParseTimesForm(d.Conf, formValue(f, "n"), closeAt, starts, b.now(), b.zone()); msg != "" {
			note = "-# " + msg
		} else {
			if d.Started {
				c.Deadline, c.StartsAt = d.Conf.Deadline, d.Conf.StartsAt
			}
			d.Conf = c
		}
	case "dmm":
		if i.Type != discordgo.InteractionModalSubmit {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		f := i.ModalSubmitData()
		if c, msg := ParseMoreForm(d.Conf, formValue(f, "h"), formValue(f, "c"), formValue(f, "r"), formValue(f, "w")); msg != "" {
			note = "-# " + msg
		} else {
			if d.Started {
				c.CheckIn = d.Conf.CheckIn
			}
			d.Conf = c
		}
	}
	b.b59.put(key, d)
	text, comps := DraftCard(d, key, b.now(), b.zone(), note)
	b.respondComps(i, text, comps)
}

// draftForm: [Name and times…] / [More options…]: the form (a form must be the first answer).
func (b *Bot) draftForm(i *discordgo.InteractionCreate, kind string, key int64, mod string) {
	d, ok := b.b59.get(key, mod, b.now())
	if !ok {
		b.replyEphemeral(i, StaleDraftText)
		return
	}
	form := MoreForm(d, key)
	if kind == "dt" {
		form = TimesForm(d, key, b.zone())
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal, Data: form}); err != nil {
		log.Printf("tournament form: %v", err)
	}
}

// draftDone: [Create] / [Save changes].
func (b *Bot) draftDone(i *discordgo.InteractionCreate, g *GuildConfig, key int64, mod string) {
	d, ok := b.b59.get(key, mod, b.now())
	if !ok {
		b.replyEphemeral(i, StaleDraftText)
		return
	}
	if b.store == nil {
		b.replyEphemeral(i, "Couldn't read the tournament. Try again.")
		return
	}
	b.deferPrivate(i)
	c := d.Conf
	if d.TID == 0 {
		for _, at := range []time.Time{c.Deadline, c.StartsAt} {
			if !at.IsZero() && !at.After(b.now()) {
				text, comps := DraftCard(d, key, b.now(), b.zone(), "-# A time on this card has passed. Pick another.")
				b.editReplyComps(i, text, comps)
				return
			}
		}
		t := &Tournament{GuildID: g.GuildID, CreatedBy: mod, Rated: false} // owner 2026-12-09: never rated
		c.apply(t)
		b.mu.Lock()
		ctx, cancel := b.ctx()
		text, comps := b.createTournament(ctx, g, mod, t, c.StartsAt)
		cancel()
		b.mu.Unlock()
		if t.ID != 0 {
			b.b59.drop(key)
		}
		b.editReplyComps(i, text, comps)
		return
	}
	text, undo, done := b.saveEdit(g, mod, &d)
	if !done {
		b.b59.put(key, d)
		text, comps := DraftCard(d, key, b.now(), b.zone(), "-# "+text)
		b.editReplyComps(i, text, comps)
		return
	}
	b.b59.drop(key)
	b.editReplyComps(i, text, withUndo(tcardRowT(d.TID, mod), undo))
}

// ConfChanges: what an edit changes, in plain words ("best of 3 → 5", "name").
func ConfChanges(a, c TConfSnap) []string {
	var out []string
	when := func(t time.Time, none string) string {
		if t.IsZero() {
			return none
		}
		return ts(t, "f")
	}
	if a.Name != c.Name {
		out = append(out, "name: "+escapeName(c.Name))
	}
	if a.Format != c.Format {
		out = append(out, FormatLabel(a.Format)+" → "+FormatLabel(c.Format))
	}
	if a.BestOf != c.BestOf {
		out = append(out, fmt.Sprintf("best of %d → %d", a.BestOf, c.BestOf))
	}
	if !sameTime(a.Deadline, c.Deadline) {
		out = append(out, "sign-ups close: "+when(c.Deadline, "no deadline"))
	}
	if !sameTime(a.StartsAt, c.StartsAt) {
		out = append(out, "starts: "+when(c.StartsAt, "when sign-ups close"))
	}
	if a.RoundHours != c.RoundHours {
		out = append(out, fmt.Sprintf("hours per set %d → %d", a.RoundHours, c.RoundHours))
	}
	if a.CheckIn != c.CheckIn {
		out = append(out, fmt.Sprintf("check-in %d → %d minutes", a.CheckIn, c.CheckIn))
	}
	if a.NoShow != c.NoShow {
		out = append(out, fmt.Sprintf("Ready time %d → %d minutes", a.NoShow, c.NoShow))
	}
	if a.SwissRounds != c.SwissRounds {
		out = append(out, fmt.Sprintf("Swiss rounds %d → %d", a.SwissRounds, c.SwissRounds))
	}
	if a.Seeding != c.Seeding {
		out = append(out, map[string]string{"random": "random seeds", "manual": "seeds set by the mods"}[c.Seeding])
		if out[len(out)-1] == "" {
			out[len(out)-1] = "seeded by rating"
		}
	}
	if a.TierLimit != c.TierLimit {
		out = append(out, tierLimitText(c.TierLimit))
	}
	return out
}

// saveEdit applies an edit card (M40): done=false keeps the card (text says why). undo: the mod action.
func (b *Bot) saveEdit(g *GuildConfig, mod string, d *tDraft) (text string, undo int64, done bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	t, err := b.store.Tournament(ctx, d.TID)
	if err != nil || t.GuildID != g.GuildID {
		return "That tournament can't be found.", 0, false
	}
	if t.State != TStateSignup && t.State != TStateCheckIn {
		if !d.Started && t.State != TStateCancelled { // the card is from before the start: shown again for what can change now
			d.Started, d.Conf = true, confOf(t, d.Conf.StartsAt)
			return "The tournament has started meanwhile, so the card has changed. Nothing is saved yet.", 0, false
		}
		return b.saveStartedEdit(ctx, g, mod, t, d)
	}
	e, err := b.store.TournamentEvent(ctx, t.ID)
	if err != nil {
		return "Couldn't read the tournament. Try again.", 0, false
	}
	before := confOf(t, e.StartsAt)
	after := d.Conf
	after.TID = t.ID
	changes := ConfChanges(before, after)
	if len(changes) == 0 {
		return "Nothing changed: the card is the same as the tournament.", 0, false
	}
	for _, at := range []struct{ was, now time.Time }{{before.Deadline, after.Deadline}, {before.StartsAt, after.StartsAt}} {
		if !sameTime(at.was, at.now) && !at.now.IsZero() && !at.now.After(b.now()) {
			return "A time on this card has passed. Pick another.", 0, false
		}
	}
	after.apply(t)
	if t.State == TStateCheckIn && before.CheckIn != after.CheckIn && t.CheckInEnds.Before(b.now().Add(5*time.Minute)) {
		return "Check-in is already open, and that length would end it right away. Pick a longer one.", 0, false
	}
	if err := b.store.UpdateTournamentSettings(ctx, t); err != nil {
		log.Printf("tournament %d edit: %v", t.ID, err)
		return "Couldn't save that. Try again.", 0, false
	}
	if !sameTime(before.StartsAt, after.StartsAt) {
		e.TID, e.StartsAt = t.ID, after.StartsAt
		if err := b.store.SaveTournamentEvent(ctx, e); err != nil {
			log.Printf("tournament %d edit event: %v", t.ID, err)
		}
	}
	b.refreshTournamentPosts(ctx, t)
	line := fmt.Sprintf("%s edited **%s** before the start: %s.", mention(mod), escapeName(t.Name), strings.Join(changes, ", "))
	undo = b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTEdit, Target: strconv.FormatInt(t.ID, 10),
		Before: &ActSnap{TConf: &before}, After: &ActSnap{TConf: &after}}, truncRunes(line, 1900))
	return truncRunes(fmt.Sprintf("Saved **%s**: %s.", escapeName(t.Name), strings.Join(changes, ", ")), 1900), undo, true
}

// saveStartedEdit: saveEdit for a tournament that has started (batch 198). When sets are opened again by it, the card says
// so once, and the next Save changes does it. Caller holds b.mu.
func (b *Bot) saveStartedEdit(ctx context.Context, g *GuildConfig, mod string, t *Tournament, d *tDraft) (text string, undo int64, done bool) {
	st, msg := b.startedT(ctx, g, t.ID)
	if msg != "" {
		return msg, 0, false
	}
	ss, err := b.store.TournamentSessions(ctx, t.ID)
	if err != nil {
		return "Couldn't read the matches. Try again.", 0, false
	}
	before := confOf(t, d.Conf.StartsAt)
	after, msg := PlanChange(st, b.now(), opConf(d.Conf, ss))
	if msg != "" {
		return msg, 0, false
	}
	conf := confOf(&after.T, d.Conf.StartsAt)
	changes := ConfChanges(before, conf)
	if len(changes) == 0 {
		if d.Conf.SwissRounds != before.SwissRounds && t.Format == FormatSwiss {
			return "Rounds that are posted stay, so there can't be fewer than that. Nothing changed.", 0, false
		}
		return "Nothing changed: the card is the same as the tournament.", 0, false
	}
	lines := PlanLines(st, after, -1, b.tName(g.GuildID))
	if h := planHash(lines); len(lines) > 0 && h != d.Agreed {
		d.Agreed = h
		return "This also changes: " + strings.Join(lines, " ") + " Select **Save changes** again to do it.", 0, false
	}
	if msg := b.applyChange(ctx, st, after); msg != "" {
		return msg, 0, false
	}
	undo = b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTEdit, Target: strconv.FormatInt(t.ID, 10),
		Before: &ActSnap{TConf: &before}, After: &ActSnap{TConf: &conf}},
		withLines(fmt.Sprintf("%s edited **%s**: %s.", mention(mod), escapeName(t.Name), strings.Join(changes, ", ")), lines))
	return truncRunes(fmt.Sprintf("Saved **%s**: %s.", escapeName(after.T.Name), strings.Join(changes, ", ")), 1900), undo, true
}

// refreshTournamentPosts: the bracket post and (during check-in) the check-in post show t as it is now.
func (b *Bot) refreshTournamentPosts(ctx context.Context, t *Tournament) {
	if t.State == TStateCheckIn && t.CheckInMsg != "" {
		if ps, err := b.store.Players(ctx, t.ID); err == nil {
			text, comps := CheckInText(t, ps), CheckInButtons(t)
			if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.CheckInMsg, Channel: t.CheckInChannel, Content: &text,
				Components: &comps, AllowedMentions: noMentions()}); err != nil {
				log.Printf("check-in edit %d: %v", t.ID, err)
			}
		}
	}
	b.renderTournament(ctx, t)
}

// ---------------------------------------------------------------- the tournament card

// TCardData: what the mods' tournament card shows.
type TCardData struct {
	T        *Tournament // nil = no tournament here
	Players  []TPlayer
	Sets     []*TMatch
	StartsAt time.Time
	Name     func(id string) string // plain display names
	Mod      string
	Now      time.Time
	Others   []*Tournament  // this server's other tournaments, newest first
	Page     int            // which decided sets "Change a result…" lists
	OpenPage int            // which open sets "Pick a set…" lists
	Zone     *time.Location // for the dates in Others
}

// menuPage: how many entries a menu lists at a time when they don't all fit (Discord: 25), with the ways to the other pages.
const menuPage = 23

// pagedOptions: opts, or one page of them (from 0) with next and prev ("page1") at the end when there are more than 25.
func pagedOptions(opts []discordgo.SelectMenuOption, page int, next, prev string) []discordgo.SelectMenuOption {
	if len(opts) <= 25 {
		return opts
	}
	from := page * menuPage
	if from < 0 || from >= len(opts) {
		page, from = 0, 0
	}
	to := min(from+menuPage, len(opts))
	out := append([]discordgo.SelectMenuOption(nil), opts[from:to]...)
	if to < len(opts) {
		out = append(out, discordgo.SelectMenuOption{Label: next, Value: fmt.Sprintf("page%d", page+1)})
	}
	if from > 0 {
		out = append(out, discordgo.SelectMenuOption{Label: prev, Value: fmt.Sprintf("page%d", page-1)})
	}
	return out
}

// pageOf: the page a menu pick asks for (ok=false: it's an entry).
func pageOf(v string) (int, bool) {
	s, ok := strings.CutPrefix(v, "page")
	n, err := strconv.Atoi(s)
	return n, ok && err == nil
}

// changeMenu: every decided set, the newest first, a page at a time.
func (d TCardData) changeMenu() []discordgo.MessageComponent {
	var opts []discordgo.SelectMenuOption
	for _, m := range pickableSets(d.Sets) {
		if m.State == TMDone {
			opts = append(opts, discordgo.SelectMenuOption{Label: label(fmt.Sprintf("Set %d: %s", m.Key+1, setResultText(m, d.name))),
				Value: strconv.Itoa(m.Key), Description: roundLabelLong(m)})
		}
	}
	if len(opts) == 0 {
		return nil
	}
	opts = pagedOptions(opts, d.Page, "Earlier sets…", "Later sets…")
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
		CustomID: tid59("sd", d.T.ID, d.Mod), Placeholder: "Change a result…", Options: opts}}}}
}

// otherMenu: the server's other tournaments.
func (d TCardData) otherMenu() []discordgo.MessageComponent {
	var opts []discordgo.SelectMenuOption
	loc := d.Zone
	if loc == nil {
		loc = time.UTC
	}
	for _, t := range d.Others {
		if len(opts) < 25 && (d.T == nil || t.ID != d.T.ID) {
			opts = append(opts, discordgo.SelectMenuOption{Label: label(TournamentChoiceName(t, loc)), Value: strconv.FormatInt(t.ID, 10)})
		}
	}
	if len(opts) == 0 {
		return nil
	}
	ph := "Another tournament…"
	if d.T == nil {
		ph = "Change an earlier tournament…"
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
		CustomID: b59Prefix + "ot:" + d.Mod, Placeholder: ph, Options: opts}}}}
}

func (d TCardData) name(id string) string {
	if d.Name == nil {
		return mention(id)
	}
	return d.Name(id)
}

func tid59(kind string, tid int64, mod string) string {
	return fmt.Sprintf("%s%s:%d:%s", b59Prefix, kind, tid, mod)
}

// setWhy: why a playable set waits on the mods ("" = it doesn't).
func setWhy(t *Tournament, m *TMatch) string {
	for _, ds := range DashSets(t, []*TMatch{m}) {
		return ds.Why
	}
	return ""
}

// startLabel: the card's button for the next step before the start.
func startLabel(t *Tournament) string {
	switch {
	case t.State == TStateCheckIn:
		return "Start now…"
	case t.CheckInMinutes > 0:
		return "Open check-in…"
	}
	return "Start…"
}

// TCard: the mods' tournament card, at most 5 lines; note is an extra last line.
func TCard(d TCardData, note string) (string, []discordgo.MessageComponent) {
	t := d.T
	if t == nil {
		lines := []string{"**Tournament**", "No tournament here right now."}
		if note != "" {
			lines = append(lines, note)
		}
		return strings.Join(lines, "\n"), append([]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "New tournament", Style: discordgo.SuccessButton, CustomID: b59Prefix + "new:" + d.Mod}}}}, d.otherMenu()...)
	}
	name := escapeName(t.Name)
	l1, l2 := ConfLines(confOf(t, d.StartsAt))
	var lines []string
	var comps []discordgo.MessageComponent
	cancelBtn := discordgo.Button{Label: "Cancel tournament…", Style: discordgo.DangerButton, CustomID: tid59("cx", t.ID, d.Mod)}
	editBtn := discordgo.Button{Label: "Edit", Style: discordgo.SecondaryButton, CustomID: tid59("ed", t.ID, d.Mod)}
	playersBtn := discordgo.Button{Label: fmt.Sprintf("Players (%d)", len(d.Players)), Style: discordgo.SecondaryButton, CustomID: tid59("pl", t.ID, d.Mod)}
	switch t.State {
	case TStateSignup, TStateCheckIn:
		open := "sign-ups open"
		if t.noteSignups(d.Now); t.SignupsOver {
			open = "sign-ups closed"
		}
		head := fmt.Sprintf("**%s** · %s · %s", name, open, plural(len(d.Players), "player", "players"))
		if t.State == TStateCheckIn {
			head = fmt.Sprintf("**%s** · check-in · %d of %d checked in, ends %s", name, len(CheckedIn(d.Players)), len(d.Players), ts(t.CheckInEnds, "R"))
		}
		lines = []string{head, l1, l2}
		comps = []discordgo.MessageComponent{
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{Label: startLabel(t), Style: discordgo.PrimaryButton, CustomID: tid59("st", t.ID, d.Mod)},
				editBtn, playersBtn,
			}},
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{cancelBtn}},
		}
	case TStateRunning:
		open, wait := 0, 0
		var opts []discordgo.SelectMenuOption
		var later []discordgo.SelectMenuOption
		for _, m := range d.Sets {
			if m.State != TMPlayable || m.A == ByeID || m.B == ByeID {
				continue
			}
			open++
			o := discordgo.SelectMenuOption{Label: label(fmt.Sprintf("Set %d: %s vs %s", m.Key+1, d.name(m.A), d.name(m.B))),
				Value: strconv.Itoa(m.Key), Description: roundLabelLong(m)}
			if why := setWhy(t, m); why != "" {
				wait++
				o.Description += " · " + why
				opts = append(opts, o)
			} else {
				later = append(later, o)
			}
		}
		opts = pagedOptions(append(opts, later...), d.OpenPage, "More sets…", "Back to the sets before…")
		head := fmt.Sprintf("**%s** · running · round %d", name, t.Round)
		if t.Format == FormatDoubleElim {
			head = fmt.Sprintf("**%s** · running", name)
		}
		lines = []string{head, fmt.Sprintf("%s being played · %d waiting on the mods", plural(open, "set", "sets"), wait),
			"-# Pick a set to decide it, give it more time or remind its players. Decided sets can be changed too."}
		if t.Format == FormatSwiss || t.Format == FormatRoundRobin {
			lines[2] += " The next round starts by itself."
		}
		if len(opts) > 0 {
			comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
				CustomID: tid59("sp", t.ID, d.Mod), Placeholder: "Pick a set…", Options: opts}}})
		}
		comps = append(comps, d.changeMenu()...)
		comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{editBtn, playersBtn}})
		row := []discordgo.MessageComponent{}
		if open, refusal := NextRoundOpen(t, d.Sets); open == "" && refusal == "" { // the round is done but the next one isn't posted (a save failed)
			row = append(row, discordgo.Button{Label: "Next round…", Style: discordgo.PrimaryButton, CustomID: tid59("nr", t.ID, d.Mod)})
		}
		comps = append(comps, discordgo.ActionsRow{Components: append(row, cancelBtn)})
	case TStateFinished:
		lines = []string{fmt.Sprintf("**%s** · finished · champion: %s", name, d.name(t.Champion)), l1,
			"-# Results, players and settings can still change. The rest follows: later sets, the champion and the roles."}
		comps = append(d.changeMenu(), discordgo.ActionsRow{Components: []discordgo.MessageComponent{editBtn, playersBtn}})
	default:
		lines = []string{fmt.Sprintf("**%s** · cancelled", name), "To bring it back, select **Undo** under its mod log line."}
	}
	comps = append(comps, d.otherMenu()...)
	if note != "" {
		lines = append(lines, note)
	}
	return strings.Join(lines, "\n"), comps
}

// tcardData: the card's data of tournament tid of server g (0 = the current one).
func (b *Bot) tcardData(ctx context.Context, g *GuildConfig, tid int64, mod string) (TCardData, error) {
	d := TCardData{Mod: mod, Now: b.now(), Zone: b.zone(), Name: b.tName(g.GuildID)}
	d.Others, _ = b.store.GuildTournaments(ctx, g.GuildID, 26)
	t, err := b.currentT(ctx, g, tid)
	if err != nil || t == nil {
		return d, err
	}
	d.T = t
	if d.Players, err = b.store.Players(ctx, t.ID); err != nil {
		return d, err
	}
	if d.Sets, err = b.store.TMatches(ctx, t.ID); err != nil {
		return d, err
	}
	if e, err := b.store.TournamentEvent(ctx, t.ID); err == nil {
		d.StartsAt = e.StartsAt
	}
	return d, nil
}

// showTCard: the tournament card (Mod tools → Tournament, /mod tournament manage, Back), privately.
func (b *Bot) showTCard(i *discordgo.InteractionCreate, g *GuildConfig, note string) {
	b.deferPrivate(i)
	b.fillTCard(i, g, note)
}

// tcardHint: the menu's lines about tournaments, for the card that Mod tools opens.
func tcardHint() string { return strings.TrimPrefix(modHint("tournament"), "\n") }

// showPickedTCard: the card of the tournament the command named ("" = the current one), with note.
func (b *Bot) showPickedTCard(i *discordgo.InteractionCreate, g *GuildConfig, raw, note string) {
	b.deferPrivate(i)
	if raw == "" || b.store == nil {
		b.fillTCard(i, g, note)
		return
	}
	ctx, cancel := b.ctx()
	t, err := b.pickedTournament(ctx, g, raw)
	cancel()
	if err != nil || t == nil {
		b.fillTCard(i, g, "-# There's no tournament of that name here.")
		return
	}
	b.fillTCardT(i, g, t.ID, 0, note)
}

// fillTCard: the (deferred) answer becomes the card of the current tournament.
func (b *Bot) fillTCard(i *discordgo.InteractionCreate, g *GuildConfig, note string) {
	b.fillTCardT(i, g, 0, 0, note)
}

// fillTCardT: the (deferred) answer becomes the card of tournament tid (0 = the current one), at a page of its decided sets.
func (b *Bot) fillTCardT(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, page int, note string) {
	b.fillTCardAt(i, g, tid, page, 0, note)
}

// fillTCardAt is fillTCardT at a page of the open sets too.
func (b *Bot) fillTCardAt(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, page, openPage int, note string) {
	if b.store == nil {
		b.editReplyComps(i, "Couldn't read the tournament. Try again.", nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	d, err := b.tcardData(ctx, g, tid, i.Member.User.ID)
	d.Page, d.OpenPage = page, openPage
	if err != nil {
		b.editReplyComps(i, "Couldn't read the tournament. Try again.", nil)
		return
	}
	if note == tcardHint() && (d.T == nil || len(d.changeMenu()) == 0) {
		note = "" // no result to change yet
	}
	text, comps := TCard(d, note)
	b.editReplyComps(i, text, comps)
}

// cardTournament: tournament tid of server g in one of states (msg != "" is the refusal).
func (b *Bot) cardTournament(ctx context.Context, g *GuildConfig, tid int64, states ...string) (*Tournament, string) {
	t, err := b.store.Tournament(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && t.GuildID != g.GuildID) {
		return nil, "That tournament can't be found."
	}
	if err != nil {
		return nil, "Couldn't read the tournament. Try again."
	}
	for _, s := range states {
		if t.State == s {
			return t, ""
		}
	}
	switch t.State {
	case TStateRunning:
		return nil, "**" + escapeName(t.Name) + "** has started."
	case TStateFinished, TStateCancelled:
		return nil, "**" + escapeName(t.Name) + "** is over."
	}
	return nil, "**" + escapeName(t.Name) + "** hasn't started yet."
}

// ---------------------------------------------------------------- players (M41, M46)

const morePlayers, prevPlayers = "More players…", "Back to the players before…"

// PlayersCard: the players of a tournament, with Add, Remove and (check-in) Check in by hand. After the start (batch 198),
// Remove means that they lose their open sets, and Add also brings back somebody who is out. pages: which players the Remove
// and the Check in menu list when there are more than 25 (they list everybody, also who left Discord).
func PlayersCard(t *Tournament, ps []TPlayer, name func(string) string, mod, note string, pages ...int) (string, []discordgo.MessageComponent) {
	pages = append(pages, 0, 0)
	names := func(xs []TPlayer) string {
		var out []string
		for _, p := range xs {
			out = append(out, name(p.ID))
		}
		return truncRunes(orNone(out), 600)
	}
	lines := []string{fmt.Sprintf("**%s: players** (%d)", escapeName(t.Name), len(ps))}
	var out []TPlayer
	add, remove, rm := "Add a player…", "pd", ps
	started := t.State == TStateRunning || t.State == TStateFinished
	if started {
		var gone []TPlayer
		rm = nil
		for _, p := range ps {
			if p.Dropped {
				gone = append(gone, p)
			} else {
				rm = append(rm, p)
			}
		}
		add, remove = "Add or put back a player…", "fp"
		lines = append(lines, names(rm))
		if len(gone) > 0 {
			lines = append(lines, fmt.Sprintf("Out (%d): %s", len(gone), names(gone)))
		}
	} else if t.State == TStateCheckIn {
		in := CheckedIn(ps)
		for _, p := range ps {
			if !p.CheckedIn {
				out = append(out, p)
			}
		}
		lines = append(lines, fmt.Sprintf("Checked in (%d): %s", len(in), names(in)), fmt.Sprintf("Not yet (%d): %s", len(out), names(out)))
	} else {
		lines = append(lines, names(ps))
	}
	if note != "" {
		lines = append(lines, note)
	}
	sel := func(kind, ph string, opts []discordgo.SelectMenuOption) discordgo.MessageComponent {
		return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
			CustomID: tid59(kind, t.ID, mod), Placeholder: ph, Options: opts}}}
	}
	pick := func(kind, ph string, xs []TPlayer, page int) discordgo.MessageComponent {
		var o []discordgo.SelectMenuOption
		for _, p := range xs {
			o = append(o, discordgo.SelectMenuOption{Label: label(name(p.ID)), Value: p.ID})
		}
		if len(o) > 25 { // easier to find on a page
			sort.SliceStable(o, func(i, j int) bool { return strings.ToLower(o[i].Label) < strings.ToLower(o[j].Label) })
		}
		return sel(kind, ph, pagedOptions(o, page, morePlayers, prevPlayers))
	}
	comps := []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		MenuType: discordgo.UserSelectMenu, CustomID: tid59("pa", t.ID, mod), Placeholder: add}}}}
	if len(rm) > 0 {
		comps = append(comps, pick(remove, "Remove a player…", rm, pages[0]))
	}
	if len(out) > 0 {
		comps = append(comps, pick("pc", "Check in by hand…", out, pages[1]))
	}
	var row []discordgo.MessageComponent
	if len(ps) > 1 && (!started || t.Format == FormatDoubleElim) {
		row = append(row, discordgo.Button{Label: "Seeds…", Style: discordgo.SecondaryButton, CustomID: tid59("sl", t.ID, mod)})
	}
	comps = append(comps, discordgo.ActionsRow{Components: append(row,
		discordgo.Button{Label: "Back", Style: discordgo.SecondaryButton, CustomID: tid59("ct", t.ID, mod)})})
	return strings.Join(lines, "\n"), comps
}

// SeedsCard: the players in seed order (batch 198). Before the start a player is moved to a place; after it two players of the
// bracket swap. pick: the player that was picked ("" = none yet). page: which players or places the menu lists.
func SeedsCard(t *Tournament, ps []TPlayer, name func(string) string, mod, pick, note string, page ...int) (string, []discordgo.MessageComponent) {
	page = append(page, 0)
	started := t.State == TStateRunning || t.State == TStateFinished
	how, order := "By rating (ties are drawn at the start).", SeedPlayers(ps, t.Seeding, nil)
	switch {
	case started:
		how, order = "The places in the bracket.", SeedPlayers(ps, "manual", nil)
	case t.Seeding == "random":
		how, order = "Random: drawn at the start.", SeedPlayers(ps, "elo", nil)
	case t.Seeding == "manual":
		how = "Set by the mods. Who signs up later comes last."
	}
	var list []string
	var who, to []discordgo.SelectMenuOption
	for k, p := range order {
		if started {
			k = p.Seed - 1
		}
		if t.Seeding != "random" || started {
			list = append(list, fmt.Sprintf("%d. %s", k+1, name(p.ID)))
		} else {
			list = append(list, name(p.ID))
		}
		who = append(who, discordgo.SelectMenuOption{Label: label(fmt.Sprintf("%d. %s", k+1, name(p.ID))), Value: p.ID})
		if p.ID != pick {
			o := discordgo.SelectMenuOption{Label: label(fmt.Sprintf("Place %d (now %s)", k+1, name(p.ID))), Value: strconv.Itoa(k + 1)}
			if started {
				o.Value = p.ID
			}
			to = append(to, o)
		}
	}
	lines := []string{fmt.Sprintf("**%s: seeds**", escapeName(t.Name)), how, truncRunes(strings.Join(list, " · "), 1200)}
	if pick != "" {
		lines = append(lines, "Where does **"+name(pick)+"** go?")
	}
	if note != "" {
		lines = append(lines, note)
	}
	sel := func(id, ph string, opts []discordgo.SelectMenuOption) discordgo.MessageComponent {
		return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu, CustomID: id, Placeholder: ph, Options: opts}}}
	}
	var comps []discordgo.MessageComponent
	if pick == "" {
		ph := "Move a player…"
		if started {
			ph = "Swap a player…"
		}
		comps = append(comps, sel(tid59("sm", t.ID, mod), ph, pagedOptions(who, page[0], morePlayers, prevPlayers)))
	} else {
		ph := "To place…"
		if started {
			ph = "With…"
		}
		comps = append(comps, sel(fmt.Sprintf("%ssq:%d:%s:%s", b59Prefix, t.ID, pick, mod), ph, pagedOptions(to, page[0], "More places…", "Back to the places before…")))
	}
	var row []discordgo.MessageComponent
	if !started {
		for k, s := range []struct{ code, lbl string }{{"elo", "By rating"}, {"random", "Random"}} {
			row = append(row, discordgo.Button{Label: s.lbl, Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%sso:%d:%d:%s", b59Prefix, t.ID, k, mod), Disabled: t.Seeding == s.code})
		}
	}
	return strings.Join(lines, "\n"), append(comps, discordgo.ActionsRow{Components: append(row,
		discordgo.Button{Label: "Back", Style: discordgo.SecondaryButton, CustomID: tid59("pl", t.ID, mod)})})
}

// showSeeds: the seeds card of tournament tid (deferred answer). undo: the mod action the note is about (0 = none).
func (b *Bot) showSeeds(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, pick, note string, undo int64, page ...int) {
	ctx, cancel := b.ctx()
	defer cancel()
	t, msg := b.cardTournament(ctx, g, tid, TStateSignup, TStateCheckIn, TStateRunning, TStateFinished)
	if msg != "" {
		b.fillTCardT(i, g, tid, 0, "-# "+msg)
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		b.editReplyComps(i, "Couldn't read the tournament. Try again.", nil)
		return
	}
	text, comps := SeedsCard(t, ps, b.tName(g.GuildID), i.Member.User.ID, pick, note, page...)
	b.editReplyComps(i, text, withUndo(comps, undo))
}

// showPlayers: the players card of tournament tid (deferred answer); undo as in showSeeds.
func (b *Bot) showPlayers(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, note string, undo int64, pages ...int) {
	ctx, cancel := b.ctx()
	defer cancel()
	t, msg := b.cardTournament(ctx, g, tid, TStateSignup, TStateCheckIn, TStateRunning, TStateFinished)
	if msg != "" {
		b.fillTCardT(i, g, tid, 0, msg)
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		b.editReplyComps(i, "Couldn't read the tournament. Try again.", nil)
		return
	}
	text, comps := PlayersCard(t, ps, func(id string) string { return escapeName(b.quickName(g.GuildID, id)) }, i.Member.User.ID, note, pages...)
	b.editReplyComps(i, text, withUndo(comps, undo))
}

// addTPlayer: a member picked in "Add a player…" (M41): a linked game, not banned, not in yet. During check-in they
// are checked in too (a mod added them).
func (b *Bot) addTPlayer(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, player string) {
	b.deferPrivate(i)
	mod := i.Member.User.ID
	who := "**" + escapeName(b.quickName(g.GuildID, player)) + "**"
	if player == "" {
		b.showPlayers(i, g, tid, "-# Pick a member.", 0)
		return
	}
	ctx, cancel := b.ctx()
	ps, err := b.api.Profiles(ctx, player)
	banned := err == nil && b.bannedSet(ctx)[player]
	cancel()
	switch {
	case err != nil:
		b.showPlayers(i, g, tid, "-# The game server didn't answer. Try again in a minute.", 0)
		return
	case len(ps) == 0:
		b.showPlayers(i, g, tid, "-# "+who+" has no linked game, so they can't play. They select **Link my game** first.", 0)
		return
	case banned:
		b.showPlayers(i, g, tid, "-# A banned game can't join tournaments.", 0)
		return
	}
	b.mu.Lock()
	sctx, scancel := b.ctx()
	t, _ := b.cardTournament(sctx, g, tid, TStateRunning, TStateFinished)
	if t != nil { // batch 198: after the start it asks first
		text, comps := b.addStarted(sctx, g, mod, tid, player, "")
		scancel()
		b.mu.Unlock()
		b.editReplyComps(i, text, comps)
		return
	}
	scancel()
	b.mu.Unlock()
	note, undo := b.addTPlayerLocked(g, mod, tid, player, who)
	b.showPlayers(i, g, tid, note, undo)
}

func (b *Bot) addTPlayerLocked(g *GuildConfig, mod string, tid int64, player, who string) (note string, undo int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	t, msg := b.cardTournament(ctx, g, tid, TStateSignup, TStateCheckIn)
	if msg != "" {
		return "-# " + msg, 0
	}
	rating := StartRating
	if r, err := b.store.RatingOf(ctx, player); err == nil && r != nil {
		rating = r.Rating
	}
	checked := t.State == TStateCheckIn
	ok, err := b.store.AddPlayerChecked(ctx, t.ID, player, rating, checked)
	if err != nil {
		log.Printf("tournament %d add %s: %v", t.ID, player, err)
		return "-# Couldn't save that. Try again.", 0
	}
	if !ok {
		return "-# " + who + " is already in.", 0
	}
	b.refreshTournamentPosts(ctx, t)
	extra := ""
	if checked {
		extra = " (checked in)"
	}
	p := TPlayer{ID: player, Rating: rating, CheckedIn: checked}
	undo = b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTAdd, Target: strconv.FormatInt(t.ID, 10), A: player,
		Before: &ActSnap{TP: &TPlayerSnap{TID: t.ID, Player: TPlayer{ID: player}}}, After: &ActSnap{TP: &TPlayerSnap{TID: t.ID, Player: p, In: true}}},
		fmt.Sprintf("%s added %s to **%s**%s.", mention(mod), mention(player), escapeName(t.Name), extra))
	return "Added " + who + extra + ".", undo
}

// removeTPlayer: "Take a player off…" before the start (M41): off the list (they can sign up again during sign-ups).
func (b *Bot) removeTPlayer(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, player string) {
	b.deferPrivate(i)
	var undo int64
	note := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		ctx, cancel := b.ctx()
		defer cancel()
		t, msg := b.cardTournament(ctx, g, tid, TStateSignup, TStateCheckIn)
		if msg != "" {
			return "-# " + msg
		}
		mod := i.Member.User.ID
		ps, err := b.store.Players(ctx, t.ID)
		if err != nil {
			return "-# Couldn't read the tournament. Try again."
		}
		who := "**" + escapeName(b.quickName(g.GuildID, player)) + "**"
		var row *TPlayer
		for k := range ps {
			if ps[k].ID == player {
				row = &ps[k]
			}
		}
		if row == nil {
			return "-# " + who + " isn't in it any more."
		}
		if ok, err := b.store.RemovePlayer(ctx, t.ID, player); err != nil || !ok {
			if err != nil {
				log.Printf("tournament %d remove %s: %v", t.ID, player, err)
			}
			return "-# Couldn't save that. Try again."
		}
		b.refreshTournamentPosts(ctx, t)
		undo = b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTRemove, Target: strconv.FormatInt(t.ID, 10), A: player,
			Before: &ActSnap{TP: &TPlayerSnap{TID: t.ID, Player: *row, In: true}}, After: &ActSnap{TP: &TPlayerSnap{TID: t.ID, Player: TPlayer{ID: player}}}},
			fmt.Sprintf("%s took %s off **%s** (before the start).", mention(mod), mention(player), escapeName(t.Name)))
		return "Took " + who + " off."
	}()
	b.showPlayers(i, g, tid, note, undo)
}

// checkInTPlayer: "Check in by hand…" during check-in (M46).
func (b *Bot) checkInTPlayer(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, player string) {
	b.deferPrivate(i)
	var undo int64
	note := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		ctx, cancel := b.ctx()
		defer cancel()
		t, msg := b.cardTournament(ctx, g, tid, TStateCheckIn)
		if msg != "" {
			if t, _ := b.store.Tournament(ctx, tid); t != nil && t.State == TStateSignup {
				return "-# Check-in hasn't opened yet."
			}
			return "-# " + msg
		}
		mod := i.Member.User.ID
		ps, err := b.store.Players(ctx, t.ID)
		if err != nil {
			return "-# Couldn't read the tournament. Try again."
		}
		who := "**" + escapeName(b.quickName(g.GuildID, player)) + "**"
		var row *TPlayer
		for k := range ps {
			if ps[k].ID == player {
				row = &ps[k]
			}
		}
		switch {
		case row == nil:
			return "-# " + who + " isn't signed up."
		case row.CheckedIn:
			return "-# " + who + " is checked in already."
		}
		if ok, err := b.store.SetCheckedIn(ctx, t.ID, player, true); err != nil || !ok {
			return "-# Couldn't save that. Try again."
		}
		b.eventData(ctx, EventTCheckIn, 0, t.GuildID, map[string]any{"tournament": t.ID}) // batch 38: once per player
		b.refreshTournamentPosts(ctx, t)
		after := *row
		after.CheckedIn = true
		undo = b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTCheckIn, Target: strconv.FormatInt(t.ID, 10), A: player,
			Before: &ActSnap{TP: &TPlayerSnap{TID: t.ID, Player: *row, In: true}}, After: &ActSnap{TP: &TPlayerSnap{TID: t.ID, Player: after, In: true}}},
			fmt.Sprintf("%s checked %s in to **%s** by hand.", mention(mod), mention(player), escapeName(t.Name)))
		return "Checked " + who + " in."
	}()
	b.showPlayers(i, g, tid, note, undo)
}

// ---------------------------------------------------------------- the set card (U13, M43, M44)

// SetScores: every score a best-of-bo set can end on, winner first: {need, 0}, {need, 1}, …
func SetScores(bo int) [][2]int {
	n := Need(bo)
	var out [][2]int
	for l := 0; l < n; l++ {
		out = append(out, [2]int{n, l})
	}
	return out
}

func setID(kind string, tid int64, key int, mod string) string {
	return fmt.Sprintf("%s%s:%d:%d:%s", b59Prefix, kind, tid, key, mod)
}

// moreTimeLabel: what more time means for set m: 24 hours on its deadline; without one its Ready time can only be switched off
// ("" = neither: a deadline would be the first thing that can make a player lose).
func moreTimeLabel(t *Tournament, m *TMatch) string {
	switch {
	case !m.Deadline.IsZero():
		return "+24 hours"
	case readyCounts(t, m):
		return "No Ready time"
	}
	return ""
}

// SetCard: the mods' card of set m (names plain), at most 5 lines: an open one, or (batch 198) a decided one to change.
func SetCard(t *Tournament, m *TMatch, nameA, nameB, mod, note string) (string, []discordgo.MessageComponent) {
	info := fmt.Sprintf("%s · best of %d · so far %d–%d", roundLabelLong(m), t.BestOf, m.AWins, m.BWins)
	if why := setWhy(t, m); why != "" {
		info += " · " + why
	}
	when := "No time limit."
	if !m.Deadline.IsZero() {
		when = "Play by " + ts(m.Deadline, "f") + " (" + ts(m.Deadline, "R") + ")."
	}
	lines := []string{fmt.Sprintf("**%s · set %d: %s vs %s**", escapeName(t.Name), m.Key+1, nameA, nameB), info, when,
		"Who won the set? Pick the score."}
	if m.State == TMDone {
		name := func(id string) string { return map[bool]string{true: nameA, false: nameB}[id == m.A] }
		by := map[string]string{"play": "their battles", "deadline": "the deadline", DecidedNoShow: "a no-show", "forfeit": "somebody left"}[m.DecidedBy]
		if by == "" {
			by = "a mod"
		}
		lines = []string{lines[0], fmt.Sprintf("%s · best of %d · decided by: %s", roundLabelLong(m), t.BestOf, by), "Now: " + setResultText(m, name) + ".",
			"Pick the right score. You see first what else changes."}
	}
	if note != "" {
		lines = append(lines, note)
	}
	btn := func(lbl string, aw, bw int, style discordgo.ButtonStyle) discordgo.MessageComponent {
		return discordgo.Button{Label: label(lbl), Style: style, CustomID: fmt.Sprintf("%ssr:%d:%d:%d:%d:%s", b59Prefix, t.ID, m.Key, aw, bw, mod)}
	}
	var rowA, rowB []discordgo.MessageComponent
	for _, s := range SetScores(t.BestOf) {
		rowA = append(rowA, btn(fmt.Sprintf("%s %d–%d", truncRunes(plainLabel(nameA), 30), s[0], s[1]), s[0], s[1], discordgo.SuccessButton))
		rowB = append(rowB, btn(fmt.Sprintf("%s %d–%d", truncRunes(plainLabel(nameB), 30), s[0], s[1]), s[1], s[0], discordgo.PrimaryButton))
	}
	var comps []discordgo.MessageComponent
	if len(rowA) == 1 {
		comps = append(comps, discordgo.ActionsRow{Components: append(rowA, rowB...)})
	} else {
		comps = append(comps, discordgo.ActionsRow{Components: rowA}, discordgo.ActionsRow{Components: rowB})
	}
	if m.State == TMDone {
		return strings.Join(lines, "\n"), append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Play it again…", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%ssg:%d:%d:1:%s", b59Prefix, t.ID, m.Key, mod)},
			discordgo.Button{Label: "Back", Style: discordgo.SecondaryButton, CustomID: tid59("ct", t.ID, mod)},
		}})
	}
	var row []discordgo.MessageComponent
	if lbl := moreTimeLabel(t, m); lbl != "" {
		row = append(row, discordgo.Button{Label: lbl, Style: discordgo.SecondaryButton, CustomID: setID("sx", t.ID, m.Key, mod)})
	}
	comps = append(comps, discordgo.ActionsRow{Components: append(row,
		discordgo.Button{Label: "Send a reminder", Style: discordgo.SecondaryButton, CustomID: setID("sn", t.ID, m.Key, mod)},
		discordgo.Button{Label: "Remove a player…", Style: discordgo.DangerButton, CustomID: setID("sf", t.ID, m.Key, mod)},
	)}, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Back", Style: discordgo.SecondaryButton, CustomID: tid59("ct", t.ID, mod)}}})
	return strings.Join(lines, "\n"), comps
}

// setCardFor: open set key of tournament tid for mod, or the refusal (more time, a reminder and remove are for open sets).
func (b *Bot) setCardFor(ctx context.Context, g *GuildConfig, tid int64, key int, mod string) (*Tournament, []*TMatch, *TMatch, string) {
	st, m, msg := b.changeableSet(ctx, g, mod, tid, key)
	if msg == "" && m.State != TMPlayable {
		msg = fmt.Sprintf("Set %d is already decided.", key+1)
	}
	if msg != "" {
		return nil, nil, nil, msg
	}
	return &st.T, st.Ms, m, ""
}

// showSetCard: the set card, privately (a new message from the dashboard, in place on a private card).
func (b *Bot) showSetCard(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, key int, note string) {
	b.deferPrivate(i)
	b.fillSetCard(i, g, tid, key, note, 0)
}

func (b *Bot) fillSetCard(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, key int, note string, undo int64) {
	ctx, cancel := b.ctx()
	defer cancel()
	mod := i.Member.User.ID
	st, m, msg := b.changeableSet(ctx, g, mod, tid, key)
	if msg != "" {
		if note != "" {
			msg = note + "\n" + msg
		}
		b.editReplyComps(i, msg, withUndo(tcardRowT(tid, mod), undo))
		return
	}
	text, comps := SetCard(&st.T, m, escapeName(b.quickName(g.GuildID, m.A)), escapeName(b.quickName(g.GuildID, m.B)), mod, note)
	b.editReplyComps(i, text, withUndo(comps, undo))
}

// SetScorePrompt: "Set 3: Nate wins 2–1 against Tyra?" (aw, bw in the set's A/B order), with what else changes (PlanLines).
func SetScorePrompt(t *Tournament, m *TMatch, nameA, nameB string, aw, bw int, mod string, lines []string) (string, []discordgo.MessageComponent) {
	w, l, ww, lw := nameA, nameB, aw, bw
	if bw > aw {
		w, l, ww, lw = nameB, nameA, bw, aw
	}
	text := fmt.Sprintf("**%s set %d: %s wins %d–%d against %s?** ", escapeName(t.Name), m.Key+1, w, ww, lw, l)
	if m.State == TMDone {
		text += "Now: " + setResultText(m, func(id string) string { return map[bool]string{true: nameA, false: nameB}[id == m.A] }) + "."
		if len(lines) == 0 {
			text += " Nothing else changes."
		}
	} else {
		text += "The bracket moves on at once: the next sets are posted."
	}
	yes := fmt.Sprintf("%ssy:%d:%d:%d:%d:%s", b59Prefix, t.ID, m.Key, aw, bw, mod)
	if len(lines) > 0 {
		yes = fmt.Sprintf("%ssz:%d:%d:%d:%d:%s:%s", b59Prefix, t.ID, m.Key, aw, bw, planHash(lines), mod)
	}
	return withLines(text, lines), confirmRow(fmt.Sprintf("Yes, %s %d–%d", truncRunes(w, 40), ww, lw), discordgo.PrimaryButton, yes, "Don't change it", keepT(t.ID, mod))
}

// locked: f under b.mu with a fresh context, on a button whose prompt is replaced by its answer.
func (b *Bot) locked(i *discordgo.InteractionCreate, f func(ctx context.Context) (string, []discordgo.MessageComponent)) {
	b.updateComponentMessage(i, "Saving…", nil) // the buttons go at once (a second press can't decide twice)
	b.mu.Lock()
	ctx, cancel := b.ctx()
	text, comps := f(ctx)
	cancel()
	b.mu.Unlock()
	b.editComponentMessage(i, text, comps)
}

// extendSet: [+24 hours] (M43; without a deadline: [No Ready time], see moreTimeLabel): the deadline moves 24 hours (from
// now when it passed), the mods' flags on it go, its
// no-show rule is off; the pairing post shows the new time (no pings) and a line in the set's thread says so.
func (b *Bot) extendSet(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, key int) {
	b.deferPrivate(i)
	mod := i.Member.User.ID
	var undo int64
	note := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		ctx, cancel := b.ctx()
		defer cancel()
		t, ms, m, msg := b.setCardFor(ctx, g, tid, key, mod)
		if msg != "" {
			return msg
		}
		if moreTimeLabel(t, m) == "" {
			return "This set has no time limit, so it needs no more time."
		}
		before, timed := setSnapOf(t.ID, m), !m.Deadline.IsZero()
		if timed {
			base := m.Deadline
			if base.Before(b.now()) {
				base = b.now()
			}
			m.Deadline = base.Add(moreTime).Truncate(time.Second)
		}
		m.Flagged, m.NoShowFlagged, m.TieFlagged, m.RemindHalf, m.RemindHour = false, false, false, false, false
		m.MoreTime += int(moreTime / time.Hour)
		if err := b.store.SaveTMatches(ctx, t.ID, ms); err != nil {
			log.Printf("tournament %d set %d more time: %v", t.ID, key+1, err)
			return "Couldn't save that. Try again."
		}
		b.postPairings(ctx, t, ms)
		post := fmt.Sprintf("A mod gave set %d 24 more hours: play by %s (%s).", m.Key+1, ts(m.Deadline, "f"), ts(m.Deadline, "R"))
		did, done := "24 more hours: play by "+ts(m.Deadline, "f"), "Done: 24 more hours."
		if !timed {
			post = fmt.Sprintf("A mod switched off the Ready time of set %d: nobody loses it for not being ready.", m.Key+1)
			did, done = "no Ready time any more", "Done: no Ready time for this set any more."
		}
		_, _ = b.sendTo(b.setChannel(ctx, t, m), iconPrefix("ui_timer")+post, nil, nil)
		undo = b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTMoreTime, Target: strconv.FormatInt(t.ID, 10), A: m.A, B: m.B,
			Before: &ActSnap{TSet: before}, After: &ActSnap{TSet: setSnapOf(t.ID, m)}},
			fmt.Sprintf("%s gave **%s** set %d (%s vs %s) %s.", mention(mod), escapeName(t.Name), m.Key+1, mention(m.A), mention(m.B), did))
		b.pokeDashboard()
		return done
	}()
	b.fillSetCard(i, g, tid, key, note, undo)
}

// NudgeText: the reminder in the set's thread (pings only the two players).
func NudgeText(t *Tournament, m *TMatch) string {
	when := ""
	if !m.Deadline.IsZero() {
		when = " Play by " + ts(m.Deadline, "f") + "."
	}
	if readyCounts(t, m) {
		when += " Select **Ready** on the set post, then battle."
	}
	return fmt.Sprintf("%s %s a reminder from the mods: please play set %d of **%s**.%s", mention(m.A), mention(m.B), m.Key+1, escapeName(t.Name), when)
}

// nudgeSet: Yes on the Send a reminder prompt (M44): the reminder, once per set in 30 minutes.
func (b *Bot) nudgeSet(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, key int) {
	b.updateComponentMessage(i, "Sending…", nil)
	mod := i.Member.User.ID
	msg := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		ctx, cancel := b.ctx()
		defer cancel()
		t, _, m, msg := b.setCardFor(ctx, g, tid, key, mod)
		if msg != "" {
			return msg
		}
		if at, ok := b.b59.nudge(fmt.Sprintf("%d:%d", tid, key), b.now()); !ok {
			return fmt.Sprintf("Set %d got a reminder %s. One every 30 minutes.", key+1, ts(at, "R"))
		}
		ch := b.setChannel(ctx, t, m)
		if _, err := b.sendTo(ch, NudgeText(t, m), nil, []string{m.A, m.B}); err != nil {
			log.Printf("tournament %d set %d nudge: %v", t.ID, key+1, err)
			return "The bot couldn't post the reminder. Try again."
		}
		b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTournament, Target: strconv.FormatInt(t.ID, 10), A: m.A, B: m.B},
			fmt.Sprintf("%s sent a reminder for **%s** set %d (%s vs %s).", mention(mod), escapeName(t.Name), m.Key+1, mention(m.A), mention(m.B)))
		return fmt.Sprintf("The reminder is in <#%s> and pings only the two players.", ch)
	}()
	b.editComponentMessage(i, msg, tcardRowT(tid, mod))
}

// ---------------------------------------------------------------- My next set (P34)

// NextSet: player's next set in tournament t (nil = none), and why there is none.
func NextSet(t *Tournament, ps []TPlayer, ms []*TMatch, player string) (*TMatch, string) {
	in, dropped := false, false
	for _, p := range ps {
		if p.ID == player {
			in, dropped = true, p.Dropped
		}
	}
	name := "**" + escapeName(t.Name) + "**"
	switch {
	case !in:
		return nil, "You're not playing in " + name + "."
	case dropped:
		return nil, "You left " + name + "."
	case t.State == TStateSignup || t.State == TStateCheckIn:
		return nil, name + " hasn't started yet. Your first set shows here once it starts."
	case t.State == TStateFinished && t.Champion == player:
		return nil, "You won " + name + "."
	case t.State != TStateRunning:
		return nil, name + " is over."
	}
	var waiting *TMatch
	for _, m := range ms {
		if m.A != player && m.B != player || m.NotNeeded {
			continue
		}
		if m.State == TMPlayable && m.A != ByeID && m.B != ByeID {
			return m, ""
		}
		if m.State == TMWaiting && waiting == nil {
			waiting = m
		}
	}
	if waiting != nil {
		return waiting, ""
	}
	if t.Format == FormatDoubleElim {
		return nil, "You have no set left in " + name + "."
	}
	return nil, "Your sets of this round are done. The next round is posted when everyone has played."
}

// sourceText: "the winner of set 6".
func sourceText(src Source) string {
	switch src.Kind {
	case "win":
		return fmt.Sprintf("the winner of set %d", src.Match+1)
	case "lose":
		return fmt.Sprintf("the loser of set %d", src.Match+1)
	}
	return "a player not known yet"
}

// NextSetText: the My next set answer for player (m from NextSet), at most 5 lines.
func NextSetText(t *Tournament, m *TMatch, player, otherName, code string) string {
	head := fmt.Sprintf("**Your next set: %s set %d** · %s · best of %d", escapeName(t.Name), m.Key+1, roundLabelLong(m), t.BestOf)
	if t.TierLimit != "" {
		head += " · " + tierLimitText(t.TierLimit)
	}
	other, src := m.B, m.SrcB
	if m.B == player {
		other, src = m.A, m.SrcA
	}
	if m.State == TMWaiting || other == "" {
		return head + "\nvs " + sourceText(src) + " (not played yet). It opens when that set is done."
	}
	fc := "friend code not known yet"
	if code != "" {
		fc = "friend code `" + fmtFC(code) + "`"
	}
	lines := []string{head, "vs **" + otherName + "** · " + fc}
	if m.Deadline.IsZero() {
		lines = append(lines, "No deadline.")
	} else {
		lines = append(lines, "Play by "+ts(m.Deadline, "f")+" ("+ts(m.Deadline, "R")+").")
	}
	if m.AWins+m.BWins > 0 {
		mine, theirs := m.AWins, m.BWins
		if m.B == player {
			mine, theirs = m.BWins, m.AWins
		}
		lines = append(lines, fmt.Sprintf("So far: you %d–%d.", mine, theirs))
	}
	ready := (m.A == player && m.ReadyA) || (m.B == player && m.ReadyB)
	do := "Battle any time. "
	switch {
	case ready:
		do = "You selected **Ready**. Now battle. "
	case readyCounts(t, m):
		do = "Select **Ready** on the set post, then battle. "
	}
	lines = append(lines, do+SetGoal(t.BestOf, m.AWins, m.BWins)+" "+setScoreHow)
	return strings.Join(lines, "\n")
}

// showNextSet: /tournament next-set (deferred): the server's current tournament.
func (b *Bot) showNextSet(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.nextSetFor(i, g, 0)
}

// nextSetFor: My next set of tournament tid (0 = the server's current one), deferred.
func (b *Bot) nextSetFor(i *discordgo.InteractionCreate, g *GuildConfig, tid int64) {
	if b.store == nil {
		b.editReplyComps(i, "Couldn't read the tournament. Try again.", nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	t, err := b.currentT(ctx, g, tid)
	switch {
	case err != nil || t == nil:
		b.editReplyComps(i, "There's no tournament here right now.", nil)
		return
	}
	ps, err1 := b.store.Players(ctx, t.ID)
	ms, err2 := b.store.TMatches(ctx, t.ID)
	if err1 != nil || err2 != nil {
		b.editReplyComps(i, "Couldn't read the tournament. Try again.", nil)
		return
	}
	user := i.Member.User.ID
	m, why := NextSet(t, ps, ms, user)
	if m == nil {
		b.editReplyComps(i, why, nil)
		return
	}
	other := m.B
	if m.B == user {
		other = m.A
	}
	name := ""
	if other != "" && other != ByeID {
		name = escapeName(b.quickName(g.GuildID, other))
	}
	var comps []discordgo.MessageComponent
	if m.MsgID != "" && m.MsgChannel != "" && m.State == TMPlayable {
		comps = linkRow("Open set post", "https://discord.com/channels/"+t.GuildID+"/"+m.MsgChannel+"/"+m.MsgID)
	}
	codes := b.cachedCodeMap()
	b.editReplyComps(i, NextSetText(t, m, user, name, codeFor(codes[user], codes[other])), comps)
}

// ---------------------------------------------------------------- Tournament news (P2)

// NewsReply: the private answer of the Tournament news button.
func NewsReply(on bool, user string) (string, []discordgo.MessageComponent) {
	if on {
		return "**Tournament news is on**: you get a ping here when a tournament opens sign-ups. Never a DM.",
			[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{Label: "Turn off", Style: discordgo.SecondaryButton, CustomID: b59Prefix + "tnoff:" + user}}}}
	}
	return "**Tournament news is off.** Turn it on to get a ping here when a tournament opens sign-ups. Never a DM.",
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Turn on", Style: discordgo.SuccessButton, CustomID: b59Prefix + "tnon:" + user}}}}
}

// newsMentionable lets the news role be pinged, or not. No name: a server may have renamed it.
func (b *Bot) newsMentionable(gid, role string, on bool) {
	if _, err := b.s.GuildRoleEdit(gid, role, &discordgo.RoleParams{Mentionable: &on}); err != nil {
		log.Printf("news role %s in %s: mentionable %v: %v", role, gid, on, err)
	}
}

// newsRole: server gid's Tournament news role id ("" = none; made when create is set).
func (b *Bot) newsRole(ctx context.Context, gid string, create bool) string {
	if b.store == nil {
		return ""
	}
	b.b17.roleMu.Lock() // batch 168: two first presses at once made two roles
	defer b.b17.roleMu.Unlock()
	key := "news_role:" + gid
	id, err := b.store.Meta(ctx, key)
	if err != nil {
		log.Printf("news role in %s: %v", gid, err)
		return ""
	}
	if id != "" {
		roles, err := b.s.GuildRoles(gid)
		if err != nil {
			return id // can't check now: keep using it
		}
		for _, r := range roles {
			if r.ID == id {
				if r.Mentionable {
					b.newsMentionable(gid, id, false) // batch 168: a role from before
				}
				return id
			}
		}
		id = "" // deleted by hand
	}
	if !create {
		return ""
	}
	// Not mentionable, so members can't ping everybody who opted in; the bot turns it on for its own ping (announceSignups).
	hoist, mentionable, none := false, false, int64(0) // permissions left out would be those of @everyone
	r, err := b.s.GuildRoleCreate(gid, &discordgo.RoleParams{Name: NewsRoleName, Hoist: &hoist, Mentionable: &mentionable, Permissions: &none})
	if err != nil {
		b.modLogOnce(ctx, gid, "news:role", fmt.Sprintf("Couldn't create the \"%s\" role (%s). Give the bot **Manage Roles** so players can opt in.",
			NewsRoleName, discordReason(err)))
		return ""
	}
	if err := b.store.SetMeta(ctx, key, r.ID); err != nil {
		log.Printf("news role id: %v", err)
		if derr := b.s.GuildRoleDelete(gid, r.ID); derr != nil { // a role the bot doesn't remember is of no use
			log.Printf("news role %s in %s: not saved and not deleted: %v", r.ID, gid, derr)
		}
		return ""
	}
	b.modLog(ctx, gid, fmt.Sprintf("Made the **%s** role: players opt in with the Tournament news button; the bot pings it when sign-ups open.", NewsRoleName))
	return r.ID
}

// setNews gives or takes member's Tournament news role in gid; "" = done, else what went wrong.
func (b *Bot) setNews(ctx context.Context, gid string, member *discordgo.Member, on bool) string {
	role := b.newsRole(ctx, gid, on)
	if role == "" {
		if on {
			return "The bot can't make the Tournament news role here. Tell a mod (it needs Manage Roles)."
		}
		return ""
	}
	var err error
	if on {
		err = b.s.GuildMemberRoleAdd(gid, member.User.ID, role)
	} else {
		err = b.s.GuildMemberRoleRemove(gid, member.User.ID, role)
	}
	if err != nil {
		log.Printf("news role %s %s: %v", gid, member.User.ID, err)
		return "The bot can't change your roles here. Tell a mod (the bot needs Manage Roles)."
	}
	// The interaction's copy of the member follows (a card drawn next shows the new state).
	var roles []string
	for _, r := range member.Roles {
		if r != role {
			roles = append(roles, r)
		}
	}
	if on {
		roles = append(roles, role)
	}
	member.Roles = roles
	return ""
}

// newsOn: member holds server gid's Tournament news role (no role made yet = off).
func (b *Bot) newsOn(ctx context.Context, gid string, member *discordgo.Member) bool {
	if b.store == nil || member == nil {
		return false
	}
	role, err := b.store.Meta(ctx, "news_role:"+gid)
	if err != nil || role == "" {
		return false
	}
	for _, r := range member.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// onNews: [Tournament news] (want nil: show the state), Turn on / Turn off.
func (b *Bot) onNews(i *discordgo.InteractionCreate, g *GuildConfig, want *bool) {
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	user := i.Member.User.ID
	if want != nil {
		if msg := b.setNews(ctx, g.GuildID, i.Member, *want); msg != "" {
			b.editReplyComps(i, msg, nil)
			return
		}
	}
	text, comps := NewsReply(b.newsOn(ctx, g.GuildID, i.Member), user)
	b.editReplyComps(i, text, comps)
}

// announceSignups: when sign-ups open, one post pinging only the Tournament news role (nothing when no role exists
// yet: nobody opted in).
func (b *Bot) announceSignups(ctx context.Context, t *Tournament) {
	role := b.newsRole(ctx, t.GuildID, false)
	ch := b.tChannel(t)
	if role == "" || ch == "" {
		return
	}
	text := fmt.Sprintf("<@&%s> Sign-ups are open for **%s**. Select **Sign up** on the tournament post.", role, escapeName(t.Name))
	if !t.SignupDeadline.IsZero() {
		text += " They close " + ts(t.SignupDeadline, "f") + "."
	}
	if t.BracketMsg != "" {
		text += " https://discord.com/channels/" + t.GuildID + "/" + t.BracketChannel + "/" + t.BracketMsg
	}
	b.newsMentionable(t.GuildID, role, true) // only while the bot pings it
	defer b.newsMentionable(t.GuildID, role, false)
	if _, err := b.postMessage(ch, &discordgo.MessageSend{Content: text,
		AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}, Roles: []string{role}}}); err != nil {
		log.Printf("tournament %d news ping: %v", t.ID, err)
	}
}

// dropNewsRoles: /forget-me takes the Tournament news role away in every server.
func (b *Bot) dropNewsRoles(ctx context.Context, user string) {
	if b.store == nil {
		return
	}
	for _, g := range b.guildList() {
		if role, _ := b.store.Meta(ctx, "news_role:"+g.GuildID); role != "" {
			_ = b.s.GuildMemberRoleRemove(g.GuildID, user, role)
		}
	}
}

// ---------------------------------------------------------------- Undo (M40, M41, M43, M46)

// undoTimeWarning (batch 144): the tick after the undo goes by the old times.
const undoTimeWarning = " If its time is up, a player who didn't select **Ready** can lose the set within a minute."

// UndoTournamentLine: what an undo of a batch 59 action changes back ("" for other kinds).
func UndoTournamentLine(a ModAction) string {
	if a.Before == nil {
		return ""
	}
	switch a.Kind {
	case ActTEdit:
		if c := a.Before.TConf; c != nil {
			l1, _ := ConfLines(*c)
			return "The settings go back to: **" + escapeName(c.Name) + "** · " + l1 + "."
		}
	case ActTAdd, ActTRemove:
		if p := a.Before.TP; p != nil && p.wasIn() {
			return mention(a.A) + " goes back on the tournament's list."
		}
		return mention(a.A) + " comes off the tournament's list again."
	case ActTCheckIn:
		if p := a.Before.TP; p != nil && p.Player.CheckedIn {
			return mention(a.A) + " is checked in again."
		}
		return mention(a.A) + " isn't checked in any more."
	case ActTResult:
		if r := a.Before.TRes; r != nil {
			m := TMatch{A: r.Res.A, B: r.Res.B}
			m.put(r.Res)
			if m.State != TMDone {
				return fmt.Sprintf("Set %d is open again: %s.", r.Key+1, setResultText(&m, mention))
			}
			return fmt.Sprintf("Set %d goes back to: %s.", r.Key+1, setResultText(&m, mention))
		}
	case ActTSeeds:
		if s := a.Before.TSeeds; s != nil && a.B != "" {
			return mention(a.A) + " and " + mention(a.B) + " swap places again."
		}
		return "The seeds go back to how they were."
	case ActTState:
		if f := a.Before.TFull; f != nil {
			return fmt.Sprintf("**%s** goes back to: %s, with %s.", escapeName(f.T.Name), stateWord(f.T.State), plural(len(f.Players), "player", "players"))
		}
	case ActTMoreTime:
		if s := a.Before.TSet; s != nil {
			if s.Deadline.IsZero() && a.After != nil && a.After.TSet != nil && a.After.TSet.Deadline.IsZero() {
				return fmt.Sprintf("Set %d's Ready time counts again."+undoTimeWarning, s.Key+1)
			}
			if s.Deadline.IsZero() {
				return fmt.Sprintf("Set %d goes back to no time limit."+undoTimeWarning, s.Key+1)
			}
			return fmt.Sprintf("Set %d's deadline goes back to %s."+undoTimeWarning, s.Key+1, ts(s.Deadline, "f"))
		}
	}
	return ""
}

// ---------------------------------------------------------------- components

// onB59Component: every batch 59 button, menu and form (custom id "x59:…").
func (b *Bot) onB59Component(i *discordgo.InteractionCreate, g *GuildConfig, id string) {
	parts := strings.Split(strings.TrimPrefix(id, b59Prefix), ":")
	user := i.Member.User.ID
	if g == nil {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	// The players' buttons first (anyone; a player's own state only).
	switch parts[0] {
	case "ns":
		if len(parts) != 2 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		tid, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || tid <= 0 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.deferPrivate(i)
		b.nextSetFor(i, g, tid)
		return
	case "tn":
		b.onNews(i, g, nil)
		return
	case "tnon", "tnoff":
		if len(parts) != 2 || parts[1] == "" {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		if parts[1] != user {
			b.replyEphemeral(i, NotYourButtonText)
			return
		}
		on := parts[0] == "tnon"
		b.onNews(i, g, &on)
		return
	}
	if !CanRunTournament(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	want := map[string]int{"c": 2, "new": 2, "nm": 2, "k": 2, "kt": 3,
		"ct": 3, "sd": 3, "sl": 3, "sm": 3, "so": 4, "sq": 4, "sw": 6, "pb": 5, "sg": 5, "sz": 7, "ot": 2,
		"df": 3, "db": 3, "dl": 3, "dd": 3, "dt": 3, "dtm": 3, "dm": 3, "dmm": 3, "dc": 3,
		"ed": 3, "pl": 3, "pa": 3, "pd": 3, "pc": 3, "st": 3, "cx": 3, "nr": 3, "sp": 3, "fp": 3,
		"ny": 4, "sx": 4, "sn": 4, "sny": 4, "sf": 4, "sr": 6, "sy": 6}
	n, ok := want[parts[0]]
	if !ok || len(parts) != n {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if parts[len(parts)-1] != user {
		b.replyEphemeral(i, NotYourButtonText)
		return
	}
	num := func(k int) int64 {
		v, err := strconv.ParseInt(parts[k], 10, 64)
		if err != nil {
			return -1
		}
		return v
	}
	if n >= 3 && parts[0] != "nm" && num(1) <= 0 {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	for k := 2; k < n-1; k++ {
		if num(k) < 0 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
	}
	draftKinds := map[string]bool{"df": true, "db": true, "dl": true, "dd": true, "dt": true, "dtm": true, "dm": true, "dmm": true, "dc": true, "k": true, "kt": true, "new": true}
	if b.store == nil && !draftKinds[parts[0]] {
		b.replyEphemeral(i, "Couldn't read the tournament. Try again.")
		return
	}
	switch parts[0] {
	case "c":
		b.showTCard(i, g, "")
	case "ct":
		b.deferPrivate(i)
		b.fillTCardT(i, g, num(1), 0, "")
	case "ot":
		tid, err := strconv.ParseInt(pickedValue(i), 10, 64)
		if err != nil || tid <= 0 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.deferPrivate(i)
		b.fillTCardT(i, g, tid, 0, "")
	case "sl":
		b.deferPrivate(i)
		b.showSeeds(i, g, num(1), "", "", 0)
	case "sm":
		b.deferPrivate(i)
		if p, ok := pageOf(pickedValue(i)); ok {
			b.showSeeds(i, g, num(1), "", "", 0, p)
			return
		}
		b.showSeeds(i, g, num(1), pickedValue(i), "", 0)
	case "so", "sq":
		b.pickSeeds(i, g, parts[0], num(1), parts[2])
	case "sw":
		b.locked(i, func(ctx context.Context) (string, []discordgo.MessageComponent) {
			return b.swapSeeds(ctx, g, user, num(1), parts[2], parts[3], parts[4])
		})
	case "pb":
		b.locked(i, func(ctx context.Context) (string, []discordgo.MessageComponent) {
			return b.addStarted(ctx, g, user, num(1), parts[2], parts[3])
		})
	case "k":
		b.updateComponentMessage(i, "Nothing changed.", tcardRow(user))
	case "kt":
		b.updateComponentMessage(i, "Nothing changed.", tcardRowT(num(1), user))
	case "new":
		if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal,
			Data: &discordgo.InteractionResponseData{CustomID: b59Prefix + "nm:" + user, Title: "New tournament",
				Components: []discordgo.MessageComponent{textField("n", "Name", "", "Winter Cup", true, 60)}}}); err != nil {
			log.Printf("tournament name form: %v", err)
		}
	case "nm":
		if i.Type != discordgo.InteractionModalSubmit {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		name := strings.TrimSpace(formValue(i.ModalSubmitData(), "n"))
		b.deferPrivate(i)
		if name == "" {
			b.fillTCard(i, g, "-# The name can't be empty.")
			return
		}
		b.openDraft(i, g, tDraft{Mod: user, Guild: g.GuildID, Conf: DefaultConf(truncRunes(name, 60))}, "")
	case "df", "db", "dl", "dd", "dtm", "dmm":
		b.draftPick(i, parts[0], num(1), user)
	case "dt", "dm":
		b.draftForm(i, parts[0], num(1), user)
	case "dc":
		b.draftDone(i, g, num(1), user)
	case "ed":
		b.deferPrivate(i)
		ctx, cancel := b.ctx()
		t, msg := b.cardTournament(ctx, g, num(1), TStateSignup, TStateCheckIn, TStateRunning, TStateFinished)
		var ps []TPlayer
		var e TEvent
		if msg == "" {
			ps, _ = b.store.Players(ctx, t.ID)
			e, _ = b.store.TournamentEvent(ctx, t.ID)
		}
		cancel()
		if msg != "" {
			b.fillTCardT(i, g, num(1), 0, "-# "+msg)
			return
		}
		b.openDraft(i, g, tDraft{Mod: user, Guild: g.GuildID, TID: t.ID, Conf: confOf(t, e.StartsAt), Players: len(ps),
			Started: t.State == TStateRunning || t.State == TStateFinished}, "")
	case "pl":
		b.deferPrivate(i)
		b.showPlayers(i, g, num(1), "", 0)
	case "pa":
		b.addTPlayer(i, g, num(1), pickedValue(i))
	case "pd", "fp", "pc":
		if p, ok := pageOf(pickedValue(i)); ok {
			pages := []int{p, 0}
			if parts[0] == "pc" {
				pages = []int{0, p}
			}
			b.deferPrivate(i)
			b.showPlayers(i, g, num(1), "", 0, pages...)
			return
		}
		if parts[0] == "fp" {
			b.tcardPrompt(i, g, "fp", num(1))
			return
		}
		if parts[0] == "pc" {
			b.checkInTPlayer(i, g, num(1), pickedValue(i))
			return
		}
		b.removeTPlayer(i, g, num(1), pickedValue(i))
	case "st", "cx", "nr":
		b.tcardPrompt(i, g, parts[0], num(1))
	case "ny":
		b.updateComponentMessage(i, "Posting…", nil)
		b.mu.Lock()
		ctx, cancel := b.ctx()
		text := func() string {
			t, msg := b.cardTournament(ctx, g, num(1), TStateRunning)
			if msg != "" {
				return msg
			}
			if t.Round != int(num(2)) {
				return ChangedMeanwhileText
			}
			ms, err := b.store.TMatches(ctx, t.ID)
			if err != nil {
				return "Couldn't read the bracket. Try again in a minute."
			}
			return b.nextRoundLocked(ctx, g, user, t, ms)
		}()
		cancel()
		b.mu.Unlock()
		b.editComponentMessage(i, text, tcardRowT(num(1), user))
	case "sp", "sd":
		if p, ok := pageOf(pickedValue(i)); ok {
			b.deferPrivate(i)
			if parts[0] == "sd" {
				b.fillTCardAt(i, g, num(1), p, 0, "")
			} else {
				b.fillTCardAt(i, g, num(1), 0, p, "")
			}
			return
		}
		key, err := strconv.Atoi(pickedValue(i))
		if err != nil || key < 0 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.showSetCard(i, g, num(1), key, "")
	case "sx":
		b.extendSet(i, g, num(1), int(num(2)))
	case "sn", "sf", "sr":
		b.setPrompt(i, g, parts[0], num(1), int(num(2)), parts)
	case "sny":
		b.nudgeSet(i, g, num(1), int(num(2)))
	case "sy", "sz":
		hash := "0"
		if parts[0] == "sz" {
			hash = parts[5]
		}
		b.locked(i, func(ctx context.Context) (string, []discordgo.MessageComponent) {
			return b.setResult(ctx, g, user, num(1), int(num(2)), int(num(3)), int(num(4)), hash)
		})
	case "sg":
		b.locked(i, func(ctx context.Context) (string, []discordgo.MessageComponent) {
			return b.replaySet(ctx, g, user, num(1), int(num(2)), parts[3])
		})
	}
}

// pickSeeds: By rating / Random (so), or the place or the other player for a picked one (sq).
func (b *Bot) pickSeeds(i *discordgo.InteractionCreate, g *GuildConfig, kind string, tid int64, arg string) {
	b.deferPrivate(i)
	if p, ok := pageOf(pickedValue(i)); ok && kind == "sq" {
		b.showSeeds(i, g, tid, arg, "", 0, p)
		return
	}
	b.mu.Lock()
	ctx, cancel := b.ctx()
	mod := i.Member.User.ID
	note, text, undo := "", "", int64(0)
	var comps []discordgo.MessageComponent
	t, _ := b.cardTournament(ctx, g, tid, TStateRunning, TStateFinished)
	switch v := pickedValue(i); {
	case kind == "so":
		note, undo = b.setSeeding(ctx, g, mod, tid, map[string]string{"0": "elo", "1": "random"}[arg], "", 0)
	case t != nil:
		text, comps = b.swapSeeds(ctx, g, mod, tid, arg, v, "")
	default:
		place, _ := strconv.Atoi(v)
		note, undo = b.setSeeding(ctx, g, mod, tid, "manual", arg, place)
	}
	cancel()
	b.mu.Unlock()
	if text != "" {
		b.editReplyComps(i, text, comps)
		return
	}
	b.showSeeds(i, g, tid, "", "-# "+note, undo)
}

// tcardPrompt: Start…, Cancel tournament…, Next round… and "A player leaves" on the tournament card: the prompt in
// place (Start, Cancel and Remove are the batch 55 confirms).
func (b *Bot) tcardPrompt(i *discordgo.InteractionCreate, g *GuildConfig, kind string, tid int64) {
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	mod := i.Member.User.ID
	states := []string{TStateSignup, TStateCheckIn, TStateRunning}
	switch kind {
	case "st":
		states = []string{TStateSignup, TStateCheckIn}
	case "nr":
		states = []string{TStateRunning}
	case "fp":
		states = []string{TStateRunning, TStateFinished}
	}
	t, msg := b.cardTournament(ctx, g, tid, states...)
	if msg != "" {
		b.fillTCardT(i, g, tid, 0, "-# "+msg)
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		b.editReplyComps(i, "Couldn't read the tournament. Try again.", tcardRowT(tid, mod))
		return
	}
	switch kind {
	case "st":
		if len(ps) < 2 {
			b.fillTCardT(i, g, tid, 0, "-# A tournament needs at least 2 players.")
			return
		}
		text, yes := StartPrompt(t, ps)
		if yes == "" {
			b.fillTCardT(i, g, tid, 0, "-# "+text)
			return
		}
		b.editReplyComps(i, text, confirmRow(yes, discordgo.PrimaryButton, fmt.Sprintf("%sts:%d:%s:%s", b17Prefix, t.ID, t.State, mod),
			"Not yet", keepT(t.ID, mod)))
	case "cx":
		b.editReplyComps(i, CancelPromptText(t, len(ps)), confirmRow("Yes, cancel tournament", discordgo.DangerButton,
			fmt.Sprintf("%stc:%d:%s", b17Prefix, t.ID, mod), "Keep it", keepT(t.ID, mod)))
	case "fp":
		player := pickedValue(i)
		if msg := forfeitRefusal(ps, player); msg != "" || player == "" {
			if player == "" {
				msg = "Pick the player."
			}
			b.fillTCardT(i, g, tid, 0, "-# "+msg)
			return
		}
		name := b.quickName(g.GuildID, player)
		b.editReplyComps(i, fmt.Sprintf("**Remove %s from %s?** Their open sets are lost and they're out of the tournament.",
			mention(player), escapeName(t.Name)),
			confirmRow(label("Remove "+name), discordgo.DangerButton, fmt.Sprintf("%stf:%d:%s:%s", b17Prefix, t.ID, player, mod),
				label("Keep "+name), keepT(t.ID, mod)))
	case "nr":
		ms, err := b.store.TMatches(ctx, t.ID)
		if err != nil {
			b.editReplyComps(i, "Couldn't read the bracket. Try again in a minute.", tcardRowT(tid, mod))
			return
		}
		open, refusal := NextRoundOpen(t, ms)
		switch {
		case refusal != "":
			b.fillTCardT(i, g, tid, 0, "-# "+refusal)
			return
		case open != "":
			b.fillTCardT(i, g, tid, 0, "-# Round "+strconv.Itoa(t.Round)+" still has open sets: "+open+". Decide them first: pick a set above.")
			return
		}
		b.editReplyComps(i, fmt.Sprintf("**Start the next round of %s?** Round %d is done. The new sets are posted and their players pinged (after the last round, the tournament finishes).",
			escapeName(t.Name), t.Round),
			confirmRow("Next round", discordgo.PrimaryButton, fmt.Sprintf("%sny:%d:%d:%s", b59Prefix, t.ID, t.Round, mod), "Not now", keepT(tid, mod)))
	}
}

// setPrompt: Send a reminder, Remove a player… and a score on the set card: the prompt in place.
func (b *Bot) setPrompt(i *discordgo.InteractionCreate, g *GuildConfig, kind string, tid int64, key int, parts []string) {
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	mod := i.Member.User.ID
	st, m, msg := b.changeableSet(ctx, g, mod, tid, key)
	if msg == "" && kind != "sr" && m.State != TMPlayable {
		msg = fmt.Sprintf("Set %d is already decided.", key+1)
	}
	t := &st.T
	if msg != "" {
		b.editReplyComps(i, msg, tcardRowT(tid, mod))
		return
	}
	nameA, nameB := escapeName(b.quickName(g.GuildID, m.A)), escapeName(b.quickName(g.GuildID, m.B))
	switch kind {
	case "sn":
		b.editReplyComps(i, fmt.Sprintf("**Send a reminder for set %d?** The bot posts it in the set's thread and pings only %s and %s.", key+1, nameA, nameB),
			confirmRow("Send it", discordgo.PrimaryButton, setID("sny", tid, key, mod), "Not now", keepT(tid, mod)))
	case "sf":
		ps, err := b.store.Players(ctx, t.ID)
		if err != nil {
			b.editReplyComps(i, "Couldn't read the tournament. Try again.", tcardRowT(tid, mod))
			return
		}
		var row []discordgo.MessageComponent
		for _, p := range []struct{ id, name string }{{m.A, nameA}, {m.B, nameB}} {
			if forfeitRefusal(ps, p.id) == "" {
				row = append(row, discordgo.Button{Label: label("Remove " + p.name), Style: discordgo.DangerButton,
					CustomID: fmt.Sprintf("%stf:%d:%s:%s", b17Prefix, t.ID, p.id, mod)})
			}
		}
		row = append(row, discordgo.Button{Label: "Keep both", Style: discordgo.SecondaryButton, CustomID: keepT(tid, mod)})
		b.editReplyComps(i, fmt.Sprintf("**Who leaves %s?** Their open sets are lost and they're out of the tournament.", escapeName(t.Name)),
			[]discordgo.MessageComponent{discordgo.ActionsRow{Components: row}})
	case "sr":
		aw, _ := strconv.Atoi(parts[3])
		bw, _ := strconv.Atoi(parts[4])
		if !ValidSetScore(t.BestOf, aw, bw) {
			b.editReplyComps(i, StaleButtonText, tcardRowT(tid, mod))
			return
		}
		after, msg := PlanChange(st, b.now(), opResult(key, aw, bw, "mod:"+mod))
		if msg != "" {
			b.editReplyComps(i, msg, tcardRowT(tid, mod))
			return
		}
		text, comps := SetScorePrompt(t, m, nameA, nameB, aw, bw, mod, PlanLines(st, after, key, b.tName(g.GuildID)))
		b.editReplyComps(i, text, comps)
	}
}
