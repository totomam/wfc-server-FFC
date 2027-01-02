package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// "Looking for battle" board (batch 17b, owner). `/setup lfb_channel:#x` posts ONE message there (batch 19: not pinned;
// it is kept the channel's last message, sticky.go) with the buttons **I want to battle**, **Stop looking** and, in
// servers that ping, **Battle pings**. The message lists everyone looking right now (every server's players: the list
// is global, the names are this server's), with the friend code of the linked profile they picked and how long they
// have been waiting (a Discord relative time, which counts up by itself), and "N online" from the status poll
// (status.go).
//   - An entry lasts LFBFor (30 minutes), or ends sooner with **Stop looking** or when a battle of that player is
//     recorded (pollBattles; a connect-and-drop under 2 minutes doesn't count).
//   - The message is edited in place, at most once per lfbDebounce and only when its text changes; a deleted board
//     is posted again.
//   - Pings: an opt-in role (lfb.ping_role, default "Battle pings"; created when missing, never mentionable, members
//     toggle it with the Battle pings button). When someone STARTS looking, the board's channel gets one short message that
//     pings that role, at most once per LFBPingEvery (15 minutes) per server, and only in servers that ping
//     (lfb.pings; batch 21: default on in every server) and where the role exists. Nobody else is
//     pinged, and the bot never DMs.
//   - Banned players can't be listed; a player needs a linked profile.
//   - Tier (batch 22, owner: "let players choose what tier they are looking for opponents for"): after **I want to
//     battle** (and the game pick, for a player with more than one linked game) a select offers **Any tier**, one
//     "<label> tier" per tier_labels entry and **Other…**, which opens a form with one short field (at most 40
//     characters; mentions and markdown are stripped, empty is refused). The choice is stored on the entry
//     (lfb_entries.tier, "" = any) and shown on the board ("· wants: A tier"; nothing for any tier) and in the ping
//     line ("wants to battle (A tier)!"). A listed player who selects **I want to battle** again changes it (no new
//     ping).

const (
	LFBFor       = 30 * time.Minute
	LFBPingEvery = 15 * time.Minute
	lfbDebounce  = 3 * time.Second
	lfbPrefix    = "lfb:"
	lfbMaxShown  = 25 // entries listed on the board (the rest as "and N more")
	// batch 22: the tier select and the "Other…" form
	lfbTierMax         = 40
	lfbTierModalPrefix = "lfbtier:" // + profile id
	lfbTierField       = "tier"
	lfbTierAny         = "any"
	lfbTierOther       = "other"
	lfbTierLabel       = "t:" // + a tier_labels entry
	lfbBoardMax        = 1990
)

// LFBBoardText: the board message. names = display names in that server; online < 0 = the game server isn't
// answering.
func LFBBoardText(es []LFBEntry, names map[string]string, online int) string {
	return LFBBoardTextBusy(es, names, online, "")
}

// LFBBoardTextBusy is LFBBoardText with, on an empty board, when most players are usually on (batch 60, P12: the
// weekly post's busiest hours as Discord times; "" = not enough data, no line).
func LFBBoardTextBusy(es []LFBEntry, names map[string]string, online int, busy string) string {
	var sb strings.Builder
	sb.WriteString("## Looking for a battle\n")
	if online >= 0 {
		fmt.Fprintf(&sb, "%s**%d online** in the game right now\n", iconPrefix("ui_online"), online)
	} else {
		sb.WriteString("Online count unavailable right now\n")
	}
	if len(es) == 0 {
		sb.WriteString("Nobody is looking. Select **I want to battle** to be the first.\n" + battleBotLine + "\n")
		if l := LFBBusyLine(busy); l != "" {
			sb.WriteString(l + "\n")
		}
	} else {
		fmt.Fprintf(&sb, "**%s:**\n", plural(len(es), "player looking", "players looking"))
		for k, e := range es {
			line := LFBLine(e, names[e.DiscordID])
			// batch 22: the lines stop before the footer would be cut (long tiers), the rest as "and N more"
			if k == lfbMaxShown || len([]rune(sb.String()+line))+len([]rune(lfbFooter()))+20 > lfbBoardMax {
				fmt.Fprintf(&sb, "…and %d more\n", len(es)-k)
				break
			}
			sb.WriteString(line)
		}
	}
	sb.WriteString(lfbFooter())
	return truncRunes(sb.String(), lfbBoardMax)
}

// battleBotCodes: the computer opponent on the game server: its friend code for each version of the game.
const battleBotCodes = "`336006 449089` (Japanese game: `477740 369857`)"

const battleBotLine = "Nobody around? " + battleBotText

// lfbFooter: the board's last line (batch 20). Adding only one way does nothing in the game, and the other player isn't told.
func lfbFooter() string {
	return "-# You must both add each other's friend code. Easiest: **Challenge someone looking…** gives you both the codes. More: " + HelpRef(HelpFinding)
}

// LFBLine: one board line: "• **Nate** · `999100 000123` · wants: A tier · since <t:…:R>" (name = the display
// name in that server; "wants" only when they picked a tier). Each version of the game refuses the other's codes, so the line
// has both, the player's own first.
func LFBLine(e LFBEntry, display string) string {
	name := escapeName(display)
	if ign := strings.TrimSpace(e.Name); ign != "" && !strings.EqualFold(ign, strings.TrimSpace(display)) {
		name += " (" + escapeName(ign) + ")"
	}
	wants := ""
	if e.Tier != "" {
		wants = " · wants: " + escapeName(e.Tier)
	}
	code := "`" + fmtFC(e.FriendCode) + "`"
	if us, jp, ok := bothCodes(e.FriendCode); ok && us == fcDigits(e.FriendCode) {
		code += " (US game; Japanese game: `" + fmtFC(jp) + "`)"
	} else if ok {
		code += " (Japanese game; US game: `" + fmtFC(us) + "`)"
	}
	if e.Ranked {
		code += " · Ranked"
	}
	return fmt.Sprintf("• **%s** · %s%s · since %s\n", name, code, wants, ts(e.Since, "R"))
}

// LFBButtons: the board's buttons (the Battle pings toggle only where the server pings).
func LFBButtons(pings bool) []discordgo.MessageComponent {
	row := []discordgo.MessageComponent{
		discordgo.Button{Label: "I want to battle", Style: discordgo.SuccessButton, CustomID: lfbPrefix + "on"},
		discordgo.Button{Label: "Stop looking", Style: discordgo.SecondaryButton, CustomID: lfbPrefix + "off"},
	}
	if pings {
		row = append(row, discordgo.Button{Label: "Battle pings", Style: discordgo.SecondaryButton, CustomID: lfbPrefix + "ping"})
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}}
}

// LFBPingText: the short message that pings the role when someone starts looking (batch 22: with the tier they
// picked, "" = any). The name and the tier are escaped: no user mention can get in.
func LFBPingText(name, roleID, tier string) string { return LFBPingTextAt(name, roleID, tier, "") }

// LFBPingTextAt is LFBPingText with a link to the board, for a player who can't be challenged (batch 53, wording audit W74; "" = no
// link: the ping has a **Challenge** button).
func LFBPingTextAt(name, roleID, tier, boardLink string) string {
	t := ""
	if tier != "" {
		t = " (" + escapeName(tier) + ")"
	}
	where := ""
	if boardLink != "" {
		where = " · friend code: [on the board](<" + boardLink + ">)"
	}
	return fmt.Sprintf("**%s** wants to battle%s. <@&%s>%s", escapeName(name), t, roleID, where)
}

// LFBTierText: the stored tier of a tier_labels entry ("A" -> "A tier").
func LFBTierText(label string) string { return label + " tier" }

// SanitizeLFBTier: the "Other…" text as stored: no mentions, no markdown, one line, trimmed, at most 40 characters.
func SanitizeLFBTier(s string) string { return plainText(s, "@<>`*_~|#[]()\\", lfbTierMax) }

// LFBTierSelect: the tier select for profile pid; current = the tier of their entry ("" = any). Only a listed player's tier is marked:
// Discord sends nothing when the marked entry is picked again.
func LFBTierSelect(labels []string, pid uint32, current string, listed bool) []discordgo.MessageComponent {
	opts := []discordgo.SelectMenuOption{{Label: "Any tier", Value: lfbTierAny, Default: listed && current == ""}}
	other := current != ""
	for _, l := range labels {
		t := LFBTierText(l)
		opts = append(opts, discordgo.SelectMenuOption{Label: t, Value: lfbTierLabel + l, Default: current == t})
		other = other && current != t
	}
	opts = append(opts, discordgo.SelectMenuOption{Label: "Other…", Value: lfbTierOther, Description: "Type your own (up to 40 characters)",
		Default: other})
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		CustomID: lfbPrefix + "tier:" + strconv.FormatUint(uint64(pid), 10), Placeholder: "Pick a tier", Options: opts}}}}
}

// LFBTierModal: the "Other…" form for profile pid.
func LFBTierModal(pid string) *discordgo.InteractionResponseData {
	return &discordgo.InteractionResponseData{CustomID: lfbTierModalPrefix + pid, Title: "What are you looking for?",
		Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{
			CustomID: lfbTierField, Label: "Tier or team", Style: discordgo.TextInputShort, Placeholder: "e.g. Mono-fire teams",
			Required: true, MaxLength: lfbTierMax}}}}}
}

// ---------------------------------------------------------------- board messages

// lfbDirty asks for a board refresh: after lfbDebounce (several changes in that time make one edit), at once in tests.
func (b *Bot) lfbDirty() {
	if b.store == nil {
		return // tests without a database (status.go tests)
	}
	st := &b.b17
	st.mu.Lock()
	if st.sync {
		st.mu.Unlock()
		b.lfbRefresh()
		return
	}
	if st.timer == nil {
		st.timer = time.AfterFunc(lfbDebounce, func() {
			st.mu.Lock()
			st.timer = nil
			st.mu.Unlock()
			safely("looking-to-battle board refresh", b.lfbRefresh)
		})
	}
	st.mu.Unlock()
}

// lfbSetOnline: the status poll's count; the boards follow when it changed.
func (b *Bot) lfbSetOnline(n int, ok bool) {
	st := &b.b17
	st.mu.Lock()
	changed := st.online != n || st.onlineOK != ok
	st.online, st.onlineOK = n, ok
	st.mu.Unlock()
	if changed {
		b.lfbDirty()
	}
}

// lfbTick (every minute): drop expired entries; the first tick after a start refreshes every board once.
func (b *Bot) lfbTick() {
	ctx, cancel := b.ctx()
	defer cancel()
	gone, err := b.store.ExpireLFBSince(ctx, b.now())
	if err != nil {
		log.Printf("lfb expire: %v", err)
		return
	}
	n := len(gone)
	for _, since := range gone {
		b.eventData(ctx, EventLFBExpired, 0, "", map[string]any{"wait_min": waitMinutes(since, b.now())}) // batch 38
	}
	b.b17.mu.Lock()
	first := !b.b17.started
	b.b17.started = true
	b.b17.mu.Unlock()
	if n > 0 || first {
		b.lfbDirty()
	}
}

// lfbBattle: a battle between a and c that ended at `ended` was recorded; they are no longer looking (an entry made
// after that battle ended stays: a late poll doesn't remove a new entry).
// Batch 38: each removed entry is counted with the minutes from joining to the session's start (0 when they joined
// during it).
func (b *Bot) lfbBattle(ctx context.Context, a, c string, started, ended time.Time) {
	if gone, err := b.store.RemoveLFBBeforeSince(ctx, ended, a, c); err != nil {
		log.Printf("lfb battle: %v", err)
	} else if len(gone) > 0 {
		for _, since := range gone {
			b.eventData(ctx, EventLFBBattle, 0, "", map[string]any{"wait_min": waitMinutes(since, started)})
		}
		b.lfbDirty()
	}
}

// lfbRefresh edits every server's board when its text changed.
func (b *Bot) lfbRefresh() {
	st := &b.b17
	st.refreshMu.Lock()
	defer st.refreshMu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	es, online, err := b.lfbState(ctx)
	if err != nil {
		log.Printf("lfb entries: %v", err)
		return
	}
	for _, g := range b.guildList() {
		ch, _ := b.store.Meta(ctx, "lfb_channel:"+g.GuildID)
		if ch == "" {
			continue
		}
		g := g
		text, comps, key := b.lfbView(ctx, &g, es, online) // batch 60: the challenge select and the busy hours (find60.go)
		b.lfbPublish(ctx, &g, ch, text, comps, key)
	}
}

// lfbState: everyone looking now and the online count (-1: the game server isn't answering).
func (b *Bot) lfbState(ctx context.Context) ([]LFBEntry, int, error) {
	es, err := b.store.LFBEntries(ctx, b.now())
	if err != nil {
		return nil, 0, err
	}
	st := &b.b17
	st.mu.Lock()
	online := st.online
	if !st.onlineOK {
		online = -1
	}
	st.mu.Unlock()
	return es, online, nil
}

// lfbKey: what lfbPublish compares to skip an edit that changes nothing.
func lfbKey(text string, pings bool) string { return text + "\x00" + strconv.FormatBool(pings) }

// lfbPublish edits the server's board (or posts it when there is none or it was deleted; batch 19: not pinned, it
// stays the channel's last message, sticky.go). Caller holds refreshMu.
func (b *Bot) lfbPublish(ctx context.Context, g *GuildConfig, ch, text string, comps []discordgo.MessageComponent, key string) {
	st := &b.b17
	msgID, _ := b.store.Meta(ctx, "lfb_msg:"+g.GuildID)
	st.mu.Lock()
	unsaved := st.unsaved[g.GuildID]
	st.mu.Unlock()
	if unsaved != "" { // batch 52 (bot audit M10): the posted board whose id wasn't saved
		msgID = unsaved
		if b.store.SetMeta(ctx, "lfb_msg:"+g.GuildID, unsaved) == nil {
			st.mu.Lock()
			delete(st.unsaved, g.GuildID)
			st.mu.Unlock()
		}
	}
	st.mu.Lock()
	if st.shown == nil {
		st.shown = map[string]string{}
	}
	same := msgID != "" && st.shown[g.GuildID] == key
	st.mu.Unlock()
	if same {
		return
	}
	if msgID != "" {
		_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msgID, Channel: ch, Content: &text, Components: &comps,
			AllowedMentions: noMentions()})
		if err == nil {
			st.mu.Lock()
			st.shown[g.GuildID] = key
			st.mu.Unlock()
			return
		}
		var re *discordgo.RESTError
		if !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode != http.StatusNotFound {
			log.Printf("lfb board edit in %s: %v", g.GuildID, err) // tried again at the next change or tick
			return
		}
	}
	msg, err := b.s.ChannelMessageSendComplex(ch, silent(&discordgo.MessageSend{Content: text, Components: comps, AllowedMentions: noMentions()}))
	if err != nil {
		log.Printf("lfb board post in %s: %v", g.GuildID, err)
		return
	}
	serr := b.store.SetMeta(ctx, "lfb_msg:"+g.GuildID, msg.ID)
	st.mu.Lock()
	if serr != nil {
		// Batch 52 (bot audit M10): kept in memory, so the next refresh edits this board instead of posting another.
		log.Printf("lfb board id in %s: %v", g.GuildID, serr)
		if st.unsaved == nil {
			st.unsaved = map[string]string{}
		}
		st.unsaved[g.GuildID] = msg.ID
	}
	st.shown[g.GuildID] = key
	st.mu.Unlock()
}

// lfbSetup (/setup lfb_channel): stores the channel, removes the old board (best effort), posts the new one now and,
// in a server that pings, makes sure the ping role exists. Returns the /setup reply line.
func (b *Bot) lfbSetup(g *GuildConfig, ch string) string {
	if ch == "" {
		return "Looking for a battle board: pick a text channel."
	}
	ctx, cancel := b.ctx()
	defer cancel()
	oldCh, _ := b.store.Meta(ctx, "lfb_channel:"+g.GuildID)
	oldMsg, _ := b.store.Meta(ctx, "lfb_msg:"+g.GuildID)
	if oldCh != ch {
		if err := b.store.SetMeta(ctx, "lfb_channel:"+g.GuildID, ch); err != nil {
			return "Looking for a battle board: couldn't save that. Try again."
		}
		b.stickyChannelsChanged() // batch 52 (bot audit UX-14)
		_ = b.store.SetMeta(ctx, "lfb_msg:"+g.GuildID, "")
		if oldCh != "" && oldMsg != "" {
			_ = b.s.ChannelMessageDelete(oldCh, oldMsg)
		}
	}
	b.b17.refreshMu.Lock()
	b.b17.mu.Lock()
	delete(b.b17.shown, g.GuildID)
	b.b17.mu.Unlock()
	b.b17.refreshMu.Unlock()
	line := "Looking for a battle board: <#" + ch + ">"
	if b.cfg().LFBPings(g) {
		if role := b.lfbRole(ctx, g.GuildID, true); role != "" { // the permission it needs: setup_check.go
			line += " · pings <@&" + role + "> at most every 15 minutes (players turn it on with **Battle pings**)"
		} else {
			line += " · pings: couldn't create the \"" + escapeName(b.cfg().LFBPingRole()) + "\" role (I need Manage Roles)"
		}
	} else {
		line += " · no pings in this server"
	}
	b.lfbRefresh()
	return line
}

// lfbRole: the ping role's id in guild: the stored one if it still exists, else a role with the configured name,
// else (create) a new one, never mentionable by members. "" when none.
func (b *Bot) lfbRole(ctx context.Context, guildID string, create bool) string {
	if create { // Batch 52 (bot audit M10): two presses at once made two "Battle pings" roles
		b.b17.roleMu.Lock()
		defer b.b17.roleMu.Unlock()
	}
	roles, err := b.s.GuildRoles(guildID)
	if err != nil {
		log.Printf("lfb roles in %s: %v", guildID, err)
		return ""
	}
	everyone := int64(0) // the @everyone role has the server's id
	if r := roleByID(roles, guildID); r != nil {
		everyone = r.Permissions
	}
	// The bot made this role without naming permissions until batch 197, so Discord gave it a copy of those of @everyone.
	plain := func(r *discordgo.Role) {
		if none := int64(0); create && r.Permissions != 0 && r.Permissions&^everyone == 0 {
			if _, err := b.s.GuildRoleEdit(guildID, r.ID, &discordgo.RoleParams{Permissions: &none}); err != nil {
				log.Printf("lfb ping role permissions in %s: %v", guildID, err)
			}
		}
	}
	stored, _ := b.store.Meta(ctx, "lfb_role:"+guildID)
	name, modRoles := b.cfg().LFBPingRole(), []string(nil)
	if g := b.guild(guildID); g != nil {
		modRoles = g.AllModRoles()
	}
	var byName *discordgo.Role
	for _, r := range roles {
		if r.ID == stored && stored != "" {
			plain(r)
			return stored
		}
		if r.Name == name && byName == nil && !r.Managed && !slices.Contains(modRoles, r.ID) && r.Permissions&^everyone == 0 { // batch 168: only a plain role, everybody can get it
			byName = r
		}
	}
	id := ""
	if byName != nil {
		id = byName.ID
		plain(byName)
	} else {
		if !create {
			return ""
		}
		no, none := false, int64(0)
		r, err := b.s.GuildRoleCreate(guildID, &discordgo.RoleParams{Name: name, Hoist: &no, Mentionable: &no, Permissions: &none})
		if err != nil {
			log.Printf("lfb ping role in %s: %v", guildID, err)
			return ""
		}
		id = r.ID
	}
	_ = b.store.SetMeta(ctx, "lfb_role:"+guildID, id)
	return id
}

// dropPingRoles takes the battle-ping role from user in every server (Delete my data, a moved account).
func (b *Bot) dropPingRoles(ctx context.Context, user string) {
	if b.store == nil {
		return
	}
	for _, g := range b.guildList() {
		if role, _ := b.store.Meta(ctx, "lfb_role:"+g.GuildID); role != "" {
			_ = b.s.GuildMemberRoleRemove(g.GuildID, user, role)
		}
	}
}

// pingServers: the servers in which user has the battle-ping role, with that role (a moved account keeps it).
func (b *Bot) pingServers(ctx context.Context, user string) map[string]string {
	out := map[string]string{}
	for _, g := range b.guildList() {
		role, _ := b.store.Meta(ctx, "lfb_role:"+g.GuildID)
		if role == "" {
			continue
		}
		if mem, err := b.s.GuildMember(g.GuildID, user); err == nil && slices.Contains(mem.Roles, role) {
			out[g.GuildID] = role
		}
	}
	return out
}

// lfbPing: someone started looking: one ping per server that pings, has the role and hasn't pinged in LFBPingEvery.
// Batch 60 (W76): broken = a ping that should have gone out couldn't (no role any more, or the post failed); the
// server's mods are told (pingWarn: once in 6 hours).
func (b *Bot) lfbPing(ctx context.Context, user, tier string) (broken bool) {
	b.b17.pingMu.Lock()
	defer b.b17.pingMu.Unlock()
	now := b.now()
	st, err := b.store.Settings(ctx, user)
	noChallenge := err != nil || st.HideBoard // challengeCheck refuses them: the ping links to the board instead
	for _, g := range b.guildList() {
		g := g
		if !b.cfg().LFBPings(&g) {
			continue
		}
		ch, _ := b.store.Meta(ctx, "lfb_channel:"+g.GuildID)
		if ch == "" {
			continue
		}
		if last, _ := b.store.Meta(ctx, "lfb_ping_last:"+g.GuildID); last != "" {
			if t, err := strconv.ParseInt(last, 10, 64); err == nil && now.Sub(time.Unix(t, 0)) < LFBPingEvery {
				continue
			}
		}
		role := b.lfbRole(ctx, g.GuildID, false)
		if role == "" {
			// the role doesn't exist (any more): a new one, but nobody has it yet, so no ping
			broken = true
			text := "Battle pings: the battle-ping role is gone, and the bot couldn't make a new one (it needs **Manage Roles**)."
			if b.lfbRole(ctx, g.GuildID, true) != "" {
				text = "The **" + escapeName(b.cfg().LFBPingRole()) + "** role was deleted. I made a new one; players have to turn on battle pings again."
			}
			b.pingWarn(ctx, g.GuildID, text)
			continue
		}
		link, name := "", b.displayName(g.GuildID, user)
		if msgID, _ := b.store.Meta(ctx, "lfb_msg:"+g.GuildID); digitsOnly(msgID) {
			link = "https://discord.com/channels/" + g.GuildID + "/" + ch // the channel: the board is posted again below new messages
		}
		var comps []discordgo.MessageComponent
		if !noChallenge {
			link, comps = "", buttonRow(ChallengePlayerButton(user, name))
		}
		if _, err := b.postMessage(ch, &discordgo.MessageSend{Content: LFBPingTextAt(name, role, tier, link), Components: comps,
			AllowedMentions: &discordgo.MessageAllowedMentions{Roles: []string{role}}}); err != nil {
			log.Printf("lfb ping in %s: %v", g.GuildID, err)
			broken = true
			b.pingWarn(ctx, g.GuildID, "Battle pings: the bot couldn't post the battle ping in <#"+ch+"> (it needs **Send Messages** there).")
			continue
		}
		_ = b.store.SetMeta(ctx, "lfb_ping_last:"+g.GuildID, strconv.FormatInt(now.Unix(), 10))
	}
	return broken
}

// ---------------------------------------------------------------- buttons

// onLFBButton: lfb:on, lfb:pick (the profile menu), lfb:tier:<profile> (batch 22), lfb:off, lfb:ping.
func (b *Bot) onLFBButton(i *discordgo.InteractionCreate, g *GuildConfig, id string) {
	user := i.Member.User.ID
	if pid, ok := strings.CutPrefix(id, lfbPrefix+"tier:"); ok { // batch 22: the tier select
		b.onLFBTier(i, user, pid)
		return
	}
	if rest, ok := strings.CutPrefix(id, lfbPrefix+"ps:"); ok { // batch 56 (U28): Turn on / Turn off
		b.onPingSet(i, g, rest)
		return
	}
	switch strings.TrimPrefix(id, lfbPrefix) {
	case "on":
		b.defer_(i, true)
		ctx, cancel := b.ctx()
		defer cancel()
		if b.bannedSet(ctx)[user] {
			b.editReply(i, "You can't use the board while your game is banned.")
			return
		}
		ps, err := b.api.Profiles(ctx, user)
		if err != nil {
			b.editReply(i, "The game server didn't answer. Try again in a minute.")
			return
		}
		switch len(ps) {
		case 0:
			b.editReplyComps(i, LinkFirstText("select **I want to battle** again"), linkFirstButtons())
		case 1:
			text, cur, listed := b.lfbTierPrompt(ctx, user)
			b.editReplyComps(i, text, LFBTierSelect(FormatTiers, ps[0].ProfileID, cur, listed)) // batch 22: the tier first
		default:
			var opts []discordgo.SelectMenuOption
			for k, p := range ps {
				if k == 25 {
					break
				}
				opts = append(opts, discordgo.SelectMenuOption{Label: label(p.Name), Description: fmtFC(p.FriendCode),
					Value: strconv.FormatUint(uint64(p.ProfileID), 10)})
			}
			b.editReplyComps(i, "Which game do you want to battle with? Its friend code goes on the board.",
				[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					discordgo.SelectMenu{CustomID: lfbPrefix + "pick", Placeholder: "Pick a game", Options: opts}}}})
		}
	case "pick":
		b.ackUpdate(i)
		ctx, cancel := b.ctx()
		defer cancel()
		vals := i.MessageComponentData().Values
		ps, err := b.api.Profiles(ctx, user)
		if err != nil || len(vals) != 1 {
			b.editReplyComps(i, "The game server didn't answer. Select **I want to battle** again in a minute.", []discordgo.MessageComponent{})
			return
		}
		for _, p := range ps {
			if strconv.FormatUint(uint64(p.ProfileID), 10) == vals[0] {
				text, cur, listed := b.lfbTierPrompt(ctx, user) // batch 22: then the tier
				b.editReplyComps(i, text, LFBTierSelect(FormatTiers, p.ProfileID, cur, listed))
				return
			}
		}
		b.editReplyComps(i, "That game isn't linked to you any more.", []discordgo.MessageComponent{})
	case "off", "off:here":
		answer := func(text string) { b.replyEphemeral(i, text) }
		if strings.HasSuffix(id, ":here") { // on the private "You're on the board" card, which isn't true any more after it
			answer = func(text string) {
				_ = b.respondPrivate(i, &discordgo.InteractionResponseData{Content: text, Components: []discordgo.MessageComponent{}})
			}
		}
		ctx, cancel := b.ctx()
		defer cancel()
		gone, err := b.store.RemoveLFBSince(ctx, user)
		switch {
		case err != nil:
			b.replyEphemeral(i, "Couldn't save that. Try again.")
		case len(gone) == 0:
			answer("You weren't on the board.")
		default:
			b.eventData(ctx, EventLFBStopped, 0, "", map[string]any{"wait_min": waitMinutes(gone[0], b.now())}) // batch 38
			b.lfbDirty()
			answer("You're off the board.")
		}
	case "ping": // batch 56 (U28): the answer says on or off, with the way back (players56.go)
		b.defer_(i, true)
		b.setBattlePings(i, g, nil)
	}
}

// lfbTierPrompt: the text above the tier select, the tier of the user's entry ("" = any) and whether they are listed.
func (b *Bot) lfbTierPrompt(ctx context.Context, user string) (text, tier string, listed bool) {
	es, err := b.store.LFBEntries(ctx, b.now())
	if err == nil {
		for _, e := range es {
			if e.DiscordID == user {
				wants := "any tier"
				if e.Tier != "" {
					wants = escapeName(e.Tier)
				}
				return "You're on the board (" + wants + "). Pick a tier to change it, or select **Stop looking** on the board.", e.Tier, true
			}
		}
	}
	return "Which tier do you want to play? A tier says how strong the vivosaurs are. Not sure? Pick **Any tier**.", "", false
}

// onLFBTier: lfb:tier:<profile>, a tier picked. "Other…" opens the form (a modal must be the first answer).
func (b *Bot) onLFBTier(i *discordgo.InteractionCreate, user, pid string) {
	vals := i.MessageComponentData().Values
	if len(vals) != 1 {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	tier := ""
	switch v := vals[0]; {
	case v == lfbTierOther:
		if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal,
			Data: b.sayData(i, LFBTierModal(pid))}); err != nil {
			log.Printf("lfb tier form: %v", err)
		}
		return
	case v == lfbTierAny:
	case strings.HasPrefix(v, lfbTierLabel):
		// Batch 53 (wording audit W72): the board offers the match tiers (S+..F) the who-won card and the tier
		// leaderboards use, not the tier-list labels.
		l, ok := strings.TrimPrefix(v, lfbTierLabel), false
		for _, t := range FormatTiers {
			ok = ok || t == l
		}
		if !ok {
			b.ackUpdate(i)
			b.editReplyComps(i, "That tier isn't offered any more. Select **I want to battle** again.", []discordgo.MessageComponent{})
			return
		}
		tier = LFBTierText(l)
	default:
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	b.ackUpdate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	text, comps := b.lfbJoinComps(ctx, user, pid, tier)
	b.editReplyComps(i, text, comps)
}

// onLFBTierModal: the "Other…" form came back.
func (b *Bot) onLFBTierModal(i *discordgo.InteractionCreate, d discordgo.ModalSubmitInteractionData) {
	pid := strings.TrimPrefix(d.CustomID, lfbTierModalPrefix)
	tier := SanitizeLFBTier(ModalValues(d.Components)[lfbTierField])
	if tier == "" {
		b.replyEphemeral(i, "Type what you're looking for (up to 40 characters), or pick a tier.")
		return
	}
	b.ackUpdate(i) // the form came from the private tier select: that message shows the answer
	ctx, cancel := b.ctx()
	defer cancel()
	text, comps := b.lfbJoinComps(ctx, i.Member.User.ID, pid, tier)
	b.editReplyComps(i, text, comps)
}

// lfbJoinComps is lfbJoin with the stay buttons under a successful join (batch 60, P9: find60.go).
func (b *Bot) lfbJoinComps(ctx context.Context, user, pid, tier string) (string, []discordgo.MessageComponent) {
	text := b.lfbJoin(ctx, user, pid, tier)
	if !strings.Contains(text, "You're on the board") {
		return text, []discordgo.MessageComponent{}
	}
	return b.lfbJoined(ctx, user, text)
}

// lfbJoin lists user with their linked profile pid and tier (checked again: the select may be minutes old).
func (b *Bot) lfbJoin(ctx context.Context, user, pid, tier string) string {
	if b.bannedSet(ctx)[user] {
		return "You can't use the board while your game is banned."
	}
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		return "The game server didn't answer. Select **I want to battle** again in a minute."
	}
	for _, p := range ps {
		if strconv.FormatUint(uint64(p.ProfileID), 10) == pid {
			return b.lfbAdd(ctx, user, p, tier)
		}
	}
	return "That game isn't linked to you any more."
}

// lfbAdd lists user with profile p and tier for LFBFor; a new entry pings, a change of tier doesn't. Returns the
// private answer.
func (b *Bot) lfbAdd(ctx context.Context, user string, p Profile, tier string) string {
	now := b.now()
	fresh, err := b.store.SetLFB(ctx, LFBEntry{DiscordID: user, ProfileID: p.ProfileID, Name: p.Name, FriendCode: p.FriendCode,
		Since: now, ExpiresAt: now.Add(LFBFor), Tier: tier})
	if err != nil {
		log.Printf("lfb add: %v", err)
		return "Couldn't save that. Try again."
	}
	b.lfbDirty()
	broken := false
	if fresh {
		b.eventData(ctx, EventLFBJoined, 0, "", map[string]any{"tier": LFBTierKind(FormatTiers, tier)}) // batch 38
		broken = b.lfbPing(ctx, user, tier)
	}
	wants := ""
	if tier != "" {
		wants = ", " + escapeName(tier) // batch 53 (wording audit W71)
	}
	// Batch 60 (P9): a longer stay picked before is kept (SetLFB never shortens it); the buttons below change it.
	stay := fmt.Sprintf("for %d minutes", int(LFBFor/time.Minute))
	if m, until, ok, err := b.store.LFBStay(ctx, user, now); err == nil && ok && until.Sub(now) > LFBFor+time.Minute {
		stay = fmt.Sprintf("for %s, until %s", stayWords(m), ts(until, "t"))
	}
	text := iconPrefix("ui_check") + fmt.Sprintf("You're on the board with **%s** (`%s`%s) %s.\nStay longer? Pick below. Done early? Select **Stop looking**. A battle with another linked player also takes you off.",
		escapeName(p.Name), fmtFC(p.FriendCode), wants, stay)
	if broken {
		text += "\n" + PingsBrokenText // batch 60 (W76)
	}
	return text
}
