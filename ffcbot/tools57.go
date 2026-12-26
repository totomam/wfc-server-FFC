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
	"github.com/jackc/pgx/v5"
)

// Batch 57 (owner-approved "Do now" items of the 2026-12-17 audit): the mods' tools.
//
//   - M0: one "Mod tools" menu on the Mod dashboard post ("What do you want to do?"): Fix a score, Cancel a match, Look
//     up a player, Looking for a battle board, Pairs, Tournament, Tier list, Help texts, Bot posts and channels, Bot
//     activity, Mod log. Each opens privately, step by step (a match list, a member pick, a form); the slash commands
//     stay for mods who like them.
//   - M10 + M11 + U17: "Look up a player": hold (phone) or right-click a member → Apps → "FFC mod actions", /mod
//     player lookup (a member, or an in-game name or friend code), or Mod tools. A private card in 5 lines: games and
//     friend codes, game ban yes/no, home server, rating and record, open matches and disagreements, the last 2
//     matches, marks (one player with / allowed pair with / on the board). Never IP addresses or locations (the bot
//     has none). Buttons: Move games to another account, Pairs, Take off the board, and an "Unlink a game…" menu.
//     On a mod's own card the buttons are left out: another mod acts on their account.
//   - U18: [Move games to another account] → pick the new account → the /mod bot transfer preview and its Move it.
//   - M60: the allowed and same-person pairs, 5 a page, each with a Remove button (logged, with Undo).
//   - M38: who is on the Looking for a battle board, each with a Remove button (logged, with Undo).
//   - M68: "Post this help for a player" under some How to mod answers: pick the player, then the channel; the bot
//     posts the player help there and mentions that player once (nobody else).
//
// Every component carries the mod who opened it (re-checked: "That button isn't yours.") and is for mods only
// (CanModerate, on every press). Light on the host: one card reads one player's rows (and one game-server call).
//
//	x57:mt                       the Mod tools menu (dashboard)
//	x57:lu:<mod>                 Look up: member pick
//	x57:lf:<mod>                 … Find by name or friend code (form x57:lm:<mod>)
//	x57:lk:<player>:<mod>        … one of several found
//	x57:mv:<player>:<mod>        Move games to another account (then x57:ms:<player>:<mod>, a member pick)
//	x57:gu:<player>:<mod>        Unlink a game… (menu; then the batch 55 prompt)
//	x57:pl:<page>:<player|->:<mod> the pairs list
//	x57:pr:<a|s>:<a>:<b>:<mod>   … Remove
//	x57:bl:<mod>                 the board list
//	x57:br:<player>:<mod>        … Remove
//	x57:mf:<mod>, x57:mfm:<match>:<mod>  Fix a score: match pick, score form
//	x57:mc:<mod>                 Cancel a match: match pick
//	x57:ml:<mod>                 Mod log
//	x57:hp:<topic>               Post this help for a player (How to mod); x57:hu:<topic>:<mod>, x57:hc:<topic>:<player>:<mod>

// ModToolsMenuID: the Mod tools menu on the dashboard.
const ModToolsMenuID = b57Prefix + "mt"

// LookupMenuName: the member Apps menu item for mods (U17).
const LookupMenuName = "FFC mod actions"

var modToolsOptions = []struct{ Value, Label, Desc string }{
	{"fix", "Fix a score", "A score or tier is wrong"},
	{"cancel", "Cancel a match", "A match shouldn't count"},
	{"lookup", "Look up a player", "Games, rating, matches, marks"},
	{"board", "Looking for a battle board", "Take someone off it"},
	{"pairs", "Pairs", "Allowed and same-person pairs"},
	{"log", "Mod log", "Recent mod actions, with Undo"},
	{"tournament", "Tournament", "Create, edit, players, decide or nudge a set"},
	{"tiers", "Tier list", "A vivosaur's tier, the picture"},
	{"help", "Help texts", "Error code answers"},
	{"posts", "Bot posts and channels", "Panel, boards, channels"},
	{"activity", "Bot activity", "What the bot did this week"},
}

// ModToolsMenu: the dashboard's last row (M0).
func ModToolsMenu() discordgo.MessageComponent {
	var opts []discordgo.SelectMenuOption
	for _, o := range modToolsOptions {
		opts = append(opts, discordgo.SelectMenuOption{Label: o.Label, Value: o.Value, Description: o.Desc})
	}
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		MenuType: discordgo.StringSelectMenu, CustomID: ModToolsMenuID, Placeholder: "What do you want to do?", Options: opts,
	}}}
}

// DashboardComponents: the dashboard's buttons and the Mod tools menu below them.
func DashboardComponents(d DashData) []discordgo.MessageComponent {
	return append(DashboardButtons(d), ModToolsMenu())
}

// modToolsText: the pointer answers (tools that are slash commands for now).
var modToolsText = map[string]string{
	"tiers": "**Tier list**\nOne vivosaur: `/mod tier-set` or `/mod tier-remove` (Undo under its mod log line).\nNew picture: `/mod tier-image`.",
	"help":  "**Help texts**\nThe error code answers: `/mod bot error-list`. Change one: `/mod bot error-edit`.",
	"posts": "**Bot posts and channels**\nThis server's channels, panel and boards: `/mod setup channels`.\n" +
		"New server: `/mod setup create_channels`. Too many bot channels: `/mod setup consolidate`.",
}

func pickedValue(i *discordgo.InteractionCreate) string {
	if i.Type != discordgo.InteractionMessageComponent {
		return ""
	}
	if vs := i.MessageComponentData().Values; len(vs) == 1 {
		return vs[0]
	}
	return ""
}

// onModTools: the batch 57 tools (parts = the custom id after "x57:", checked by onB57Component).
func (b *Bot) onModTools(i *discordgo.InteractionCreate, g *GuildConfig, parts []string) {
	mod := i.Member.User.ID
	switch parts[0] {
	case "mt":
		b.modToolsPick(i, g, pickedValue(i))
	case "lu":
		player := pickedValue(i)
		if player == "" {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.deferPrivate(i)
		b.showLookup(i, g, player)
	case "lk":
		b.deferPrivate(i)
		b.showLookup(i, g, parts[1])
	case "lf":
		b.lookupForm(i, mod)
	case "lm":
		b.lookupSearch(i, g)
	case "mv":
		b.moveAskNew(i, parts[1])
	case "ms":
		b.movePicked(i, parts[1], pickedValue(i))
	case "gu":
		b.unlinkPicked(i, g, parts[1], pickedValue(i))
	case "pl":
		page, _ := strconv.Atoi(parts[1])
		b.deferPrivate(i)
		b.showPairs(i, g, page, strings.TrimPrefix(parts[2], "-"), "")
	case "pr":
		b.deferPrivate(i)
		b.removePair57(i, g, parts[1], parts[2], parts[3])
	case "bl":
		b.deferPrivate(i)
		b.showBoard(i, g, "")
	case "br":
		b.deferPrivate(i)
		b.removeFromBoard(i, g, parts[1])
	case "mf":
		b.fixPicked(i, pickedValue(i))
	case "mfm":
		b.fixSubmitted(i, g, parts[1])
	case "mc":
		id, err := strconv.ParseInt(pickedValue(i), 10, 64)
		if err != nil || id == 0 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.ackUpdate(i)
		b.previewCorrection(i, g, CorrVoid, id, "")
	case "ml":
		b.deferPrivate(i)
		b.showModLog(i)
	case "hp":
		b.helpPostWho(i, parts[1])
	case "hu":
		b.helpPostWhere(i, parts[1], pickedValue(i))
	case "hc":
		b.helpPostDo(i, g, parts[1], parts[2], pickedValue(i))
	default:
		b.replyEphemeral(i, StaleButtonText)
	}
}

// modToolsPick: an entry picked in the Mod tools menu (a new private message; the dashboard stays as it is).
func (b *Bot) modToolsPick(i *discordgo.InteractionCreate, g *GuildConfig, v string) {
	mod := i.Member.User.ID
	switch v {
	case "fix", "cancel":
		b.deferPrivate(i)
		b.showMatchPick(i, g, v == "cancel")
	case "lookup":
		b.respondComps(i, LookupStartText, LookupStartComps(mod))
	case "board":
		b.deferPrivate(i)
		b.showBoard(i, g, "")
	case "pairs":
		b.deferPrivate(i)
		b.showPairs(i, g, 0, "", "")
	case "log":
		b.deferPrivate(i)
		b.showModLog(i)
	case "activity":
		b.cmdStats(i, g)
	case "tournament": // batch 59: the tournament card, step by step (tourn59.go)
		if !CanRunTournament(g, i.Member) {
			b.replyEphemeral(i, "Only this server's mods can do that.")
			return
		}
		b.showTCard(i, g, "")
	default:
		if t, ok := modToolsText[v]; ok {
			b.respondComps(i, t, nil)
			return
		}
		b.replyEphemeral(i, StaleButtonText)
	}
}

// respondComps answers privately (in place on a private message) with text and components.
func (b *Bot) respondComps(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	if comps == nil {
		comps = []discordgo.MessageComponent{}
	}
	if err := b.respondPrivate(i, &discordgo.InteractionResponseData{Content: text, Components: comps}); err != nil {
		log.Printf("mod tools answer: %v", err)
	}
}

// ---------------------------------------------------------------- Fix a score / Cancel a match (M0)

// showMatchPick: the last 7 days' matches to pick from (deferred).
func (b *Bot) showMatchPick(i *discordgo.InteractionCreate, g *GuildConfig, cancelling bool) {
	mod := i.Member.User.ID
	if b.store == nil {
		b.editReplyComps(i, "Couldn't read the matches. Try again.", nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	cs := b.matchChoices(ctx, g, "", cancelling)
	head, id, cmd := "**Fix a score**\nWhich match?", b57Prefix+"mf:"+mod, "`/mod match fix-score`"
	if cancelling {
		head, id, cmd = "**Cancel a match**\nWhich match? Results up to 7 days old.", b57Prefix+"mc:"+mod, "`/mod match cancel`"
	}
	if len(cs) == 0 {
		b.editReplyComps(i, head+"\nNo match in the last 7 days can be picked. Older: "+cmd+".", nil)
		return
	}
	var opts []discordgo.SelectMenuOption
	for _, c := range cs {
		opts = append(opts, discordgo.SelectMenuOption{Label: label(c.Name), Value: fmt.Sprint(c.Value)})
	}
	b.editReplyComps(i, head+" Newest first. Not listed? "+cmd+" and type a player's name.",
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu, CustomID: id, Placeholder: "Pick the match", Options: opts}}}})
}

// fixForm: the score form for match m (Fix a score).
func fixForm(m *Match, nameA, nameB, mod string) *discordgo.InteractionResponseData {
	field := func(id, text string) discordgo.MessageComponent {
		return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{CustomID: id, Label: truncRunes(text, 45),
			Style: discordgo.TextInputShort, Required: id != "d", MaxLength: 2, Placeholder: "0"}}}
	}
	return &discordgo.InteractionResponseData{CustomID: fmt.Sprintf("%smfm:%d:%s", b57Prefix, m.ID, mod),
		Title: truncRunes(fmt.Sprintf("Match #%d: the right score", m.ID), 45),
		Components: []discordgo.MessageComponent{field("a", "Battles "+nameA+" won"), field("b", "Battles "+nameB+" won"),
			field("d", "Draws (empty = 0)")}}
}

// fixPicked: a match picked for Fix a score: batch 58 (U12) the mods' who-won card (fix58.go; was the score form,
// which is now its Add exact score).
func (b *Bot) fixPicked(i *discordgo.InteractionCreate, v string) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id == 0 || b.store == nil {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	b.showFixCard(i, id, nil)
}

// ParseFixForm: the three numbers of the score form (empty draws = 0); ok=false for anything else.
func ParseFixForm(a, bw, d string) (Score, bool) {
	num := func(s string, empty bool) (int, bool) {
		s = strings.TrimSpace(s)
		if s == "" && empty {
			return 0, true
		}
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= 0 && n <= MaxPerField
	}
	x, ok1 := num(a, false)
	y, ok2 := num(bw, false)
	z, ok3 := num(d, true)
	if !ok1 || !ok2 || !ok3 || x+y+z == 0 {
		return Score{}, false
	}
	return Score{A: x, B: y, D: z}, true
}

// formValue: a text field of a submitted form.
func formValue(d discordgo.ModalSubmitInteractionData, id string) string {
	for _, row := range d.Components {
		if r, ok := row.(*discordgo.ActionsRow); ok {
			for _, c := range r.Components {
				if t, ok := c.(*discordgo.TextInput); ok && t.CustomID == id {
					return t.Value
				}
			}
		}
	}
	return ""
}

// fixSubmitted: the score form sent: the usual fix-score preview (its Yes applies it).
func (b *Bot) fixSubmitted(i *discordgo.InteractionCreate, g *GuildConfig, idText string) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id == 0 || i.Type != discordgo.InteractionModalSubmit {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	d := i.ModalSubmitData()
	sc, ok := ParseFixForm(formValue(d, "a"), formValue(d, "b"), formValue(d, "d"))
	if !ok {
		b.replyEphemeral(i, fmt.Sprintf("Type numbers from 0 to %d, at least one battle.", MaxPerField))
		return
	}
	b.deferPrivate(i)
	b.previewCorrectionTier(i, g, CorrSetScore, id, sc.Claim(), "")
}

// ---------------------------------------------------------------- Look up a player (M10, M11, U17)

// LookupStartText: Look up a player, the first step.
const LookupStartText = "**Look up a player**\nPick the member, or find them by in-game name or friend code. Only you see the answer."

// LookupStartComps: the member pick and the Find button.
func LookupStartComps(mod string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.UserSelectMenu,
			CustomID: b57Prefix + "lu:" + mod, Placeholder: "Pick the member"}}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: "Find by name or friend code",
			Style: discordgo.SecondaryButton, CustomID: b57Prefix + "lf:" + mod}}},
	}
}

// LookupData: what the lookup card shows.
type LookupData struct {
	ID, Name    string
	Self        bool
	Home        string // a server label, "" = none
	Hidden      bool   // hidden from leaderboards
	Games       []Profile
	GamesErr    bool // the game server didn't answer
	Rating      *PlayerRating
	Recent      []*Match
	Open, Disag int
	OneWith     []string // same-person marks
	AllowedWith []string // allowed pairs
	OnBoard     bool
	Names       map[string]string // other players' names
	Now         time.Time
}

// LookupText: the private card, 5 lines at most. Never an IP address or a location (the bot has neither).
func LookupText(d LookupData) string {
	name := func(id string) string {
		if n := d.Names[id]; n != "" {
			return escapeName(n)
		}
		return mention(id)
	}
	var lines []string
	head := fmt.Sprintf("**%s** · %s", escapeName(d.Name), mention(d.ID))
	if d.Home != "" {
		head += " · home server " + d.Home
	}
	if d.Hidden {
		head += " · hidden from leaderboards"
	}
	if d.Self {
		head += " · you: another mod acts on your account"
	}
	lines = append(lines, head)
	var games []string
	banned := false
	for _, p := range d.Games {
		games = append(games, fmt.Sprintf("**%s** `%s`", escapeName(p.Name), fmtFC(p.FriendCode)))
		banned = banned || p.Banned
	}
	switch {
	case d.GamesErr:
		lines = append(lines, "Games: the game server didn't answer")
	case len(games) == 0:
		lines = append(lines, "Games: none linked · game ban: no")
	default:
		ban := "no"
		if banned {
			ban = "yes"
		}
		lines = append(lines, "Games: "+strings.Join(games, ", ")+" · game ban: "+ban)
	}
	rating := "No rated match yet"
	if r := d.Rating; r != nil && r.Rated > 0 {
		rating = fmt.Sprintf("Rating %d · %s (%d–%d–%d)", Shown(r.Rating), plural(r.Rated, "rated match", "rated matches"), r.Wins, r.Losses, r.Draws)
	}
	var open []string
	if d.Open > 0 {
		open = append(open, plural(d.Open, "match waiting for a score", "matches waiting for a score"))
	}
	if d.Disag > 0 {
		open = append(open, plural(d.Disag, "score disagreement", "score disagreements"))
	}
	if len(open) > 0 {
		rating += " · open: " + strings.Join(open, ", ")
	}
	lines = append(lines, rating)
	var recent []string
	for _, m := range d.Recent {
		other := m.B
		if m.B == d.ID {
			other = m.A
		}
		recent = append(recent, fmt.Sprintf("`#%d` vs %s · %s · %s", m.ID, name(other), matchStateText(m), ts(m.StartedAt, "R")))
	}
	if len(recent) == 0 {
		lines = append(lines, "Last matches: none")
	} else {
		lines = append(lines, "Last matches: "+strings.Join(recent, "; "))
	}
	var marks []string
	for _, id := range d.OneWith {
		marks = append(marks, "one player with "+name(id))
	}
	for _, id := range d.AllowedWith {
		marks = append(marks, "allowed pair with "+name(id))
	}
	if d.OnBoard {
		marks = append(marks, "on the Looking for a battle board")
	}
	if len(marks) == 0 {
		marks = []string{"none"}
	}
	lines = append(lines, "Marks: "+strings.Join(marks, " · "))
	return truncRunes(strings.Join(lines, "\n"), 1900)
}

// LookupButtons: the card's buttons for mod (none on their own card): Move games, Pairs, Take off the board, and
// the "Unlink a game…" menu.
func LookupButtons(d LookupData, mod string) []discordgo.MessageComponent {
	if d.Self || d.ID == mod {
		return nil
	}
	row := []discordgo.MessageComponent{discordgo.Button{Label: "Move games to another account", Style: discordgo.SecondaryButton,
		CustomID: fmt.Sprintf("%smv:%s:%s", b57Prefix, d.ID, mod)}}
	if n := len(d.OneWith) + len(d.AllowedWith); n > 0 {
		row = append(row, discordgo.Button{Label: fmt.Sprintf("Pairs (%d)", n), Style: discordgo.SecondaryButton,
			CustomID: fmt.Sprintf("%spl:0:%s:%s", b57Prefix, d.ID, mod)})
	}
	if d.OnBoard {
		row = append(row, discordgo.Button{Label: "Take off the board", Style: discordgo.SecondaryButton,
			CustomID: fmt.Sprintf("%sbr:%s:%s", b57Prefix, d.ID, mod)})
	}
	out := []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}}
	if len(d.Games) > 0 {
		var opts []discordgo.SelectMenuOption
		for k, p := range d.Games {
			if k == 24 {
				break
			}
			opts = append(opts, discordgo.SelectMenuOption{Label: label(fmt.Sprintf("%s (%s)", p.Name, fmtFC(p.FriendCode))), Value: strconv.FormatUint(uint64(p.ProfileID), 10)})
		}
		if len(d.Games) > 1 {
			opts = append(opts, discordgo.SelectMenuOption{Label: fmt.Sprintf("All their games (%d)", len(d.Games)), Value: unlinkAll})
		}
		out = append(out, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
			CustomID: fmt.Sprintf("%sgu:%s:%s", b57Prefix, d.ID, mod), Placeholder: "Unlink a game…", Options: opts}}})
	}
	return out
}

// RatingOf: one player's combined rating row (nil when none).
func (s *Store) RatingOf(ctx context.Context, id string) (*PlayerRating, error) {
	var p PlayerRating
	err := s.pool.QueryRow(ctx, `SELECT discord_id, rating, rated, wins, losses, draws FROM ratings WHERE discord_id = $1`, id).
		Scan(&p.DiscordID, &p.Rating, &p.Rated, &p.Wins, &p.Losses, &p.Draws)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// LookupMatches: a player's newest n matches (skipped ones left out) and how many are open and disputed.
func (s *Store) LookupMatches(ctx context.Context, id string, n int) ([]*Match, int, int, error) {
	ms, err := s.queryMatches(ctx, `WHERE (a_discord = $1 OR b_discord = $1) AND state <> 'skipped' ORDER BY started_at DESC, id DESC LIMIT $2`, id, n)
	if err != nil {
		return nil, 0, 0, err
	}
	var open, disag int
	err = s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state IN ('pending', 'waiting')), count(*) FILTER (WHERE state = 'disputed')
		FROM matches WHERE (a_discord = $1 OR b_discord = $1) AND state IN ('pending', 'waiting', 'disputed')`, id).Scan(&open, &disag)
	return ms, open, disag, err
}

// PairMark: one row of the allow-list (Kind "a") or the same-person list ("s").
type PairMark struct {
	Kind, A, B, By string
	At             time.Time
}

// PairMarks: both lists, newest first.
func (s *Store) PairMarks(ctx context.Context) ([]PairMark, error) {
	rows, err := s.pool.Query(ctx, `SELECT 's', a, b, added_by, added_at FROM rating_same_person
		UNION ALL SELECT 'a', a, b, added_by, added_at FROM rating_allowed_pairs ORDER BY 5 DESC, 2, 3`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PairMark
	for rows.Next() {
		var p PairMark
		if err := rows.Scan(&p.Kind, &p.A, &p.B, &p.By, &p.At); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OnBoard: player is on the Looking for a battle board now.
func (s *Store) OnBoard(ctx context.Context, id string, now time.Time) (LFBEntry, bool, error) {
	var e LFBEntry
	var pid int64
	err := s.pool.QueryRow(ctx, `SELECT discord_id, profile_id, name, friend_code, since, expires_at, tier FROM lfb_entries
		WHERE discord_id = $1 AND expires_at > $2`, id, now).Scan(&e.DiscordID, &pid, &e.Name, &e.FriendCode, &e.Since, &e.ExpiresAt, &e.Tier)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, false, nil
	}
	e.ProfileID = uint32(pid)
	return e, err == nil, err
}

// lookupData gathers one player's card (one game-server call, a few small reads).
func (b *Bot) lookupData(ctx context.Context, g *GuildConfig, player, mod string) LookupData {
	d := LookupData{ID: player, Name: b.quickName(g.GuildID, player), Self: player == mod, Names: map[string]string{}, Now: b.now()}
	if ps, err := b.api.Profiles(ctx, player); err != nil {
		d.GamesErr = true
	} else {
		d.Games = profilesOf(ps, player)
	}
	if b.store == nil {
		return d
	}
	if home, _, err := b.store.Home(ctx, player); err == nil && home != "" {
		d.Home = b.serverLabel(home)
	}
	if st, err := b.store.Settings(ctx, player); err == nil {
		d.Hidden = st.HideBoard
	}
	d.Rating, _ = b.store.RatingOf(ctx, player)
	d.Recent, d.Open, d.Disag, _ = b.store.LookupMatches(ctx, player, 2)
	if marks, err := b.store.PairMarks(ctx); err == nil {
		for _, p := range marks {
			other := ""
			switch player {
			case p.A:
				other = p.B
			case p.B:
				other = p.A
			default:
				continue
			}
			if p.Kind == "s" {
				d.OneWith = append(d.OneWith, other)
			} else {
				d.AllowedWith = append(d.AllowedWith, other)
			}
		}
	}
	_, d.OnBoard, _ = b.store.OnBoard(ctx, player, b.now())
	for _, m := range d.Recent {
		for _, id := range []string{m.A, m.B} {
			if id != player {
				d.Names[id] = b.quickName(g.GuildID, id)
			}
		}
	}
	for _, id := range append(append([]string{}, d.OneWith...), d.AllowedWith...) {
		d.Names[id] = b.quickName(g.GuildID, id)
	}
	return d
}

// showLookup answers the deferred interaction with player's card.
func (b *Bot) showLookup(i *discordgo.InteractionCreate, g *GuildConfig, player string) {
	ctx, cancel := b.ctx()
	defer cancel()
	d := b.lookupData(ctx, g, player, i.Member.User.ID)
	b.editReplyComps(i, LookupText(d), LookupButtons(d, i.Member.User.ID))
}

// lookupForm: Find by name or friend code (a one-field form).
func (b *Bot) lookupForm(i *discordgo.InteractionCreate, mod string) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{CustomID: b57Prefix + "lm:" + mod, Title: "Find a player",
			Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{
				CustomID: "q", Label: "In-game name or friend code", Style: discordgo.TextInputShort, Required: true, MaxLength: 32}}}}}}); err != nil {
		log.Printf("lookup form: %v", err)
	}
}

// FindPlayers (M11): the Discord accounts whose linked games match q: a friend code (12 digits, spaces or dashes
// allowed) exactly, else a part of the in-game or leaderboard name (any case). At most max accounts, in list order.
func FindPlayers(ps []Profile, q string, max int) []Profile {
	q = strings.TrimSpace(q)
	code := fcDigits(q)
	byCode := len(code) == 12 && strings.Trim(q, "0123456789 -") == ""
	low := strings.ToLower(q)
	var out []Profile
	seen := map[string]bool{}
	for _, p := range ps {
		if p.DiscordID == "" || seen[p.DiscordID] {
			continue
		}
		hit := false
		if byCode {
			hit = fcDigits(p.FriendCode) == code
		} else if low != "" {
			for _, n := range []string{p.Name, p.IGN, p.LBName} {
				if n != "" && strings.Contains(strings.ToLower(n), low) {
					hit = true
				}
			}
		}
		if hit {
			seen[p.DiscordID] = true
			out = append(out, p)
			if len(out) == max {
				break
			}
		}
	}
	return out
}

// lookupSearch: the Find form sent.
func (b *Bot) lookupSearch(i *discordgo.InteractionCreate, g *GuildConfig) {
	if i.Type != discordgo.InteractionModalSubmit {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	q := strings.TrimSpace(formValue(i.ModalSubmitData(), "q"))
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, "")
	if err != nil {
		b.editReplyComps(i, "The game server didn't answer. Try again in a minute, or pick the member.", LookupStartComps(i.Member.User.ID))
		return
	}
	b.showFound(i, g, q, ps)
}

// showFound answers the deferred interaction with the players whose games match q: one card, or a pick (M11).
func (b *Bot) showFound(i *discordgo.InteractionCreate, g *GuildConfig, q string, ps []Profile) {
	found := FindPlayers(ps, q, 6)
	mod := i.Member.User.ID
	switch len(found) {
	case 0:
		b.editReplyComps(i, "No linked game matches **"+escapeName(q)+"**. Check the spelling, or pick the member.", LookupStartComps(mod))
	case 1:
		b.showLookup(i, g, found[0].DiscordID)
	default:
		var lines []string
		var bs []discordgo.MessageComponent
		for k, p := range found {
			if k < 4 {
				lines = append(lines, fmt.Sprintf("• %s: **%s** `%s`", mention(p.DiscordID), escapeName(p.Name), fmtFC(p.FriendCode)))
			}
			bs = append(bs, discordgo.Button{Label: label(p.Name), Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%slk:%s:%s", b57Prefix, p.DiscordID, mod)})
		}
		b.editReplyComps(i, fmt.Sprintf("%d players match **%s**. Pick one:\n%s", len(found), escapeName(q), strings.Join(lines, "\n")), rows3(bs))
	}
}

// rows3: buttons 3 to a row (phones).
func rows3(bs []discordgo.MessageComponent) []discordgo.MessageComponent {
	var out []discordgo.MessageComponent
	for k := 0; k < len(bs); k += 3 {
		out = append(out, discordgo.ActionsRow{Components: bs[k:min(k+3, len(bs))]})
	}
	return out
}

// onLookupMenu: the member Apps menu item (U17), mods only.
func (b *Bot) onLookupMenu(i *discordgo.InteractionCreate, g *GuildConfig, target string) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	if target == "" {
		b.replyEphemeral(i, "Pick a member.")
		return
	}
	b.defer_(i, true)
	b.showLookup(i, g, target)
}

// profilesOf: the profiles of ps linked to player (the game server answers only theirs; this keeps it so).
func profilesOf(ps []Profile, player string) []Profile {
	var out []Profile
	for _, p := range ps {
		if p.DiscordID == player || p.DiscordID == "" {
			out = append(out, p)
		}
	}
	return out
}

// ---------------------------------------------------------------- Move games to another account (U18)

// moveAskNew: the member pick for the new account.
func (b *Bot) moveAskNew(i *discordgo.InteractionCreate, player string) {
	mod := i.Member.User.ID
	if player == mod {
		b.replyEphemeral(i, OwnTransferText)
		return
	}
	b.respondComps(i, fmt.Sprintf("**Move %s's games to which account?** Pick their new Discord account. It shows what moves before anything changes.",
		mention(player)),
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.UserSelectMenu, CustomID: fmt.Sprintf("%sms:%s:%s", b57Prefix, player, mod), Placeholder: "Their new account"}}}})
}

// movePicked: the new account picked: the /mod bot transfer preview with its Move it button.
func (b *Bot) movePicked(i *discordgo.InteractionCreate, player, to string) {
	mod := i.Member.User.ID
	switch {
	case to == "":
		b.replyEphemeral(i, StaleButtonText)
		return
	case to == player:
		b.replyEphemeral(i, "Pick a different account: that's the one they have now.")
		return
	case PlayedIn(mod, player, to):
		b.replyEphemeral(i, OwnTransferText)
		return
	}
	b.deferPrivate(i)
	b.transferPrompt(i, player, to, mod)
}

// ---------------------------------------------------------------- Unlink a game… (from the card)

// unlinkPicked: a game picked in the card's menu: the batch 55 prompt (Yes, unlink / Don't unlink).
func (b *Bot) unlinkPicked(i *discordgo.InteractionCreate, g *GuildConfig, player, v string) {
	if v == "" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, player)
	if err != nil {
		b.editReplyComps(i, "The game server didn't answer. Try again in a minute.", nil)
		return
	}
	text, comps := UnlinkPrompt(profilesOf(ps, player), player, v, i.Member.User.ID)
	b.editReplyComps(i, text, comps)
}

// bannedUnlinkNote: the bot knows a ban by the linked game (batch 168).
func bannedUnlinkNote(banned bool) string {
	if !banned {
		return ""
	}
	return "\n" + iconPrefix("ui_warn") + "**Banned game:** the bot won't know about the ban any more after this. The ban on the game server stays."
}

// UnlinkPrompt: the /mod unlink-player question for one of player's games (fc: a friend code or profile id from the
// list, or "all"), with its buttons; no buttons when there is nothing to unlink.
func UnlinkPrompt(ps []Profile, player, fc, mod string) (string, []discordgo.MessageComponent) {
	if len(ps) == 0 {
		return fmt.Sprintf("%s has no linked game.", mention(player)), nil
	}
	keep := b17Prefix + "uk:" + mod
	if strings.EqualFold(fc, unlinkAll) && len(ps) == 1 {
		fc = ps[0].FriendCode // "all" of one game: that game's prompt
	}
	if strings.EqualFold(fc, unlinkAll) {
		banned := false
		for _, p := range ps {
			banned = banned || p.Banned
		}
		return fmt.Sprintf("**Unlink all %s of %s?** Their rating and matches stay; they can link again with `/link`.%s",
				plural(len(ps), "game", "games"), mention(player), bannedUnlinkNote(banned)),
			confirmRow("Unlink "+plural(len(ps), "game", "games"), discordgo.DangerButton, fmt.Sprintf("%sul:%s:0:%s", b17Prefix, player, mod),
				"Don't unlink", keep)
	}
	var p *Profile
	for k := range ps {
		if strconv.FormatUint(uint64(ps[k].ProfileID), 10) == fc {
			p = &ps[k]
		}
	}
	if p == nil {
		var msg string
		if p, msg = pickProfile(ps, fc); p == nil {
			return strings.Replace(msg, "You linked", "They linked", 1), nil
		}
	}
	return fmt.Sprintf("**Unlink %s (%s) from %s?** Their rating and matches stay; they can link it again with `/link`.%s",
			escapeName(p.Name), fmtFC(p.FriendCode), mention(player), bannedUnlinkNote(p.Banned)),
		confirmRow("Yes, unlink", discordgo.DangerButton, fmt.Sprintf("%sul:%s:%d:%s", b17Prefix, player, p.ProfileID, mod), "Don't unlink", keep)
}

// ---------------------------------------------------------------- Pairs (M60)

const pairsPerPage = 4 // a title and 4 lines: 5 lines

// PairsText: one page of the list (player != "": only their pairs). names: Discord id -> name.
func PairsText(ps []PairMark, page int, names map[string]string, head string) (string, int) {
	pages := max(1, (len(ps)+pairsPerPage-1)/pairsPerPage)
	page = min(max(page, 0), pages-1)
	name := func(id string) string {
		if n := names[id]; n != "" {
			return escapeName(n)
		}
		return mention(id)
	}
	var sb strings.Builder
	switch {
	case head != "": // what just happened replaces the title (5 lines in all)
		sb.WriteString(head)
	case len(ps) == 0:
		sb.WriteString("**Allowed and same-person pairs**")
	default:
		fmt.Fprintf(&sb, "**Allowed and same-person pairs** · %d", len(ps))
		if pages > 1 {
			fmt.Fprintf(&sb, " (page %d of %d)", page+1, pages)
		}
	}
	if len(ps) == 0 {
		sb.WriteString("\nNone yet. Add one with `/mod rating allow-pair` or `/mod rating same-person`.")
		return sb.String(), 0
	}
	for k, p := range ps[page*pairsPerPage : min(len(ps), (page+1)*pairsPerPage)] {
		what := "Allowed"
		if p.Kind == "s" {
			what = "One player"
		}
		by := ""
		if p.By != "" {
			by = " · by " + mention(p.By)
		}
		fmt.Fprintf(&sb, "\n%d. %s: %s + %s%s %s", page*pairsPerPage+k+1, what, name(p.A), name(p.B), by, ts(p.At, "R"))
	}
	return truncRunes(sb.String(), 1900), page
}

// PairsButtons: a Remove button per shown pair (3 a row) and Prev / Next.
func PairsButtons(ps []PairMark, page int, player, mod string, names map[string]string) []discordgo.MessageComponent {
	short := func(id string) string {
		n := names[id]
		if n == "" {
			n = "…" + id[max(0, len(id)-4):]
		}
		return truncRunes(n, 14)
	}
	var bs []discordgo.MessageComponent
	for _, p := range ps[min(len(ps), page*pairsPerPage):min(len(ps), (page+1)*pairsPerPage)] {
		bs = append(bs, discordgo.Button{Label: label("Remove " + short(p.A) + " + " + short(p.B)), Style: discordgo.SecondaryButton,
			CustomID: fmt.Sprintf("%spr:%s:%s:%s:%s", b57Prefix, p.Kind, p.A, p.B, mod)})
	}
	out := rows3(bs)
	pages := (len(ps) + pairsPerPage - 1) / pairsPerPage
	if pages > 1 {
		who := player
		if who == "" {
			who = "-"
		}
		out = append(out, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Prev", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%spl:%d:%s:%s", b57Prefix, max(page-1, 0), who, mod), Disabled: page == 0},
			discordgo.Button{Label: "Next", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%spl:%d:%s:%s", b57Prefix, page+1, who, mod), Disabled: page >= pages-1},
		}})
	}
	return out
}

// showPairs answers the deferred interaction with a page of the list (player != "": only theirs).
func (b *Bot) showPairs(i *discordgo.InteractionCreate, g *GuildConfig, page int, player, head string) {
	if b.store == nil {
		b.editReplyComps(i, "Couldn't read the list. Try again.", nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	all, err := b.store.PairMarks(ctx)
	if err != nil {
		b.editReplyComps(i, "Couldn't read the list. Try again.", nil)
		return
	}
	var ps []PairMark
	for _, p := range all {
		if player == "" || p.A == player || p.B == player {
			ps = append(ps, p)
		}
	}
	names := map[string]string{}
	for _, p := range ps {
		names[p.A], names[p.B] = b.quickName(g.GuildID, p.A), b.quickName(g.GuildID, p.B)
	}
	text, page := PairsText(ps, page, names, head)
	b.editReplyComps(i, text, PairsButtons(ps, page, player, i.Member.User.ID, names))
}

// removePair57: Remove on the list (logged, with Undo; never the mod's own pair).
func (b *Bot) removePair57(i *discordgo.InteractionCreate, g *GuildConfig, kind, pa, pb string) {
	mod := i.Member.User.ID
	if (kind != "a" && kind != "s") || pa == "" || pb == "" || pa == pb {
		b.editReplyComps(i, StaleButtonText, nil)
		return
	}
	if PlayedIn(mod, pa, pb) {
		b.showPairs(i, g, 0, "", "That's your own pair, so another mod has to do this.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	var changed bool
	var err error
	if kind == "s" {
		changed, err = b.store.UnmarkSamePerson(ctx, pa, pb)
	} else {
		changed, err = b.store.RemovePair(ctx, pa, pb)
	}
	if err != nil {
		log.Printf("remove pair: %v", err)
		b.showPairs(i, g, 0, "", "Couldn't save that. Try again.")
		return
	}
	if !changed {
		b.showPairs(i, g, 0, "", "That pair was already off the list.")
		return
	}
	if kind == "s" {
		b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActNotSame, A: pa, B: pb, Before: onSnap(true), After: onSnap(false)},
			fmt.Sprintf("%s took %s and %s off the one-player list (in %s).", mention(mod), mention(pa), mention(pb), b.serverLabel(g.GuildID)))
		b.rerenderPairAll(ctx, pa, pb)
	} else {
		b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActRemovePair, A: pa, B: pb, Before: onSnap(true), After: onSnap(false)},
			fmt.Sprintf("%s removed %s and %s from the same console / connection allow-list (in %s).", mention(mod), mention(pa), mention(pb), b.serverLabel(g.GuildID)))
		b.rerenderPair(ctx, pa, pb)
	}
	b.showPairs(i, g, 0, "", fmt.Sprintf("Removed %s + %s. "+UndoHint, mention(pa), mention(pb)))
}

// ---------------------------------------------------------------- Looking for a battle board (M38)

const boardShown = 3 // a title, 3 lines and "…and N more": 5 lines

// BoardListText: who is on the board, for mods (5 at most, then "and N more").
func BoardListText(es []LFBEntry, names map[string]string, head string) string {
	var sb strings.Builder
	switch {
	case head != "": // what just happened replaces the title (5 lines in all)
		sb.WriteString(head)
	case len(es) == 0:
		sb.WriteString("**Looking for a battle**")
	default:
		fmt.Fprintf(&sb, "**Looking for a battle** · %s", plural(len(es), "player", "players"))
	}
	if len(es) == 0 {
		sb.WriteString("\nNobody is on the board right now.")
		return sb.String()
	}
	for k, e := range es {
		if k == boardShown {
			fmt.Fprintf(&sb, "\n…and %d more", len(es)-k)
			break
		}
		sb.WriteString("\n" + strings.TrimSuffix(LFBLine(e, names[e.DiscordID]), "\n"))
	}
	return truncRunes(sb.String(), 1900)
}

// BoardButtons: Remove <name> for each shown entry (3 a row), never for mod's own entry.
func BoardButtons(es []LFBEntry, names map[string]string, mod string) []discordgo.MessageComponent {
	var bs []discordgo.MessageComponent
	for k, e := range es {
		if k == boardShown {
			break
		}
		if e.DiscordID == mod {
			continue
		}
		bs = append(bs, discordgo.Button{Label: label("Remove " + truncRunes(names[e.DiscordID], 30)), Style: discordgo.SecondaryButton,
			CustomID: fmt.Sprintf("%sbr:%s:%s", b57Prefix, e.DiscordID, mod)})
	}
	return rows3(bs)
}

// showBoard answers the deferred interaction with the board list.
func (b *Bot) showBoard(i *discordgo.InteractionCreate, g *GuildConfig, head string) {
	if b.store == nil {
		b.editReplyComps(i, "Couldn't read the board. Try again.", nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	es, err := b.store.LFBEntries(ctx, b.now())
	if err != nil {
		b.editReplyComps(i, "Couldn't read the board. Try again.", nil)
		return
	}
	names := map[string]string{}
	for _, e := range es {
		names[e.DiscordID] = b.quickName(g.GuildID, e.DiscordID)
	}
	b.editReplyComps(i, BoardListText(es, names, head), BoardButtons(es, names, i.Member.User.ID))
}

// removeFromBoard: Remove on the list or the card (logged, with Undo).
func (b *Bot) removeFromBoard(i *discordgo.InteractionCreate, g *GuildConfig, player string) {
	mod := i.Member.User.ID
	if player == mod {
		b.showBoard(i, g, "That's you: select **Stop looking** on the board.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	e, on, err := b.store.OnBoard(ctx, player, b.now())
	if err != nil {
		b.showBoard(i, g, "Couldn't read the board. Try again.")
		return
	}
	if !on {
		b.showBoard(i, g, mention(player)+" isn't on the board any more.")
		return
	}
	if _, err := b.store.RemoveLFB(ctx, player); err != nil {
		log.Printf("board remove %s: %v", player, err)
		b.showBoard(i, g, "Couldn't save that. Try again.")
		return
	}
	b.lfbDirty()
	b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActBoardRemove, A: player, Before: &ActSnap{Board: &e}, After: &ActSnap{}},
		fmt.Sprintf("%s took %s off the Looking for a battle board (in %s).", mention(mod), mention(player), b.serverLabel(g.GuildID)))
	b.showBoard(i, g, fmt.Sprintf("Took %s off the board. "+UndoHint, mention(player)))
}

// ---------------------------------------------------------------- Mod log (M0, with M29's record)

const modLogShown = 4 // a title and 4 lines

// ModLogText: the newest actions, one line each, numbered (the Undo buttons follow the numbers).
func ModLogText(as []ModAction) string {
	if len(as) == 0 {
		return "**Mod log**\nNo mod action saved yet."
	}
	var sb strings.Builder
	sb.WriteString("**Mod log** · newest first")
	for k, a := range as {
		s := strings.TrimSpace(a.Summary)
		if !a.UndoneAt.IsZero() {
			s += " (undone)"
		}
		fmt.Fprintf(&sb, "\n%d. %s %s", k+1, ts(a.At, "R"), truncRunes(s, 300))
	}
	return truncRunes(sb.String(), 1900)
}

// ModLogButtons: "Undo 1" … for the lines that can still be undone.
func ModLogButtons(as []ModAction, now time.Time) []discordgo.MessageComponent {
	var bs []discordgo.MessageComponent
	for k, a := range as {
		if Undoable(a.Kind) && a.Before != nil && a.UndoneAt.IsZero() && now.Sub(a.At) <= UndoWindow {
			bs = append(bs, discordgo.Button{Label: fmt.Sprintf("Undo %d", k+1), Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%su:%d", b57Prefix, a.ID)})
		}
	}
	return rows3(bs)
}

// showModLog answers the deferred interaction with the newest actions.
func (b *Bot) showModLog(i *discordgo.InteractionCreate) {
	if b.store == nil {
		b.editReplyComps(i, "Couldn't read the mod log. Try again.", nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	as, err := b.store.RecentModActions(ctx, modLogShown)
	if err != nil {
		b.editReplyComps(i, "Couldn't read the mod log. Try again.", nil)
		return
	}
	b.editReplyComps(i, ModLogText(as), ModLogButtons(as, b.now()))
}

// ---------------------------------------------------------------- Post this help for a player (M68)

// helpPostTopics: How to mod answers that have a player help to post, and its first words.
var helpPostTopics = map[string]string{
	"connect": "here's how to connect to the FFC server:",
	"link":    "here's how to link your game:",
	"restore": "lost your friend code? Here's what to do:",
	"unlink":  "to unlink a game: use `/settings` and pick it in **Unlink a game…**. Your rating and matches stay.",
}

// HelpPostRow: the button under a How to mod answer that has a player help (nil otherwise).
func HelpPostRow(topic string) discordgo.MessageComponent {
	if _, ok := helpPostTopics[topic]; !ok {
		return nil
	}
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: "Post this help for a player",
		Style: discordgo.SecondaryButton, CustomID: b57Prefix + "hp:" + topic}}}
}

// HelpPostMessage: the public post: one mention of the player, then the help (an embed for the longer ones).
func (b *Bot) HelpPostMessage(g *GuildConfig, topic, player string) *discordgo.MessageSend {
	m := &discordgo.MessageSend{Content: mention(player) + " " + helpPostTopics[topic],
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{player}}}
	var text string
	switch topic {
	case "connect":
		text = b.helpText(g, HelpConnection)
	case "link":
		text = b.helpText(g, HelpLinking)
	case "restore":
		text = ErrorTextFor(b.cfg(), b.errorTable(), "60000")
	}
	if text != "" {
		m.Embeds = []*discordgo.MessageEmbed{topicEmbed(text)}
	}
	return m
}

// helpPostWho: step 1, the player.
func (b *Bot) helpPostWho(i *discordgo.InteractionCreate, topic string) {
	if _, ok := helpPostTopics[topic]; !ok {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	b.respondComps(i, "**Post this help for a player**\nPick the player. Next you pick the channel: the bot posts the help there and mentions only them.",
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.UserSelectMenu, CustomID: fmt.Sprintf("%shu:%s:%s", b57Prefix, topic, i.Member.User.ID), Placeholder: "The player"}}},
			HowToModMenu(topic)[0]})
}

// helpPostWhere: step 2, the channel.
func (b *Bot) helpPostWhere(i *discordgo.InteractionCreate, topic, player string) {
	if _, ok := helpPostTopics[topic]; !ok || player == "" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	b.respondComps(i, fmt.Sprintf("**Post this help for %s**\nPick the channel to post it in (where they asked).", mention(player)),
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.ChannelSelectMenu, CustomID: fmt.Sprintf("%shc:%s:%s:%s", b57Prefix, topic, player, i.Member.User.ID),
			Placeholder: "The channel", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}}}},
			HowToModMenu(topic)[0]})
}

// helpPostDo: step 3, the post.
func (b *Bot) helpPostDo(i *discordgo.InteractionCreate, g *GuildConfig, topic, player, ch string) {
	if _, ok := helpPostTopics[topic]; !ok || player == "" || ch == "" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if _, err := b.postMessage(ch, b.HelpPostMessage(g, topic, player)); err != nil {
		log.Printf("help post in %s: %v", ch, err)
		b.respondComps(i, fmt.Sprintf("The bot couldn't post in <#%s>. Pick another channel.", ch), nil)
		return
	}
	b.respondComps(i, fmt.Sprintf("Posted in <#%s> for %s.", ch, mention(player)), []discordgo.MessageComponent{HowToModMenu(topic)[0]})
}

// ---------------------------------------------------------------- /mod player (M10, M60, M38; U25)

const playerGroup = "player"

var playerSubcommands = []*discordgo.ApplicationCommandOption{
	{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "lookup",
		Description: "Who is this player? Their games, rating, matches and marks (only you see it)",
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionUser, Name: "player", Description: "The member"},
			{Type: discordgo.ApplicationCommandOptionString, Name: "name_or_code", Description: "Or: their in-game name or friend code", MaxLength: 32},
		}},
	{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "pairs",
		Description: "Which pairs are allowed or one player? The list, with Remove"},
	{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "board",
		Description: "Someone shouldn't be on the Looking for a battle board: take them off"},
}

// cmdPlayer57: /mod player lookup|pairs|board.
func (b *Bot) cmdPlayer57(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	if len(opts) != 1 {
		b.replyEphemeral(i, "Pick a subcommand.")
		return
	}
	sub, so := opts[0].Name, opts[0].Options
	switch sub {
	case "lookup":
		if p := optUserID(so, "player"); p != "" {
			b.defer_(i, true)
			b.showLookup(i, g, p)
			return
		}
		q := optString(so, "name_or_code")
		if q == "" {
			b.replyEphemeralComps(i, LookupStartText, LookupStartComps(i.Member.User.ID))
			return
		}
		b.defer_(i, true)
		ctx, cancel := b.ctx()
		ps, err := b.api.Profiles(ctx, "")
		cancel()
		if err != nil {
			b.editReply(i, "The game server didn't answer. Try again in a minute, or pick the member.")
			return
		}
		b.showFound(i, g, q, ps)
	case "pairs":
		b.defer_(i, true)
		b.showPairs(i, g, 0, "", "")
	case "board":
		b.defer_(i, true)
		b.showBoard(i, g, "")
	default:
		b.replyEphemeral(i, "Pick a subcommand.")
	}
}
