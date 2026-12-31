package main

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The rules of a tournament as settings (batch 198, owner: the organizer can customize everything). A new tournament has the
// usual rules; [More options…] on the create and edit card lists the others in groups. A menu picks the setting, the next one its
// value: no typing unless the value isn't listed.
//
//	x59:m0…m3:<draft>:<mod>       a setting picked (group 0–3)     x59:dm:<draft>:<mod>  the groups     x59:bk:<draft>:<mod>  the card
//	x59:mv:<draft>:<n>:<mod>      its value picked                 x59:mf:<draft>:<n>:<mod>  a typed one
//
// Not settings: tournaments are never rated; best of 1, 3 or 5; a set in Swiss without an opponent is a win; the champion's role
// goes to the newest champion of the server; a tournament needs 2 players.

// TRules: what TConfSnap doesn't have. The zero value of each is the usual rule, so tournaments and undos of before keep theirs.
type TRules struct {
	OneFinal    bool   `json:"one_final,omitempty"`     // no second grand final
	FinalBestOf int    `json:"final_best_of,omitempty"` // of both grand finals; 0 = like the other sets
	Ties        string `json:"ties,omitempty"`          // Swiss, round robin: what decides between equal points (Ties…)
	MaxPlayers  int    `json:"max_players,omitempty"`   // for sign-ups; 0 = no limit
	TimeOut     string `json:"time_out,omitempty"`      // "" = the ready player wins, TimeOutMods
	ExtraHours  int    `json:"extra_hours,omitempty"`   // what a mod's more time adds; 0 = 24
	AutoStart   bool   `json:"auto_start,omitempty"`    // it starts by itself
	Threads     string `json:"threads,omitempty"`       // "" = a private thread per set, ThreadsPublic, ThreadsNone
	Remind      string `json:"remind,omitempty"`        // "" = on the set post, RemindPing, RemindOff
	RemindHours int    `json:"remind_hours,omitempty"`  // the last reminder before the deadline; 0 = 1
}

const (
	TiesBattles   = "battles"   // battles won (round robin: minus lost), then the sets between them, then rating
	TiesOpponents = "opponents" // Swiss: the points of their opponents, then as usual
	TiesRating    = "rating"
	TimeOutMods   = "mods"
	ThreadsPublic = "public"
	ThreadsNone   = "none"
	RemindPing    = "ping"
	RemindOff     = "off"
)

// defaultRoundHours: how long a set of a new tournament has (owner 2026-12-31: 5 days).
const defaultRoundHours = 120

// bo: the best of that set m is played as; one that was decided before an edit keeps its own (also when one of its matches is
// corrected: opConf).
func (t *Tournament) bo(m *TMatch) int {
	if m.Bo > 0 {
		return m.Bo
	}
	return t.ruleBo(m)
}

// ruleBo: the best of for sets like m by the settings of now.
func (t *Tournament) ruleBo(m *TMatch) int {
	if t.Rules.FinalBestOf > 0 && (m.Bracket == BracketFinal || m.Bracket == BracketReset) {
		return t.Rules.FinalBestOf
	}
	return t.BestOf
}

// bestOfText: "best of 3", with the grand final's own ("best of 3, grand final best of 5").
func bestOfText(format string, bestOf int, r TRules) string {
	s := fmt.Sprintf("best of %d", bestOf)
	if format == FormatDoubleElim && r.FinalBestOf > 0 && r.FinalBestOf != bestOf {
		s += fmt.Sprintf(", grand final best of %d", r.FinalBestOf)
	}
	return s
}

func (r TRules) extra() time.Duration {
	if r.ExtraHours > 0 {
		return time.Duration(r.ExtraHours) * time.Hour
	}
	return 24 * time.Hour
}

// hoursText: "36 hours", "5 days".
func hoursText(h int) string {
	if h >= 48 && h%24 == 0 {
		return plural(h/24, "day", "days")
	}
	return plural(h, "hour", "hours")
}

// tiesText: the order between players with equal points, for the standings' title.
func tiesText(format, ties string) string {
	switch ties {
	case TiesBattles:
		return "tied players: battles first"
	case TiesOpponents:
		if format == FormatSwiss {
			return "tied players: their opponents' points first"
		}
	case TiesRating:
		return "tied players: rating first"
	}
	return "tied players: their own set first"
}

// ---------------------------------------------------------------- the settings

type tChoice struct{ v, label, desc string }

// tOption is one setting of the More options page.
type tOption struct {
	group       int
	label, desc string
	show        func(c *TConfSnap, started bool) bool // nil = always
	get         func(c *TConfSnap) string
	set         func(c *TConfSnap, v string)
	choices     []tChoice
	unit        string // typed too: "h" hours, "m" minutes, "n" a number ("" = only the choices)
	min, max    int
	zero        string                    // the value that 0 stands for ("" = 0 is a value of its own)
	say         func(c *TConfSnap) string // when it isn't the usual rule: what the cards say ("" = they say it elsewhere)
	players     bool                      // the sign-up post says it too
}

var tOptionGroups = []string{"Time…", "Players and start…", "Sets…", "Standings…"}

func numOpt(f func(c *TConfSnap) *int) (func(*TConfSnap) string, func(*TConfSnap, string)) {
	return func(c *TConfSnap) string { return strconv.Itoa(*f(c)) }, func(c *TConfSnap, v string) { *f(c), _ = strconv.Atoi(v) }
}

func strOption(f func(c *TConfSnap) *string) (func(*TConfSnap) string, func(*TConfSnap, string)) {
	return func(c *TConfSnap) string { return *f(c) }, func(c *TConfSnap, v string) { *f(c) = v }
}

func boolOpt(f func(c *TConfSnap) *bool) (func(*TConfSnap) string, func(*TConfSnap, string)) {
	return func(c *TConfSnap) string {
		if *f(c) {
			return "1"
		}
		return ""
	}, func(c *TConfSnap, v string) { *f(c) = v == "1" }
}

func hourChoices(zero string, hs ...int) []tChoice {
	var out []tChoice
	if zero != "" {
		out = append(out, tChoice{v: "0", label: zero})
	}
	for _, h := range hs {
		out = append(out, tChoice{v: strconv.Itoa(h), label: hoursText(h)})
	}
	return out
}

func minuteChoices(zero string, ms ...int) []tChoice {
	out := []tChoice{{v: "0", label: zero}}
	for _, m := range ms {
		out = append(out, tChoice{v: strconv.Itoa(m), label: minutesText(m, "")})
	}
	return out
}

func beforeStart(_ *TConfSnap, started bool) bool { return !started }
func hasTime(c *TConfSnap, _ bool) bool           { return c.RoundHours > 0 || c.NoShow > 0 }
func isDE(c *TConfSnap, _ bool) bool              { return c.Format == FormatDoubleElim }

// tOptions: every setting of the page, in its order.
var tOptions = func() []*tOption {
	var out []*tOption
	add := func(o tOption, get func(*TConfSnap) string, set func(*TConfSnap, string)) {
		o.get, o.set = get, set
		out = append(out, &o)
	}
	num := func(o tOption, f func(c *TConfSnap) *int) { g, s := numOpt(f); add(o, g, s) }
	str := func(o tOption, f func(c *TConfSnap) *string) { g, s := strOption(f); add(o, g, s) }
	yes := func(o tOption, f func(c *TConfSnap) *bool) { g, s := boolOpt(f); add(o, g, s) }

	num(tOption{group: 0, label: "Time for each set", desc: "How long two players have to play it", unit: "h", max: 720,
		choices: hourChoices("No time limit", 24, 48, 72, 120, 168, 336)}, func(c *TConfSnap) *int { return &c.RoundHours })
	num(tOption{group: 0, label: "Ready time", desc: "Minutes to select Ready after a set opens", unit: "m", max: 1440,
		choices: minuteChoices("Off", 15, 30, 60, 1440)}, func(c *TConfSnap) *int { return &c.NoShow })
	str(tOption{group: 0, label: "When the time is up", desc: "Who wins a set that nobody played", show: hasTime, players: true,
		choices: []tChoice{{"", "The player who is ready wins", "None or both ready: a mod decides"}, {TimeOutMods, "A mod decides", ""}},
		say:     func(c *TConfSnap) string { return "a mod decides when the time is up" }}, func(c *TConfSnap) *string { return &c.Rules.TimeOut })
	num(tOption{group: 0, label: "More time from a mod", desc: "What the button on a set adds", unit: "h", min: 1, max: 720, zero: "24",
		show:    func(c *TConfSnap, _ bool) bool { return c.RoundHours > 0 },
		choices: hourChoices("", 12, 24, 48, 72, 120),
		say:     func(c *TConfSnap) string { return "more time from a mod: " + hoursText(c.Rules.ExtraHours) }},
		func(c *TConfSnap) *int { return &c.Rules.ExtraHours })
	str(tOption{group: 0, label: "Reminder before the deadline", desc: "For the two players of a set",
		show: func(c *TConfSnap, _ bool) bool { return c.RoundHours > 0 },
		choices: []tChoice{{"", "On the set post, no ping", "At half the time, and shortly before the end"}, {RemindPing, "With a ping", "Shortly before the end"},
			{RemindOff, "No reminder", ""}},
		say: func(c *TConfSnap) string {
			return map[string]string{RemindPing: "reminder with a ping", RemindOff: "no reminders"}[c.Rules.Remind]
		}}, func(c *TConfSnap) *string { return &c.Rules.Remind })
	num(tOption{group: 0, label: "Last reminder", desc: "How long before the deadline it comes", unit: "h", min: 1, max: 168, zero: "1",
		show:    func(c *TConfSnap, _ bool) bool { return c.RoundHours > 0 && c.Rules.Remind != RemindOff },
		choices: hourChoices("", 1, 3, 6, 12, 24, 48),
		say: func(c *TConfSnap) string {
			return "last reminder " + hoursText(c.Rules.RemindHours) + " before the deadline"
		}},
		func(c *TConfSnap) *int { return &c.Rules.RemindHours })

	num(tOption{group: 1, label: "Most players", desc: "Sign-ups are full then. Mods can still add somebody", unit: "n", min: 2, max: 512, show: beforeStart,
		choices: []tChoice{{v: "0", label: "No limit"}, {v: "8", label: "8"}, {v: "16", label: "16"}, {v: "32", label: "32"}, {v: "64", label: "64"}}, players: true,
		say: func(c *TConfSnap) string { return fmt.Sprintf("at most %d players", c.Rules.MaxPlayers) }}, func(c *TConfSnap) *int { return &c.Rules.MaxPlayers })
	num(tOption{group: 1, label: "Check-in before the start", desc: "Who doesn't check in is left out", unit: "m", max: 1440, show: beforeStart,
		choices: minuteChoices("None", 15, 30, 60)}, func(c *TConfSnap) *int { return &c.CheckIn })
	yes(tOption{group: 1, label: "Who starts it", desc: "A mod, or it starts by itself", show: beforeStart,
		choices: []tChoice{{"", "A mod", "The mods get a note when it's time"}, {"1", "It starts by itself", "At the start time, or when sign-ups close"}}},
		func(c *TConfSnap) *bool { return &c.Rules.AutoStart })
	str(tOption{group: 1, label: "Seeds", desc: "Who plays whom first. By hand: Players, then Seeds…", show: beforeStart,
		choices: []tChoice{{"elo", "By rating", "Ties are drawn"}, {"random", "Random", ""}}}, func(c *TConfSnap) *string { return &c.Seeding })

	num(tOption{group: 2, label: "Best of in the grand final", desc: "Longer or shorter than the other sets", show: isDE,
		choices: []tChoice{{v: "0", label: "Like the other sets"}, {v: "1", label: "Best of 1"}, {v: "3", label: "Best of 3"}, {v: "5", label: "Best of 5"}}},
		func(c *TConfSnap) *int { return &c.Rules.FinalBestOf })
	yes(tOption{group: 2, label: "Second grand final", desc: "If the player who lost a set before wins the first one", show: isDE,
		choices: []tChoice{{"", "Yes", "Everybody is out only after 2 lost sets"}, {"1", "No", "One grand final decides"}}, players: true,
		say: func(c *TConfSnap) string { return "one grand final" }}, func(c *TConfSnap) *bool { return &c.Rules.OneFinal })
	str(tOption{group: 2, label: "Where a set is posted", desc: "For sets that open from now on",
		choices: []tChoice{{"", "In a private thread", "For its two players and the mods"}, {ThreadsPublic, "In a public thread", "Everybody can read it"},
			{ThreadsNone, "In the channel", "No thread"}},
		say: func(c *TConfSnap) string {
			return map[string]string{ThreadsPublic: "public threads", ThreadsNone: "no threads"}[c.Rules.Threads]
		}}, func(c *TConfSnap) *string { return &c.Rules.Threads })

	num(tOption{group: 3, label: "Swiss rounds", desc: "How many rounds are played", unit: "n", min: 1, max: 15,
		show:    func(c *TConfSnap, _ bool) bool { return c.Format == FormatSwiss },
		choices: []tChoice{{v: "0", label: "By the number of players"}, {v: "3", label: "3"}, {v: "4", label: "4"}, {v: "5", label: "5"}, {v: "6", label: "6"}, {v: "7", label: "7"}}},
		func(c *TConfSnap) *int { return &c.SwissRounds })
	str(tOption{group: 3, label: "Equal points", desc: "What decides who is first", players: true,
		show: func(c *TConfSnap, _ bool) bool { return c.Format != FormatDoubleElim },
		choices: []tChoice{{"", "The sets between them", "Then battles, then rating"}, {TiesBattles, "Battles", "Then the sets between them, then rating"},
			{TiesOpponents, "Their opponents' points", "Swiss only. Then as usual"}, {TiesRating, "Rating", ""}},
		say: func(c *TConfSnap) string {
			if c.Rules.Ties == TiesOpponents && c.Format != FormatSwiss {
				return "" // it doesn't count there
			}
			return "equal points: " + map[string]string{TiesBattles: "battles", TiesOpponents: "the opponents' points", TiesRating: "rating"}[c.Rules.Ties] + " first"
		}}, func(c *TConfSnap) *string { return &c.Rules.Ties })
	return out
}()

// usual: the value of a tournament where nobody changed it.
func (o *tOption) usual() string {
	c := DefaultConf("")
	return o.value(&c)
}

// value: the option's value in c.
func (o *tOption) value(c *TConfSnap) string {
	if v := o.get(c); v != "0" || o.zero == "" {
		return v
	}
	return o.zero
}

// put sets the option in c.
func (o *tOption) put(c *TConfSnap, v string) {
	if o.zero != "" && v == o.zero {
		v = "0"
	}
	o.set(c, v)
}

// text: value v in words.
func (o *tOption) text(v string) string {
	for _, ch := range o.choices {
		if ch.v == v {
			return ch.label
		}
	}
	n, err := strconv.Atoi(v)
	switch {
	case err != nil:
		return "By hand" // the seeds
	case o.unit == "h":
		return hoursText(n)
	case o.unit == "m":
		return minutesText(n, "")
	}
	return v
}

func (o *tOption) shown(c *TConfSnap, started bool) bool { return o.show == nil || o.show(c, started) }

// valid: v can be picked or typed for the option.
func (o *tOption) valid(v string) bool {
	for _, ch := range o.choices {
		if ch.v == v {
			return true
		}
	}
	n, err := strconv.Atoi(v)
	return err == nil && o.unit != "" && n >= max(o.min, 1) && n <= o.max
}

var amountRe = regexp.MustCompile(`^(\d{1,4}) *([a-z]*)$`)

// typed: what somebody typed for the option ("5 days", "36 hours", "30 min", "12"; without a unit its own one).
func (o *tOption) typed(s string) (string, bool) {
	m := amountRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return "", false
	}
	n, _ := strconv.Atoi(m[1])
	minutes := map[string]int{"m": 1, "min": 1, "mins": 1, "minute": 1, "minutes": 1, "h": 60, "hr": 60, "hrs": 60, "hour": 60, "hours": 60,
		"d": 1440, "day": 1440, "days": 1440, "w": 7 * 1440, "week": 7 * 1440, "weeks": 7 * 1440}[m[2]]
	if m[2] != "" {
		if minutes == 0 || o.unit == "n" {
			return "", false
		}
		n *= minutes
		if o.unit == "h" {
			if n%60 != 0 {
				return "", false
			}
			n /= 60
		}
	}
	v := strconv.Itoa(n)
	return v, o.valid(v)
}

// typedHint: what can be typed.
func (o *tOption) typedHint() string {
	lo := max(o.min, 1)
	switch o.unit {
	case "h":
		return fmt.Sprintf("For example 5 days or 36 hours, at most %s.", hoursText(o.max))
	case "m":
		return fmt.Sprintf("For example 45 minutes or 2 hours, at most %s.", minutesText(o.max, ""))
	}
	return fmt.Sprintf("A number from %d to %d.", lo, o.max)
}

// rulesText: the settings of c that aren't the usual rules, for the cards; players: only what the players need to know.
func rulesText(c TConfSnap, players bool) string {
	var out []string
	for _, o := range tOptions {
		if o.say == nil || players && !o.players || o.value(&c) == o.usual() {
			continue
		}
		if o.show != nil && !o.show(&c, false) {
			continue
		}
		if s := o.say(&c); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, " · ")
}

// openRulesText is rulesText before the start, with what is known only then: the Swiss rounds, and for the mods the seeds.
func openRulesText(c TConfSnap, players bool) string {
	var out []string
	if c.Format == FormatSwiss && c.SwissRounds > 0 {
		out = append(out, plural(c.SwissRounds, "Swiss round", "Swiss rounds"))
	}
	if s := map[string]string{"random": "random seeds", "manual": "seeds set by the mods"}[c.Seeding]; s != "" && !players {
		out = append(out, s)
	}
	if s := rulesText(c, players); s != "" {
		out = append(out, s)
	}
	return strings.Join(out, " · ")
}

// ---------------------------------------------------------------- the pages

func draftIDn(kind string, key int64, n int, mod string) string {
	return fmt.Sprintf("%s%s:%d:%d:%s", b59Prefix, kind, key, n, mod)
}

// MorePage: [More options…]: every setting with its value, in a menu per group.
func MorePage(d tDraft, key int64, note string) (string, []discordgo.MessageComponent) {
	lines := []string{"**More options: " + escapeName(d.Conf.Name) + "**", "Pick what to change. Everything else stays as it is."}
	if note != "" {
		lines = append(lines, note)
	}
	var comps []discordgo.MessageComponent
	for g, ph := range tOptionGroups {
		var opts []discordgo.SelectMenuOption
		for n, o := range tOptions {
			if o.group == g && o.shown(&d.Conf, d.Started) {
				opts = append(opts, discordgo.SelectMenuOption{Label: label(o.label + ": " + o.text(o.value(&d.Conf))), Description: o.desc, Value: strconv.Itoa(n)})
			}
		}
		if len(opts) > 0 {
			comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
				CustomID: draftID("m"+strconv.Itoa(g), key, d.Mod), Placeholder: ph, Options: opts}}})
		}
	}
	return strings.Join(lines, "\n"), append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Back", Style: discordgo.PrimaryButton, CustomID: draftID("bk", key, d.Mod)}}})
}

// optionPage: the values of setting n.
func optionPage(d tDraft, key int64, n int) (string, []discordgo.MessageComponent) {
	o := tOptions[n]
	cur := o.value(&d.Conf)
	var opts []discordgo.SelectMenuOption
	known := false
	for _, ch := range o.choices {
		if ch.v == TiesOpponents && d.Conf.Format != FormatSwiss {
			continue
		}
		known = known || ch.v == cur
		opts = append(opts, discordgo.SelectMenuOption{Label: ch.label, Description: ch.desc, Value: "v" + ch.v, Default: ch.v == cur})
	}
	if !known {
		opts = append([]discordgo.SelectMenuOption{{Label: o.text(cur), Value: "v" + cur, Default: true}}, opts...)
	}
	if o.unit != "" {
		opts = append(opts, discordgo.SelectMenuOption{Label: "Type another…", Value: "type", Description: o.typedHint()})
	}
	return fmt.Sprintf("**%s**\n%s. Now: %s.", o.label, o.desc, o.text(cur)), []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
			CustomID: draftIDn("mv", key, n, d.Mod), Placeholder: o.label, Options: opts}}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Back", Style: discordgo.SecondaryButton, CustomID: draftID("dm", key, d.Mod)}}}}
}

// moreOptions: every press on these pages (dm, bk, m0–m3, mv, mf).
func (b *Bot) moreOptions(i *discordgo.InteractionCreate, kind string, key int64, n int, mod string) {
	d, ok := b.b59.get(key, mod, b.now())
	if !ok {
		b.replyEphemeral(i, StaleDraftText)
		return
	}
	pick, note := pickedValue(i), ""
	switch kind {
	case "bk":
		text, comps := DraftCard(d, key, b.now(), b.zone(), "")
		b.respondComps(i, text, comps)
		return
	case "m0", "m1", "m2", "m3":
		at, err := strconv.Atoi(pick)
		if err != nil || at < 0 || at >= len(tOptions) {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		text, comps := optionPage(d, key, at)
		b.respondComps(i, text, comps)
		return
	case "mv", "mf":
		if n < 0 || n >= len(tOptions) {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		o := tOptions[n]
		v, isValue := strings.CutPrefix(pick, "v")
		ok := isValue && (o.valid(v) || v == o.value(&d.Conf))
		if kind == "mv" && pick == "type" {
			if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal,
				Data: &discordgo.InteractionResponseData{CustomID: draftIDn("mf", key, n, mod), Title: truncRunes(o.label, 45),
					Components: []discordgo.MessageComponent{textField("v", o.label, "", o.typedHint(), true, 20)}}}); err != nil {
				log.Printf("tournament option form: %v", err)
			}
			return
		}
		if kind == "mf" {
			if i.Type != discordgo.InteractionModalSubmit {
				b.replyEphemeral(i, StaleButtonText)
				return
			}
			if v, ok = o.typed(formValue(i.ModalSubmitData(), "v")); !ok {
				note = "-# " + o.label + ": that can't be read. " + o.typedHint()
			}
		} else if !ok {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		if ok {
			o.put(&d.Conf, v)
			b.b59.put(key, d)
			note = "-# " + o.label + ": " + o.text(o.value(&d.Conf)) + "."
			if o.label == "Who starts it" && d.Conf.Rules.AutoStart && d.Conf.Deadline.IsZero() && d.Conf.StartsAt.IsZero() {
				note = "-# It needs a start time: **Back**, then **Name and times…**."
			}
		}
	}
	text, comps := MorePage(d, key, note)
	b.respondComps(i, text, comps)
}

// ---------------------------------------------------------------- starts by itself

// autoAt: when a tournament with these settings starts, or opens its check-in, by itself: check-in ends at the start time; without a
// start time it is the sign-up deadline. Zero = it doesn't. Only a time that was still ahead when it was set (AutoFrom) counts, so a
// start that was undone, or an edit after the time, starts nothing. Sign-ups are never closed right after they opened.
func (c TConfSnap) autoAt() time.Time {
	at := c.StartsAt
	if at.IsZero() {
		at = c.Deadline
	} else if in := at.Add(-time.Duration(c.CheckIn) * time.Minute); c.CheckIn > 0 && in.After(c.AutoFrom.Add(5*time.Minute)) {
		at = in
	}
	if !c.Rules.AutoStart || !at.After(c.AutoFrom) {
		return time.Time{}
	}
	return at
}

// autoFrom: AutoFrom after an edit of was to now at a time.
func autoFrom(was, now TConfSnap, at time.Time) time.Time {
	now.AutoFrom = was.AutoFrom
	if now.autoAt().Equal(was.autoAt()) {
		return was.AutoFrom
	}
	return at
}

// schedule: when sign-ups really close (check-in and a start by itself close them too) and when it starts (zero = open), for
// everything that shows them. auto: it starts by itself.
func (c TConfSnap) schedule() (closeAt, start time.Time, auto bool) {
	at := c.autoAt()
	if at.IsZero() {
		return c.Deadline, c.StartsAt, false
	}
	if closeAt = c.Deadline; closeAt.IsZero() || at.Before(closeAt) {
		closeAt = at
	}
	return closeAt, at.Add(time.Duration(c.CheckIn) * time.Minute), true
}

// autoStart starts t, or opens its check-in, without a mod, as planned for at; the answer is why not. Caller holds b.mu.
func (b *Bot) autoStart(ctx context.Context, t *Tournament, at time.Time) string {
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		return "its players couldn't be read"
	}
	if len(ps) < 2 {
		return "it needs at least 2 players"
	}
	act := ModAction{Guild: t.GuildID, Kind: ActTState, Target: strconv.FormatInt(t.ID, 10), Before: b.fullSnap(ctx, t), After: &ActSnap{}} // as the start after check-in
	if t.CheckInMinutes > 0 {
		from := b.now()
		if from.Sub(at) < 5*time.Minute { // so that it starts at the time that is shown; not when the bot was away
			from = at
		}
		if !b.openCheckIn(ctx, t, ps, from) {
			return "the check-in message couldn't be posted"
		}
		b.modAct(ctx, false, act, fmt.Sprintf("Check-in for **%s** opened by itself.", escapeName(t.Name)))
		return ""
	}
	if msg := b.startTournament(ctx, t, ps); msg != "" {
		return "it couldn't be saved"
	}
	b.modAct(ctx, false, act, fmt.Sprintf("**%s** started by itself with %d players.", escapeName(t.Name), len(ps)))
	return ""
}

// readyNote: who selected Ready, when only one did (a mod decides then).
func readyNote(m *TMatch) string {
	switch {
	case m.ReadyA && !m.ReadyB:
		return " Only " + mention(m.A) + " was ready."
	case m.ReadyB && !m.ReadyA:
		return " Only " + mention(m.B) + " was ready."
	}
	return ""
}

// dueText: the last reminder as a ping.
func dueText(t *Tournament, m *TMatch) string {
	return fmt.Sprintf("%s %s please play set %d of **%s** by %s (%s).", mention(m.A), mention(m.B), m.Key+1, escapeName(t.Name), ts(m.Deadline, "f"), ts(m.Deadline, "R"))
}

// reminderStep is ReminderStep with t's settings.
func (t *Tournament) reminderStep(m *TMatch, now time.Time) int {
	if t.Rules.Remind == RemindOff {
		return 0
	}
	lead := time.Hour
	if t.Rules.RemindHours > 0 {
		lead = time.Duration(t.Rules.RemindHours) * time.Hour
	}
	if half := m.Deadline.Sub(m.PlayableAt) / 2; (t.Rules.RemindHours > 0 || t.Rules.Remind == RemindPing) && !m.PlayableAt.IsZero() && half < lead {
		lead = half // not right after the set opened
	}
	return reminderStepAt(m, now, lead)
}
