package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Batch 21: equal servers with home servers (owner: "Is there any way to remove the main and side server divide?";
// the design below approved "Yes").
//   - Every approved server is equal: the Get-started panel, the mod dashboard, the status embed, looking-for-battle
//     pings (still the opt-in role; on by default everywhere), restore reviews, disputes and the mod queue, /match,
//     /mod and /setup create_channels work the same in each. The allowlist (config `guilds`) is unchanged.
//   - Each linked player has a HOME server (table home_servers): where they linked, else (links from before batch
//     21) the server flagged "main" in the config; /settings home_server changes it (approved servers they are in).
//   - Battle reports are posted in every approved server where either player is a member (as before for copies);
//     a player is pinged ONLY in their home server and only when they are a member there; every other copy pings
//     nobody (allowed_mentions without users), so nobody is pinged twice. Copies stay in sync as before.
//   - Report window: 24 h for everyone (everyone is pinged at home). long_window is no longer set for new matches;
//     matches recorded with it keep their 48 h.
//   - Mods of ANY approved server settle disputes, use Send to mods' queue, /restore, /match and /mod. A dispute goes
//     to the mod queue of each player's home server (once per server); when none of those has a mod queue, to every
//     approved server's queue. The decision is atomic in the database (Store.SaveReportIf: UPDATE … WHERE state =
//     the state the mod saw), so the first one wins and a later one is told "Already decided by <mod> in <server>";
//     the other queue posts are edited to show it, with their buttons disabled. Every decision goes to the mod log
//     of EVERY approved server (modLogAll, no pings). R-codes: the same first-wins rule (restore_decisions).
//   - Head mods (batch 21-53) are gone (batch 54, owner: "There are no owner and head mods, just mods"): every mod
//     changes final results; IsHeadMod is CanModerate.
//   - The "main" flag is legacy: only the home-server default above and /admin's home (admin43.go) use it.

// legacyMain: the server flagged "main" in the config (nil when none). Batch 21: used ONLY for defaults (the home
// server of players linked before batch 21, the server whose Administrators may use /admin).
func (b *Bot) legacyMain() *GuildConfig {
	for _, g := range b.guildList() {
		if g.Main {
			return &g
		}
	}
	return nil
}

// homeOf: a player's effective home server: their stored one while it is still approved, else the legacy main
// server, else "" (then no copy pings them). Deleted players have none.
func (b *Bot) homeOf(ctx context.Context, user string) string {
	if user == "" || IsTombstone(user) {
		return ""
	}
	if b.store != nil {
		if gid, _, err := b.store.Home(ctx, user); err == nil && gid != "" && b.guild(gid) != nil {
			return gid
		} else if err != nil {
			log.Printf("home server of %s: %v", user, err)
		}
	}
	if m := b.legacyMain(); m != nil {
		return m.GuildID
	}
	return ""
}

// backfillHomes (start-up, idempotent): every known player without a home server gets one (Store.BackfillHomes).
func (b *Bot) backfillHomes(ctx context.Context) {
	if b.store == nil {
		return
	}
	def := ""
	if m := b.legacyMain(); m != nil {
		def = m.GuildID
	}
	n, err := b.store.BackfillHomes(ctx, def)
	if err != nil {
		log.Printf("home servers backfill: %v", err)
		return
	}
	if n > 0 {
		log.Printf("home servers backfill: %d player(s) got a home server", n)
	}
}

// PostTarget is one copy of a battle post: the server and which players it pings (only those at home there).
type PostTarget struct {
	GuildID  string
	Mentions []string
}

// PostTargets: where a battle between a and b is posted (batch 21): every approved server with a battle channel
// where at least one of them is a member, in config order, all identical (same text with the mentions rendered,
// same working buttons, kept in sync). A copy pings a player only when it is that player's home server (home) and
// they are a member there, so each player is pinged at most once and only at home; the rest ping nobody. Edits
// never ping. member(guild, user) reports membership.
func PostTargets(guilds []GuildConfig, member func(guild, user string) bool, home func(user string) string, a, b string) []PostTarget {
	var out []PostTarget
	for _, g := range guilds {
		if g.BattleChannel == "" {
			continue
		}
		ma, mb := member(g.GuildID, a), member(g.GuildID, b)
		if !ma && !mb {
			continue
		}
		t := PostTarget{GuildID: g.GuildID}
		if ma && home(a) == g.GuildID {
			t.Mentions = append(t.Mentions, a)
		}
		if mb && b != a && home(b) == g.GuildID {
			t.Mentions = append(t.Mentions, b)
		}
		out = append(out, t)
	}
	return out
}

// ModQueueGuilds: where a dispute is posted (batch 21): the mod queue of each given home server (once per server,
// approved servers with a mod queue only); when none of them has one, every approved server's mod queue.
func ModQueueGuilds(guilds []GuildConfig, homes ...string) []string {
	byID := map[string]GuildConfig{}
	for _, g := range guilds {
		byID[g.GuildID] = g
	}
	var out []string
	seen := map[string]bool{}
	for _, h := range homes {
		if g, ok := byID[h]; ok && g.ModQueueChannel != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, g := range guilds {
		if g.ModQueueChannel != "" {
			out = append(out, g.GuildID)
		}
	}
	return out
}

// modQueueGuildsFor: the mod queues of match m's dispute (its players' home servers).
func (b *Bot) modQueueGuildsFor(ctx context.Context, m *Match) []string {
	return ModQueueGuilds(b.guildList(), b.homeOf(ctx, m.A), b.homeOf(ctx, m.B))
}

// CanModerate: a mod (IsMod: the server's mod role or Administrator) of ANY approved server (batch 21; was the main
// server only). Required for anything that changes results or reads match history: dispute buttons, /match, /mod,
// /restore, someone else's match list.
func CanModerate(g *GuildConfig, member *discordgo.Member) bool {
	return g != nil && IsMod(g, member)
}

// IsHeadMod (batch 54, owner 2026-12-17: "There are no owner and head mods, just mods"): the head-mod tier is gone;
// every check that asked for a head mod now asks for a mod of the server the action is in (CanModerate). The old
// head_mod_role config field is still read (old configs load) but no longer used. guilds and rolesIn are unused,
// kept so the callers stay as they were. A mod still never decides or changes their own match or pair (PlayedIn).
func IsHeadMod(_ []GuildConfig, g *GuildConfig, member *discordgo.Member, _ func(guild string) ([]string, bool)) bool {
	return g != nil && member != nil && member.User != nil && CanModerate(g, member)
}

// isHeadMod: IsHeadMod (batch 54: CanModerate).
func (b *Bot) isHeadMod(g *GuildConfig, member *discordgo.Member) bool {
	return IsHeadMod(nil, g, member, nil)
}

// headModDeferred is requireHeadMod after a private defer (batch 52, bot audit B17/M3): the refusal is an edit of the
// deferred answer (batch 54: the check no longer reads Discord, but the callers defer first anyway).
func (b *Bot) headModDeferred(i *discordgo.InteractionCreate, g *GuildConfig) bool {
	if b.isHeadMod(g, i.Member) {
		return true
	}
	b.editReply(i, onlyModsText(g))
	return false
}

// otherServersSet (batch 36, red team): match m belongs to a set of a tournament run by another server than
// guildID. Batch 36 let a plain mod manage their own server's tournaments only and a head mod any; batch 54: every
// mod is what was a head mod, so the callers' "!head &&" never refuses a mod. A tournament that can't be read counts
// as another server's.
func (b *Bot) otherServersSet(ctx context.Context, m *Match, guildID string) bool {
	if m.TID == 0 {
		return false
	}
	t, err := b.store.Tournament(ctx, m.TID)
	return err != nil || t == nil || t.GuildID != guildID
}

// HeadModOnlyText: why someone who isn't a mod can't change a final result (batch 54: no head mods).
const HeadModOnlyText = "That match is already final. Only mods can change it." // batch 53 (wording audit M30; owner: no head mods)

// serverLabel: a server's name for mod texts ("another server" when the gateway doesn't know it).
func (b *Bot) serverLabel(guildID string) string {
	if guildID == "" {
		return "another server"
	}
	if n := b.serverName(guildID); n != "" {
		return "**" + escapeName(n) + "**"
	}
	return "another server"
}

// deciderOf: the mod who settled or voided m ("" when no mod decided it).
func deciderOf(m *Match) string {
	switch m.Report.State {
	case StateVoid:
		return m.Report.VoidedBy
	case StateFinal:
		if id, ok := strings.CutPrefix(m.Report.FinalBy, "mod:"); ok {
			return id
		}
	}
	return ""
}

// AlreadyDecidedText: the answer to a mod whose decision came second. where = the deciding server's label.
func AlreadyDecidedText(m *Match, where string) string {
	if mod := deciderOf(m); mod != "" {
		return fmt.Sprintf("Already decided by %s in %s: match `#%d` is %s.", mention(mod), where, m.ID, decidedWhat(m))
	}
	return "That match isn't waiting for a mod any more."
}

// decidedWhat: "cancelled" or "final: <score>".
func decidedWhat(m *Match) string {
	if m.Report.State == StateVoid {
		return "cancelled"
	}
	return "final: " + claimText(m, m.Report.Outcome)
}

// ---------------------------------------------------------------- /settings home_server

var homeServerOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: "home_server",
	Description: "The server where battle reports ping you (pick one you're in)", Autocomplete: true}

func init() {
	for _, c := range commands {
		if c.Name == "settings" {
			c.Options = append(c.Options, homeServerOption)
		}
	}
}

// homeChoices: the approved servers user is a member of, for /settings home_server (names from the gateway).
func (b *Bot) homeChoices(user, typed string) []*discordgo.ApplicationCommandOptionChoice {
	var out []*discordgo.ApplicationCommandOptionChoice
	typed = strings.ToLower(strings.TrimSpace(typed))
	for _, g := range b.guildList() {
		if !b.isMember(g.GuildID, user) {
			continue
		}
		name := b.serverName(g.GuildID)
		if name == "" {
			name = "Server …" + g.GuildID[max(0, len(g.GuildID)-4):]
		}
		if typed != "" && !strings.Contains(strings.ToLower(name), typed) && !strings.Contains(g.GuildID, typed) {
			continue
		}
		out = append(out, choice(name, g.GuildID))
	}
	return out
}

// setHomeServer: /settings home_server:<id>. Returns the reply line ("" = nothing asked) and whether it was saved.
func (b *Bot) setHomeServer(ctx context.Context, i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) (string, bool) {
	raw := optString(opts, "home_server")
	if raw == "" {
		return "", false
	}
	user := i.Member.User.ID
	g := b.guild(raw)
	if g == nil {
		return "That isn't an approved FFC server. Pick one from the list.", false
	}
	if raw != i.GuildID && !b.isMember(raw, user) {
		return "You aren't a member of that server. Pick one you're in.", false
	}
	if err := b.store.SetHome(ctx, user, raw, HomeFromUser); err != nil {
		log.Printf("set home %s: %v", user, err)
		return "Couldn't save your home server. Try again.", false
	}
	return "", true
}
