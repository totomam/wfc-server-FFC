package main

import (
	"context"
	"log"
	"slices"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The "Linked" role (batch 17a, owner): per server, config "linked_role" (a name) in the guild entry. The bot
// creates the role when it is missing (never mentionable, no permissions, not shown separately), keeps its id in
// meta (linked_role_id:<guild>) and renames it in place when the name in the config changes (a name the server gave it stays, batch 195). Emoji policy
// (2026-12-14, emoji_policy.go): the name is used without emoji, so a config that still says "Linked ✅" gives
// "Linked" and the role the bot made under the old name is renamed in place, never made twice; a role of either name
// that the bot has no id for (meta lost) is taken over when it is a plain one (no permissions, not managed). A member gets it after
// a successful link (pollLinks) and from the sync below (players linked before, rejoins, /mod bot transfer's new
// account); it goes on /unlink of their last profile, /mod unlink-player of all of them, /forget-me and a
// /mod bot transfer away (removeMemberRoles). The bot has no member list (no privileged intents), so it only removes the
// role on those events, never by scanning the server. Roles never ping: the role isn't mentionable and every post
// uses allowed mentions.

const (
	metaLinkedRole  = "linked_role_id:"   // + guild id
	metaLinkedName  = "linked_role_name:" // + guild id: the name from the config that the role last got
	linkedSyncEvery = 15 * time.Minute
	linkedFullEvery = time.Hour
)

// ensureLinkedRole: the id of guild g's linked role, created or renamed as needed ("" when none is configured).
func (b *Bot) ensureLinkedRole(ctx context.Context, g GuildConfig) (string, error) {
	name := linkedRoleName(g)
	store := b.uxKV()
	if name == "" || store == nil {
		return "", nil
	}
	b.ux.postMu.Lock() // the link poll and the sync may both get here: create the role once
	defer b.ux.postMu.Unlock()
	stored, err := store.Meta(ctx, metaLinkedRole+g.GuildID)
	if err != nil {
		return "", err
	}
	roles, err := b.s.GuildRoles(g.GuildID)
	if err != nil {
		return "", err
	}
	off := false
	for _, r := range roles {
		if r.ID != stored || stored == "" {
			continue
		}
		given, err := store.Meta(ctx, metaLinkedName+g.GuildID)
		if err != nil {
			return "", err
		}
		want := r.Name // batch 195: a name the server gave stays, until the name in the config changes
		if given != name {
			want = name
		}
		if r.Name != want || r.Mentionable {
			if _, err := b.s.GuildRoleEdit(g.GuildID, r.ID, &discordgo.RoleParams{Name: want, Mentionable: &off}); err != nil {
				log.Printf("linked role %s in %s: %v", r.ID, g.GuildID, err)
				return r.ID, nil
			}
		}
		if given != name {
			if err := store.SetMeta(ctx, metaLinkedName+g.GuildID, name); err != nil {
				return "", err
			}
		}
		return r.ID, nil
	}
	if r := adoptableLinkedRole(withoutRole(roles, g.AllModRoles()...), g.LinkedRole, name); r != nil {
		if r.Name != name || r.Mentionable {
			if _, err := b.s.GuildRoleEdit(g.GuildID, r.ID, &discordgo.RoleParams{Name: name, Mentionable: &off}); err != nil {
				log.Printf("linked role %s in %s: %v", r.ID, g.GuildID, err)
			}
		}
		if err := store.SetMeta(ctx, metaLinkedRole+g.GuildID, r.ID); err != nil {
			return "", err
		}
		_ = store.SetMeta(ctx, metaLinkedName+g.GuildID, name)
		log.Printf("took over the existing linked role %q (%s) in %s", r.Name, r.ID, g.GuildID)
		return r.ID, nil
	}
	var none int64
	r, err := b.s.GuildRoleCreate(g.GuildID, &discordgo.RoleParams{Name: name, Hoist: &off, Mentionable: &off, Permissions: &none})
	if err != nil {
		return "", err
	}
	if err := store.SetMeta(ctx, metaLinkedRole+g.GuildID, r.ID); err != nil {
		return "", err
	}
	_ = store.SetMeta(ctx, metaLinkedName+g.GuildID, name)
	log.Printf("created the linked role %q in %s", name, g.GuildID)
	return r.ID, nil
}

// linkedRoleName: the linked role's name in guild g, without emoji ("Linked ✅" -> "Linked"; "" = none).
func linkedRoleName(g GuildConfig) string { return stripEmoji(g.LinkedRole) }

// withoutRole: roles without id. The bot never takes over the mod role for something it gives to players.
func withoutRole(roles []*discordgo.Role, ids ...string) []*discordgo.Role {
	return slices.DeleteFunc(slices.Clone(roles), func(r *discordgo.Role) bool { return r != nil && slices.Contains(ids, r.ID) })
}

// adoptableLinkedRole: a role the bot has no id for but that is the linked role under the configured name, the
// emoji-free name or the old emoji one ("Linked ✅"), preferring the emoji-free name; only a plain role (no
// permissions, not managed by an integration), since every linked member gets it.
func adoptableLinkedRole(roles []*discordgo.Role, configured, name string) *discordgo.Role {
	var found *discordgo.Role
	for _, r := range roles {
		if r == nil || r.Managed || r.Permissions != 0 || name == "" {
			continue
		}
		switch {
		case r.Name == name:
			return r
		case found == nil && (r.Name == configured || stripEmoji(r.Name) == name):
			found = r
		}
	}
	return found
}

// giveLinkedRole: user gets the linked role in every server that has one and where they are a member.
func (b *Bot) giveLinkedRole(ctx context.Context, user string) {
	for _, g := range b.guildList() {
		if g.LinkedRole == "" {
			continue
		}
		rid, err := b.ensureLinkedRole(ctx, g)
		if err != nil || rid == "" {
			if err != nil {
				log.Printf("linked role in %s: %v", g.GuildID, err)
			}
			continue
		}
		b.addLinkedRole(g.GuildID, rid, user, false)
	}
}

// addLinkedRole gives the role unless the member already has it (or isn't in the server). seen = skip members the
// last sync already found with it.
//
// Batch 52 (bot audit M11): looked = a member lookup was made (the sync paces those); a member who isn't in the
// server (Discord's 404) is remembered until the next full sync, so the syncs between don't look them up again.
func (b *Bot) addLinkedRole(guildID, roleID, user string, seen bool) (looked bool) {
	key := guildID + ":" + user
	if seen {
		b.ux.mu.Lock()
		ok := b.ux.linkedOK[key] || b.ux.linkedAbsent[key]
		b.ux.mu.Unlock()
		if ok {
			return false
		}
	}
	mem, err := b.s.GuildMember(guildID, user)
	if err != nil || mem == nil || mem.User == nil {
		if isNotFound(err) {
			b.ux.mu.Lock()
			if b.ux.linkedAbsent == nil {
				b.ux.linkedAbsent = map[string]bool{}
			}
			b.ux.linkedAbsent[key] = true
			b.ux.mu.Unlock()
		}
		return true // not a member there
	}
	b.ux.mu.Lock()
	delete(b.ux.linkedAbsent, key)
	b.ux.mu.Unlock()
	for _, r := range mem.Roles {
		if r == roleID {
			b.markLinked(key, true)
			return true
		}
	}
	if err := b.s.GuildMemberRoleAdd(guildID, user, roleID); err != nil {
		log.Printf("add linked role: %v", err)
		return true
	}
	b.markLinked(key, true)
	return true
}

func (b *Bot) markLinked(key string, ok bool) {
	b.ux.mu.Lock()
	defer b.ux.mu.Unlock()
	if b.ux.linkedOK == nil {
		b.ux.linkedOK = map[string]bool{}
	}
	if ok {
		b.ux.linkedOK[key] = true
	} else {
		delete(b.ux.linkedOK, key)
	}
}

// dropLinkedRole takes the linked role from user in every server where the bot made one.
func (b *Bot) dropLinkedRole(ctx context.Context, user string) {
	store := b.uxKV()
	if store == nil {
		return
	}
	for _, g := range b.guildList() {
		rid, err := store.Meta(ctx, metaLinkedRole+g.GuildID)
		if err != nil || rid == "" {
			continue
		}
		b.markLinked(g.GuildID+":"+user, false)
		if err := b.s.GuildMemberRoleRemove(g.GuildID, user, rid); err != nil {
			log.Printf("remove linked role in %s: %v", g.GuildID, err)
		}
	}
}

// linkedPace: the pause after each member lookup of a linked-role sync (batch 52, bot audit M11), so the sync
// doesn't crowd the member endpoint that interaction-time lookups use.
const linkedPace = 100 * time.Millisecond

// syncLinkedRoles gives the linked role to every linked player who lacks it (full = also re-check members the last
// sync already found with it: someone who left and rejoined). Paced like the level roles.
func (b *Bot) syncLinkedRoles(full bool) {
	var gs []GuildConfig
	for _, g := range b.guildList() {
		if g.LinkedRole != "" {
			gs = append(gs, g)
		}
	}
	if len(gs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ids, err := b.linkedPlayers(ctx)
	if err != nil {
		return
	}
	if full {
		b.ux.mu.Lock()
		b.ux.linkedOK = map[string]bool{}
		b.ux.linkedAbsent = map[string]bool{} // batch 52 (bot audit M11)
		b.ux.mu.Unlock()
	}
	for _, g := range gs {
		rid, err := b.ensureLinkedRole(ctx, g)
		if err != nil || rid == "" {
			if err != nil {
				log.Printf("linked role in %s: %v", g.GuildID, err)
			}
			continue
		}
		for _, id := range ids {
			if ctx.Err() != nil {
				return
			}
			if b.addLinkedRole(g.GuildID, rid, id, true) && !b.noPace {
				time.Sleep(linkedPace) // batch 52 (bot audit M11): the comment above said paced; nothing paced it
			}
		}
	}
}
