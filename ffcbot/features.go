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
	// Batch 52 (bot audit UX-12): with no ban list at all, a failed refresh is not tried again for bannedRetry.
	backoff := b.banned == nil && !b.cacheFail.IsZero() && b.now().Sub(b.cacheFail) < bannedRetry
	b.cacheMu.Unlock()
	if fresh || backoff {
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
		} else {
			b.cacheFail = b.now() // batch 52 (bot audit UX-12)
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
				b.lfbUnlinked(ctx, id, nil, true) // batch 168: off the looking-for-battle board
				b.modLogAll(ctx, fmt.Sprintf("%s has a banned game: hidden from leaderboards, no battle posts, no tournaments, no level roles.", mention(id)))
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
	b.modLogC(ctx, guildID, text, nil)
}

// modLogC is modLog with buttons under the line (batch 57: Undo, mod57.go).
func (b *Bot) modLogC(ctx context.Context, guildID, text string, comps []discordgo.MessageComponent) {
	b.pokeDashboard() // batch 17c: a mod action may change the mod dashboard (mod_dashboard.go)
	g := b.guild(guildID)
	if g == nil || g.LogChannel == "" {
		log.Printf("mod log (%s): %s", guildID, text)
		return
	}
	if _, err := b.sendTo(g.LogChannel, truncRunes(text, 1900), comps, nil); err != nil {
		log.Printf("mod log in %s: %v", guildID, err)
	}
}

// modLogAll posts in every approved server's mod log, without pings (batch 21: every mod decision, whichever
// server it was made in, plus season rollovers and bans; was the main server's for mod actions). Batch 43 (owner):
// moderation only. The bot's own state (start, health, config reloads, missing permissions) goes to the journal
// (log.Printf), never to Discord: ops reads the journal.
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

// HealthAlertAfter: how long polling must fail before the journal gets the alert line.
const HealthAlertAfter = 5 * time.Minute

// healthFail records a failed poll; after HealthAlertAfter of failures, one alert line in the journal (batch 43: no
// longer in the mod logs).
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
		log.Printf("health: the %s has been failing since %s: battle reports are delayed (%v)", what, since.Format(time.RFC3339), err)
	}
}

// healthOK records a successful poll; after an alert, one recovery line in the journal.
func (b *Bot) healthOK(ctx context.Context) {
	h := &b.health
	h.mu.Lock()
	recovered := h.alerted
	what := h.what
	h.failingSince, h.alerted, h.what = time.Time{}, false, ""
	h.mu.Unlock()
	if recovered {
		log.Printf("health: the %s is answering again; battle reports are back to normal", what)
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

// startupMessage: "bot started <version>, API ok, DB ok", with how many servers still lack a mod queue or mod log
// channel. Batch 43: the journal only (it was in every mod log).
func (b *Bot) startupMessage() {
	ctx, cancel := b.ctx()
	defer cancel()
	api, db := "ok", "ok"
	if _, err := b.api.Banned(ctx); err != nil {
		api = "NOT answering"
	}
	if b.store == nil { // tests
		db = "not set"
	} else if _, err := b.store.Meta(ctx, "battle_cursor"); err != nil {
		db = "NOT answering"
	}
	line := fmt.Sprintf("FFC BOT started %s · game API %s · database %s · %d server(s)", Version(), api, db, len(b.guildList()))
	noQueue, noLog := 0, 0
	for _, g := range b.guildList() {
		if g.ModQueueChannel == "" {
			noQueue++
		}
		if g.LogChannel == "" {
			noLog++
		}
	}
	if noQueue > 0 {
		line += fmt.Sprintf(" · %d without a mod queue channel", noQueue)
	}
	if noLog > 0 {
		line += fmt.Sprintf(" · %d without a mod log channel", noLog)
	}
	log.Print(line)
}

// ---------------------------------------------------------------- /help and the rules post

// /help by topic (batch 16, owner): /help shows a short index that fits one phone screen; /help topic:<x> shows one
// section. The mods topic is answered only to mods (that server's mod role, Manage Server or Administrator). Plain
// words for casual players: a "match" is everything two players play in one online connection (the code says
// session).
//
// Batch 20 (owner: "way wordy and just a wall of text", rules approved "Yes"): every player topic is at most about 8
// short lines (bullets or numbered steps, the action first), and each rule is explained in ONE topic only: other
// replies point to it with HelpRef. Where each rule lives:
//   - 2-minute minimum, linked players only, what a match is, /reports: HelpBattles
//   - the 24 h windows (one-sided reports and the unreported expiry; batch 21: 24 h for everyone), Fix mine / Send to
//     mods, the modded-ROM Dispute: HelpDeadlines
//   - where reports ping you (your home server, batch 21): HelpBattles
//   - Elo, daily and weekly rating limits, same console / connection, provisional, leaderboard entry (batch 42:
//     established players, rules42.go): HelpRating
//   - XP, levels, seasons, badges: HelpLevels
//   - the looking-for-battle board (batch 22: and its tier choice), battle pings, rematch: HelpFinding
//   - the vivosaur tier list, /tierlist (batch 22), and /vivo, one vivosaur's card (batch 25): HelpTierList
//   - tournaments (never change Elo): HelpTournaments
//   - error codes: HelpConnection; DNS, Wi-Fi, each system's steps and the restore steps: HelpDNS (/dns; batch 27:
//     the owner's join instructions, dns.go)
//   - commands for your data, /settings, /forget-me, no DMs: HelpData; what is kept and how long: HelpPolicy

const (
	HelpLinking     = "linking"
	HelpBattles     = "battles"
	HelpDeadlines   = "deadlines"
	HelpRating      = "rating"
	HelpLevels      = "levels"
	HelpFinding     = "finding"
	HelpTournaments = "tournaments"
	HelpConnection  = "connection"
	HelpDNS         = "dns"
	HelpData        = "data"
	HelpPolicy      = "policy"
	HelpMods        = "mods"
	HelpTierList    = "tierlist" // batch 22
)

var helpCommand = &discordgo.ApplicationCommand{Name: "help", Description: "How FFC BOT works, how to connect, and error codes",
	Options: []*discordgo.ApplicationCommandOption{{Type: discordgo.ApplicationCommandOptionString, Name: "topic", Description: "Which part",
		Choices: helpChoices()},
		// Batch 29: /help error:<code> is what /error was (public, its own cooldown).
		{Type: discordgo.ApplicationCommandOptionString, Name: "error", Description: "An error code the game shows, e.g. 60000", MaxLength: 12}}}

// helpChoices: the /help topic choices, the same list as the card's select (help_card.go).
func helpChoices() []*discordgo.ApplicationCommandOptionChoice {
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, t := range helpTopics {
		out = append(out, &discordgo.ApplicationCommandOptionChoice{Name: t.Label, Value: t.Value})
	}
	return out
}

// HelpRef: "/help → **Report deadlines**", the few words other replies use to point to a rule's one home.
func HelpRef(topic string) string {
	for _, t := range helpTopics {
		if t.Value == topic {
			return "`/help` → **" + t.Label + "**"
		}
	}
	return "`/help`"
}

// HelpIndex: the short /help answer and the panel's "How it works" (batch 20, the owner's example): four numbered
// steps; the topics are buttons and a select under it (help_card.go). mods = mention the mods topic.
func HelpIndex(mods bool) string {
	lines := []string{
		"**How it works**",
		"1. Connect the game to our server once: **Connection help** below",
		"2. Link your game: `/link`",
		"3. Battle a linked player online",
		"4. Both of you confirm the score on the bot's post",
		"-# One **match** = every battle until one of you disconnects.", // batch 53 (wording audit W103)
	}
	if mods {
		lines = append(lines, "Mods: pick **For mods** below.")
	}
	return strings.Join(lines, "\n")
}

// HelpTopic: one section ("" for an unknown topic). The first line is the title (help_card.go shows it as the
// embed's title). HelpDNS needs the DNS value: helpText.
func HelpTopic(g *GuildConfig, topic string) string {
	battleCh := "the battle channel" // batch 53 (wording audit W104): this server's channel when it has one
	if g != nil && g.BattleChannel != "" {
		battleCh = "<#" + g.BattleChannel + ">"
	}
	switch topic {
	case HelpLinking:
		return strings.Join([]string{"**Linking your game**",
			"1. Never been online on this server? Connect once first: " + HelpRef(HelpConnection),
			"2. `/link` + your friend code (or **Link my game**), then **Confirm**",
			"3. Within 15 minutes, add the code you get to your friend roster in the game",
			"4. Go online from the Wi-Fi menu. Linked within a minute!",
			"• You can link more than one game.",
			"• `/code` shares your friend code. `/settings unlink` removes a game.",
			"• Friend on the other version (US or Japanese)? Each of you runs `/crosscode` and gives the other that code."}, "\n") // batch 132
	case HelpBattles:
		return strings.Join([]string{"**Battles: Ranked or Casual**",
			"• Only **2+ minute** battles between **linked** players count.",
			"• One **match** = every battle until one of you disconnects.",
			"• Then a post appears in " + battleCh + ". It pings you only in your **home server** (where you linked; change it: `/settings home_server`).",
			"1. After some minutes it shows the score the game server saw. Select **That's right**, or **Report score** if it's wrong or missing.",
			"2. The other player selects " + iconText("ui_check", "**Agree**") + ". Done!",
			"• **My matches** (on the Get started panel or your `/profile`) lists matches that wait for you.", // batch 56 (W105)
			"• No answer, or a wrong score: " + HelpRef(HelpDeadlines) + "."}, "\n")
	case HelpDeadlines:
		return strings.Join([]string{"**Report deadlines**",
			"• Only one of you answered? That score becomes final after **24 h**.",
			"• Nobody reports within **24 h**? The match is dropped.",
			"• You don't agree on the score? Select **Fix mine** or **Send to mods**. No agreement when time is up: a mod decides.",
			"• The game server or the modded game set the final score, and it's wrong? Select **That's wrong** within **24 h**.",
			"• Any other final score is wrong? Ask a mod."}, "\n")
	case HelpRating:
		return ratingHelp(new(Config))
	case HelpLevels:
		return strings.Join([]string{"**Levels and seasons**",
			fmt.Sprintf("• Earn XP: **36 XP** per hour you play (up to 4 h a day) and **%d XP** per rated match, win or lose.", XPMatch),
			fmt.Sprintf("• Your XP sets your **Level** (1–%d) and its role.", MaxRank),
			"• A season lasts about 3 months (`/profile` shows when it ends). Then levels start again at 1; your rating stays.",
			"• Badges on `/profile`: 1, 10, 50 and 100 matches, 5 wins in a row, 10 different opponents, beating #1, tournaments and more. Casual matches don't count for them."}, "\n")
	case HelpFinding:
		return strings.Join([]string{"**Finding a battle**",
			"• No friend code needed: search in **Battle with Anyone** in the game.",
			"• Select **I want to battle** on the looking-for-battle board. It lasts 30 minutes to 2 hours, or until you battle a linked player.",
			"• Then pick a tier (or **Other…** to type one).",
			"• **Battle pings**: get pinged when someone starts looking (at most every 15 minutes, where the server uses them).",
			"• **Challenge** someone who is on the board or has battle pings on: Apps → **Challenge to a battle**. You both get the codes. After a match: **Ask for a rematch**.",
			"• `/code` posts your friend code. Both of you must add each other's.",
			"• Nobody around? " + battleBotText}, "\n")
	case HelpTierList:
		return strings.Join([]string{"**Vivosaurs and tier list**",
			"• `/vivo`: stats, skills and tier for any vivosaur. Type its short or long name (T-Rex or Tyrannosaurus).",
			"• On the card, select **Skills** or **More** (ability, super evolution, dex), or another rank or fossil. If you used the command, the card changes for everyone. On another player's card you get your own copy.",
			"• To start on another page: `/vivo name:Gorgo page:Skills`.",
			"• A tier says how strong a vivosaur is: S+ is the best, F the weakest. The mods set them.",
			"• `/tierlist`: the mods' tier-list picture. For one vivosaur, use `/vivo`."}, "\n")
	case HelpTournaments:
		return strings.Join([]string{"**Tournaments**",
			"• Join: **Sign up** on the post, or `/tournament join`. Link your game first.",
			"• Leave: **Leave** on the post or `/tournament leave`, any time. After the start you lose your remaining sets.",
			"• Your set gets a private thread. **My next set** on the post or `/tournament next-set`: who, friend code, deadline.", // batch 59 (P34)
			"• Battle your opponent. The post shows the score or asks for it: confirm it, also if you're Casual.",
			"• Your set has a time limit? Select **Ready** in time: if only your opponent is ready, you lose the set.",
			"• **Tournament news** on the post: a ping when sign-ups open.", // batch 59 (P2)
			"• Tournament matches **never** change your rating. `/tournament bracket` shows the bracket."}, "\n")
	case HelpConnection, HelpDNS: // batch 29: /dns folded in; the owner's join instructions (dns.go), one home
		return "**Connection help**\n" + DNSText("") + "\n" +
			"Error code? `/help error:<code>` (or hold / right-click the message > Apps > **Explain FFC error**)."
	case HelpData:
		return strings.Join([]string{"**Your data**",
			"• `/profile`: your card and matches (older ones too, not rated); **My matches** lists those that wait for you. `/leaderboard`.",
			"• `/profile player:@x`: their card and your record vs them.",
			"• `/profile player:@x versus:@y`: x vs y.",
			"• **My settings** on the panel (or `/settings`): leaderboards, home server, unlink a game.", // batch 56 (U1)
			"• **Delete my data…** there unlinks your games and deletes your bot data.",
			"• The bot never DMs you. What it keeps: " + HelpRef(HelpPolicy) + "."}, "\n")
	case HelpPolicy:
		return DataPolicyText() // batch 17c: data_policy.go
	case HelpMods: // batch 54 (owner: "Mods should be able to do just about anything related to the discord bot")
		// Batch 53 (wording audit W112; owner: no head mods): the buttons' real names; no "head mods".
		return strings.Join([]string{"**For mods**",
			"• Everything that needs you is on the Mod dashboard post in #mod. Its **How to mod** button explains each case; **Mod tools** opens each tool.", // batch 57 (M0)
			"• A score two players don't agree on, or one a player says is wrong: select **Decide score**. The first mod to decide wins; another mod decides your own matches.",
			"• `/mod match fix-score`, `cancel`, `enter`: fix a score, cancel a match, enter one the server missed. On a battle post: **Apps → " + FixMatchMenu + "**.", // batch 58 (M20)
			"• `/mod restore`: lost friend codes; `check` lets a player prove which save is theirs.",
			"• `/mod tournament`: run this server's tournament. `/mod rating`: siblings on one console or Wi-Fi, one player with two accounts, cancel a pair's matches.",
			"• `/mod tier-set`, `tier-remove`, `tier-image`: the tier list. `/mod player`: look up a player (also the member's Apps menu: **" +
				LookupMenuName + "**), the pairs list, the board.", // batch 57
			// Batch 54: the bot tools are every mod's.
			"• `/mod unlink-player`: unlink a player's game. `/mod bot transfer`: move their games to a new Discord account. `/mod bot`: stats, error texts. `/mod setup`: this server's channels.",
			"• Every mod action goes to the mod log; most have **Undo** for 24 hours. Problems with the game server: ask @totomam."}, "\n")
	}
	return ""
}

// ratingHelp: the Rating topic with the configured limits.
func ratingHelp(cfg *Config) string {
	r := cfg.RatingRules()
	// Batch 53 (wording audit W99-W101, W115): plain words; the limits on two lines.
	return strings.Join([]string{"**Rating**",
		"• One rating per Discord account, from **1000**. Same number of wins = a draw.",
		fmt.Sprintf("• Vs the same player: **%d** rated a day, **%d** a week. Then only a draw, or a win by whoever won fewer of your matches, is rated.",
			PairDailyRated, r.PairWeekly), // batch 47
		fmt.Sprintf("• Total: **%d** a day (%s).", PlayerDailyRated, DailyResetText(time.Now())), // batch 55 (U22): a Discord time
		"• Same console or home Wi-Fi (siblings): not rated until a mod allows the pair.",        // batch 42
		fmt.Sprintf("• Your first **%d** rated matches move it faster.", ProvisionalN),
		fmt.Sprintf("• Leaderboard: after rated matches (%d+ min) vs **%d** different players; one every %d days keeps you on.",
			r.EstMinS/60, r.EstOpponents, cfg.InactiveDays()),
		"• The teams you use set a match's tier, S+ to F (you pick it if the bot can't see them). Each has its own leaderboard: `/leaderboard tier:A`."}, "\n") // batch 44
}

// rulesTopics: the topics of the rules post, in order; the rest is pointed to in its last embed.
var rulesTopics = []string{HelpLinking, HelpBattles, HelpDeadlines, HelpRating, HelpTournaments}

// rulesMore: the rules post's last embed.
func rulesMore() string {
	return strings.Join([]string{"**More help**",
		"• Select **More help** below (or `/help`): levels, finding a battle, tiers, connecting.", // batch 56 (WR-W113)
		"• Your settings and your data: `/settings` (`/settings forget_me` deletes it).",
		"• The bot never DMs you. Stuck? Ask a mod."}, "\n")
}

// HelpText: the rules post (pinned by /setup post_rules) as one text: the rules topics and the "More help" part.
func HelpText(g *GuildConfig) string {
	var parts []string
	for _, t := range rulesTopics {
		parts = append(parts, HelpTopic(g, t))
	}
	return strings.Join(append(parts, rulesMore()), "\n\n")
}

// RulesEmbeds: the rules post, one embed per topic (batch 20: a title and short bullets each, easier on a phone).
func RulesEmbeds(g *GuildConfig) []*discordgo.MessageEmbed {
	var out []*discordgo.MessageEmbed
	for _, t := range rulesTopics {
		out = append(out, topicEmbed(HelpTopic(g, t)))
	}
	return append(out, topicEmbed(rulesMore()))
}

// rulesEmbeds: RulesEmbeds as the modes are now (batch 126; the pinned post keeps its text until it is posted again).
func (b *Bot) rulesEmbeds(g *GuildConfig) []*discordgo.MessageEmbed {
	var es []*discordgo.MessageEmbed
	for _, t := range rulesTopics {
		es = append(es, topicEmbed(b.helpText(g, t)))
	}
	return append(es, topicEmbed(rulesMore()))
}

// RulesButtons: the rules post's buttons (batch 56, WR-W113): More help (the /help card, privately) and What else
// can I do? (the menu).
func RulesButtons() []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "More help", Style: discordgo.PrimaryButton, CustomID: uxPrefix + helpBtnKind + ":"},
		discordgo.Button{Label: "What else can I do?", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "p:feat"},
	}}}
}

func (b *Bot) cmdHelp(i *discordgo.InteractionCreate, g *GuildConfig, topic string) {
	if err := b.respondPrivate(i, b.helpCard(g, i.Member, topic)); err != nil { // batch 17a: help_card.go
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
		msg, err := b.postMessage(ch, &discordgo.MessageSend{
			Embeds: b.rulesEmbeds(g), Components: RulesButtons(), AllowedMentions: noMentions()}) // batch 20: one short embed per topic
		if err != nil {
			out = append(out, "couldn't post in <#"+ch+">")
			continue
		}
		if err := b.s.ChannelMessagePin(ch, msg.ID); err != nil {
			out = append(out, "posted in <#"+ch+"> (I couldn't pin it: please pin it by hand)")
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
	// Batch 52 (bot audit UX-5): deferred first (DB reads and writes and member lookups come before the answer).
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	st, err := b.store.Settings(ctx, user)
	if err != nil {
		b.editReply(i, "Couldn't read your settings. Try again.")
		return
	}
	changed := false
	if v, ok := optBool(opts, "hide_from_leaderboard"); ok {
		st.HideBoard, changed = v, true
	}
	if changed {
		if err := b.store.SetSettings(ctx, user, st); err != nil {
			b.editReply(i, "Couldn't save that. Try again.")
			return
		}
	}
	refused, saved := b.setHomeServer(ctx, i, opts) // batch 21: equal21.go
	if refused != "" {
		b.editReply(i, refused)
		return
	}
	rank, refusedRank := b.saveRankRole(ctx, user, opts) // batch 17b: tiers.go
	if refusedRank != "" {
		b.editReply(i, refusedRank)
		return
	}
	// Batch 56 (U1, P1): the answer is the settings card (buttons and menus); the typed options still work.
	head := ""
	if changed || saved || rank {
		head = "**Saved.** Your settings"
	}
	b.fillSettingsCard(i, head)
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

// H2HSelfText: /h2h with yourself as the player and no versus (batch 27).
const H2HSelfText = "That's you. To compare two other players, add the **versus** option: select it after picking the first player."

func (b *Bot) cmdH2H(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	other := optUser(b.s, opts, "player") // batch 27: was "user" / "vs"
	if other == nil {
		b.replyEphemeral(i, "Pick a player.")
		return
	}
	a := i.Member.User.ID
	vs := optUser(b.s, opts, "versus")
	if vs != nil {
		a = vs.ID
	}
	if vs == nil && other.ID == a {
		b.replyEphemeral(i, H2HSelfText)
		return
	}
	if a == other.ID {
		b.replyEphemeral(i, "Pick two different players.")
		return
	}
	b.defer_(i, true) // Batch 52 (bot audit UX-5): a DB read and two member lookups come before the answer
	ctx, cancel := b.ctx()
	defer cancel()
	ms, err := b.store.Between(ctx, a, other.ID)
	if err != nil {
		b.editReply(i, "Couldn't read the matches.")
		return
	}
	b.editReply(i, H2HText(HeadToHead(ms, a), b.displayName(g.GuildID, a), b.displayName(g.GuildID, other.ID)))
}

// H2HText: "**A vs B**" and the matches and battles won–lost–drawn (or "no finished matches yet").
func H2HText(h H2H, a, other string) string {
	na, nb := escapeName(a), escapeName(other)
	if h.Sessions == 0 {
		return fmt.Sprintf("**%s vs %s**: no finished matches yet (casual ones don't count here).", na, nb)
	}
	return fmt.Sprintf("**%s vs %s**\n• Matches won–lost–drawn: %d–%d–%d (%d played, %d rated)\n• Battles won–lost–drawn: %d–%d–%d",
		na, nb, h.W, h.L, h.D, h.Sessions, h.Rated, h.BW, h.BL, h.BD)
}

// h2hLine: viewer's record against target for /profile player:@x (batch 29; "" when the matches can't be read).
func (b *Bot) h2hLine(ctx context.Context, g *GuildConfig, viewer, target string) string {
	if b.store == nil || viewer == target {
		return ""
	}
	ms, err := b.store.Between(ctx, viewer, target)
	if err != nil {
		return ""
	}
	return H2HText(HeadToHead(ms, viewer), b.displayName(g.GuildID, viewer), b.displayName(g.GuildID, target))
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
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource, Data: ForgetPrompt(i.Member.User.ID)}) // batch 56: players56.go
	if err != nil {
		log.Printf("forget-me: %v", err)
	}
}

func (b *Bot) onForgetConfirm(i *discordgo.InteractionCreate, customID string) {
	parts := strings.Split(customID, ":")
	user := i.Member.User.ID
	if len(parts) != 3 || parts[1] != user || (parts[2] != "yes" && parts[2] != "no") {
		b.replyEphemeral(i, "That button isn't yours.")
		return
	}
	if parts[2] == "no" { // batch 55 (WR-W82): "Keep my data"
		b.updateComponentMessage(i, "Nothing was deleted.", nil)
		return
	}
	b.updateComponentMessage(i, "Deleting your data…", nil) // batch 31: the button goes at once
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		log.Printf("forget-me %s: profiles: %v", user, err)
		b.editComponentMessage(i, "The game server didn't answer. Nothing was deleted; try again in a minute.", promptButtons(i))
		return
	}
	kept := false
	for _, p := range ps {
		if p.Banned { // batch 100 (owner): a banned game stays linked, or the ban would go with the data
			kept = true
			continue
		}
		// Batch 36 (red team): the player's own unlink (only while the link is still theirs), not a mod's (any owner).
		if ok, err := b.api.Unlink(ctx, user, p.ProfileID, false); err != nil || !ok {
			log.Printf("forget-me %s: unlink %d: ok=%v err=%v", user, p.ProfileID, ok, err)
			b.editComponentMessage(i, "Couldn't unlink all your games. Nothing else was deleted; try again in a minute.", promptButtons(i))
			return
		}
	}
	b.removeMemberRoles(ctx, user)
	b.dropChallengePosts(ctx, user) // batch 60 (P8): find60.go
	tomb := NewTombstone()
	// Batch 51 (bot audit UX-2): only the rewrite and the replay under b.mu; the changed posts are re-rendered
	// afterwards in the background (rerenderMember: b.mu per session, paced, its own long context).
	var changed []int64
	func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		err = b.store.RewriteMember(ctx, user, tomb, true)
		if err == nil {
			changed = b.replay(ctx)
		}
	}()
	if err != nil {
		log.Printf("forget %s: %v", user, err)
		b.editComponentMessage(i, "Your games are unlinked, but deleting the rest failed. Try **Delete my data…** again in a minute. Still failing? Tell "+b.cfg().OwnerContact()+".", nil)
		return
	}
	b.memberGone17(ctx, "", 0) // batch 17: integration17.go
	b.modLogAll(ctx, "A player used /settings forget_me: games unlinked and bot data deleted.")
	done := "Done: your games are unlinked and your FFC BOT data is deleted."
	if kept {
		done = "Done: your FFC BOT data is deleted and your other games are unlinked. A banned game stays linked until its ban ends."
	}
	done += "\nMatch posts change to \"(deleted player)\" over the next few minutes. Another post names you, like the one from when you linked? Ask a mod to delete it."
	b.editComponentMessage(i, done, nil)
	go safely("re-render after forget_me", func() { b.rerenderMember(tomb, changed) })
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
// other render. Posts the bot doesn't keep ids of (the link post, the champion announcement, the mod log) can't
// be edited; mods delete those by hand when asked. Batch 51 (bot audit UX-2): also the sessions in changed (the
// replay's: other players' ratings moved), each once.
func (b *Bot) rerenderMember(id string, changed []int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	ms, err := b.store.MatchesOf(ctx, id)
	if err != nil {
		log.Printf("re-render %s: %v", id, err)
		ms = nil // the replay's sessions are still re-rendered
	}
	ids := make([]int64, 0, len(ms)+len(changed))
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	ids = append(ids, changed...)
	edits := b.rerenderSessions(ctx, ids)
	ts, err := b.store.TournamentsOf(ctx, id)
	if err != nil {
		log.Printf("re-render %s tournaments: %v", id, err)
	}
	for _, t := range ts {
		edits += b.rerenderTournamentPosts(ctx, t, id) // batch 52 (bot audit UX-3): takes b.mu per edit itself
	}
	log.Printf("forget-me: %d post(s) of %d session(s) and %d tournament(s) re-rendered", edits, len(ms), len(ts))
}

// rerenderSessions edits the posts of sessions ids (each once) and returns the number of edits: each session
// re-read and rendered under b.mu like any other render, then editPace before the next (batch 51, bot audit UX-2 /
// M5: was every session at once, unpaced, under one b.mu). The caller gives a long context; b.mu not held.
func (b *Bot) rerenderSessions(ctx context.Context, ids []int64) int {
	edits := 0
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		b.mu.Lock()
		n := 0
		if fresh, err := b.store.Match(ctx, id); err == nil {
			if posts, _ := b.store.Posts(ctx, id); len(posts) > 0 {
				b.render(ctx, fresh)
				n = len(posts)
			}
		}
		b.mu.Unlock()
		if n > 0 {
			edits += n
			b.pace()
		}
	}
	return edits
}

// rerenderLater re-renders sessions ids in the background with its own long context (batch 51, bot audit UX-2 /
// M5); what names the change in the log.
func (b *Bot) rerenderLater(what string, ids []int64) {
	if len(ids) == 0 {
		return
	}
	go safely("re-render after "+what, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		log.Printf("%s: %d post(s) of %d session(s) re-rendered", what, b.rerenderSessions(ctx, ids), len(ids))
	})
}

// rerenderTournamentPosts edits tournament t's bracket post and the pairing and check-in posts that show player id.
// Returns the number of edits. Batch 52 (bot audit UX-3): the caller doesn't hold b.mu; each edit takes it on its
// own (with the tournament and its sets read again) and the editPace pause is outside it (was: b.mu held through
// every 1.1 s pause of a whole tournament). The friend codes are read before any lock (game API, T1).
func (b *Bot) rerenderTournamentPosts(ctx context.Context, t *Tournament, id string) int {
	n := 0
	codes := b.codeMap(ctx)
	fresh := func() *Tournament { // under b.mu
		if ft, err := b.store.Tournament(ctx, t.ID); err == nil && ft != nil {
			return ft
		}
		return t
	}
	b.mu.Lock()
	t = fresh()
	edited := false
	if t.BracketMsg != "" {
		text := b.tournamentText(ctx, t)
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.BracketMsg, Channel: t.BracketChannel, Content: &text,
			AllowedMentions: noMentions()}); err != nil {
			log.Printf("bracket edit %d: %v", t.ID, err)
		}
		n, edited = n+1, true
	}
	b.mu.Unlock()
	if edited {
		b.pace()
	}
	b.mu.Lock()
	t = fresh()
	edited = false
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
			n, edited = n+1, true
		}
	}
	tms, err := b.store.TMatches(ctx, t.ID)
	b.mu.Unlock()
	if edited {
		b.pace()
	}
	if err != nil {
		return n
	}
	for _, key := range pairingKeysOf(tms, id) {
		b.mu.Lock()
		edited = b.rerenderPairing(ctx, fresh(), key, codes)
		b.mu.Unlock()
		if edited {
			n++
			b.pace()
		}
	}
	return n
}

// pairingKeysOf: the keys of the sets in tms that have a pairing post and show player id (batch 52).
func pairingKeysOf(tms []*TMatch, id string) []int {
	var keys []int
	for _, m := range tms {
		if m.MsgID != "" && (m.A == id || m.B == id) {
			keys = append(keys, m.Key)
		}
	}
	return keys
}

// rerenderPairing edits the pairing post of set key of tournament t (sets read again) and saves its hash. Caller
// holds b.mu (batch 52, bot audit UX-3). ok = edited.
func (b *Bot) rerenderPairing(ctx context.Context, t *Tournament, key int, codes map[string]string) bool {
	tms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		return false
	}
	for _, m := range tms {
		if m.Key != key || m.MsgID == "" {
			continue
		}
		text, comps := PairingText(t, m, codes), PairingButtons(t, m)
		if err := b.editPairingPost(&discordgo.MessageEdit{ID: m.MsgID, Channel: m.MsgChannel, Content: &text,
			Components: &comps, AllowedMentions: noMentions()}, m.State == TMDone); err != nil { // batch 17c: archived set threads
			log.Printf("pairing edit %d/%d: %v", t.ID, m.Key, err)
			return false
		}
		m.MsgHash = pairingHash(text, comps)
		if err := b.store.SaveTMatches(ctx, t.ID, tms); err != nil {
			log.Printf("pairing hash %d/%d: %v", t.ID, m.Key, err)
		}
		return true
	}
	return false
}

// removeMemberRoles takes every level role, the champion role and the linked role from a member in every server.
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
	b.dropLinkedRole(ctx, user)        // batch 17a: linkedrole.go
	b.dropTournamentRoles(ctx, user)   // batch 17c: tournament_threads.go
	b.dropNewsRoles(ctx, user)         // batch 59: the Tournament news role (tourn59.go)
	b.dropPingRoles(ctx, user)         // batch 197: else a deleted player is still pinged (lfb.go)
	b.setRankedRoles(ctx, user, false) // batch 126: modes.go
	b.reloadGuilds(ctx)
}

// ---------------------------------------------------------------- /transfer

// /mod bot transfer (batch 16, owner; batch 54: every mod, was /admin): a confirm button first (only the mod who
// asked can press it), then the move, a mod-log line with how to undo it. The undo is the same command the other
// way round, and it is only clean when the new account had nothing before (no linked profile, no match): then moving
// everything back restores exactly the old state. Otherwise an undo would also take the new account's own earlier
// profiles and matches, so the log says to ask @totomam instead.

const transferPrefix = "xfer:"

// transferNo stands where the old account's id is in the "Don't move it" button.
const transferNo = "no"

// OwnTransferText (batch 54): a mod moving their own account (to or from it); like their own match, another mod does it.
const OwnTransferText = "That's your own account, so another mod has to move it."

func (b *Bot) cmdTransfer(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !b.requireBotMod(i, g) { // batch 54: every mod (was /admin, admin43.go)
		return
	}
	oldU, newU := optUser(b.s, opts, "old"), optUser(b.s, opts, "new")
	if oldU == nil || newU == nil || oldU.ID == newU.ID {
		b.replyEphemeral(i, "Pick two different accounts.")
		return
	}
	if PlayedIn(i.Member.User.ID, oldU.ID, newU.ID) { // batch 54: a mod never moves to or from their own account
		b.replyEphemeral(i, OwnTransferText)
		return
	}
	b.defer_(i, true)
	b.transferPrompt(i, oldU.ID, newU.ID, i.Member.User.ID)
}

// transferPrompt answers the deferred interaction with the move preview and its Move it button (batch 57: also from
// the player lookup's "Move games to another account", tools57.go).
func (b *Bot) transferPrompt(i *discordgo.InteractionCreate, oldID, newID, mod string) {
	ctx, cancel := b.ctx()
	defer cancel()
	clean, err := b.transferClean(ctx, newID)
	if err != nil {
		log.Printf("transfer check %s: %v", newID, err)
		b.editReplyComps(i, "The game server didn't answer, nothing was moved.", nil)
		return
	}
	undo := "It can be undone with `/mod bot transfer` the other way round (" + mention(newID) + " has no game or match yet)."
	if !clean {
		undo = iconPrefix("ui_warn") + "Note: " + mention(newID) + " already has games or matches: after this they are mixed, and an undo would move those too " +
			"(ask @totomam to sort it out by hand)."
	}
	b.editReplyComps(i, fmt.Sprintf("**Move everything of %s to %s?** Their linked games, matches, tournament entries, settings "+
		"and season results move; ratings are recalculated.\n%s", mention(oldID), mention(newID), undo),
		confirmRow("Move it", discordgo.DangerButton, transferPrefix+oldID+":"+newID+":"+mod, "Don't move it", transferPrefix+transferNo+":"+newID+":"+mod))
}

// bothRunning: the name of a running tournament both accounts play in ("" = none).
func (b *Bot) bothRunning(ctx context.Context, x, y string) (string, error) {
	ts, err := b.store.RunningTournaments(ctx)
	if err != nil {
		return "", err
	}
	for _, t := range ts {
		ps, err := b.store.Players(ctx, t.ID)
		if err != nil {
			return "", err
		}
		if playingIn(ps, x) && playingIn(ps, y) {
			return t.Name, nil
		}
	}
	return "", nil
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

// onTransferConfirm: the confirm button of /mod bot transfer, "xfer:<old>:<new>:<mod>".
// transferRunning: "old:new" of the transfers running now (batch 52, bot audit UX-4).
var transferRunning sync.Map

func (b *Bot) onTransferConfirm(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	parts := strings.Split(strings.TrimPrefix(customID, transferPrefix), ":")
	if len(parts) != 3 || parts[0] == parts[1] {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	oldID, newID, mod := parts[0], parts[1], parts[2]
	if !b.requireBotMod(i, g) { // batch 54: every mod (was /admin, admin43.go)
		return
	}
	if mod != i.Member.User.ID {
		b.replyEphemeral(i, "That button isn't yours.")
		return
	}
	if oldID == transferNo {
		b.updateComponentMessage(i, "Nothing was moved.", nil)
		return
	}
	if PlayedIn(mod, oldID, newID) { // batch 54
		b.replyEphemeral(i, OwnTransferText)
		return
	}
	// Batch 52 (bot audit UX-4): the button goes at once (as forget_me's), and one transfer per old:new runs at a
	// time, so a second press can't move everything again.
	key := oldID + ":" + newID
	if _, busy := transferRunning.LoadOrStore(key, true); busy {
		b.replyEphemeral(i, "That move is already running.")
		return
	}
	defer transferRunning.Delete(key)
	b.updateComponentMessage(i, "Moving…", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if name, err := b.bothRunning(ctx, oldID, newID); err != nil {
		log.Printf("transfer check %s: tournaments: %v", newID, err)
		b.replaceComponentMessage(i, "Couldn't check the tournaments, nothing was moved. Try again.")
		return
	} else if name != "" {
		b.replaceComponentMessage(i, "Both accounts play in **"+escapeName(name)+"**, so nothing was moved. Remove one of them there, or wait until it's over.")
		return
	}
	clean, err := b.transferClean(ctx, newID)
	if err != nil {
		log.Printf("transfer check %s: %v", newID, err)
		b.replaceComponentMessage(i, "The game server didn't answer, nothing was moved.")
		return
	}
	moved, err := b.api.Transfer(ctx, oldID, newID)
	if err != nil {
		log.Printf("transfer %s -> %s: %v", oldID, newID, err)
		b.replaceComponentMessage(i, "The game server didn't answer in time, so the move may be half done. Run the same transfer again: it finishes what is left.")
		return
	}
	// Batch 51 (bot audit UX-2): only the rewrite and the replay under b.mu; the changed posts are re-rendered in
	// the background (rerenderLater: b.mu per session, paced, its own long context).
	var changed []int64
	b.mu.Lock()
	err = b.store.RewriteMember(ctx, oldID, newID, false)
	if err == nil {
		changed = b.replay(ctx)
	}
	b.mu.Unlock()
	b.rerenderLater("transfer", changed)
	if err != nil {
		log.Printf("transfer %s -> %s: %v", oldID, newID, err)
		b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTransfer, A: oldID, B: newID}, fmt.Sprintf("%s moved %s's linked games (%d) to %s, but moving the matches and settings failed",
			mention(mod), mention(oldID), moved, mention(newID)))
		b.replaceComponentMessage(i, fmt.Sprintf("Moved %d linked game(s), but moving the matches and settings failed. Tell %s.", moved, b.cfg().OwnerContact()))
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
	if b.cfg().RatingModes { // batch 126: the choice moved, so the Ranked role follows
		if ranked, err := b.store.RankedAt(ctx, newID, b.now()); err == nil && ranked {
			b.setRankedRoles(ctx, newID, true)
		}
	}
	b.memberGone17(ctx, newID, moved) // batch 17: integration17.go
	undo := fmt.Sprintf("Undo: `/mod bot transfer old:%s new:%s` (%s had nothing before, so that restores it exactly).", newID, oldID, mention(newID))
	if !clean {
		undo = fmt.Sprintf("No simple undo: %s already had games or matches, which an undo would move too. Ask @totomam.", mention(newID))
	}
	// Batch 54: a mod action, so the mod log (was the journal).
	b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTransfer, A: oldID, B: newID}, fmt.Sprintf("%s moved %s's games (%d) and history to %s (in %s). %s", mention(mod), mention(oldID), moved,
		mention(newID), b.serverLabel(g.GuildID), undo))
	b.replaceComponentMessage(i, fmt.Sprintf("Moved %d linked game(s) and the history of %s to %s. Ratings recalculated. %s",
		moved, mention(oldID), mention(newID), undo))
}

// ---------------------------------------------------------------- /export

// ExportCSV: the ratings and the sessions as two CSV files (Discord ids only; no profile ids or friend codes).
func ExportCSV(ratings map[string]*PlayerRating, ms []*Match) (ratingsCSV, sessionsCSV []byte) {
	var rb, sb bytes.Buffer
	w := csv.NewWriter(&rb)
	_ = w.Write([]string{"discord_id", "rating", "rated_matches", "wins", "losses", "draws", "battle_wins", "battle_losses", "battle_draws", "last_rated_at"})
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
	_ = w.Write([]string{"match", "a_discord", "b_discord", "started_at", "duration_s", "state", "outcome", "final_by", "rated", "capped",
		"delta_a", "delta_b", "tournament", "tier", "tier_delta_a", "tier_delta_b"}) // batch 44: the tier columns
	for _, m := range ms {
		by := m.Report.FinalBy
		if strings.HasPrefix(by, "mod:") {
			by = "mod"
		}
		_ = w.Write([]string{strconv.FormatInt(m.ID, 10), m.A, m.B, m.StartedAt.UTC().Format(time.RFC3339), strconv.Itoa(m.DurationS),
			m.Report.State, m.Report.Outcome, by, strconv.FormatBool(m.Rated), strconv.FormatBool(m.Capped), strconv.Itoa(m.DeltaA),
			strconv.Itoa(m.DeltaB), strconv.FormatInt(m.TID, 10), m.Tier(), strconv.Itoa(m.TierDeltaA), strconv.Itoa(m.TierDeltaB)})
	}
	w.Flush()
	return rb.Bytes(), sb.Bytes()
}

// ExportTierCSV: one row per player and tier with rated matches (batch 44), by player then tier order.
func ExportTierCSV(ratings map[string]*PlayerRating) []byte {
	var tb bytes.Buffer
	w := csv.NewWriter(&tb)
	_ = w.Write([]string{"discord_id", "tier", "rating", "rated_matches", "wins", "losses", "draws", "opponents", "last_rated_at"})
	ids := make([]string, 0, len(ratings))
	for id := range ratings {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, t := range FormatTiers {
			p := ratings[id].Tiers[t]
			if p == nil {
				continue
			}
			last := ""
			if !p.LastRatedAt.IsZero() {
				last = p.LastRatedAt.UTC().Format(time.RFC3339)
			}
			_ = w.Write([]string{id, t, strconv.Itoa(Shown(p.Rating)), strconv.Itoa(p.Rated), strconv.Itoa(p.Wins), strconv.Itoa(p.Losses),
				strconv.Itoa(p.Draws), strconv.Itoa(p.Opponents), last})
		}
	}
	w.Flush()
	return tb.Bytes()
}

func (b *Bot) cmdExport(i *discordgo.InteractionCreate, g *GuildConfig) {
	if !b.requireOwnerAdmin(i, g) { // batch 43: /admin (admin43.go); batch 54: still the owner's (everyone's data)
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
	tc := ExportTierCSV(ratings) // batch 44
	text := fmt.Sprintf("Export: %d players, %d matches.", len(ratings), len(ms))
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, AllowedMentions: noMentions(),
		Files: []*discordgo.File{{Name: "ffc-ratings.csv", ContentType: "text/csv", Reader: bytes.NewReader(rc)},
			{Name: "ffc-matches.csv", ContentType: "text/csv", Reader: bytes.NewReader(sc)},
			{Name: "ffc-tier-ratings.csv", ContentType: "text/csv", Reader: bytes.NewReader(tc)}}}); err != nil {
		log.Printf("export: %v", err)
	}
	b.ownerLog(fmt.Sprintf("%s exported the ratings and matches (in %s).", mention(i.Member.User.ID), b.serverLabel(g.GuildID)))
}

// ---------------------------------------------------------------- /match create, /match set-score

var matchCommand = &discordgo.ApplicationCommand{
	Name: "match", Description: "Mods: fix a score, cancel a match, or enter one the server missed", DefaultMemberPermissions: &permModOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "enter", Description: "Add a match the server missed",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionUser, Name: "a", Description: "Player A", Required: true},
				{Type: discordgo.ApplicationCommandOptionUser, Name: "b", Description: "Player B", Required: true},
				// Batch 58 (U12): optional; left out, a who-won card with buttons asks (fix58.go).
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "a_wins", Description: "Battles A won (leave out to pick who won with buttons)", MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "b_wins", Description: "Battles B won (leave out to pick who won with buttons)", MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "draws", Description: "Drawn battles", MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionString, Name: "time", Description: "When it was played, up to 7 days ago: pick one, or type e.g. yesterday 9pm (default: now)", Autocomplete: true}, // batch 55 (U26)
				{Type: discordgo.ApplicationCommandOptionString, Name: "tier", Description: "The tier it was played in (default: no tier)",
					Choices: tierChoices("No tier")}, // batch 44
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "fix-score", Description: "Fix a match's score",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "match", Description: "Pick the match (or type its #number)", Required: true, Autocomplete: true},
				// Batch 58 (U12): optional; left out, the who-won card with the players' names asks (fix58.go).
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "a_wins", Description: "Battles the first-listed player won (leave out to pick who won with buttons)", MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "b_wins", Description: "Battles the second-listed player won (leave out to pick who won with buttons)", MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "draws", Description: "Drawn battles", MinValue: ptrF(0), MaxValue: MaxPerField},
				{Type: discordgo.ApplicationCommandOptionBoolean, Name: "didnt_finish", Description: "The match didn't finish (no result)"},
				{Type: discordgo.ApplicationCommandOptionString, Name: "tier", Description: "The tier it was played in (default: keep the match's tier)",
					Choices: tierChoices("No tier")}, // batch 44
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "cancel", Description: "Cancel a match (results up to 7 days old)",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "match", Description: "Pick the match (or type its #number)", Required: true, Autocomplete: true},
			}},
	},
}

func (b *Bot) cmdMatch(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	sub, opts := subOpts(d)
	switch sub { // batch 43: enter, fix-score and cancel were create, set-score and void (old names still accepted)
	case "enter", "create":
		b.matchCreate(i, g, opts) // batch 52 (bot audit M3/B17): the head-mod check is in there, after the defer
	case "fix-score", "set-score":
		b.matchSetScore(i, g, opts)
	case "cancel", "void":
		b.cmdVoid(i, g, opts)
	}
}

func (b *Bot) matchCreate(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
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
	typed := hasOpt(opts, "a_wins") || hasOpt(opts, "b_wins") || hasOpt(opts, "draws") // batch 58: else the card
	if typed && sc.Total() == 0 {
		b.replyEphemeral(i, "Enter at least one battle.")
		return
	}
	tier, _ := parseTierCode(optString(opts, "tier")) // batch 44: omitted or "none" = no tier
	at := b.now()
	if raw := optString(opts, "time"); raw != "" {
		t, ok := ParseWhen(raw, b.now(), b.zone()) // batch 55 (U26): a picked preset, or typed (when.go)
		if !ok || t.After(b.now()) {
			b.replyEphemeral(i, "Time must be a past time: pick one from the list, or type e.g. `yesterday 9pm` (Eastern).")
			return
		}
		if b.now().Sub(t) > EnterMaxAge { // before the card asks who won
			b.replyEphemeral(i, EnterTooOldText)
			return
		}
		at = t
	}
	if !typed { // batch 58 (U12): who won with buttons, then "Add match: …?" (fix58.go)
		b.startEnterCard(i, g, ua.ID, ub.ID, at, tier)
		return
	}
	b.defer_(i, true)
	// Batch 52 (bot audit M3/B17): after the defer (the check makes REST lookups in the other servers).
	if !b.headModDeferred(i, g) { // batch 36 (red team): an invented match is rated at once and can decide a set
		return
	}
	b.editReply(i, b.enterMatch(i.Member.User.ID, g, ua.ID, ub.ID, sc, tier, at))
}

// EnterMaxAge: how far back a mod can enter a match (batch 168): an older one would change every later rating.
const EnterMaxAge = 7 * 24 * time.Hour

// EnterTooOldText: the answer for an older one.
const EnterTooOldText = "That's more than 7 days ago. Nothing was entered: it would change every rating since."

// enterTwice: why the pair's match at that time can't be entered ("" = it can): one is there already within a minute.
func (b *Bot) enterTwice(ctx context.Context, a, bID string, at time.Time) string {
	ms, err := b.store.MatchesOf(ctx, a)
	if err != nil {
		return "Couldn't check their matches. Try again."
	}
	for _, m := range ms {
		if (m.A == bID || m.B == bID) && m.Report.State == StateFinal && m.StartedAt.Sub(at).Abs() < time.Minute {
			return fmt.Sprintf("Match `#%d` of these two is at that time already. Another one? Give it its own time.", m.ID)
		}
	}
	return ""
}

// enterMatch adds a match of a and bID with score sc in tier, played at, for mod acting in g (the typed
// `/mod match enter`, and Yes on the batch 58 add card), and returns the answer for the mod.
func (b *Bot) enterMatch(mod string, g *GuildConfig, a, bID string, sc Score, tier string, at time.Time) string {
	aw, bw, dr := sc.A, sc.B, sc.D
	ctx, cancel := b.ctx()
	defer cancel()
	if b.now().Sub(at) > EnterMaxAge {
		return EnterTooOldText
	}
	b.mu.Lock()
	if no := b.enterCasual(ctx, a, bID, at); no != "" {
		b.mu.Unlock()
		return no
	}
	if no := b.enterTwice(ctx, a, bID, at); no != "" {
		b.mu.Unlock()
		return no
	}
	id, err := b.store.NextManualID(ctx)
	if err != nil {
		b.mu.Unlock()
		return "Couldn't create it. Try again."
	}
	m := &Match{ID: id, A: a, B: bID, StartedAt: at, EndedAt: at}
	m.Report = Report{EndedAt: at, State: StatePending}
	if _, err := b.store.InsertMatch(ctx, m); err != nil {
		b.mu.Unlock()
		return "Couldn't create it. Try again."
	}
	prev := m.Report.State
	m.Report.SetScore(ClaimWithTier(sc.Claim(), tier), mod, b.now())
	m.DecidedIn = g.GuildID
	if _, err := b.store.SaveReportIf(ctx, m, prev); err != nil {
		// Batch 52 (bot audit UX-13): the half-made match is removed again (it stayed as a "no score yet" match),
		// with its own context. It isn't attached to a tournament set yet (that comes after the score).
		log.Printf("enter match %d: save score: %v", m.ID, err)
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		if derr := b.store.DeleteManualMatch(dctx, m.ID); derr != nil {
			log.Printf("enter match %d: remove the half-made match: %v", m.ID, derr)
		}
		dcancel()
		b.mu.Unlock()
		return "Couldn't save the score. Try again."
	}
	b.tournamentForSession(ctx, m)
	b.event(ctx, EventModCreated, m.ID, g.GuildID)
	b.afterChange(ctx, m, prev)
	b.mu.Unlock()
	b.postMatch(ctx, m)
	tierText := ""
	if tier != "" {
		tierText = ", " + TierName(tier)
	}
	b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActEnter, Target: strconv.FormatInt(m.ID, 10), A: a, B: bID}, fmt.Sprintf("%s entered match `#%d`: %s %d–%d %s (%s%s) in %s.", mention(mod), m.ID, mention(a), aw, bw, mention(bID),
		plural(dr, "draw", "draws"), tierText, b.serverLabel(g.GuildID)))
	return fmt.Sprintf("Added the match: %s %d–%d %s%s. Ratings recalculated.", mention(a), aw, bw, mention(bID), tierText)
}

func (b *Bot) matchSetScore(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	id := optInt(opts, "match")
	aw, bw, dr := int(optInt(opts, "a_wins")), int(optInt(opts, "b_wins")), int(optInt(opts, "draws"))
	claim := Score{A: aw, B: bw, D: dr}.Claim()
	dnf, _ := optBool(opts, "didnt_finish")
	if !dnf && !hasOpt(opts, "a_wins") && !hasOpt(opts, "b_wins") && !hasOpt(opts, "draws") {
		// Batch 58 (U12): no numbers: the who-won card with the players' names (fix58.go); a tier option picks its tier.
		var tier *string
		if t, ok := parseTierCode(optString(opts, "tier")); ok && optString(opts, "tier") != "" {
			tier = &t
		}
		b.showFixCard(i, id, tier)
		return
	}
	if dnf {
		claim = ClaimDNF
	} else if aw+bw+dr == 0 {
		b.replyEphemeral(i, "Enter at least one battle, or set didnt_finish.")
		return
	}
	b.defer_(i, true)
	// batch 17c: the effect first, Confirm applies it (correction.go); batch 44: with the tier option
	b.previewCorrectionTier(i, g, CorrSetScore, id, claim, optString(opts, "tier"))
}

// SetScoreRefusedText: why /mod match fix-score can't change a match (batch 51, bot audit M6: + the expired ones
// older than 7 days).
const SetScoreRefusedText = "That match can't be changed: it was cancelled or never posted, or it was dropped over 7 days ago."

// applySetScore sets match id's score for mod, acting in guildID (after the preview's Confirm), and returns the
// answer for the mod. head: a head mod (batch 21: needed when the match is already final). The write only lands
// while the match is still in the state read here (first decision wins).
func (b *Bot) applySetScore(mod, guildID string, head bool, id int64, claim string) string {
	b.mu.Lock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit B2): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.mu.Unlock()
		return "No match with that number."
	}
	if PlayedIn(mod, m.A, m.B) {
		b.mu.Unlock()
		return OwnMatchText
	}
	prev := m.Report.State
	if prev == StateFinal && !head {
		b.mu.Unlock()
		return HeadModOnlyText
	}
	if !head && b.otherServersSet(ctx, m, guildID) {
		b.mu.Unlock()
		return HeadModActionText
	}
	before := snapOf(m) // batch 57 (M29): what Undo puts back
	if !m.Report.SetScore(claim, mod, b.now()) {
		b.mu.Unlock()
		return SetScoreRefusedText
	}
	m.DecidedIn = guildID
	won, err := b.store.SaveReportIf(ctx, m, prev)
	if err != nil {
		b.mu.Unlock()
		return "Couldn't save that. Try again."
	}
	if !won {
		b.mu.Unlock()
		if cur, err := b.store.Match(ctx, id); err == nil && deciderOf(cur) != "" {
			return AlreadyDecidedText(cur, b.serverLabel(cur.DecidedIn))
		}
		return "Someone changed that match just now, so nothing happened. Try again."
	}
	b.event(ctx, EventModScore, m.ID, guildID)
	after := snapOf(m)
	b.afterChangeLater(ctx, m, prev, true, fmt.Sprintf("set-score of #%d", m.ID)) // Batch 52 (bot audit UX-2/M5 follow-up): other posts in the background
	b.mu.Unlock()
	what := claimText(m, claim)
	b.modAct(ctx, true, ModAction{Mod: mod, Guild: guildID, Kind: ActScore, Target: strconv.FormatInt(m.ID, 10), A: m.A, B: m.B,
		Before: before, After: after}, // batch 57 (M29, M25)
		fmt.Sprintf("%s set match `#%d` (%s vs %s) to %s in %s.", mention(mod), m.ID, mention(m.A), mention(m.B), what, b.serverLabel(guildID)))
	return fmt.Sprintf("Match `#%d` set to %s. Ratings recalculated. "+UndoHint, m.ID, what)
}
