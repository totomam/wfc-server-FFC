package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Tournament set threads and the temporary tournament role (batch 17c, owner-approved).
//
// Threads: when a set opens, its pairing post (Ready button, friend codes, deadline, and later the result) goes into
// a new PRIVATE thread of the tournament channel with only the two players added and pinged (a tournament may ping
// in the server running it). When the server can't make private threads, a public thread; when the bot can't make
// threads at all, or can't post in one, the pairing post goes in the channel as before and the mod log gets the
// reason once per tournament. The thread name is "Match 3 · <tournament>" (no player names: /forget-me can't rename
// threads). Once the set is decided the result is posted there (no pings) and the thread is archived; an edit of an
// archived thread's post (a correction, /forget-me) unarchives it for the edit and archives it again, and a set
// that is reopened gets its thread back. Config `tournament_threads` (default on).
//
// Role: tournament players hold a temporary role (config `tournament_role`, default "In tournament", created
// below the bot's role, not mentionable, not hoisted) while they are still in: from the start until they drop,
// are forfeited, are knocked out of a double elimination (no set left to play), or the tournament ends or is
// cancelled. Who holds it is kept in tournament_role_holders, so the bot only ever takes it from members it gave
// it to. Missing Manage Roles: skipped, logged to the mod log once per tournament.

// threadArchiveMinutes: a set thread auto-archives after a week without messages (Discord's longest).
const threadArchiveMinutes = 10080

// noteOnce: notes already made this run (key "<tournament>:<what>"), so a missing permission is logged once
// per tournament, not once per set.
var noteOnce sync.Map

// modLogOnce: a note about the bot's own permissions (no thread, no role, no event). Batch 43 (owner: server and bot
// matters are the owner's): the journal only, once per key; it was a mod-log post.
func (b *Bot) modLogOnce(_ context.Context, guildID, key, text string) {
	if _, dup := noteOnce.LoadOrStore(key, true); dup {
		return
	}
	log.Printf("bot permissions in %s: %s", guildID, text)
}

// threadRetry: after a refused thread, the bot posts in the channel without trying again for this long (a mod who
// fixes the permission sees threads again within it, without a restart).
const threadRetry = 30 * time.Minute

// threadBlocks: "<tournament>:<what>" -> when threads were last refused.
var threadBlocks sync.Map

func (b *Bot) block(tid int64, what string) {
	threadBlocks.Store(fmt.Sprintf("%d:%s", tid, what), b.now())
}

func (b *Bot) blocked(tid int64, what string) bool {
	v, ok := threadBlocks.Load(fmt.Sprintf("%d:%s", tid, what))
	return ok && b.now().Sub(v.(time.Time)) < threadRetry
}

// discordReason: Discord's short reason for a refused request ("Missing Permissions (50013)").
func discordReason(err error) string {
	var re *discordgo.RESTError
	if errors.As(err, &re) && re.Message != nil && re.Message.Message != "" {
		return fmt.Sprintf("%s (%d)", re.Message.Message, re.Message.Code)
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// ThreadName: "Match 3 · Winter Cup" (at most 100 characters).
func ThreadName(t *Tournament, m *TMatch) string {
	return truncRunes(fmt.Sprintf("Set %d · %s", m.Key+1, t.Name), 100)
}

// sendPairing posts a new pairing post: in a new set thread when possible, else in ch (the old behaviour).
func (b *Bot) sendPairing(ctx context.Context, t *Tournament, m *TMatch, ch, text string, comps []discordgo.MessageComponent) (*discordgo.Message, error) {
	users := []string{m.A, m.B}
	if !b.cfg().ThreadsOn() || ch == "" || t.Rules.Threads == ThreadsNone {
		return b.sendTo(ch, text, comps, users)
	}
	name := ThreadName(t, m)
	if b.blocked(t.ID, "nothread") {
		return b.sendTo(ch, text, comps, users)
	}
	var th *discordgo.Channel
	err := errors.New("private threads refused earlier")
	private := !b.blocked(t.ID, "private") && t.Rules.Threads != ThreadsPublic
	if private {
		th, err = b.s.ThreadStartComplex(ch, &discordgo.ThreadStart{Name: name, AutoArchiveDuration: threadArchiveMinutes,
			Type: discordgo.ChannelTypeGuildPrivateThread, Invitable: false})
	}
	if err != nil {
		if private {
			b.block(t.ID, "private")
		}
		perr := err
		private = false
		th, err = b.s.ThreadStartComplex(ch, &discordgo.ThreadStart{Name: name, AutoArchiveDuration: threadArchiveMinutes,
			Type: discordgo.ChannelTypeGuildPublicThread})
		if err == nil {
			b.stickyPosted(ch) // batch 19: a public thread leaves a "started a thread" line in the channel (sticky.go)
			if t.Rules.Threads != ThreadsPublic {
				b.modLogOnce(ctx, t.GuildID, fmt.Sprintf("%d:public", t.ID), fmt.Sprintf("**%s**: couldn't create private threads (%s), so set threads are public. Give the bot **Create Private Threads** in <#%s>.",
					escapeName(t.Name), discordReason(perr), ch))
			}
		}
	}
	if err != nil {
		b.block(t.ID, "nothread")
		b.modLogOnce(ctx, t.GuildID, fmt.Sprintf("%d:nothread", t.ID), fmt.Sprintf("**%s**: couldn't create a thread for the sets (%s), so the sets are posted in <#%s> as before. Give the bot **Create Private Threads** (or Create Public Threads) and **Send Messages in Threads** there.",
			escapeName(t.Name), discordReason(err), ch))
		return b.sendTo(ch, text, comps, users)
	}
	for _, u := range users {
		if aerr := b.s.ThreadMemberAdd(th.ID, u); aerr != nil {
			log.Printf("thread %s: add %s: %v", th.ID, u, aerr) // the ping in the post adds them too
		}
	}
	msg, err := b.sendTo(th.ID, text, comps, users)
	if err != nil {
		b.modLogOnce(ctx, t.GuildID, fmt.Sprintf("%d:threadpost", t.ID), fmt.Sprintf("**%s**: couldn't post in a set thread (%s), so the sets are posted in <#%s> as before. Give the bot **Send Messages in Threads** there.",
			escapeName(t.Name), discordReason(err), ch))
		if _, derr := b.s.ChannelDelete(th.ID); derr != nil {
			log.Printf("thread %s: delete the empty thread: %v", th.ID, derr)
		}
		return b.sendTo(ch, text, comps, users)
	}
	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second) // Batch 51 (bot audit T1): fresh
	defer scancel()
	if err := b.store.AddTournamentThread(sctx, TThread{ThreadID: th.ID, GuildID: t.GuildID, TID: t.ID, Key: m.Key, Private: private}); err != nil {
		log.Printf("thread %s: save: %v", th.ID, err)
	}
	return msg, nil
}

// setArchived archives or unarchives a set thread (and stores it). Errors are logged; the next change retries.
func (b *Bot) setArchived(ctx context.Context, threadID string, archived bool) error {
	_, err := b.s.ChannelEditComplex(threadID, &discordgo.ChannelEdit{Archived: &archived})
	if err != nil {
		log.Printf("thread %s: archived=%v: %v", threadID, archived, err)
		return err
	}
	return b.store.SetThreadArchived(ctx, threadID, archived)
}

// editPairingPost edits a pairing post; when it is in an archived set thread (archived by the bot or by Discord
// after a week), the thread is unarchived and the edit tried again. rearchive: archive it again afterwards (a
// stale post); otherwise the caller decides (syncThread).
func (b *Bot) editPairingPost(e *discordgo.MessageEdit, rearchive bool) error {
	_, err := b.s.ChannelMessageEditComplex(e)
	if err == nil || b.store == nil {
		return err
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if _, ok, _ := b.store.TournamentThread(ctx, e.Channel); !ok {
		return err
	}
	if uerr := b.setArchived(ctx, e.Channel, false); uerr != nil {
		return err
	}
	_, err = b.s.ChannelMessageEditComplex(e)
	if rearchive {
		_ = b.setArchived(ctx, e.Channel, true)
	}
	return err
}

// syncThread: after set m's post changed, post the result in its thread and archive it when the set is decided;
// unarchive it when the set is open again.
func (b *Bot) syncThread(ctx context.Context, t *Tournament, m *TMatch) {
	if m.MsgChannel == "" {
		return
	}
	th, ok, err := b.store.TournamentThread(ctx, m.MsgChannel)
	if err != nil || !ok {
		return
	}
	switch done := m.State == TMDone; {
	case done && !th.Archived:
		if _, err := b.sendTo(th.ThreadID, SetDoneLineIn(t, m, b.tChannel(t)), nil, nil); err != nil {
			log.Printf("thread %s: result: %v", th.ThreadID, err)
		}
		_ = b.setArchived(ctx, th.ThreadID, true)
	case !done && th.Archived:
		_ = b.setArchived(ctx, th.ThreadID, false)
	}
}

// SetDoneLineIn: the closing line of a set thread (no pings), linking the bracket's channel ("" = not known).
func SetDoneLineIn(t *Tournament, m *TMatch, bracketCh string) string {
	where := "the tournament channel"
	if bracketCh != "" {
		where = "<#" + bracketCh + ">"
	}
	if t.State != TStateRunning {
		return iconPrefix("ui_lock") + fmt.Sprintf("Set %d is done. The bracket: %s.", m.Key+1, where)
	}
	return iconPrefix("ui_lock") + fmt.Sprintf("Set %d is done. What's next? **My next set** in %s.", m.Key+1, where)
}

// setChannel: where notes about set m go: its thread while it is open, else the tournament channel.
func (b *Bot) setChannel(ctx context.Context, t *Tournament, m *TMatch) string {
	if m.MsgChannel != "" && m.MsgChannel != b.tChannel(t) {
		if th, ok, err := b.store.TournamentThread(ctx, m.MsgChannel); err == nil && ok && !th.Archived {
			return th.ThreadID
		}
	}
	return b.tChannel(t)
}

// ---------------------------------------------------------------- the temporary tournament role

// StillIn: the players of tournament t who should hold the role now: none unless it is running; the players who
// haven't dropped; in a double elimination only those with a set left (playable or waiting for them).
func StillIn(t *Tournament, ps []TPlayer, ms []*TMatch) map[string]bool {
	out := map[string]bool{}
	if t.State != TStateRunning {
		return out
	}
	for _, p := range ps {
		if !p.Dropped && !IsTombstone(p.ID) {
			out[p.ID] = true
		}
	}
	if t.Format != FormatDoubleElim {
		return out
	}
	alive := map[string]bool{}
	for _, m := range ms {
		if m.State != TMDone && !m.NotNeeded {
			alive[m.A], alive[m.B] = true, true
		}
	}
	for id := range out {
		if !alive[id] {
			delete(out, id)
		}
	}
	return out
}

// tournamentRole: the server's tournament role id (created when missing and create is set; "" = none/off).
func (b *Bot) tournamentRole(ctx context.Context, t *Tournament, create bool) string {
	name := b.cfg().TournamentRoleName()
	if name == "" {
		return ""
	}
	key, nameKey := "tournament_role:"+t.GuildID, "tournament_role_name:"+t.GuildID
	id, err := b.store.Meta(ctx, key)
	if err != nil { // Batch 52 (bot audit T9): a failed read isn't "no role yet" (it made another role)
		log.Printf("tournament role in %s: %v", t.GuildID, err)
		return ""
	}
	if id != "" {
		roles, err := b.s.GuildRoles(t.GuildID)
		if err != nil {
			return id // can't check now: keep using it
		}
		for _, r := range roles {
			if r.ID == id {
				// As linkedRole: a name the server gave stays, until the name in the config changes.
				if given, err := b.store.Meta(ctx, nameKey); err == nil && given != name {
					if r.Name != name {
						if _, err := b.s.GuildRoleEdit(t.GuildID, id, &discordgo.RoleParams{Name: name}); err != nil {
							log.Printf("tournament role rename in %s: %v", t.GuildID, err)
							return id
						}
					}
					_ = b.store.SetMeta(ctx, nameKey, name)
				}
				return id
			}
		}
		id = "" // deleted by hand
	}
	if !create {
		return ""
	}
	hoist, mentionable, none := false, false, int64(0) // permissions left out would be those of @everyone
	r, err := b.s.GuildRoleCreate(t.GuildID, &discordgo.RoleParams{Name: name, Hoist: &hoist, Mentionable: &mentionable, Permissions: &none})
	if err != nil {
		b.modLogOnce(ctx, t.GuildID, fmt.Sprintf("%d:role", t.ID), fmt.Sprintf("**%s**: couldn't create the \"%s\" role (%s). Give the bot **Manage Roles** (and keep its role above that one), or set `tournament_role` to \"off\".",
			escapeName(t.Name), escapeName(name), discordReason(err)))
		return ""
	}
	if err := b.store.SetMeta(ctx, key, r.ID); err != nil {
		log.Printf("tournament role id: %v", err)
		if derr := b.s.GuildRoleDelete(t.GuildID, r.ID); derr != nil { // batch 168: a role the bot doesn't remember is of no use
			log.Printf("tournament role %s: not saved and not deleted: %v", r.ID, derr)
		}
		return ""
	}
	_ = b.store.SetMeta(ctx, nameKey, name)
	return r.ID
}

// syncTournamentRole gives the role to the players still in and takes it from everyone else the bot gave it to in
// that server. Called after every tournament change (renderTournament); does nothing when nothing changed.
func (b *Bot) syncTournamentRole(ctx context.Context, t *Tournament) {
	if b.store == nil {
		return
	}
	want := map[string]int64{} // of every running tournament here: an old one can be open again next to the current one
	running, err := b.store.RunningTournaments(ctx)
	if err != nil {
		return
	}
	for _, r := range running {
		if r.GuildID != t.GuildID {
			continue
		}
		ps, err := b.store.Players(ctx, r.ID)
		if err != nil {
			return
		}
		ms, err := b.store.TMatches(ctx, r.ID)
		if err != nil {
			return
		}
		for id := range StillIn(r, ps, ms) {
			want[id] = r.ID
		}
	}
	held, err := b.store.RoleHolders(ctx, t.GuildID)
	if err != nil {
		return
	}
	var add, drop []string
	for id := range want {
		if _, ok := held[id]; !ok {
			add = append(add, id)
		}
	}
	for id := range held {
		if want[id] == 0 {
			drop = append(drop, id)
		}
	}
	if len(add) == 0 && len(drop) == 0 {
		return
	}
	role := b.tournamentRole(ctx, t, len(add) > 0)
	if role == "" { // off, deleted by hand or can't be made: nobody holds it any more
		for _, id := range drop {
			_ = b.store.SetRoleHolder(ctx, t.GuildID, id, 0, false)
		}
		return
	}
	for _, id := range add {
		if err := b.s.GuildMemberRoleAdd(t.GuildID, id, role); err != nil {
			b.modLogOnce(ctx, t.GuildID, fmt.Sprintf("%d:roleadd", t.ID), fmt.Sprintf("**%s**: couldn't give the tournament role (%s). Give the bot **Manage Roles** and keep its role above that one.",
				escapeName(t.Name), discordReason(err)))
			continue
		}
		_ = b.store.SetRoleHolder(ctx, t.GuildID, id, want[id], true)
	}
	for _, id := range drop {
		if err := b.s.GuildMemberRoleRemove(t.GuildID, id, role); err != nil {
			log.Printf("tournament role: remove %s in %s: %v", id, t.GuildID, err) // left the server, or no permission
		}
		_ = b.store.SetRoleHolder(ctx, t.GuildID, id, 0, false)
	}
}

// dropTournamentRoles takes the tournament role from a member everywhere (/forget-me).
func (b *Bot) dropTournamentRoles(ctx context.Context, id string) {
	gs, err := b.store.RoleHeldBy(ctx, id)
	if err != nil {
		return
	}
	for _, g := range gs {
		if role, _ := b.store.Meta(ctx, "tournament_role:"+g); role != "" {
			_ = b.s.GuildMemberRoleRemove(g, id, role)
		}
		_ = b.store.SetRoleHolder(ctx, g, id, 0, false)
	}
}

// closeStaleThread archives a set thread whose pairing post was replaced (a correction moved the set).
func (b *Bot) closeStaleThread(channel string) {
	if b.store == nil {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if th, ok, err := b.store.TournamentThread(ctx, channel); err == nil && ok && !th.Archived {
		_ = b.setArchived(ctx, channel, true)
	}
}
