package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Mod dashboard (batch 17c, owner-approved). `/setup mod_dashboard:#channel` (Manage Server; batch 21: any approved
// server, one dashboard per server) keeps ONE message there that edits itself: open disputes (all of them: mods of
// every server can settle them), tournament sets waiting on the mods (deadline passed or tied), double no-shows,
// pending restore R-codes and the integrity flags of the last 7 days. Each item has a button that opens the right
// action privately (the server's mods; tournament buttons: that server's tournament mods): a dispute
// shows the mod-queue choices, a set offers "<player> takes the set", an R-code shows its candidates with
// "Resolve onto …" (then the usual confirm prompt), integrity shows the week's summary.
//
// Batch 43 (owner: "A lot of mod stuff is weird and confusing for them ... Ease of use and understanding is key"):
// "Nothing needs you right now." when empty; otherwise a count and only the non-empty sections in plain words (Score
// disagreements, Tournament matches needing a decision, Neither player showed up, Friend-code restore requests,
// Unusual matches), one line per item, Decide/Review buttons, the Mod tools menu. No regulars count (owner:
// /mod bot regulars), no "Updated" line, no "didn't answer" line.
//
// Edits are debounced: a mod action (anything posted to the mod log) or a new dispute asks for a refresh, which runs
// dashDebounce later, once for every request in between; a refresh every dashEvery picks up what the bot isn't told
// about (new R-codes, deadlines). The message is edited only when what it shows changed; when it was deleted a new
// one is posted. Kept in meta (`dashboard_channel:<guild>`, `dashboard_msg:<guild>`); no schema change. Each
// server's dashboard lists that server's tournament (tournaments stay single-server). Never pings.
//
// Batch 198 (owner: yes): an edit doesn't make the channel unread, so when something new needs a mod, the dashboard also moves
// to the bottom of its channel, once for everything within a minute (dash_move.go, sticky.go).

const (
	dashDebounce = 10 * time.Second
	dashEvery    = 5 * time.Minute
	dashButtons  = 20 // Discord: 5 rows of 5; batch 57: 4 rows, the 5th is the Mod tools menu
	dashShown    = 10 // lines per section
	// dashCheckEvery (batch 52, bot audit UX-7): how often an unchanged dashboard is checked to still exist
	dashCheckEvery = 30 * time.Minute
)

// dashState: whether any server has a dashboard (cached), the pending debounced refresh and what each server's
// dashboard last showed.
type dashState struct {
	mu     sync.Mutex
	loaded bool
	any    bool // some server has a dashboard channel
	timer  *time.Timer
	hash   map[string]string // guild -> hash of what was last shown
	run    sync.Mutex        // one refresh at a time

	seen map[string]time.Time // guild -> when its dashboard message was last seen to exist (batch 52, UX-7)

	setup map[string]setupCheck // guild -> what the bot lost there (lost198.go)
}

// DashSet is a tournament set waiting on the mods.
type DashSet struct {
	T    *Tournament
	M    *TMatch
	Why  string
	Kind string // "wait" (deadline or tie) or "noshow"
}

// DashData is what the dashboard shows.
type DashData struct {
	Disputes  []*Match
	Sets      []DashSet
	Reviews   []RestoreReview
	Lost      []string          // what the bot lost in this server (lost198.go)
	Integrity *IntegrityReport  // nil = the summary is off
	Names     map[string]string // batch 43: Discord id -> display name (plain text); missing = a mention
	Unread    []string          // the kinds of item (dashKeys) whose source didn't answer: what they had stays known
	Now       time.Time
}

// DashSets: the open sets of t the mods were told about.
func DashSets(t *Tournament, ms []*TMatch) []DashSet {
	var out []DashSet
	for _, m := range ms {
		if m.State != TMPlayable {
			continue
		}
		switch {
		case m.NoShowFlagged && m.ReadyA != m.ReadyB: // a mod decides these when the tournament says so
			out = append(out, DashSet{t, m, "only one player was ready", "wait"})
		case m.NoShowFlagged:
			out = append(out, DashSet{t, m, "neither player showed up", "noshow"})
		case m.TieFlagged:
			out = append(out, DashSet{t, m, fmt.Sprintf("tied %d–%d", m.AWins, m.BWins), "wait"})
		case m.Flagged:
			out = append(out, DashSet{t, m, "time ran out", "wait"})
		}
	}
	return out
}

// originShown: how many pairs on one console or home Wi-Fi the dashboard names.
const originShown = 3

// suspiciousLines: the integrity flags as plain sentences (nil = nothing flagged). Batch 43 (owner:
// "ease of use and understanding is key"): what was seen and what to look for. name: a player's name for the line.
func suspiciousLines(r IntegrityReport, name func(string) string) []string {
	var out []string
	for k, p := range r.SameOrigin {
		if k == originShown {
			out = append(out, plural(len(r.SameOrigin)-k, "more pair", "more pairs")+" on one console or home Wi-Fi")
			break
		}
		out = append(out, fmt.Sprintf("%s and %s: %s from one console or home Wi-Fi", name(p.A), name(p.B), plural(p.N, "match", "matches")))
	}
	for _, c := range []struct {
		n         int
		one, many string
	}{
		{len(r.Pairs), "1 pair played each other unusually often", "%d pairs played each other unusually often"},
		{len(r.OneSided), "1 pair where one player wins nearly every match", "%d pairs where one player wins nearly every match"},
		{len(r.Focus), "1 player plays almost only one opponent", "%d players play almost only one opponent"},
		{len(r.Bursts), "1 player gave many scores within minutes", "%d players gave many scores within minutes"},
		{len(r.Disputes), "1 player with several scores that went to the mods", "%d players with several scores that went to the mods"},
		{len(r.LostDisputes), "1 player whose score the mods didn't use, several times", "%d players whose score the mods didn't use, several times"},
	} {
		switch {
		case c.n == 1:
			out = append(out, c.one)
		case c.n > 1:
			out = append(out, fmt.Sprintf(c.many, c.n))
		}
	}
	return out
}

// name: a player's display name as plain text (a mention when the name isn't known).
func (d DashData) name(id string) string {
	if n := strings.TrimSpace(d.Names[id]); n != "" {
		return escapeName(n)
	}
	return mention(id)
}

// label: a player's name for a button (plain; "a player" when the name isn't known).
func (d DashData) label(id string) string {
	if n := strings.TrimSpace(d.Names[id]); n != "" {
		return n
	}
	return "a player"
}

// decideLabel: "Decide score: Nate vs Tyra" / "Decide tournament: Nate vs Tyra" (owner: the two kinds must be told
// apart when the same players have both). Long names are cut so the label stays within Discord's 80 characters.
func decideLabel(kind, a, b string) string {
	room := (80 - len([]rune(kind+": "+" vs "))) / 2
	return label(kind + ": " + truncRunes(a, room) + " vs " + truncRunes(b, room))
}

// dashItem is one line of the dashboard with its button (nil = no button).
type dashItem struct {
	line   string
	button *discordgo.Button
}

// dashSection is one titled part of the dashboard.
type dashSection struct {
	title string
	items []dashItem
}

// dashSections: the non-empty sections in order (batch 43, owner-approved names).
func dashSections(d DashData) []dashSection {
	var out []dashSection
	add := func(title string, items []dashItem) {
		if len(items) > 0 {
			out = append(out, dashSection{title, items})
		}
	}
	var items []dashItem
	for _, m := range d.Disputes {
		l := d.name(m.A) + " and " + d.name(m.B) + " gave " + DisagreeWhat(m.Report.ClaimA, m.Report.ClaimB) // batch 44: or tiers
		if m.Report.DisputedBy != "" {
			other := m.A
			if m.Report.DisputedBy == m.A {
				other = m.B
			}
			l = d.name(m.Report.DisputedBy) + " says the " + autoScoreBy(m) + " score vs " + d.name(other) + " is wrong"
		}
		if !m.Report.DisputedAt.IsZero() {
			l += " · " + ts(m.Report.DisputedAt, "R")
			if d.Now.Sub(m.Report.DisputedAt) >= 48*time.Hour {
				l += " · waiting over 2 days"
			}
		}
		items = append(items, dashItem{l, &discordgo.Button{Label: decideLabel("Decide score", d.label(m.A), d.label(m.B)),
			Style: discordgo.PrimaryButton, CustomID: fmt.Sprintf("%sdd:%d", b17Prefix, m.ID)}})
	}
	add("**Scores to decide**", items)
	for _, kind := range []struct{ kind, title string }{{"wait", "Tournament sets to decide"}, {"noshow", "Neither player showed up"}} {
		items = nil
		for _, s := range d.Sets {
			if s.Kind != kind.kind {
				continue
			}
			l := escapeName(s.T.Name) + ": " + d.name(s.M.A) + " vs " + d.name(s.M.B)
			if s.Kind == "wait" {
				l += " · " + s.Why
			}
			items = append(items, dashItem{l, &discordgo.Button{Label: decideLabel("Decide set", d.label(s.M.A), d.label(s.M.B)),
				Style: discordgo.PrimaryButton, CustomID: fmt.Sprintf("%sdt:%d:%d", b17Prefix, s.T.ID, s.M.Key)}})
		}
		add("**"+kind.title+"**", items)
	}
	items = nil
	for _, r := range d.Reviews { // the typed in-game name stays off this (persistent) message: it is the player's claim
		line, lbl := "A player lost their friend code (new save) · "+ts(r.CreatedAt, "R"), "Review"
		if len(d.Reviews) > 1 { // the number the player got tells them apart
			line, lbl = fmt.Sprintf("%s: a player lost their friend code (new save) · %s", refText(r.ID), ts(r.CreatedAt, "R")), "Review "+refText(r.ID)
		}
		items = append(items, dashItem{line, &discordgo.Button{Label: lbl, Style: discordgo.SecondaryButton,
			CustomID: fmt.Sprintf("%sdr:%d", b17Prefix, r.ID)}})
	}
	add("**Friend-code restore requests**", items)
	items = nil
	for k, l := range d.Lost {
		it := dashItem{line: l}
		if k == 0 {
			it.button = &discordgo.Button{Label: "Check the setup", Style: discordgo.SecondaryButton, CustomID: b57Prefix + "go:setup"}
		}
		items = append(items, it)
	}
	add("**The bot's setup**", items)
	if d.Integrity != nil {
		items = nil
		for k, l := range suspiciousLines(*d.Integrity, d.name) {
			it := dashItem{line: l}
			if k == 0 {
				it.button = &discordgo.Button{Label: UnusualLabel, Style: discordgo.SecondaryButton, CustomID: b17Prefix + "di"}
			}
			items = append(items, it)
		}
		add("**Unusual matches this week** (only to look at)", items)
	}
	return out
}

// UnusualLabel: the button for the week's unusual matches.
const UnusualLabel = "Unusual matches: details"

// dashCount: how many things need the mods; the setup is one. The unusual matches don't count: nobody can clear them.
func dashCount(d DashData) int {
	return len(d.Disputes) + len(d.Sets) + len(d.Reviews) + min(1, len(d.Lost))
}

// DashEmptyText: the whole dashboard when nothing needs the mods (batch 43).
const DashEmptyText = "**Mod dashboard**\nNothing needs you right now."

// DashboardText: the dashboard message. Batch 43 (owner: "ease of use and understanding is key"): the empty state is
// two lines; otherwise a count, then only the sections that have something, one plain line per item (names and how
// long ago; no match or save numbers). The buttons are DashboardButtons.
func DashboardText(d DashData) string {
	var b strings.Builder
	if n := dashCount(d); n == 0 {
		b.WriteString(DashEmptyText)
	} else {
		fmt.Fprintf(&b, "**Mod dashboard · %s**", plural(n, "thing needs you", "things need you"))
	}
	for _, sec := range dashSections(d) {
		b.WriteString("\n\n" + sec.title)
		for k, it := range sec.items {
			if k == dashShown {
				fmt.Fprintf(&b, "\n… and %d more", len(sec.items)-dashShown)
				break
			}
			b.WriteString("\n• " + it.line)
		}
	}
	return truncRunes(b.String(), 1900)
}

// DashboardButtons: one button per item, in the text's order (Decide, Review, details), at most dashButtons.
//
// Batch 52 (bot audit UX-6): only items whose line is shown (the first dashShown of a section) get a button, and
// the dashButtons places are shared out one per section in turn, so a busy section can't take every button.
func DashboardButtons(d DashData) []discordgo.MessageComponent {
	var per [][]discordgo.Button
	for _, sec := range dashSections(d) {
		var bs []discordgo.Button
		for k, it := range sec.items {
			if k == dashShown {
				break
			}
			if it.button != nil {
				bs = append(bs, *it.button)
			}
		}
		per = append(per, bs)
	}
	take := make([]int, len(per))
	for left, more := dashButtons, true; left > 0 && more; {
		more = false
		for k := range per {
			if left > 0 && take[k] < len(per[k]) {
				take[k]++
				left--
				more = true
			}
		}
	}
	var bs []discordgo.Button
	for k := range per {
		bs = append(bs, per[k][:take[k]]...)
	}
	rows := []discordgo.MessageComponent{}
	for k := 0; k < len(bs); k += 5 {
		var row []discordgo.MessageComponent
		for _, x := range bs[k:min(k+5, len(bs))] {
			row = append(row, x)
		}
		rows = append(rows, discordgo.ActionsRow{Components: row})
	}
	return rows
}

// dashData gathers what server g's dashboard shows. A source that doesn't answer is left out (batch 43: the journal
// has it; no "didn't answer" line in Discord).
func (b *Bot) dashData(ctx context.Context, g *GuildConfig) DashData {
	d := DashData{Now: b.now(), Names: map[string]string{}}
	if ms, err := b.store.DisputedMatches(ctx); err == nil {
		sort.Slice(ms, func(i, j int) bool { return ms[i].Report.DisputedAt.Before(ms[j].Report.DisputedAt) })
		d.Disputes = ms
	} else {
		d.Unread = append(d.Unread, dashKeyScore)
	}
	if t, err := b.store.ActiveTournament(ctx, g.GuildID); err != nil {
		d.Unread = append(d.Unread, dashKeySet)
	} else if t != nil && t.State == TStateRunning {
		if ms, err := b.store.TMatches(ctx, t.ID); err == nil {
			d.Sets = DashSets(t, ms)
		} else {
			d.Unread = append(d.Unread, dashKeySet)
		}
	}
	if rs, err := b.api.RestoreReviews(ctx, restoreReviewsShown); err == nil {
		d.Reviews = rs
	} else if !notOffered(err) {
		log.Printf("mod dashboard: restore requests: %v", err)
		d.Unread = append(d.Unread, dashKeyRestore)
	}
	lost, ok := b.lostIn(ctx, g)
	if d.Lost = lost; !ok {
		d.Unread = append(d.Unread, dashKeyLost)
	}
	if cfg := b.cfg(); cfg.Integrity.On() {
		if ms, err := b.unhandledMatches(ctx, b.now().Add(-7*24*time.Hour)); err == nil {
			r := Integrity(ms, cfg.Integrity.Thresholds())
			d.Integrity = &r
		}
	}
	known := func(id string) {
		if n := b.quickName(g.GuildID, id); !strings.HasPrefix(n, "player ") { // not a stand-in: the line shows a mention then
			d.Names[id] = n
		}
	}
	for _, m := range d.Disputes {
		known(m.A)
		known(m.B)
	}
	for _, s := range d.Sets {
		known(s.M.A)
		known(s.M.B)
	}
	if d.Integrity != nil {
		for _, p := range d.Integrity.SameOrigin[:min(originShown, len(d.Integrity.SameOrigin))] {
			known(p.A)
			known(p.B)
		}
	}
	return d
}

// pokeDashboard asks for a refresh dashDebounce from now (one for every request in between). Nothing happens while
// no server has a dashboard (or before the first dashboardTick has read them).
func (b *Bot) pokeDashboard() {
	b.dash.mu.Lock()
	defer b.dash.mu.Unlock()
	if !b.dash.loaded || !b.dash.any || b.dash.timer != nil {
		return
	}
	b.dash.timer = time.AfterFunc(dashDebounce, func() {
		b.dash.mu.Lock()
		b.dash.timer = nil
		b.dash.mu.Unlock()
		safely("mod dashboard refresh", b.refreshDashboard)
	})
}

// dashboardTick (every dashEvery): reads which servers have a dashboard and refreshes them.
func (b *Bot) dashboardTick() {
	if b.store == nil {
		return
	}
	ctx, cancel := b.ctx()
	any := false
	for _, g := range b.guildList() {
		ch, err := b.store.Meta(ctx, "dashboard_channel:"+g.GuildID)
		if err != nil {
			cancel()
			return
		}
		any = any || ch != ""
	}
	cancel()
	b.dash.mu.Lock()
	b.dash.loaded, b.dash.any = true, any
	b.dash.mu.Unlock()
	b.refreshDashboard()
	b.restoreNotes()
}

// refreshDashboard refreshes every server's dashboard (refreshDashboardIn).
func (b *Bot) refreshDashboard() {
	b.dash.run.Lock()
	defer b.dash.run.Unlock()
	for _, g := range b.guildList() {
		g := g
		b.refreshDashboardIn(&g)
	}
}

// refreshDashboardIn edits server g's dashboard when what it shows changed (posts it when there is none or it was
// deleted). Caller holds b.dash.run.
func (b *Bot) refreshDashboardIn(g *GuildConfig) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch, err := b.store.Meta(ctx, "dashboard_channel:"+g.GuildID)
	if err != nil || ch == "" {
		return
	}
	msgID, _ := b.store.Meta(ctx, "dashboard_msg:"+g.GuildID)
	d := b.dashData(ctx, g)
	text, comps := DashboardText(d), DashboardComponents(d) // batch 57: + the Mod tools menu (tools57.go)
	h := sha1.Sum([]byte(text + fmt.Sprint(customIDsOf(comps))))
	hash := hex.EncodeToString(h[:8])
	b.dash.mu.Lock()
	if b.dash.hash == nil {
		b.dash.hash = map[string]string{}
	}
	same := msgID != "" && hash == b.dash.hash[g.GuildID]
	if b.dash.seen == nil {
		b.dash.seen = map[string]time.Time{}
	}
	check := same && b.now().Sub(b.dash.seen[g.GuildID]) >= dashCheckEvery
	b.dash.mu.Unlock()
	if check {
		// Batch 52 (bot audit UX-7): an unchanged dashboard is still checked now and then, so one deleted by hand
		// is posted again (it waited for a change).
		if _, err := b.s.ChannelMessage(ch, msgID); err == nil {
			b.dash.mu.Lock()
			b.dash.seen[g.GuildID] = b.now()
			b.dash.mu.Unlock()
			b.sweepDashboards(ch, msgID) // a copy that couldn't be deleted when this one was posted
		} else if isNotFound(err) {
			same = false
		} else {
			log.Printf("mod dashboard check in %s: %v", g.GuildID, err)
		}
	}
	if same {
		b.dashNews(ctx, g.GuildID, ch, d, false)
		return
	}
	full := text // batch 43: no "Updated …" line (the hash above keeps unchanged dashboards untouched)
	if msgID != "" {
		embeds := []*discordgo.MessageEmbed{} // batch 40: clears the batch 39 features embed; the list is a button now
		_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msgID, Channel: ch, Content: &full, Components: &comps, Embeds: &embeds, AllowedMentions: noMentions()})
		if err == nil {
			b.dash.mu.Lock()
			b.dash.hash[g.GuildID], b.dash.seen[g.GuildID] = hash, b.now()
			b.dash.mu.Unlock()
			b.dashNews(ctx, g.GuildID, ch, d, false)
			return
		}
		var re *discordgo.RESTError
		if !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode != http.StatusNotFound {
			log.Printf("mod dashboard edit in %s: %v", g.GuildID, err) // tried again at the next refresh
			return
		}
	}
	msg, err := b.postMessage(ch, &discordgo.MessageSend{Content: full, Components: comps, AllowedMentions: noMentions()})
	if err != nil {
		log.Printf("mod dashboard post in %s: %v", g.GuildID, err)
		b.forgetGoneChannel(ctx, "dashboard_channel:"+g.GuildID, err) // batch 52 (bot audit UX-10)
		return
	}
	if err := b.store.SetMeta(ctx, "dashboard_msg:"+g.GuildID, msg.ID); err != nil {
		log.Printf("mod dashboard id: %v", err)
		_ = b.s.ChannelMessageDelete(ch, msg.ID) // posted again at the next refresh: never two
		return
	}
	b.dashNews(ctx, g.GuildID, ch, d, true)
	b.dash.mu.Lock()
	b.dash.hash[g.GuildID], b.dash.seen[g.GuildID] = hash, b.now()
	b.dash.mu.Unlock()
}

func customIDsOf(comps []discordgo.MessageComponent) []string {
	var out []string
	for _, c := range comps {
		if row, ok := c.(discordgo.ActionsRow); ok {
			for _, x := range row.Components {
				if bt, ok := x.(discordgo.Button); ok {
					out = append(out, bt.CustomID+"="+bt.Label)
				}
				if sm, ok := x.(discordgo.SelectMenu); ok { // batch 57: the Mod tools menu
					out = append(out, sm.CustomID+"="+fmt.Sprint(len(sm.Options)))
				}
			}
		}
	}
	return out
}

var modDashboardOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionChannel, Name: "mod_dashboard",
	Description: "Mod dashboard: what needs a mod (use a mods-only channel)", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}}

// setupDashboard (/setup mod_dashboard, Manage Server already checked): any approved server (batch 21). Stores the
// channel, removes the old message (best effort) and posts the new one right away. Returns a refusal text, "" when
// done.
func (b *Bot) setupDashboard(g *GuildConfig, ch string) string {
	if ch == "" {
		return "Pick a text channel."
	}
	ctx, cancel := b.ctx()
	defer cancel()
	oldCh, _ := b.store.Meta(ctx, "dashboard_channel:"+g.GuildID)
	oldMsg, _ := b.store.Meta(ctx, "dashboard_msg:"+g.GuildID)
	err := b.store.SetMeta(ctx, "dashboard_channel:"+g.GuildID, ch)
	b.stickyChannelsChanged() // batch 52 (bot audit UX-14)
	if err == nil && oldCh != ch {
		err = b.store.SetMeta(ctx, "dashboard_msg:"+g.GuildID, "")
		if oldMsg != "" && oldCh != "" {
			_ = b.s.ChannelMessageDelete(oldCh, oldMsg)
		}
	}
	if err != nil {
		log.Printf("dashboard channel: %v", err)
		return "Couldn't save that. Try again."
	}
	b.dash.mu.Lock()
	b.dash.loaded, b.dash.any = true, true
	delete(b.dash.hash, g.GuildID)
	b.dash.mu.Unlock()
	go safely("mod dashboard refresh", b.refreshDashboard)
	return ""
}

// ---------------------------------------------------------------- the buttons

// replyEphemeralComps answers privately with buttons.
func (b *Bot) replyEphemeralComps(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	text, comps = b.say(i, text, comps)
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: text, Components: comps, Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions()}}); err != nil {
		log.Printf("dashboard answer: %v", err)
	}
}

// onDashboardButton: dd:<match>, ds:<match>:<pick>, dt:<tournament>:<set>, dr:<ref>,
// rr:<ref>:<profile> (or rr:<ref>, a menu), rd:<ref> (batch 43: "Not theirs"), di, df.
func (b *Bot) onDashboardButton(i *discordgo.InteractionCreate, g *GuildConfig, rest string) {
	parts := strings.Split(rest, ":")
	switch parts[0] {
	case "dt":
		if !CanRunTournament(g, i.Member) {
			b.replyEphemeral(i, onlyModsText(g))
			return
		}
	default:
		if !CanModerate(g, i.Member) {
			b.replyEphemeral(i, onlyModsText(g))
			return
		}
	}
	num := func(k int) int64 {
		if k >= len(parts) {
			return -1
		}
		n, err := strconv.ParseInt(parts[k], 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	switch parts[0] {
	case "dd":
		b.dashDispute(i, g, num(1))
	case "ds":
		b.dashSettle(i, g, rest)
	case "dt":
		b.dashSet(i, g, num(1), int(num(2)))
	case "dr":
		b.dashReview(i, num(1))
	case "rr":
		ref, pid := num(1), num(2)
		if len(parts) == 2 { // picked from more than a row of saves
			pid, _ = strconv.ParseInt(pickedValue(i), 10, 64)
		}
		if ref <= 0 || pid <= 0 || pid > 0xFFFFFFFF {
			return
		}
		b.defer_(i, true)
		ctx, cancel := b.ctx()
		cs, offered := b.reviewChecks(ctx, []int64{ref})
		msg := b.ownRestoreRefusal(ctx, g, i.Member, cs, ref, uint32(pid)) // batch 36 (red team)
		why := b.restoreReason(ctx, ref)
		cancel()
		if msg != "" {
			b.editReply(i, msg)
			return
		}
		b.confirmRestoreDeferred(i, "**Give the old friend code to this save?**"+why+"\n"+RestoreConfirmText+restoreCheckSummary(cs, ref, uint32(pid), offered),
			"Yes, give it", restoreConfirmID("resolve", ref, uint32(pid), i.Member.User.ID, b.now()))
	case "rd": // batch 43: "Not theirs: close the request" (a dismiss; the player can ask again, so no confirm)
		ref := num(1)
		if ref <= 0 {
			return
		}
		b.ackUpdate(i)
		ctx, cancel := b.ctx()
		defer cancel()
		b.replaceComponentMessage(i, b.dismissRestore(ctx, g, i.Member.User.ID, ref))
	case "di":
		b.dashIntegrity(i)
	case "df", "dh": // the How to mod button and menu of older posts (dh: a pick)
		b.openModMenu(i, g, pickedValue(i))
	}
}

func (b *Bot) dashDispute(i *discordgo.InteractionCreate, g *GuildConfig, id int64) {
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, "That match can't be found.")
		return
	}
	if m.Report.State != StateDisputed {
		b.replyEphemeral(i, AlreadyDecidedText(m, b.serverLabel(m.DecidedIn)))
		return
	}
	if PlayedIn(i.Member.User.ID, m.A, m.B) {
		b.replyEphemeral(i, OwnMatchText)
		return
	}
	// The mod-queue buttons, routed through ds: so this private answer shows the outcome afterwards.
	comps := ModQueueButtons(m, b.quickName(g.GuildID, m.A), b.quickName(g.GuildID, m.B))
	for _, c := range comps {
		if row, ok := c.(discordgo.ActionsRow); ok {
			for k, x := range row.Components {
				if bt, ok := x.(discordgo.Button); ok {
					bt.CustomID = b17Prefix + "ds:" + strings.TrimPrefix(bt.CustomID, "mod:")
					row.Components[k] = bt
				}
			}
		}
	}
	if btn, ok := serverScoreButton(m, b.quickName(g.GuildID, m.A), b.quickName(g.GuildID, m.B)); ok {
		btn.CustomID = b17Prefix + "ds:" + strings.TrimPrefix(btn.CustomID, "mod:")
		comps = withButton(comps, btn)
	}
	comps = append(comps, AnotherScoreRow(m.ID, i.Member.User.ID)) // batch 58 (U7, U12): any other score, the who-won card (fix58.go)
	b.replyEphemeralComps(i, ModQueueText(m)+b.contestNote(ctx, m), comps)
}

// dashSettle: a mod-queue choice pressed on the dashboard's private answer ("ds:<match>:<pick>"): batch 55 (U5) the
// same prompt as the mod queue's (the effect, then Yes), in place of this answer.
func (b *Bot) dashSettle(i *discordgo.InteractionCreate, g *GuildConfig, rest string) {
	b.onModButton(i, g, "mod:"+strings.TrimPrefix(rest, "ds:"))
}

// dashSet: Decide set on the dashboard: batch 59 (U13, M43, M44) the set card (tourn59.go): one button per score
// the set can end on, +24 hours, Send a reminder and Remove a player….
func (b *Bot) dashSet(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, key int) {
	b.showSetCard(i, g, tid, key, "")
}

func (b *Bot) dashReview(i *discordgo.InteractionCreate, ref int64) {
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	rs, err := b.api.RestoreReviews(ctx, restoreReviewsShown)
	if err != nil {
		b.editReplyComps(i, restoreErrorText(err, ref, 0), nil)
		return
	}
	for _, r := range rs {
		if r.ID != ref {
			continue
		}
		checks, _ := b.reviewChecks(ctx, []int64{ref})
		text, comps := RestoreDecide(r, checks)
		b.editReplyComps(i, text, comps)
		return
	}
	b.editReplyComps(i, RestoreClosedText, nil)
}

// RestoreDecide: the Review answer of the dashboard (batch 43, owner: plain choices). Who asks, for which friend
// code, and each new save with that name (numbered, no profile ids); one "Give the old friend code to …" button per
// save that can get it (Confirm next: it moves a friend code), and "Not theirs: close the request".
func RestoreDecide(r RestoreReview, checks []OwnerCheck) (string, []discordgo.MessageComponent) {
	who := escapeName(strings.TrimSpace(r.InGameName))
	var b strings.Builder
	fmt.Fprintf(&b, "**%s wants their old friend code back** (%s) · request %s · asked %s\n", who, strings.ReplaceAll(fmtFC(r.FriendCode), "`", ""), refText(r.ID), ts(r.CreatedAt, "R"))
	if line := RestoreReasonLine(r); line != "" {
		b.WriteString(line + "\n")
	}
	type pick struct {
		n   int
		pid uint32
	}
	var picks []pick
	for k, c := range r.Candidates {
		n := k + 1
		line := fmt.Sprintf("• Save %d: ", n)
		switch {
		case c.ProfileCreatedAt == nil:
			line += "gone (already given back, or deleted)"
		case c.HasPlayed:
			line += "has played matches, so it can't get the code"
		default:
			line += "started " + ts(*c.ProfileCreatedAt, "d") + " (" + ts(*c.ProfileCreatedAt, "R") + ")"
			if c.BattleSessions > 0 {
				line += fmt.Sprintf(", %s", plural(int(c.BattleSessions), "battle", "battles"))
			}
			picks = append(picks, pick{n, c.ThrowawayProfileID})
		}
		if cs := checksFor(checks, r.Ref, c.ThrowawayProfileID); len(cs) > 0 {
			line += " · " + PlainCheckLine(cs[0])
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("Giving it moves the old friend code onto that save; the player then just connects again.")
	var row []discordgo.MessageComponent
	var many []discordgo.SelectMenuOption
	for _, p := range picks {
		if len(picks) > 4 { // more than a row of buttons
			if len(many) < 25 {
				many = append(many, discordgo.SelectMenuOption{Label: fmt.Sprintf("Save %d", p.n), Value: fmt.Sprint(p.pid)})
			}
			continue
		}
		lbl := fmt.Sprintf("Give code to save %d", p.n) // batch 53 (wording audit M22): short on phones
		if len(picks) == 1 {
			lbl = "Give code to this save"
		}
		row = append(row, discordgo.Button{Label: lbl, Style: discordgo.PrimaryButton, CustomID: fmt.Sprintf("%srr:%d:%d", b17Prefix, r.ID, p.pid)})
	}
	row = append(row, discordgo.Button{Label: "Not theirs: close", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%srd:%d", b17Prefix, r.ID)})
	comps := []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}}
	if len(many) > 0 {
		comps = append([]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.StringSelectMenu, CustomID: fmt.Sprintf("%srr:%d", b17Prefix, r.ID), Placeholder: "Give code to…", Options: many}}}}, comps...)
	}
	if len(picks) > 0 {
		comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: "Ask for proof",
			Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%srp:%d", b57Prefix, r.ID)}}})
	}
	return truncRunes(b.String(), 1900), comps
}

func (b *Bot) dashIntegrity(i *discordgo.InteractionCreate) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	cfg := b.cfg()
	to := b.now()
	from := to.Add(-7 * 24 * time.Hour)
	ms, err := b.unhandledMatches(ctx, from)
	if err != nil {
		b.editReply(i, "Couldn't read the matches. Try again.")
		return
	}
	th := cfg.Integrity.Thresholds()
	r := Integrity(ms, th)
	parts := SplitLines(IntegrityText(r, from, to), 1900)
	rows := SameOriginButtons(r, i.Member.User.ID, func(id string) string { return b.quickName(i.GuildID, id) })
	b.editReplyComps(i, parts[0], rows)
	for _, p := range parts[1:] {
		b.followup(i, p)
	}
}

// DisagreeWhat: what two different reports differ in (batch 44): "different scores", "different tiers" (same score)
// or "different scores and tiers".
func DisagreeWhat(a, b string) string {
	tiers := ClaimTier(a) != ClaimTier(b)
	switch {
	case SameScore(a, b) && tiers:
		return "different tiers"
	case tiers && ClaimTier(a)+ClaimTier(b) != "" && a != ClaimDNF && b != ClaimDNF:
		return "different scores and tiers"
	}
	return "different scores"
}
