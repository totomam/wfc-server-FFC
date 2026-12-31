package main

import (
	"context"
	"log"
	"slices"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Rating-tier roles (batch 17b, owner): OPTIONAL twice over. A server gives them only when the config says so
// (rating_tiers.guilds; off everywhere by default), and a player only gets one after `/settings rating_tier:on`
// (off by default; table rating_tier_optin). The tier is the highest band of rating_tiers.tiers (default Bronze 0,
// Silver 1000, Gold 1100, Platinum 1200) whose min the player's shown rating reaches, once they are established
// (batch 42, rules42.go: like the leaderboard). Banned and deleted players get none. The roles ("FFC Bronze", ...) are
// created when missing, never mentionable and never hoisted, and found again by their stored id (tier_roles), never
// deleted. Checked every tierSyncEvery and right after /settings. `rating_tier:off` (or /forget-me, or /mod bot transfer
// for the old account) removes the role at the next check.

const tierSyncEvery = 15 * time.Minute

// TierFor: the tier index for a rating (-1 = none: not established yet, rules42.go).
func TierFor(tiers []Tier, p *PlayerRating, r RatingRules) int {
	if !r.EstablishedPlayer(p) {
		return -1
	}
	best := -1
	for k, t := range tiers {
		if Shown(p.Rating) >= t.Min {
			best = k
		}
	}
	return best
}

var tierSettingOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: "rank_role",
	Description: "A role for your rating (Bronze, Silver, Gold…), in servers that use them",
	Choices:     []*discordgo.ApplicationCommandOptionChoice{{Name: "on", Value: "on"}, {Name: "off", Value: "off"}}}

// commandList: the commands to register. /settings has rank_role only while a server uses rating roles.
func commandList(cfg *Config) []*discordgo.ApplicationCommand {
	used := false
	for _, on := range cfg.RatingTiers.Guilds {
		used = used || on
	}
	if !used {
		return commands
	}
	out := slices.Clone(commands)
	for k, c := range out {
		if c.Name == "settings" {
			cp := *c
			cp.Options = append(slices.Clone(c.Options), tierSettingOption)
			out[k] = &cp
		}
	}
	return out
}

// saveRankRole: the /settings rank_role option, saved when given (batch 56: the answer is the settings card).
// saved = it was given and saved; refused = why it couldn't be saved ("" = fine).
func (b *Bot) saveRankRole(ctx context.Context, user string, opts []*discordgo.ApplicationCommandInteractionDataOption) (saved bool, refused string) {
	v := optString(opts, "rank_role")
	if b.store == nil || (v != "on" && v != "off") {
		return false, ""
	}
	if err := b.store.SetTierOptIn(ctx, user, v == "on"); err != nil {
		log.Printf("tier opt-in: %v", err)
		return false, "Couldn't save your rating role. Try again."
	}
	b.goTiers() // the role follows within seconds (and at every check)
	return true, ""
}

// tierTick: start a tier check every tierSyncEvery (in the background: role changes are paced).
func (b *Bot) tierTick() {
	b.b17.mu.Lock()
	due := b.now().Sub(b.b17.tierAt) >= tierSyncEvery
	if due {
		b.b17.tierAt = b.now()
	}
	b.b17.mu.Unlock()
	if due {
		b.goTiers()
	}
}

// goTiers runs a tier check in the background (at once in tests).
func (b *Bot) goTiers() {
	if b.b17.sync {
		b.syncTiers()
		return
	}
	go safely("tier roles sync", b.syncTiers)
}

// syncTiers gives every opted-in member of each tier server exactly their tier's role and takes tier roles from
// members who opted out. One run at a time. Batch 52 (bot audit R11): a request while a run is going is not dropped:
// it marks a rerun, and the running sync goes once more when it is done (a /settings rating_tier change made during
// a sync waited for the next 15-minute one).
func (b *Bot) syncTiers() {
	b.b17.tierRerun.Store(true)
	for b.b17.tierRerun.Load() && b.b17.tierMu.TryLock() {
		b.b17.tierRerun.Store(false)
		func() {
			defer b.b17.tierMu.Unlock()
			b.syncTiersOnce()
		}()
	}
}

// syncTiersOnce is one tier-role sync (caller holds tierMu).
func (b *Bot) syncTiersOnce() {
	cfg := b.cfg()
	var guilds []GuildConfig
	for _, g := range b.guildList() {
		if cfg.TiersIn(g.GuildID) {
			guilds = append(guilds, g)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rows, err := b.store.TierOptIns(ctx)
	if err != nil || len(rows) == 0 {
		return
	}
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		return
	}
	banned := b.bannedSet(ctx)
	tiers := cfg.TierList()
	done := true
	for _, g := range guilds {
		roles, err := b.ensureTierRoles(ctx, g.GuildID, tiers)
		if err != nil {
			log.Printf("tier roles in %s: %v", g.GuildID, err)
			done = false
			continue
		}
		for _, r := range rows {
			want := -1
			if r.On && !r.Gone && !banned[r.ID] && !IsTombstone(r.ID) {
				want = TierFor(tiers, ratings[r.ID], b.cfg().RatingRules())
			}
			mem, err := b.s.GuildMember(g.GuildID, r.ID)
			if err != nil {
				continue // not in this server
			}
			if !b.applyTier(g.GuildID, mem, roles, want) {
				done = false
			}
		}
	}
	if done {
		_ = b.store.DropGoneTierOptIns(ctx) // their roles are off everywhere now
	}
}

// ensureTierRoles: the role id of each tier in guild (index = tier), creating missing ones (never mentionable) and
// making existing ones unmentionable.
func (b *Bot) ensureTierRoles(ctx context.Context, guildID string, tiers []Tier) ([]string, error) {
	existing, err := b.s.GuildRoles(guildID)
	if err != nil {
		return nil, err
	}
	stored, err := b.store.TierRoles(ctx, guildID)
	if err != nil {
		return nil, err
	}
	byID := map[string]*discordgo.Role{}
	for _, r := range existing {
		byID[r.ID] = r
	}
	out := make([]string, len(tiers))
	for k, t := range tiers {
		if id := stored[t.Name]; id != "" && byID[id] != nil {
			if byID[id].Mentionable {
				no := false
				if _, err := b.s.GuildRoleEdit(guildID, id, &discordgo.RoleParams{Mentionable: &no}); err != nil {
					log.Printf("tier role %s unmentionable: %v", id, err)
				}
			}
			out[k] = id
			continue
		}
		hoist, mentionable, none := false, false, int64(0) // none: else Discord copies those of @everyone
		r, err := b.s.GuildRoleCreate(guildID, &discordgo.RoleParams{Name: t.Name, Hoist: &hoist, Mentionable: &mentionable, Permissions: &none})
		if err != nil {
			return nil, err
		}
		if err := b.store.SetTierRole(ctx, guildID, t.Name, r.ID); err != nil {
			// Batch 52 (bot audit R12): the new role isn't remembered, so it is deleted (each sync made another).
			if derr := b.s.GuildRoleDelete(guildID, r.ID); derr != nil {
				log.Printf("delete unsaved tier role %s in %s: %v", r.ID, guildID, derr)
			}
			return nil, err
		}
		out[k] = r.ID
	}
	return out, nil
}

// applyTier: the member ends up with exactly the role of tier want among the tier roles (-1 = none). ok=false when a
// change failed (retried at the next check).
func (b *Bot) applyTier(guildID string, mem *discordgo.Member, roles []string, want int) bool {
	has := map[string]bool{}
	for _, r := range mem.Roles {
		has[r] = true
	}
	ok := true
	for k, rid := range roles {
		switch {
		case k == want && !has[rid]:
			if err := b.s.GuildMemberRoleAdd(guildID, mem.User.ID, rid); err != nil {
				log.Printf("add tier role: %v", err)
				ok = false
			}
			b.tierPace()
		case k != want && has[rid]:
			if err := b.s.GuildMemberRoleRemove(guildID, mem.User.ID, rid); err != nil {
				log.Printf("remove tier role: %v", err)
				ok = false
			}
			b.tierPace()
		}
	}
	return ok
}

func (b *Bot) tierPace() {
	if !b.noPace {
		time.Sleep(rolePace)
	}
}
