package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 56 (owner-approved "Do now" items of the 2026-12-17 audit): players help themselves. Every answer is
// private; the bot never DMs. Buttons on a private card carry the id of the player it belongs to and are re-checked
// on the press ("That button isn't yours.").
//
//	ux:ph, ux:wf             the help menus before batch 198
//	ux:mm:<owner>            "My matches (2)" on a /profile card: the presser's own list (U2)
//	ux:st:<act>:<player>[:…] the settings card (U1): hide, show, rron, rroff, home (menu), ul (menu), uy:<profile>, un, del
//	ux:lk:c:<player>:<request>:<expires>:<code>:<friend code>  link status: Check again (P43)
//	ux:lk:n:<player>:<friend code>                              … New code (P43, M14)
//	lfb:ps:<on|off>:<player>                                    battle pings: Turn on / Turn off (U28)

// ---------------------------------------------------------------- season countdown (P29)

// SeasonEndsLine: "Season 1 ends <in 104 days>" (a Discord time), "" for a zero season.
func SeasonEndsLine(s Season) string {
	if s.End.IsZero() || s.N <= 0 {
		return ""
	}
	return fmt.Sprintf("Season %d ends %s", s.N, ts(s.End, "R"))
}

// ---------------------------------------------------------------- the menus before batch 198

// onPanelHelp ("ux:ph", the panel's own Help menu) and onWhatElse ("ux:wf", "What else can I do?"): a pick on an old
// message opens the one help menu (help_card.go helpAlias).
func (b *Bot) onPanelHelp(i *discordgo.InteractionCreate, g *GuildConfig) { b.onHelpSelect(i, g) }
func (b *Bot) onWhatElse(i *discordgo.InteractionCreate)                  { b.onHelpSelect(i, b.guild(i.GuildID)) }

// ---------------------------------------------------------------- My matches (U2, U19)

// myMatchesShown: match lines on the card (the rest: their buttons only); myMatchesButtons: Report buttons.
const (
	myMatchesShown   = 4
	myMatchesButtons = 9
)

// MyMatchLine: one waiting match from viewer's side, "[#12](link) vs Tyra · <t:…:R> · Tyra says you won 3–1".
func MyMatchLine(m *Match, viewer, otherName, link string) string {
	side := SideOf(m, viewer)
	mine, other := m.Report.ClaimA, m.Report.ClaimB
	if side == ClaimB {
		mine, other = other, mine
	}
	num := fmt.Sprintf("#%d", m.ID)
	if link != "" {
		num = fmt.Sprintf("[#%d](%s)", m.ID, link)
	}
	when := m.EndedAt
	if when.IsZero() {
		when = m.StartedAt
	}
	what := "no score yet"
	switch {
	case m.Report.ContestOpen():
		what = otherName + " says " + contestSays(side, m.Report.ContestClaim)
	case other != ClaimNone && mine != ClaimNone && mine != other:
		what = "scores differ: " + otherName + " says " + saysText(side, other)
	case other != ClaimNone:
		what = otherName + " says " + saysText(side, other)
	}
	return num + " vs " + otherName + " · " + ts(when, "R") + " · " + what
}

// myMatchesButton: "My matches" on a /profile card (the presser's own list). No count: the card is public, so
// anyone may press it and sees their own list, not the card owner's number (ops review of batch 56).
func myMatchesButton(int) discordgo.MessageComponent {
	return discordgo.Button{Label: "My matches", Style: discordgo.PrimaryButton, CustomID: uxPrefix + "mm"}
}

// MyMatchesCard: the private "My matches" card of viewer: what waits for them (name = a display name, links[match] = its post) with
// a button each (3 a row), then their last matches (hist) and, when there are more, More matches.
func MyMatchesCard(ms []*Match, viewer string, name func(id string) string, links map[int64]string, hist string, more bool) (string, []discordgo.MessageComponent) {
	var last []discordgo.MessageComponent
	if more {
		last = historyButton(viewer, 1)
	}
	if len(ms) == 0 {
		return hist, last
	}
	lines := []string{"**" + needsAnswer(len(ms)) + "**"}
	shown := len(ms)
	if shown > myMatchesShown {
		shown = myMatchesShown - 1
	}
	for _, m := range ms[:shown] {
		lines = append(lines, MyMatchLine(m, viewer, escapeName(truncRunes(name(OtherPlayer(m, SideOf(m, viewer))), 40)), links[m.ID]))
	}
	if shown < len(ms) {
		lines = append(lines, fmt.Sprintf("-# And %d more: select their buttons below.", len(ms)-shown))
	}
	var rows []discordgo.MessageComponent
	var row []discordgo.MessageComponent
	for k, m := range ms {
		if k == myMatchesButtons {
			break
		}
		row = append(row, waitingButton(m, viewer, name))
		if len(row) == 3 {
			rows = append(rows, discordgo.ActionsRow{Components: row})
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, discordgo.ActionsRow{Components: row})
	}
	return fitLines(strings.Join(append(lines, hist), "\n"), 1990), append(rows, last...)
}

// showMyMatches: the presser's My matches card, privately (a new private message from a public post).
func (b *Bot) showMyMatches(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	user := i.Member.User.ID
	mine, links := b.waitingMatches(ctx, g.GuildID, user)
	hist, more := b.historyBlock(ctx, g.GuildID, user)
	if hist == "" {
		hist = "Couldn't read your last matches. Try again in a minute."
	}
	text, comps := MyMatchesCard(mine, user, func(id string) string { return b.quickName(g.GuildID, id) }, links, hist, more)
	b.editReplyComps(i, text, comps)
}

// ---------------------------------------------------------------- Find a battle (U3)

// showBoardPrivately: the Looking for a battle board, privately, with its buttons (they work from here too).
func (b *Bot) showBoardPrivately(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.deferPrivate(i)
	if b.store == nil {
		b.editReply(i, "Couldn't read the board. Try again in a minute.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	es, online, err := b.lfbState(ctx)
	if err != nil {
		log.Printf("board for %s: %v", i.Member.User.ID, err)
		b.editReply(i, "Couldn't read the board. Try again in a minute.")
		return
	}
	text, comps, _ := b.lfbView(ctx, g, es, online) // batch 60: with the challenge select (find60.go)
	b.editReplyComps(i, text, comps)
}

// ---------------------------------------------------------------- battle pings on/off (U28)

// BattlePingsReply: the private answer after a battle pings change (or a look): the state and the opposite action.
// channel: the board's, where the pings go ("" = the server has no board yet).
func BattlePingsReply(on bool, user, channel string) (string, []discordgo.MessageComponent) {
	if on {
		where := ""
		if channel != "" {
			where = " in <#" + channel + ">"
		}
		return fmt.Sprintf("Battle pings are **on**: you get a ping%s when someone starts looking, at most every %d minutes.", where, int(LFBPingEvery/time.Minute)),
			[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{Label: "Turn off", Style: discordgo.SecondaryButton, CustomID: lfbPrefix + "ps:off:" + user}}}}
	}
	return "Battle pings are **off**.",
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Turn on", Style: discordgo.SuccessButton, CustomID: lfbPrefix + "ps:on:" + user}}}}
}

// setBattlePings: user's battle pings in g set to want (nil = the other way round). The answer is already deferred;
// it is filled in here.
func (b *Bot) setBattlePings(i *discordgo.InteractionCreate, g *GuildConfig, want *bool) {
	ctx, cancel := b.ctx()
	defer cancel()
	user := i.Member.User.ID
	if !b.cfg().LFBPings(g) {
		b.editReplyComps(i, "This server doesn't use battle pings.", nil)
		return
	}
	role := b.lfbRole(ctx, g.GuildID, true)
	if role == "" {
		b.editReplyComps(i, PingsBrokenText, nil) // batch 53 (wording audit W76); batch 60: one mod-log line in 6 hours
		b.pingWarn(ctx, g.GuildID, "Battle pings: the bot couldn't set up the battle-ping role here (it needs **Manage Roles**).")
		return
	}
	has := false
	for _, r := range i.Member.Roles {
		has = has || r == role
	}
	on := !has
	if want != nil {
		on = *want
	}
	if on != has {
		var err error
		if on {
			err = b.s.GuildMemberRoleAdd(g.GuildID, user, role)
		} else {
			err = b.s.GuildMemberRoleRemove(g.GuildID, user, role)
		}
		if err != nil {
			log.Printf("lfb ping role toggle in %s: %v", g.GuildID, err)
			b.editReplyComps(i, PingsBrokenText, nil)
			b.pingWarn(ctx, g.GuildID, "Battle pings: the bot couldn't give or take the battle-ping role (its own role must be above it).")
			return
		}
	}
	ch, _ := b.store.Meta(ctx, "lfb_channel:"+g.GuildID)
	text, comps := BattlePingsReply(on, user, ch)
	b.editReplyComps(i, text, comps)
}

// onPingSet: "lfb:ps:<on|off>:<player>", Turn on / Turn off on the private battle pings answer.
func (b *Bot) onPingSet(i *discordgo.InteractionCreate, g *GuildConfig, rest string) {
	state, owner, ok := strings.Cut(rest, ":")
	if !ok || (state != "on" && state != "off") || owner == "" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if owner != i.Member.User.ID {
		b.replyEphemeral(i, NotYourButtonText)
		return
	}
	b.deferPrivate(i)
	want := state == "on"
	b.setBattlePings(i, g, &want)
}

// ---------------------------------------------------------------- link status (P43, M14) and what next (P46)

// linkCodeTTL: how long a link code lasts when the game server didn't say.
const linkCodeTTL = 15 * time.Minute

// LinkStepsButtons: [Check again] [New code] under the link steps.
func LinkStepsButtons(user string, request int64, expires time.Time, code, fc string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Check again", Style: discordgo.PrimaryButton,
			CustomID: fmt.Sprintf("%slk:c:%s:%d:%d:%s:%s", uxPrefix, user, request, expires.Unix(), fcDigits(code), fcDigits(fc))},
		newCodeButton(user, fc),
	}}}
}

func newCodeButton(user, fc string) discordgo.MessageComponent {
	return discordgo.Button{Label: "New code", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "lk:n:" + user + ":" + fcDigits(fc)}
}

// LinkedNextButtons: what next after linking (P46): [Find a battle] [Challenge someone] (batch 60) [How battles work]. Anyone may select them
// (each answer is the presser's own, privately), so they also go under the public link post.
func LinkedNextButtons(modes bool) []discordgo.MessageComponent {
	row := []discordgo.MessageComponent{
		discordgo.Button{Label: "Find a battle", Style: discordgo.SuccessButton, CustomID: uxPrefix + "p:lfb"},
		ChallengeSomeoneButton(), // batch 60 (P46, P8): find60.go
		discordgo.Button{Label: "How battles work", Style: discordgo.SecondaryButton, CustomID: uxPrefix + helpBtnKind + ":" + HelpBattles},
	}
	if modes { // batch 126: Ranked or Casual (modes.go)
		row = append(row, discordgo.Button{Label: "Ranked or Casual", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "p:mode"})
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}}
}

// LinkedText: the private "linked" answer (name = the game's in-game name).
func LinkedText(name string) string {
	return iconPrefix("ui_check") + "**" + escapeName(name) + "** is linked to you.\nNext: find a battle or challenge someone. The score shows by itself."
}

// LinkWaitingText: a pending link code, with the time left.
func LinkWaitingText(code string, left time.Duration, expires time.Time) string {
	mins := int((left + time.Minute - 1) / time.Minute)
	return "**Waiting for you to add the code in the game: " + plural(mins, "minute", "minutes") + " left**\n" +
		"# " + fmtFC(code) + "\n" +
		"Add it to your friend roster, then go online from the Wi-Fi menu. Not linked after a minute? Select **Check again**.\n" +
		"-# The code stops working " + ts(expires, "R") + "."
}

// LinkExpiredText: a link code that ran out (or was used up some other way).
const LinkExpiredText = "**That code ran out.** Codes last 15 minutes.\nSelect **New code** to get a fresh one."

// onLinkStatus: "ux:lk:c:…" (Check again) and "ux:lk:n:…" (New code) under the link steps; only the player who
// asked.
func (b *Bot) onLinkStatus(i *discordgo.InteractionCreate, g *GuildConfig, rest string) {
	parts := strings.Split(rest, ":")
	user := i.Member.User.ID
	switch {
	case len(parts) == 3 && parts[0] == "n":
	case len(parts) == 6 && parts[0] == "c":
	default:
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if parts[1] != user {
		b.replyEphemeral(i, NotYourButtonText)
		return
	}
	fc := parts[len(parts)-1]
	if len(fc) != 12 || fcDigits(fc) != fc {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if parts[0] == "n" { // a fresh code: the same start as Confirm on the read-back card
		card := ""
		if fromEphemeral(i) {
			card = withoutLinkError(i.Message.Content)
			b.updateComponentMessage(i, "Getting a new code…", nil)
		} else {
			b.defer_(i, true)
		}
		b.startLink(i, g, fc, card, promptButtons(i))
		return
	}
	req, err1 := strconv.ParseInt(parts[2], 10, 64)
	exp, err2 := strconv.ParseInt(parts[3], 10, 64)
	code := parts[4]
	if err1 != nil || err2 != nil || req <= 0 || code == "" || fcDigits(code) != code {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	st, err := b.api.LinkStatus(ctx, req)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == 404 && ae.Code == "not_found" {
		st, err = LinkStatus{RequestID: req, State: "expired"}, nil
	}
	if err != nil {
		log.Printf("link status %d: %v", req, err)
		text := linkNoAnswerText // batch 198: over the steps with the code, which stays valid
		if end := time.Unix(exp, 0); b.now().Before(end) {
			text += "\n\n" + LinkWaitingText(code, end.Sub(b.now()), end)
		}
		b.showLinkCard(i, linkCard{request: req, fc: fc}, text, promptButtons(i))
		return
	}
	if st.DiscordID != "" && st.DiscordID != user {
		b.editReplyComps(i, StaleButtonText, nil)
		return
	}
	expires := time.Unix(exp, 0)
	switch {
	case st.State == "linked":
		b.dropLinkCard(i)
		text, comps := b.linkedAnswer(ctx, user, st.ProfileID)
		b.editReplyComps(i, text, comps)
	case st.State == "pending" && b.now().Before(expires):
		b.showLinkCard(i, linkCard{request: req, fc: fc}, LinkWaitingText(code, expires.Sub(b.now()), expires), LinkStepsButtons(user, req, expires, code, fc))
	default:
		b.dropLinkCard(i)
		b.editReplyComps(i, LinkExpiredText, buttonRow(newCodeButton(user, fc)))
	}
}

// ---------------------------------------------------------------- the settings card (U1, P1)

// settingsView: what the settings card shows.
type settingsView struct {
	User       string
	Head       string // first line ("" = "**Your settings**")
	Hidden     bool
	RankOn     bool
	RankUsed   bool   // a server uses rating roles (Bronze, Silver, Gold…)
	HomeName   string // "" = none
	HomeID     string
	HomeAway   bool // not a member of the home server
	Servers    []*discordgo.ApplicationCommandOptionChoice
	Games      []Profile
	GamesErr   bool // the game server didn't answer: no unlink menu
	ServersErr bool
	NewsHere   bool // batch 59 (P2): this server runs tournaments: the Tournament news button
	NewsOn     bool // … and the player has the role
	Modes      bool // batch 125: Ranked or Casual is on (modes.go)
	Ranked     bool
}

// settingsID: a settings card component id.
func settingsID(act, user string, extra ...string) string {
	return uxPrefix + "st:" + strings.Join(append([]string{act, user}, extra...), ":")
}

// SettingsCard: the private settings card (U1): the values in 5 lines or fewer, then [Hide me / Show me on
// leaderboards] [Turn rating role on/off], the home server menu, the "Unlink a game…" menu and a red [Delete my data…].
func SettingsCard(v settingsView) (string, []discordgo.MessageComponent) {
	head := v.Head
	if head == "" {
		head = "**Your settings**"
	}
	lines := []string{head}
	if v.Modes {
		lines = append(lines, ModeLine(v.Ranked))
	}
	board := "Leaderboards: shown"
	if v.Hidden {
		board = "Leaderboards: hidden (your rating stays; others can't see your playtime or XP, or challenge you)"
	}
	if v.RankUsed {
		if v.RankOn {
			board += " · Rating role: on"
		} else {
			board += " · Rating role: off"
		}
	}
	if v.NewsHere {
		board += " · Tournament news: " + map[bool]string{true: "on", false: "off"}[v.NewsOn]
	}
	lines = append(lines, board)
	if v.HomeName == "" {
		lines = append(lines, "Home server: none (match posts don't ping you)")
	} else {
		lines = append(lines, "Home server: "+escapeName(v.HomeName)+" (match posts ping you there)")
		if v.HomeAway {
			lines = append(lines, "-# You aren't in that server, so nothing pings you. Pick another below.")
		}
	}
	if v.GamesErr {
		lines = append(lines, "-# Your games couldn't be loaded right now, so unlinking is not shown.")
	} else if len(v.Games) == 0 {
		lines = append(lines, "No game linked yet: your matches don't count.")
	}
	var row1 []discordgo.MessageComponent
	if v.Hidden {
		row1 = append(row1, discordgo.Button{Label: "Show me on leaderboards", Style: discordgo.SecondaryButton, CustomID: settingsID("show", v.User)})
	} else {
		row1 = append(row1, discordgo.Button{Label: "Hide me from leaderboards", Style: discordgo.SecondaryButton, CustomID: settingsID("hide", v.User)})
	}
	if v.RankUsed && v.RankOn {
		row1 = append(row1, discordgo.Button{Label: "Turn rating role off", Style: discordgo.SecondaryButton, CustomID: settingsID("rroff", v.User)})
	} else if v.RankUsed {
		row1 = append(row1, discordgo.Button{Label: "Turn rating role on", Style: discordgo.SecondaryButton, CustomID: settingsID("rron", v.User)})
	}
	switch { // batch 59 (P2): the opt-in ping when a tournament opens sign-ups (3 buttons at most in this row)
	case v.NewsHere && v.NewsOn:
		row1 = append(row1, discordgo.Button{Label: "Stop tournament news", Style: discordgo.SecondaryButton, CustomID: settingsID("tnoff", v.User)})
	case v.NewsHere:
		row1 = append(row1, discordgo.Button{Label: "Get tournament news", Style: discordgo.SecondaryButton, CustomID: settingsID("tnon", v.User)})
	}
	comps := []discordgo.MessageComponent{discordgo.ActionsRow{Components: row1}}
	if v.Modes {
		comps = append([]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{modeButton(v.Ranked, v.User)}}}, comps...)
	}
	pick := len(v.Servers) > 1 // one server that is already their home: nothing to pick
	for _, c := range v.Servers {
		id, _ := c.Value.(string)
		pick = pick || id != v.HomeID
	}
	if pick {
		var opts []discordgo.SelectMenuOption
		for k, c := range v.Servers {
			if k == 25 {
				break
			}
			id, _ := c.Value.(string)
			opts = append(opts, discordgo.SelectMenuOption{Label: label(c.Name), Value: id, Default: id == v.HomeID})
		}
		comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.StringSelectMenu, CustomID: settingsID("home", v.User), Placeholder: "Home server (where match posts ping you)…", Options: opts}}})
	}
	if len(v.Games) > 0 {
		var opts []discordgo.SelectMenuOption
		for k, p := range v.Games {
			if k == 25 {
				break
			}
			opts = append(opts, discordgo.SelectMenuOption{Label: label(p.Name), Description: fmtFC(p.FriendCode),
				Value: strconv.FormatUint(uint64(p.ProfileID), 10)})
		}
		comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.StringSelectMenu, CustomID: settingsID("ul", v.User), Placeholder: "Unlink a game…", Options: opts}}})
	} else if !v.GamesErr {
		comps = append(comps, linkFirstButtons()...)
	}
	comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Delete my data…", Style: discordgo.DangerButton, CustomID: settingsID("del", v.User)}}})
	return strings.Join(lines, "\n"), comps
}

// settingsView: user's settings as they are now (head: the first line, "" = the default). ok=false: the settings
// couldn't be read (the answer is the text).
func (b *Bot) loadSettingsView(ctx context.Context, user, head string) (settingsView, string, bool) {
	v := settingsView{User: user, Head: head}
	if b.store == nil {
		return v, "Couldn't read your settings. Try again.", false
	}
	st, err := b.store.Settings(ctx, user)
	if err != nil {
		return v, "Couldn't read your settings. Try again.", false
	}
	v.Hidden = st.HideBoard
	if v.Modes = b.cfg().RatingModes; v.Modes {
		if v.Ranked, err = b.store.RankedAt(ctx, user, b.now()); err != nil {
			return v, "Couldn't read your settings. Try again.", false
		}
	}
	v.RankOn, _ = b.store.TierOptIn(ctx, user)
	for _, g := range b.guildList() {
		v.RankUsed = v.RankUsed || b.cfg().TiersIn(g.GuildID)
	}
	if gid := b.homeOf(ctx, user); gid != "" {
		v.HomeID = gid
		v.HomeName = b.serverName(gid)
		if v.HomeName == "" {
			v.HomeName = "another FFC server" // batch 53 (wording audit W80): no raw Discord id
		}
		v.HomeAway = !b.isMember(gid, user)
	}
	v.Servers = b.homeChoices(user, "")
	if ps, err := b.api.Profiles(ctx, user); err != nil {
		log.Printf("settings %s: profiles: %v", user, err)
		v.GamesErr = true
	} else {
		v.Games = ps
	}
	return v, "", true
}

// showSettingsCard: the settings card, privately (the panel's My settings, and /settings).
func (b *Bot) showSettingsCard(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.deferPrivate(i)
	b.fillSettingsCard(i, "")
}

// fillSettingsCard: the (deferred) answer becomes the settings card with head as its first line.
func (b *Bot) fillSettingsCard(i *discordgo.InteractionCreate, head string) {
	ctx, cancel := b.ctx()
	defer cancel()
	v, refused, ok := b.loadSettingsView(ctx, i.Member.User.ID, head)
	if !ok {
		b.editReplyComps(i, refused, nil)
		return
	}
	if g := b.guild(i.GuildID); g != nil && (g.TournamentChannel != "" || g.BattleChannel != "") { // batch 59 (P2)
		v.NewsHere, v.NewsOn = true, b.newsOn(ctx, i.GuildID, i.Member)
	}
	text, comps := SettingsCard(v)
	b.editReplyComps(i, text, comps)
	if head == "" && v.Modes && (v.Ranked || len(v.Games) > 0) && b.guild(i.GuildID) != nil { // batch 127: joined this server after choosing
		b.fixModeRoles(ctx, i.GuildID, i.Member.User.ID, i.Member.Roles)
	}
}

// ForgetPrompt: the "Delete your FFC BOT data?" prompt of user (batch 31; batch 55: Keep my data).
func ForgetPrompt(user string) *discordgo.InteractionResponseData {
	return &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions(),
		Content: "**Delete your FFC BOT data?** This can't be undone.\n" +
			"• Unlinks every game; deletes your rating, levels, settings and season results.\n" +
			"• Past matches show \"(deleted player)\"; your opponents keep their results.\n" +
			"• Kept: a banned game's link until its ban ends, and a mod's mark that two accounts are one person.",
		Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Delete my data", Style: discordgo.DangerButton, CustomID: "forget:" + user + ":yes"},
			discordgo.Button{Label: "Keep my data", Style: discordgo.SecondaryButton, CustomID: "forget:" + user + ":no"}, // batch 55 (WR-W82)
		}}}}
}

// onSettingsComponent: "ux:st:<act>:<player>[:<profile>]", a button or menu of the settings card; only its player.
func (b *Bot) onSettingsComponent(i *discordgo.InteractionCreate, g *GuildConfig, rest string) {
	parts := strings.Split(rest, ":")
	user := i.Member.User.ID
	want := map[string]int{"hide": 2, "show": 2, "rron": 2, "rroff": 2, "home": 2, "ul": 2, "uy": 3, "un": 2, "del": 2, "tnon": 2, "tnoff": 2, "ranked": 2, "casual": 2}[parts[0]]
	if want == 0 || len(parts) != want || parts[1] == "" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if parts[1] != user {
		b.replyEphemeral(i, NotYourButtonText)
		return
	}
	if parts[0] == "del" { // the batch 31 prompt (its own Yes / Keep my data)
		if err := b.respondPrivate(i, ForgetPrompt(user)); err != nil {
			log.Printf("settings delete prompt: %v", err)
		}
		return
	}
	if b.store == nil {
		b.replyEphemeral(i, "Couldn't read your settings. Try again.")
		return
	}
	value := ""
	if vs := i.MessageComponentData().Values; len(vs) == 1 {
		value = vs[0]
	}
	switch parts[0] {
	case "ul": // the confirm first: a menu is easy to pick by mistake
		b.deferPrivate(i)
		ctx, cancel := b.ctx()
		defer cancel()
		ps, err := b.api.Profiles(ctx, user)
		if err != nil {
			b.editReplyComps(i, "The game server didn't answer. Try again in a minute.", promptButtons(i))
			return
		}
		for _, p := range ps {
			if strconv.FormatUint(uint64(p.ProfileID), 10) == value {
				text, comps := unlinkOwnPrompt(p, user, len(ps))
				b.editReplyComps(i, text, comps)
				return
			}
		}
		b.fillSettingsCard(i, "That game isn't linked to you any more.")
		return
	}
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	head := "**Saved.** Your settings"
	switch parts[0] {
	case "hide", "show":
		st, err := b.store.Settings(ctx, user)
		if err == nil {
			st.HideBoard = parts[0] == "hide"
			err = b.store.SetSettings(ctx, user, st)
		}
		if err != nil {
			log.Printf("settings %s %s: %v", parts[0], user, err)
			head = "Couldn't save that. Try again."
		}
	case "rron", "rroff":
		if err := b.store.SetTierOptIn(ctx, user, parts[0] == "rron"); err != nil {
			log.Printf("tier opt-in: %v", err)
			head = "Couldn't save that. Try again."
		} else {
			b.goTiers() // the role follows within seconds (and at every check)
		}
	case "home":
		if refused, _ := b.setHomeServer(ctx, i, []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: "home_server", Type: discordgo.ApplicationCommandOptionString, Value: value}}); refused != "" {
			head = refused
		}
	case "tnon", "tnoff": // batch 59 (P2): tourn59.go
		if msg := b.setNews(ctx, i.GuildID, i.Member, parts[0] == "tnon"); msg != "" {
			head = msg
		}
	case "ranked", "casual": // batch 125: modes.go
		saved, note := b.setMode(ctx, i.Member, parts[0] == "ranked")
		switch {
		case !saved:
			head = note
		case b.noGame(ctx, user):
			head = "**Saved.** " + linkNowText + note
		default:
			head = "**Saved.** It counts from your next match." + note
		}
	case "un":
		head = ""
	case "uy":
		head = b.unlinkOwn(ctx, user, parts[2])
	}
	b.fillSettingsCard(i, head)
}

// unlinkOwnPrompt asks user, who has n games, before p is unlinked (the settings card's menu and /settings unlink).
func unlinkOwnPrompt(p Profile, user string, n int) (string, []discordgo.MessageComponent) {
	last := ""
	if n == 1 {
		last = " " + lastUnlinkText
	}
	return fmt.Sprintf("**Unlink %s (%s)?** Your rating and matches stay.%s You can link it again with **Link my game**.", escapeName(p.Name), fmtFC(p.FriendCode), last),
		confirmRow("Unlink "+truncRunes(p.Name, 40), discordgo.DangerButton, settingsID("uy", user, strconv.FormatUint(uint64(p.ProfileID), 10)),
			"Keep it", settingsID("un", user))
}

// lastUnlinkText: what unlinking the only game means.
const lastUnlinkText = "New matches won't be recorded until you link a game again."

const BannedUnlinkText = "That game is banned on the server, so it can't be unlinked. Ask a mod."

// unlinkOwn: the player's own unlink of one game (profile id as text): the answer line.
func (b *Bot) unlinkOwn(ctx context.Context, user, profile string) string {
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		log.Printf("unlink %s: profiles: %v", user, err)
		return "The game server didn't answer. Try again in a minute."
	}
	var p *Profile
	for k := range ps {
		if strconv.FormatUint(uint64(ps[k].ProfileID), 10) == profile {
			p = &ps[k]
		}
	}
	if p == nil {
		return "That game isn't linked to you any more."
	}
	return b.unlinkProfile(ctx, user, p, len(ps))
}

// unlinkProfile: unlinks p (one of the player's n games) and says so (batch 29's /settings unlink, unchanged).
func (b *Bot) unlinkProfile(ctx context.Context, user string, p *Profile, n int) string {
	if p.Banned {
		return BannedUnlinkText // batch 100: the bot knows a ban by the linked game
	}
	if ok, err := b.api.Unlink(ctx, user, p.ProfileID, false); err != nil || !ok {
		log.Printf("unlink %s: profile %d: ok=%v err=%v", user, p.ProfileID, ok, err)
		return "Couldn't unlink that game. Try again in a minute."
	}
	last := ""
	if n == 1 {
		b.dropLinkedRole(ctx, user) // batch 17a: the last profile went
		b.dropModeRoles(ctx, user)
		last = " " + lastUnlinkText
	}
	b.lfbUnlinked(ctx, user, []uint32{p.ProfileID}, n == 1) // batch 17: integration17.go
	return fmt.Sprintf("Unlinked **%s** (%s). Your rating and matches stay.%s", escapeName(p.Name), fmtFC(p.FriendCode), last)
}
