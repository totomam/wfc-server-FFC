package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"log"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Features added with the 2026-12-09 audit (owner: "Do all"): bans, health alerts and the mod log, /help and the
// rules post, /settings, /h2h, /forget-me, /transfer, /export, /match create and set-score, /profile extras.
// No DMs anywhere (owner rule): everything is a channel post, an ephemeral reply or an edit that pings nobody.

// ---------------------------------------------------------------- bans and in-game names (cached)

const cacheTTL = 5 * time.Minute

// bannedRetry: how soon a failed refresh is tried again while the last known ban list is in use.
const bannedRetry = time.Minute

// metaBanned: the meta key of the last known ban list (Discord ids, comma-separated), so a bot that starts while the
// game server is down still hides banned players (batch 16).
const metaBanned = "banned_discord"

// refreshCaches reloads the banned Discord ids and in-game names from the game server (at most every cacheTTL) and
// logs newly banned players in the mod logs. When the game server doesn't answer, the last known ban list (kept in
// meta) stands in until a later refresh works (tried again after bannedRetry), so banned players never show up on
// leaderboards just because the bot started while the game server was down (batch 16).
func (b *Bot) refreshCaches(ctx context.Context) {
	b.cacheMu.Lock()
	fresh := b.banned != nil && b.now().Sub(b.cacheAt) < cacheTTL
	b.cacheMu.Unlock()
	if fresh {
		return
	}
	bl, err := b.api.Banned(ctx)
	var ps []Profile
	if err == nil {
		ps, err = b.api.Profiles(ctx, "")
	}
	if err != nil {
		b.cacheMu.Lock()
		missing := b.banned == nil
		b.cacheMu.Unlock()
		var last map[string]bool
		if missing {
			last = b.lastKnownBanned(ctx)
		}
		b.cacheMu.Lock()
		if b.banned == nil && last != nil {
			b.banned = last
		}
		if b.banned != nil {
			b.cacheAt = b.now().Add(bannedRetry - cacheTTL) // stale: the next refresh after bannedRetry asks again
		}
		b.cacheMu.Unlock()
		return
	}
	banned := map[string]bool{}
	for _, x := range bl {
		banned[x.DiscordID] = true
	}
	igns := IGNMap(ps)
	codes := map[string]string{}
	for _, p := range ps {
		if _, ok := codes[p.DiscordID]; !ok && p.FriendCode != "" {
			codes[p.DiscordID] = p.FriendCode
		}
	}
	b.cacheMu.Lock()
	prev := b.banned
	b.banned, b.ignOf, b.codeOf, b.cacheAt = banned, igns, codes, b.now()
	b.cacheMu.Unlock()
	if prev == nil {
		prev = b.lastKnownBanned(ctx) // bans made while the bot was down are announced too
	}
	b.saveBanned(ctx, prev, banned)
	if prev != nil {
		for id := range banned {
			if !prev[id] {
				b.modLogAll(ctx, fmt.Sprintf("🔨 %s has a banned game profile: hidden from leaderboards, no battle posts, no tournaments, no level roles.", mention(id)))
			}
		}
	}
}

// lastKnownBanned: the ban list saved by the last successful refresh (nil when none was saved yet).
func (b *Bot) lastKnownBanned(ctx context.Context) map[string]bool {
	if b.store == nil {
		return nil
	}
	v, err := b.store.Meta(ctx, metaBanned)
	if err != nil {
		log.Printf("last known bans: %v", err)
		return nil
	}
	return ParseBanned(v)
}

// saveBanned keeps the ban list in meta when it changed (or was never saved).
func (b *Bot) saveBanned(ctx context.Context, prev, now map[string]bool) {
	if b.store == nil || (prev != nil && BannedText(prev) == BannedText(now)) {
		return
	}
	if err := b.store.SetMeta(ctx, metaBanned, BannedText(now)); err != nil {
		log.Printf("save bans: %v", err)
	}
}

// BannedText: a ban list as stored in meta: "ban:" and the sorted ids, comma-separated ("ban:" = nobody banned).
func BannedText(ids map[string]bool) string {
	var out []string
	for id, v := range ids {
		if v {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return "ban:" + strings.Join(out, ",")
}

// ParseBanned reads BannedText; nil when v isn't a saved list (never saved).
func ParseBanned(v string) map[string]bool {
	rest, ok := strings.CutPrefix(v, "ban:")
	if !ok {
		return nil
	}
	out := map[string]bool{}
	for _, id := range strings.Split(rest, ",") {
		if id = strings.TrimSpace(id); id != "" {
			out[id] = true
		}
	}
	return out
}

// bannedSet: Discord ids with a banned linked profile.
func (b *Bot) bannedSet(ctx context.Context) map[string]bool {
	b.refreshCaches(ctx)
	b.cacheMu.Lock()
	defer b.cacheMu.Unlock()
	out := make(map[string]bool, len(b.banned))
	for k, v := range b.banned {
		out[k] = v
	}
	return out
}

// ignMap: Discord id -> in-game name.
func (b *Bot) ignMap(ctx context.Context) map[string]string {
	b.refreshCaches(ctx)
	b.cacheMu.Lock()
	defer b.cacheMu.Unlock()
	out := make(map[string]string, len(b.ignOf))
	for k, v := range b.ignOf {
		out[k] = v
	}
	return out
}

// IGNMap: each Discord account's in-game name: its first linked profile's save name (else its leaderboard name).
func IGNMap(ps []Profile) map[string]string {
	out := map[string]string{}
	for _, p := range ps {
		if out[p.DiscordID] != "" {
			continue
		}
		n := strings.TrimSpace(p.IGN)
		if n == "" {
			n = strings.TrimSpace(p.Name)
		}
		out[p.DiscordID] = n
	}
	return out
}

// ---------------------------------------------------------------- mod log and health

// modLog posts text (no pings) in a server's mod log channel, if it has one.
func (b *Bot) modLog(ctx context.Context, guildID, text string) {
	g := b.guild(guildID)
	if g == nil || g.LogChannel == "" {
		log.Printf("mod log (%s): %s", guildID, text)
		return
	}
	if _, err := b.sendTo(g.LogChannel, truncRunes(text, 1900), nil, nil); err != nil {
		log.Printf("mod log in %s: %v", guildID, err)
	}
}

// modLogMain posts in the main server's mod log.
func (b *Bot) modLogMain(ctx context.Context, text string) {
	for _, g := range b.guildList() {
		if g.Main {
			b.modLog(ctx, g.GuildID, text)
			return
		}
	}
	log.Printf("mod log: %s", text)
}

// modLogAll posts in every server's mod log (season rollovers, bans).
func (b *Bot) modLogAll(ctx context.Context, text string) {
	for _, g := range b.guildList() {
		b.modLog(ctx, g.GuildID, text)
	}
}

// healthState tracks failures of the game API / bot database seen by the battle poll (every 10 s).
type healthState struct {
	mu           sync.Mutex
	failingSince time.Time
	what         string
	alerted      bool
}

// HealthAlertAfter: how long polling must fail before the main mod log is told.
const HealthAlertAfter = 5 * time.Minute

// healthFail records a failed poll; after HealthAlertAfter of failures, one alert in the main mod log.
func (b *Bot) healthFail(ctx context.Context, what string, err error) {
	h := &b.health
	h.mu.Lock()
	now := b.now()
	if h.failingSince.IsZero() {
		h.failingSince, h.what = now, what
	}
	alert := !h.alerted && now.Sub(h.failingSince) >= HealthAlertAfter
	if alert {
		h.alerted = true
	}
	since := h.failingSince
	h.mu.Unlock()
	if alert {
		b.modLogMain(ctx, fmt.Sprintf("⚠️ The %s has been failing since %s: battle reports are delayed. (%s)", what, ts(since, "t"), truncRunes(err.Error(), 200)))
	}
}

// healthOK records a successful poll; after an alert, one recovery message.
func (b *Bot) healthOK(ctx context.Context) {
	h := &b.health
	h.mu.Lock()
	recovered := h.alerted
	what := h.what
	h.failingSince, h.alerted, h.what = time.Time{}, false, ""
	h.mu.Unlock()
	if recovered {
		b.modLogMain(ctx, "✅ The "+what+" is answering again; battle reports are back to normal.")
	}
}

// Version: the bot's build (VCS revision when built in the repo).
func Version() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		rev, dirty := "", ""
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				if s.Value == "true" {
					dirty = "+"
				}
			}
		}
		if len(rev) >= 7 {
			return rev[:7] + dirty
		}
	}
	return "dev"
}

// startupMessage: "bot started <version>, API ok, DB ok" in the main mod log.
func (b *Bot) startupMessage() {
	ctx, cancel := b.ctx()
	defer cancel()
	api, db := "ok", "ok"
	if _, err := b.api.Banned(ctx); err != nil {
		api = "NOT answering"
	}
	if _, err := b.store.Meta(ctx, "battle_cursor"); err != nil {
		db = "NOT answering"
	}
	line := fmt.Sprintf("🤖 FFC BOT started %s · game API %s · database %s · %d server(s)", Version(), api, db, len(b.guildList()))
	main := b.mainGuild()
	if main == nil || main.ModQueueChannel == "" {
		line += " · no mod queue channel set"
	}
	if main == nil || main.LogChannel == "" {
		// modLogMain writes it to the journal (there is no channel); batch 16: and says so.
		b.modLogMain(ctx, line+" · no mod log channel set")
		return
	}
	log.Print(line) // the journal gets the startup line too
	b.modLogMain(ctx, line)
}

// ---------------------------------------------------------------- /help and the rules post

// /help by topic (batch 16, owner): /help shows a short index that fits one phone screen; /help topic:<x> shows one
// section. The mods topic is answered only to mods (that server's mod role, Manage Server or Administrator). Plain
// words for casual players: a "match" is everything two players play in one online connection (the code says
// session).

const (
	HelpLinking     = "linking"
	HelpBattles     = "battles"
	HelpRating      = "rating"
	HelpTournaments = "tournaments"
	HelpConnection  = "connection"
	HelpData        = "data"
	HelpMods        = "mods"
)

var helpCommand = &discordgo.ApplicationCommand{Name: "help", Description: "How FFC BOT works (pick a topic for details)",
	Options: []*discordgo.ApplicationCommandOption{{Type: discordgo.ApplicationCommandOptionString, Name: "topic", Description: "Which part",
		Choices: []*discordgo.ApplicationCommandOptionChoice{
			{Name: "Linking your game", Value: HelpLinking}, {Name: "Battles and reports", Value: HelpBattles},
			{Name: "Rating and levels", Value: HelpRating}, {Name: "Tournaments", Value: HelpTournaments},
			{Name: "Connection help", Value: HelpConnection}, {Name: "Your data", Value: HelpData}, {Name: "For mods", Value: HelpMods}}}}}

// HelpIndex: the short /help answer (mods = add the mods line).
func HelpIndex(mods bool) string {
	lines := []string{
		"**FFC BOT help** · `/help topic:` for details",
		"• **Linking your game**: `/link`, `/code`",
		"• **Battles and reports**: report your scores",
		"• **Rating and levels**",
		"• **Tournaments**",
		"• **Connection help**: error codes, DNS",
		"• **Your data**: profile, settings, delete",
	}
	if mods {
		lines = append(lines, "• **For mods**")
	}
	return strings.Join(append(lines, "**Start:** `/link <your friend code>`, battle a linked friend online, then press **Report score** on the post."), "\n")
}

// HelpTopic: one section ("" for an unknown topic).
func HelpTopic(g *GuildConfig, topic string) string {
	where := "this server's battle-report channel"
	if g != nil && !g.Main {
		where = "the main FFC server's battle-report channel (a copy without pings appears here too)"
	}
	switch topic {
	case HelpLinking:
		return strings.Join([]string{"**Linking your game**",
			"`/link <friend code>` gives you a one-time friend code. Add it to your friend roster in the game, then go online (the Wi-Fi menu). Your profile is linked within a minute; the code works for 15 minutes.",
			"`/code` shows your friend codes so others can add you. `/unlink` removes a profile. You can link more than one profile."}, "\n")
	case HelpBattles:
		return strings.Join([]string{"**Battles and reports**",
			"A **match** is everything you and a linked friend play in one online connection, until one of you disconnects. When it ends, a post appears in " + where + ".",
			"Press **Report score**: **My wins** = battles you won, **Their wins** = battles your opponent won, **Draws**. Or press **Didn't finish**.",
			"Once one of you has reported, the other can press **✅ Agree** in one go. If your scores don't match, you're asked privately to fix yours or send it to the mods.",
			"Only one of you reports: it counts after 24 hours (48 hours when the other player isn't in the main server). Nobody reports within 7 days: it doesn't count.",
			"Modded ROM: the score is filled in for you; press **Dispute** within 24 hours if it's wrong.",
			"`/reports` lists the matches waiting for your score."}, "\n")
	case HelpRating:
		return strings.Join([]string{"**Rating and levels**",
			"**Rating** (Elo): one per Discord account, starting at 1000. Each match changes it once: whoever won more battles wins the match (equal = a draw).",
			fmt.Sprintf("Per day (the day starts at 6 AM Eastern), only your first %d matches against the same player and %d matches in total change your rating; later ones still count in your battle record.", PairDailyRated, PlayerDailyRated),
			fmt.Sprintf("Leaderboard: %d matches that counted for rating, and one in the last 30 days. Play again and you're back.", LeaderboardMinN),
			fmt.Sprintf("**Levels** 1–10 from season XP: 36 XP per hour you play (up to 4 hours a day), plus %d per match won, %d per draw, %d per loss (matches that counted for rating).", XPWin, XPDraw, XPLoss),
			"Seasons last three months: levels start again at 1, your rating stays."}, "\n")
	case HelpTournaments:
		return strings.Join([]string{"**Tournaments**",
			"`/tournament join` when one is open, `/tournament leave` before it starts, `/tournament drop` to stop playing, `/tournament bracket` to see it.",
			"Play your set as a normal friend battle and report it as usual; the first to the needed wins (best of 1, 3 or 5) takes the set. Press **Ready** on your pairing post. If the tournament has a no-show time, a player who isn't ready by then while the opponent is loses the set.",
			"Tournament matches never change your rating."}, "\n")
	case HelpConnection:
		return strings.Join([]string{"**Connection help**",
			"`/error code:<number>` explains an error code. `/dns` shows our DNS and Wi-Fi tips.",
			"**Friend-code restore:** if the restore page gives you an R-code (like R-12), post it in the main FFC server or ask a mod there; that code is all a mod needs (the bot never DMs). A mod checks the friend code is really yours before moving it onto your profile, and may post a code for you to add in the game (error 60000 while connecting is expected then; it still counts)."}, "\n")
	case HelpData:
		return strings.Join([]string{"**Your data**",
			"`/profile`: your rating, record, playtime, level and last matches (`/profile @someone` for others). `/h2h @player`: your record against them. `/leaderboard`. `/reports`: matches waiting for your score.",
			"`/settings hide_from_leaderboard:True` keeps you off the leaderboards (and others can't see your playtime).",
			"`/forget-me` unlinks your profiles and deletes your bot data; old posts then say \"(deleted player)\". The bot never DMs you."}, "\n")
	case HelpMods:
		return strings.Join([]string{"**For mods**",
			"Main-server mods: the mod-queue buttons settle disputed matches; `/match create|set-score|void`; `/mod unlink-player|transfer|export|stats`; `/restore list|resolve|dismiss|undo|check` for R-codes. A mod's own matches are decided by another mod.",
			"Any server's mods: `/tournament-admin create|start|forfeit|set-result|next-round|cancel`.",
			"Server admins (Manage Server): `/setup` for channels, the mod role and the rules post. Every mod action goes to the mod log."}, "\n")
	}
	return ""
}

// HelpText: the rules post (pinned by /setup post_rules): the player topics in one embed.
func HelpText(g *GuildConfig) string {
	var parts []string
	for _, t := range []string{HelpLinking, HelpBattles, HelpRating, HelpTournaments, HelpConnection, HelpData} {
		parts = append(parts, HelpTopic(g, t))
	}
	return strings.Join(parts, "\n\n")
}

func (b *Bot) cmdHelp(i *discordgo.InteractionCreate, g *GuildConfig, topic string) {
	mods := IsMod(g, i.Member) || CanSetup(i.Member)
	text := HelpIndex(mods)
	if topic != "" {
		text = HelpTopic(g, topic)
		if text == "" || (topic == HelpMods && !mods) {
			text = HelpIndex(mods)
		}
	}
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions(),
			Embeds: []*discordgo.MessageEmbed{{Description: truncRunes(text, 4000)}}},
	})
	if err != nil {
		log.Printf("help: %v", err)
	}
}

// postRules posts the rules in the server's link and battle channels and pins them when the bot may. It returns a
// line for the /setup reply.
func (b *Bot) postRules(g *GuildConfig) string {
	var out []string
	seen := map[string]bool{}
	for _, ch := range []string{g.LinksChannel, g.BattleChannel} {
		if ch == "" || seen[ch] {
			continue
		}
		seen[ch] = true
		msg, err := b.s.ChannelMessageSendComplex(ch, &discordgo.MessageSend{
			Embeds: []*discordgo.MessageEmbed{{Description: truncRunes(HelpText(g), 4000)}}, AllowedMentions: noMentions()})
		if err != nil {
			out = append(out, "couldn't post in <#"+ch+">")
			continue
		}
		if err := b.s.ChannelMessagePin(ch, msg.ID); err != nil {
			out = append(out, "posted in <#"+ch+"> (pin it by hand: I need Manage Messages to pin)")
		} else {
			out = append(out, "posted and pinned in <#"+ch+">")
		}
	}
	if len(out) == 0 {
		return "Rules: set a link or battle channel first."
	}
	return "Rules: " + strings.Join(out, "; ") + "."
}

// ---------------------------------------------------------------- /settings

func (b *Bot) cmdSettings(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	user := i.Member.User.ID
	ctx, cancel := b.ctx()
	defer cancel()
	st, err := b.store.Settings(ctx, user)
	if err != nil {
		b.replyEphemeral(i, "Couldn't read your settings. Try again.")
		return
	}
	changed := false
	if v, ok := optBool(opts, "hide_from_leaderboard"); ok {
		st.HideBoard, changed = v, true
	}
	if changed {
		if err := b.store.SetSettings(ctx, user, st); err != nil {
			b.replyEphemeral(i, "Couldn't save that. Try again.")
			return
		}
	}
	b.replyEphemeral(i, SettingsText(st, changed))
}

// SettingsText: a member's settings for the /settings reply. (Batch 16: the reminders setting was cut; reminder lines
// never pinged, and the post names both players anyway.)
func SettingsText(st MemberSettings, changed bool) string {
	head := "**Your settings**"
	if changed {
		head = "**Saved.** Your settings"
	}
	board := "shown on leaderboards"
	if st.HideBoard {
		board = "hidden from leaderboards (your rating is kept; others can't see your playtime)"
	}
	return head + ":\n· " + board
}

// ---------------------------------------------------------------- /h2h

// H2H is a head-to-head record from a's side.
type H2H struct {
	Sessions, W, L, D, Rated int
	BW, BL, BD               int
}

// HeadToHead: a's record against b over final sessions (DNF sessions count only as sessions played).
func HeadToHead(ms []*Match, a string) H2H {
	var h H2H
	for _, m := range ms {
		h.Sessions++
		if m.Rated {
			h.Rated++
		}
		sc, ok := ParseClaim(m.Report.Outcome)
		if !ok {
			continue
		}
		my, their := sc.A, sc.B
		if m.A != a {
			my, their = sc.B, sc.A
		}
		h.BW += my
		h.BL += their
		h.BD += sc.D
		switch {
		case my > their:
			h.W++
		case my < their:
			h.L++
		default:
			h.D++
		}
	}
	return h
}

func (b *Bot) cmdH2H(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	other := optUser(b.s, opts, "user")
	if other == nil {
		b.replyEphemeral(i, "Pick a player.")
		return
	}
	a := i.Member.User.ID
	if vs := optUser(b.s, opts, "vs"); vs != nil {
		a = vs.ID
	}
	if a == other.ID {
		b.replyEphemeral(i, "Pick two different players.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	ms, err := b.store.Between(ctx, a, other.ID)
	if err != nil {
		b.replyEphemeral(i, "Couldn't read the matches.")
		return
	}
	h := HeadToHead(ms, a)
	na, nb := escapeName(b.displayName(g.GuildID, a)), escapeName(b.displayName(g.GuildID, other.ID))
	if h.Sessions == 0 {
		b.replyEphemeral(i, fmt.Sprintf("**%s vs %s**: no finished matches yet.", na, nb))
		return
	}
	b.replyEphemeral(i, fmt.Sprintf("**%s vs %s**\nMatches won–lost–drawn: %d–%d–%d · %d counted for rating · %d played\nBattles won–lost–drawn: %d–%d–%d",
		na, nb, h.W, h.L, h.D, h.Rated, h.Sessions, h.BW, h.BL, h.BD))
}

// ---------------------------------------------------------------- /profile extras

// ProfileExtras: streak, best rating, rival, from a player's final sessions (oldest first).
type ProfileExtras struct {
	StreakKind    string // "W" or "L" ("" = none: the last session was a draw, or none yet)
	Streak        int
	Best          float64 // best rating after a rated session (0 = none)
	Rival         string  // most-played opponent
	RivalSessions int
	RivalW        int
	RivalL        int
	RivalD        int
}

// Extras computes ProfileExtras for id.
func Extras(ms []*Match, id string) ProfileExtras {
	var x ProfileExtras
	type rec struct{ n, w, l, d int }
	opp := map[string]*rec{}
	var results []string
	for _, m := range ms {
		sc, ok := ParseClaim(m.Report.Outcome)
		other, my, their, after := m.B, sc.A, sc.B, m.AfterA
		if m.A != id {
			other, my, their, after = m.A, sc.B, sc.A, m.AfterB
		}
		if m.Rated && after > x.Best {
			x.Best = after
		}
		if IsTombstone(other) {
			continue
		}
		r := opp[other]
		if r == nil {
			r = &rec{}
			opp[other] = r
		}
		r.n++
		if !ok {
			results = append(results, "")
			continue
		}
		switch {
		case my > their:
			r.w++
			results = append(results, "W")
		case my < their:
			r.l++
			results = append(results, "L")
		default:
			r.d++
			results = append(results, "D")
		}
	}
	for k := len(results) - 1; k >= 0; k-- {
		r := results[k]
		if r == "" {
			continue // didn't finish: doesn't break or extend a streak
		}
		if r == "D" {
			break
		}
		if x.StreakKind == "" {
			x.StreakKind = r
		}
		if r != x.StreakKind {
			break
		}
		x.Streak++
	}
	ids := make([]string, 0, len(opp))
	for k := range opp {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	for _, k := range ids {
		r := opp[k]
		if r.n > x.RivalSessions {
			x.Rival, x.RivalSessions, x.RivalW, x.RivalL, x.RivalD = k, r.n, r.w, r.l, r.d
		}
	}
	return x
}

// ExtrasText: the /profile lines for the extras.
func ExtrasText(x ProfileExtras, rivalName string) string {
	var lines []string
	if x.Streak >= 2 {
		word := "wins"
		if x.StreakKind == "L" {
			word = "losses"
		}
		lines = append(lines, fmt.Sprintf("Streak: %d %s in a row", x.Streak, word))
	}
	if x.Best > 0 {
		lines = append(lines, fmt.Sprintf("Best rating: %d", Shown(x.Best)))
	}
	if x.Rival != "" && x.RivalSessions >= 2 {
		lines = append(lines, fmt.Sprintf("Rival: %s (%d matches, %d–%d–%d)", escapeName(rivalName), x.RivalSessions, x.RivalW, x.RivalL, x.RivalD))
	}
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------- /forget-me

// tombstonePrefix: the stand-in id of a member who used /forget-me (never a Discord snowflake).
const tombstonePrefix = "forgotten-"

// IsTombstone: id belongs to a deleted (forgotten) member.
func IsTombstone(id string) bool { return strings.HasPrefix(id, tombstonePrefix) }

// NewTombstone: a fresh stand-in id.
func NewTombstone() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return tombstonePrefix + hex.EncodeToString(b[:])
}

func (b *Bot) cmdForgetMe(i *discordgo.InteractionCreate) {
	user := i.Member.User.ID
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions(),
			Content: "**Delete your FFC BOT data?** This unlinks every profile, deletes your rating, levels, settings and " +
				"season results, and replaces your name in past matches with \"(deleted player)\" (your opponents keep their " +
				"results). It can't be undone.",
			Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{Label: "Delete my data", Style: discordgo.DangerButton, CustomID: "forget:" + user + ":yes"},
			}}}},
	})
	if err != nil {
		log.Printf("forget-me: %v", err)
	}
}

func (b *Bot) onForgetConfirm(i *discordgo.InteractionCreate, customID string) {
	parts := strings.Split(customID, ":")
	user := i.Member.User.ID
	if len(parts) != 3 || parts[1] != user || parts[2] != "yes" {
		b.replyEphemeral(i, "That button isn't yours.")
		return
	}
	b.ackUpdate(i)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.followup(i, "The game server didn't answer, nothing was deleted. Try again in a minute.")
		return
	}
	for _, p := range ps {
		if ok, err := b.api.Unlink(ctx, user, p.ProfileID, true); err != nil || !ok {
			b.followup(i, "Couldn't unlink all your profiles, nothing else was deleted. Try again in a minute.")
			return
		}
	}
	b.removeMemberRoles(ctx, user)
	tomb := NewTombstone()
	b.mu.Lock()
	err = b.store.RewriteMember(ctx, user, tomb, true)
	if err == nil {
		b.replayAndRender(ctx)
	}
	b.mu.Unlock()
	if err != nil {
		log.Printf("forget %s: %v", user, err)
		b.followup(i, "Your profiles are unlinked, but deleting the rest failed. Please tell a mod.")
		return
	}
	b.modLogMain(ctx, "🗑️ A player used /forget-me: profiles unlinked and bot data deleted.")
	b.followup(i, "Done: your profiles are unlinked and your FFC BOT data is deleted. Old posts are being updated to say "+
		"\"(deleted player)\" (this can take a few minutes).")
	go b.rerenderMember(tomb)
}

// editPace: the pause between two post edits of a bulk re-render (Discord allows ~5 edits per 5 s per channel;
// discordgo also waits out any 429 itself).
const editPace = 1100 * time.Millisecond

// pace waits editPace between two edits of a bulk re-render (not in tests: Bot.noPace).
func (b *Bot) pace() {
	if !b.noPace {
		time.Sleep(editPace)
	}
}

// rerenderMember edits every post that showed a member who is now the stand-in id (forget-me, batch 16 owner fix):
// battle and mod-queue posts of their sessions, and the bracket, pairing and check-in posts of their tournaments,
// so old posts no longer show their mention or name. One edit per editPace; each session under b.mu like any
// other render. Posts the bot doesn't keep ids of (the ✅ link post, the champion announcement, the mod log) can't
// be edited; mods delete those by hand when asked.
func (b *Bot) rerenderMember(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	ms, err := b.store.MatchesOf(ctx, id)
	if err != nil {
		log.Printf("re-render %s: %v", id, err)
		return
	}
	edits := 0
	for _, m := range ms {
		b.mu.Lock()
		if fresh, err := b.store.Match(ctx, m.ID); err == nil {
			if posts, _ := b.store.Posts(ctx, m.ID); len(posts) > 0 {
				b.render(ctx, fresh)
				edits += len(posts)
			}
		}
		b.mu.Unlock()
		b.pace()
	}
	ts, err := b.store.TournamentsOf(ctx, id)
	if err != nil {
		log.Printf("re-render %s tournaments: %v", id, err)
	}
	for _, t := range ts {
		b.mu.Lock()
		edits += b.rerenderTournamentPosts(ctx, t, id)
		b.mu.Unlock()
	}
	log.Printf("forget-me: %d post(s) of %d session(s) and %d tournament(s) re-rendered", edits, len(ms), len(ts))
}

// rerenderTournamentPosts edits tournament t's bracket post and the pairing and check-in posts that show player id.
// Caller holds b.mu. Returns the number of edits.
func (b *Bot) rerenderTournamentPosts(ctx context.Context, t *Tournament, id string) int {
	n := 0
	if t.BracketMsg != "" {
		text := b.tournamentText(ctx, t)
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.BracketMsg, Channel: t.BracketChannel, Content: &text,
			AllowedMentions: noMentions()}); err != nil {
			log.Printf("bracket edit %d: %v", t.ID, err)
		}
		n++
		b.pace()
	}
	if t.CheckInMsg != "" {
		if ps, err := b.store.Players(ctx, t.ID); err == nil {
			text, comps := CheckInText(t, ps), CheckInButtons(t)
			if t.State != TStateCheckIn {
				comps = []discordgo.MessageComponent{}
			}
			if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.CheckInMsg, Channel: t.CheckInChannel, Content: &text,
				Components: &comps, AllowedMentions: noMentions()}); err != nil {
				log.Printf("check-in edit %d: %v", t.ID, err)
			}
			n++
			b.pace()
		}
	}
	tms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		return n
	}
	codes := b.codeMap(ctx)
	dirty := false
	for _, m := range tms {
		if m.MsgID == "" || (m.A != id && m.B != id) {
			continue
		}
		text, comps := PairingText(t, m, codes), PairingButtons(t, m)
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: m.MsgID, Channel: m.MsgChannel, Content: &text,
			Components: &comps, AllowedMentions: noMentions()}); err != nil {
			log.Printf("pairing edit %d/%d: %v", t.ID, m.Key, err)
			continue
		}
		m.MsgHash, dirty = pairingHash(text, comps), true
		n++
		b.pace()
	}
	if dirty {
		_ = b.store.SaveTMatches(ctx, t.ID, tms)
	}
	return n
}

// removeMemberRoles takes every level role and the champion role from a member in every server.
func (b *Bot) removeMemberRoles(ctx context.Context, user string) {
	for _, g := range b.guildList() {
		roles, err := b.store.RankRoles(ctx, g.GuildID)
		if err == nil {
			if mem, err := b.s.GuildMember(g.GuildID, user); err == nil {
				b.applyRank(g.GuildID, mem, roles, 0)
			}
		}
		if gs := b.guildSettings(g.GuildID); gs.ChampionRole != "" && gs.ChampionHolder == user {
			_ = b.s.GuildMemberRoleRemove(g.GuildID, user, gs.ChampionRole)
		}
	}
	b.reloadGuilds(ctx)
}

// replayAndRender replays ratings and re-renders every session whose numbers changed. Caller holds b.mu.
func (b *Bot) replayAndRender(ctx context.Context) {
	for _, id := range b.replay(ctx) {
		if m, err := b.store.Match(ctx, id); err == nil {
			b.render(ctx, m)
		}
	}
}

// ---------------------------------------------------------------- /transfer

// /mod transfer (batch 16, owner): a confirm button first (only the mod who asked can press it), then the move, a
// mod-log line with how to undo it. The undo is the same command the other way round, and it is only clean when
// the new account had nothing before (no linked profile, no match): then moving everything back restores exactly
// the old state. Otherwise an undo would also take the new account's own earlier profiles and matches, so the log
// says to ask an admin instead.

const transferPrefix = "xfer:"

func (b *Bot) cmdTransfer(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	oldU, newU := optUser(b.s, opts, "old"), optUser(b.s, opts, "new")
	if oldU == nil || newU == nil || oldU.ID == newU.ID {
		b.replyEphemeral(i, "Pick two different accounts.")
		return
	}
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	clean, err := b.transferClean(ctx, newU.ID)
	if err != nil {
		b.editReply(i, "The game server didn't answer, nothing was moved.")
		return
	}
	undo := "It can be undone with the same command the other way round (" + mention(newU.ID) + " has no profile or match yet)."
	if !clean {
		undo = "⚠️ " + mention(newU.ID) + " already has profiles or matches: after this they are mixed, and an undo would move those too " +
			"(ask an admin to sort it out by hand)."
	}
	b.editReplyComps(i, fmt.Sprintf("**Move everything of %s to %s?** Their linked profiles, matches, tournament entries, settings "+
		"and season results move; ratings are recalculated.\n%s", mention(oldU.ID), mention(newU.ID), undo),
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Move it", Style: discordgo.DangerButton, CustomID: transferPrefix + oldU.ID + ":" + newU.ID + ":" + i.Member.User.ID},
		}}})
}

// transferClean: account id has no linked profile and no match in the bot (an undo of a move onto it is clean).
func (b *Bot) transferClean(ctx context.Context, id string) (bool, error) {
	ps, err := b.api.Profiles(ctx, id)
	if err != nil {
		return false, err
	}
	if len(ps) > 0 {
		return false, nil
	}
	_, n, err := b.store.HistoryPage(ctx, id, 0, 1)
	return n == 0 && err == nil, err
}

// onTransferConfirm: the confirm button of /mod transfer, "xfer:<old>:<new>:<mod>".
func (b *Bot) onTransferConfirm(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	parts := strings.Split(strings.TrimPrefix(customID, transferPrefix), ":")
	if len(parts) != 3 || parts[0] == parts[1] {
		return
	}
	oldID, newID, mod := parts[0], parts[1], parts[2]
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	if mod != i.Member.User.ID {
		b.replyEphemeral(i, "That button isn't yours.")
		return
	}
	b.ackUpdate(i)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	clean, err := b.transferClean(ctx, newID)
	if err != nil {
		b.replaceComponentMessage(i, "The game server didn't answer, nothing was moved.")
		return
	}
	moved, err := b.api.Transfer(ctx, oldID, newID)
	if err != nil {
		b.replaceComponentMessage(i, "The game server didn't answer, nothing was moved.")
		return
	}
	b.mu.Lock()
	err = b.store.RewriteMember(ctx, oldID, newID, false)
	if err == nil {
		b.replayAndRender(ctx)
	}
	b.mu.Unlock()
	if err != nil {
		log.Printf("transfer %s -> %s: %v", oldID, newID, err)
		b.modLogMain(ctx, fmt.Sprintf("🔁 %s moved %s's profile links (%d) to %s, but moving the bot history FAILED: check the logs.",
			mention(mod), mention(oldID), moved, mention(newID)))
		b.replaceComponentMessage(i, fmt.Sprintf("Moved %d profile link(s), but moving the bot history failed. Check the logs.", moved))
		return
	}
	// The champion role follows; the old account loses its level roles (the next sync gives the new one its level).
	for _, gc := range b.guildList() {
		gs := b.guildSettings(gc.GuildID)
		if gs.ChampionRole != "" && gs.ChampionHolder == newID {
			_ = b.s.GuildMemberRoleRemove(gc.GuildID, oldID, gs.ChampionRole)
			_ = b.s.GuildMemberRoleAdd(gc.GuildID, newID, gs.ChampionRole)
		}
	}
	b.removeMemberRoles(ctx, oldID)
	undo := fmt.Sprintf("Undo: `/mod transfer old:%s new:%s` (%s had nothing before, so that restores it exactly).", newID, oldID, mention(newID))
	if !clean {
		undo = fmt.Sprintf("No simple undo: %s already had profiles or matches, which an undo would move too. Ask an admin.", mention(newID))
	}
	b.modLogMain(ctx, fmt.Sprintf("🔁 %s moved %s's profiles (%d) and history to %s. %s", mention(mod), mention(oldID), moved, mention(newID), undo))
	b.replaceComponentMessage(i, fmt.Sprintf("Moved %d profile link(s) and the history of %s to %s. Ratings recalculated. %s",
		moved, mention(oldID), mention(newID), undo))
}

// ---------------------------------------------------------------- /export

// ExportCSV: the ratings and the sessions as two CSV files (Discord ids only; no profile ids or friend codes).
func ExportCSV(ratings map[string]*PlayerRating, ms []*Match) (ratingsCSV, sessionsCSV []byte) {
	var rb, sb bytes.Buffer
	w := csv.NewWriter(&rb)
	_ = w.Write([]string{"discord_id", "rating", "rated_sessions", "wins", "losses", "draws", "battle_wins", "battle_losses", "battle_draws", "last_rated_at"})
	ids := make([]string, 0, len(ratings))
	for id := range ratings {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		p := ratings[id]
		last := ""
		if !p.LastRatedAt.IsZero() {
			last = p.LastRatedAt.UTC().Format(time.RFC3339)
		}
		_ = w.Write([]string{id, strconv.Itoa(Shown(p.Rating)), strconv.Itoa(p.Rated), strconv.Itoa(p.Wins), strconv.Itoa(p.Losses),
			strconv.Itoa(p.Draws), strconv.Itoa(p.BattleWins), strconv.Itoa(p.BattleLosses), strconv.Itoa(p.BattleDraws), last})
	}
	w.Flush()
	w = csv.NewWriter(&sb)
	_ = w.Write([]string{"session", "a_discord", "b_discord", "started_at", "duration_s", "state", "outcome", "final_by", "rated", "capped",
		"delta_a", "delta_b", "tournament"})
	for _, m := range ms {
		by := m.Report.FinalBy
		if strings.HasPrefix(by, "mod:") {
			by = "mod"
		}
		_ = w.Write([]string{strconv.FormatInt(m.ID, 10), m.A, m.B, m.StartedAt.UTC().Format(time.RFC3339), strconv.Itoa(m.DurationS),
			m.Report.State, m.Report.Outcome, by, strconv.FormatBool(m.Rated), strconv.FormatBool(m.Capped), strconv.Itoa(m.DeltaA),
			strconv.Itoa(m.DeltaB), strconv.FormatInt(m.TID, 10)})
	}
	w.Flush()
	return rb.Bytes(), sb.Bytes()
}

func (b *Bot) cmdExport(i *discordgo.InteractionCreate, g *GuildConfig) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	ratings, err1 := b.store.Ratings(ctx)
	ms, err2 := b.store.AllMatches(ctx)
	if err1 != nil || err2 != nil {
		b.editReply(i, "Couldn't read the data.")
		return
	}
	rc, sc := ExportCSV(ratings, ms)
	text := fmt.Sprintf("Export: %d players, %d matches.", len(ratings), len(ms))
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, AllowedMentions: noMentions(),
		Files: []*discordgo.File{{Name: "ffc-ratings.csv", ContentType: "text/csv", Reader: bytes.NewReader(rc)},
			{Name: "ffc-sessions.csv", ContentType: "text/csv", Reader: bytes.NewReader(sc)}}}); err != nil {
		log.Printf("export: %v", err)
	}
	b.modLogMain(ctx, fmt.Sprintf("📤 %s exported the ratings and matches.", mention(i.Member.User.ID)))
}

// ---------------------------------------------------------------- /match create, /match set-score

var matchCommand = &discordgo.ApplicationCommand{
	Name: "match", Description: "Main-server mods: enter, correct or void a match result", DefaultMemberPermissions: &permModOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "create", Description: "Enter a match the server missed",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionUser, Name: "a", Description: "Player A", Required: true},
				{Type: discordgo.ApplicationCommandOptionUser, Name: "b", Description: "Player B", Required: true},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "a_wins", Description: "Battles A won", Required: true, MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "b_wins", Description: "Battles B won", Required: true, MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "draws", Description: "Drawn battles", MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionString, Name: "time", Description: "When it was played: YYYY-MM-DD HH:MM Eastern (default: now)"},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "set-score", Description: "Correct (or decide) a match's score",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "match", Description: "Match number (the #number on its post)", Required: true},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "a_wins", Description: "Battles the first-listed player won", Required: true, MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "b_wins", Description: "Battles the second-listed player won", Required: true, MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "draws", Description: "Drawn battles", MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionBoolean, Name: "didnt_finish", Description: "The match didn't finish (no result)"},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "void", Description: "Void a match (within 7 days of its result)",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "match", Description: "Match number (the #number on its post)", Required: true},
			}},
	},
}

func (b *Bot) cmdMatch(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	sub, opts := subOpts(d)
	switch sub {
	case "create":
		b.matchCreate(i, opts)
	case "set-score":
		b.matchSetScore(i, opts)
	case "void":
		b.cmdVoid(i, g, opts)
	}
}

func (b *Bot) matchCreate(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	ua, ub := optUser(b.s, opts, "a"), optUser(b.s, opts, "b")
	aw, bw, dr := int(optInt(opts, "a_wins")), int(optInt(opts, "b_wins")), int(optInt(opts, "draws"))
	if ua == nil || ub == nil || ua.ID == ub.ID {
		b.replyEphemeral(i, "Pick two different players.")
		return
	}
	if PlayedIn(i.Member.User.ID, ua.ID, ub.ID) {
		b.replyEphemeral(i, OwnMatchText)
		return
	}
	sc := Score{A: aw, B: bw, D: dr}
	if sc.Total() == 0 {
		b.replyEphemeral(i, "Enter at least one battle.")
		return
	}
	at := b.now()
	if raw := optString(opts, "time"); raw != "" {
		t, err := time.ParseInLocation("2006-01-02 15:04", raw, b.zone())
		if err != nil || t.After(b.now()) {
			b.replyEphemeral(i, "Time must be a past time like `2026-12-08 21:30` (Eastern).")
			return
		}
		at = t
	}
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	id, err := b.store.NextManualID(ctx)
	if err != nil {
		b.mu.Unlock()
		b.editReply(i, "Couldn't create it. Try again.")
		return
	}
	m := &Match{ID: id, A: ua.ID, B: ub.ID, StartedAt: at, EndedAt: at}
	m.Report = Report{EndedAt: at, State: StatePending}
	if _, err := b.store.InsertMatch(ctx, m); err != nil {
		b.mu.Unlock()
		b.editReply(i, "Couldn't create it. Try again.")
		return
	}
	b.tournamentForSession(ctx, m)
	prev := m.Report.State
	m.Report.SetScore(sc.Claim(), i.Member.User.ID, b.now())
	if err := b.store.SaveReport(ctx, m); err != nil {
		b.mu.Unlock()
		b.editReply(i, "Couldn't save the score. Try again.")
		return
	}
	b.event(ctx, EventModCreated, m.ID, i.GuildID)
	b.afterChange(ctx, m, prev)
	b.mu.Unlock()
	b.postMatch(ctx, m)
	b.modLogMain(ctx, fmt.Sprintf("🛠️ %s entered match `#%d`: %s %d–%d %s (%s).", mention(i.Member.User.ID), m.ID, mention(ua.ID), aw, bw, mention(ub.ID),
		plural(dr, "draw", "draws")))
	b.editReply(i, fmt.Sprintf("Entered match `#%d`: %s %d–%d %s. Ratings recalculated.", m.ID, mention(ua.ID), aw, bw, mention(ub.ID)))
}

func (b *Bot) matchSetScore(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	id := optInt(opts, "match")
	aw, bw, dr := int(optInt(opts, "a_wins")), int(optInt(opts, "b_wins")), int(optInt(opts, "draws"))
	claim := Score{A: aw, B: bw, D: dr}.Claim()
	if dnf, _ := optBool(opts, "didnt_finish"); dnf {
		claim = ClaimDNF
	} else if aw+bw+dr == 0 {
		b.replyEphemeral(i, "Enter at least one battle, or set didnt_finish.")
		return
	}
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.mu.Unlock()
		b.editReply(i, "No match with that number.")
		return
	}
	if PlayedIn(i.Member.User.ID, m.A, m.B) {
		b.mu.Unlock()
		b.editReply(i, OwnMatchText)
		return
	}
	prev := m.Report.State
	if !m.Report.SetScore(claim, i.Member.User.ID, b.now()) {
		b.mu.Unlock()
		b.editReply(i, "That match can't be changed (it was voided or never posted).")
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		b.mu.Unlock()
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	b.event(ctx, EventModScore, m.ID, i.GuildID)
	b.afterChangeForce(ctx, m, prev, true)
	b.mu.Unlock()
	what := claimText(m, claim)
	b.modLogMain(ctx, fmt.Sprintf("🛠️ %s set match `#%d` (%s vs %s) to %s.", mention(i.Member.User.ID), m.ID, mention(m.A), mention(m.B), what))
	b.editReply(i, fmt.Sprintf("Match `#%d` set to %s. Ratings recalculated.", m.ID, what))
}
