package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// /leaderboard with buttons (batch 17a, owner): ◀ ▶ (batch 55: Prev / Next) turn the page, "Jump to me" goes to the viewer's page, a select
// sorts by Rating (default), Level (this season, from the last level sync) or Most active (final matches in the
// last 30 days). The board is the same list as before (BoardWindow: 5+ rated matches, one in the inactivity window;
// banned, hidden and deleted players left out); only its order changes. 20 players a page. Batch 43 (owner): no NEW
// tag or legend here: only established players (rules42.go Established) are listed, so it could never show; the
// NEW icon and "New: …" stay on /profile.
//
// Who presses decides where the answer goes: the member who ran /leaderboard turns their own message; anyone else
// (and anyone on the live leaderboard, livelb.go) gets a private copy they can turn themselves.

const (
	boardPer    = 20
	boardPrefix = uxPrefix + "lb:"  // ux:lb:<scope>:<sort>:<page>:<owner>:<prev|next|me>[:<tier>]
	boardSelect = uxPrefix + "lbs:" // ux:lbs:<scope>:<owner>[:<tier>]
	// batch 46 (owner: "I don't see a tier selection"): the tier select under the sort select
	boardTierSelect = uxPrefix + "lbt:" // ux:lbt:<scope>:<sort>:<owner>
	activeWindow    = 30 * 24 * time.Hour

	SortRating = "r"
	SortLevel  = "l"
	SortActive = "a"

	scopeAll  = "g" // everyone
	scopeHere = "h" // this server's members
	noOwner   = "-" // the live leaderboard: every press answers privately

	boardCombined = "combined" // batch 44: /leaderboard tier:Combined (the default)
)

// BoardQuery: one view of the board.
type BoardQuery struct {
	Scope, Sort string
	Page        int
	Owner       string // who may turn this message (noOwner = nobody)
	// Tier (batch 44): "" = the combined board; else that tier's board (its ratings, its established players).
	// It rides at the end of the custom ids only when set, so the combined board's ids are as before.
	Tier string
}

// SortBoard: board re-ordered by sort (stable: ties keep the rating order). levels/active may be nil.
func SortBoard(board []*PlayerRating, by string, levels, active map[string]int) []*PlayerRating {
	out := append([]*PlayerRating(nil), board...)
	switch by {
	case SortLevel:
		sort.SliceStable(out, func(i, j int) bool { return levels[out[i].DiscordID] > levels[out[j].DiscordID] })
	case SortActive:
		sort.SliceStable(out, func(i, j int) bool { return active[out[i].DiscordID] > active[out[j].DiscordID] })
	}
	return out
}

// BoardData: a sorted board with what the rows show.
type BoardData struct {
	Board          []*PlayerRating
	Names, IGNs    map[string]string
	Levels, Active map[string]int
	Days           int
	Need           int    // batch 44: different opponents to be on the board
	MinS           int    // and how long a match must last to count for that (0 = not said)
	Why            string // why the viewer isn't on it ("" = not known, or not for others to read)
}

// pages: the number of pages of n players.
func pages(n int) int {
	if n == 0 {
		return 1
	}
	return (n + boardPer - 1) / boardPer
}

// clampPage: page within 1..pages.
func clampPage(page, n int) int {
	if page < 1 {
		return 1
	}
	if p := pages(n); page > p {
		return p
	}
	return page
}

// boardNeed: " It takes rated A tier matches (10+ min) vs 5 different players." ("" when the rule isn't known).
func boardNeed(d BoardData, tier string) string {
	if d.Need <= 0 {
		return ""
	}
	return fmt.Sprintf(" It takes rated %smatches%s vs %d different players.", tier, minLengthText(d.MinS), d.Need)
}

// BoardText: one page of the board; viewer "" = no "You are #k" line.
func BoardText(d BoardData, q BoardQuery, viewer string) string {
	if len(d.Board) == 0 {
		if q.Tier != "" { // batch 44
			return "Nobody on the " + TierName(q.Tier) + " leaderboard yet." + boardNeed(d, TierName(q.Tier)+" ") + " The teams you battle with set a match's tier."
		}
		return "Nobody on the leaderboard yet." + boardNeed(d, "") + " More: " + HelpRef(HelpRating) + "."
	}
	page := clampPage(q.Page, len(d.Board))
	var b strings.Builder
	title := "**FFC leaderboard**"
	if q.Tier != "" {
		title = "**FFC leaderboard · " + TierName(q.Tier) + "**" // batch 44
	}
	switch q.Sort {
	case SortLevel:
		b.WriteString(title + " · sorted by level")
	case SortActive:
		b.WriteString(title + " · most matches in 30 days")
	default:
		b.WriteString(title + " · rating · W–L–D")
	}
	if p := pages(len(d.Board)); p > 1 {
		fmt.Fprintf(&b, " · page %d/%d", page, p)
	}
	b.WriteString("\n")
	for i := (page - 1) * boardPer; i < len(d.Board) && i < page*boardPer; i++ {
		p := d.Board[i]
		name := escapeName(d.Names[p.DiscordID])
		if ign := strings.TrimSpace(d.IGNs[p.DiscordID]); ign != "" && !strings.EqualFold(ign, strings.TrimSpace(d.Names[p.DiscordID])) {
			name += " (" + escapeName(ign) + ")"
		}
		switch q.Sort {
		case SortLevel:
			fmt.Fprintf(&b, "%d. %s · Lv %d · rating %d", i+1, name, max(d.Levels[p.DiscordID], 1), Shown(p.Rating))
		case SortActive:
			fmt.Fprintf(&b, "%d. %s · %s · rating %d", i+1, name, plural(d.Active[p.DiscordID], "match", "matches"), Shown(p.Rating))
		default:
			fmt.Fprintf(&b, "%d. %s · %d · %d–%d–%d", i+1, name, Shown(p.Rating), p.Wins, p.Losses, p.Draws)
		}
		b.WriteString("\n")
	}
	if viewer != "" {
		if own := RankOf(d.Board, viewer); own > 0 {
			fmt.Fprintf(&b, "You are #%d.\n", own)
		} else if d.Why != "" {
			b.WriteString(d.Why)
			return truncRunes(b.String(), 1990)
		} else {
			b.WriteString("You're not on this leaderboard.\n")
		}
	}
	if q.Tier != "" && d.Need > 0 { // batch 44
		fmt.Fprintf(&b, "-# To get on this leaderboard: rated %s matches%s vs %d different players.", TierName(q.Tier), minLengthText(d.MinS), d.Need)
	} else {
		b.WriteString("-# Not listed? See " + HelpRef(HelpRating) + ".") // batch 20: the rule lives there
	}
	return truncRunes(b.String(), 1990)
}

// boardWhy: why a viewer who isn't on the board isn't: p = their rating on it (nil = none), casual = their choice.
func boardWhy(p *PlayerRating, tier string, rules RatingRules, casual bool) string {
	n := 0
	if p != nil {
		n = p.Opponents
	}
	switch {
	case rules.EstablishedPlayer(p):
		return "Not on this leaderboard: play a rated match to get back."
	case casual && (p == nil || p.Rated == 0):
		return "Not on this leaderboard: you're **Casual**."
	}
	what := "rated"
	if tier != "" {
		what += " " + TierName(tier)
	}
	if rules.EstMinS > 0 {
		what += fmt.Sprintf(", %d+ min", rules.EstMinS/60)
	}
	return fmt.Sprintf("Not on this leaderboard yet: %d of %d different opponents (%s).", n, rules.EstOpponents, what)
}

// boardWhyFor is boardWhy for viewer; "" for a hidden or banned one (others can read the answer) and when it can't be read.
func (b *Bot) boardWhyFor(ctx context.Context, viewer, tier string) string {
	shown, err := b.boardShown(ctx)
	if err != nil || !shown(viewer) {
		return ""
	}
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		log.Printf("leaderboard: ratings: %v", err)
		return ""
	}
	if tier != "" {
		ratings = TierBoardPlayers(ratings, tier)
	}
	casual := false
	if b.cfg().RatingModes {
		ranked, err := b.store.RankedAt(ctx, viewer, b.now())
		casual = err == nil && !ranked
	}
	return boardWhy(ratings[viewer], tier, b.cfg().RatingRules(), casual)
}

// BoardComponents: Prev / Next (batch 55, U24: were ◀ ▶; only with more than one page), Jump to me, and the sort select. An empty board
// has only the tier select.
func BoardComponents(q BoardQuery, n int) []discordgo.MessageComponent {
	page := clampPage(q.Page, n)
	tier := ""
	if q.Tier != "" {
		tier = ":" + q.Tier // batch 44
	}
	id := func(act string) string {
		return fmt.Sprintf("%s%s:%s:%d:%s:%s%s", boardPrefix, q.Scope, q.Sort, page, q.Owner, act, tier)
	}
	opt := func(label, value string) discordgo.SelectMenuOption {
		return discordgo.SelectMenuOption{Label: label, Value: value, Default: value == q.Sort}
	}
	tiers := discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		MenuType: discordgo.StringSelectMenu, CustomID: boardTierSelect + q.Scope + ":" + q.Sort + ":" + q.Owner, Placeholder: "Tier…",
		Options: boardTierOptions(q.Tier),
	}}}
	if n == 0 {
		return []discordgo.MessageComponent{tiers}
	}
	var turn []discordgo.MessageComponent
	if pages(n) > 1 { // Batch 55 (U24): words, not ◀ ▶ (iPhones can draw those as emoji).
		turn = []discordgo.MessageComponent{
			discordgo.Button{Label: "Prev", Style: discordgo.SecondaryButton, CustomID: id("prev"), Disabled: page <= 1},
			discordgo.Button{Label: "Next", Style: discordgo.SecondaryButton, CustomID: id("next"), Disabled: page >= pages(n)},
		}
	}
	return []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: append(turn, discordgo.Button{Label: "Jump to me", Style: discordgo.PrimaryButton, CustomID: id("me")})},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.StringSelectMenu, CustomID: boardSelect + q.Scope + ":" + q.Owner + tier, Placeholder: "Sort by…",
			Options: []discordgo.SelectMenuOption{opt("Rating", SortRating), opt("Level", SortLevel), opt("Most active", SortActive)},
		}}},
		tiers,
	}
}

// boardTierOptions: All tiers, then each tier (batch 46); the current one is selected.
func boardTierOptions(cur string) []discordgo.SelectMenuOption {
	opts := []discordgo.SelectMenuOption{{Label: "All tiers", Value: "all", Default: cur == ""}}
	for _, t := range FormatTiers {
		opts = append(opts, discordgo.SelectMenuOption{Label: t + " tier", Value: t, Default: cur == t})
	}
	return opts
}

// ParseBoardButton reads a boardPrefix custom id.
func ParseBoardButton(id string) (q BoardQuery, act string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(id, boardPrefix), ":")
	if len(parts) != 5 && len(parts) != 6 {
		return q, "", false
	}
	page, err := strconv.Atoi(parts[2])
	if err != nil {
		return q, "", false
	}
	q = BoardQuery{Scope: parts[0], Sort: parts[1], Page: page, Owner: parts[3]}
	if len(parts) == 6 {
		q.Tier = parts[5]
	}
	return q, parts[4], validQuery(q)
}

func validQuery(q BoardQuery) bool {
	return (q.Scope == scopeAll || q.Scope == scopeHere) && (q.Sort == SortRating || q.Sort == SortLevel || q.Sort == SortActive) && q.Owner != "" &&
		(q.Tier == "" || ValidFormatTier(q.Tier))
}

// boardData: the board for guildID (scope here = only its members), sorted by q.Sort, without names.
func (b *Bot) boardData(ctx context.Context, guildID string, q BoardQuery) (BoardData, error) {
	board, err := b.visibleBoardTier(ctx, guildID, q.Scope == scopeHere, q.Tier)
	if err != nil {
		return BoardData{}, err
	}
	rules := b.cfg().RatingRules()
	d := BoardData{Days: b.cfg().InactiveDays(), Need: rules.EstOpponents, MinS: rules.EstMinS}
	switch q.Sort {
	case SortLevel:
		season := b.cfg().SeasonRule().At(b.now())
		if d.Levels, err = b.store.LevelsNow(ctx, season.N); err != nil {
			log.Printf("leaderboard levels: %v", err)
		}
	case SortActive:
		if d.Active, err = b.store.FinalCountsSince(ctx, b.now().Add(-activeWindow)); err != nil {
			log.Printf("leaderboard activity: %v", err)
		}
	}
	d.Board = SortBoard(board, q.Sort, d.Levels, d.Active)
	return d, nil
}

// boardMessage: the text and components of view q for viewer ("" = none), resolving the names of that page.
func (b *Bot) boardMessage(ctx context.Context, guildID string, q BoardQuery, viewer string, jumpToViewer bool) (string, []discordgo.MessageComponent, error) {
	d, err := b.boardData(ctx, guildID, q)
	if err != nil {
		return "", nil, err
	}
	if jumpToViewer {
		if own := RankOf(d.Board, viewer); own > 0 {
			q.Page = (own-1)/boardPer + 1
		}
	}
	q.Page = clampPage(q.Page, len(d.Board))
	d.Names, d.IGNs = b.boardNames(ctx, guildID, d.Board, q.Page, boardPer)
	if viewer != "" && RankOf(d.Board, viewer) == 0 {
		d.Why = b.boardWhyFor(ctx, viewer, q.Tier)
	}
	text := BoardText(d, q, viewer)
	if q.Scope == scopeHere {
		// Batch 52 (bot audit UX-9): cut again after the heading (BoardText fills up to 1990 on its own).
		text = truncRunes("**This server's players**\n"+text, 2000)
	}
	return text, BoardComponents(q, len(d.Board)), nil
}

// cmdLeaderboardTier is cmdLeaderboardScoped with the tier option (batch 44: "combined"/"" = the combined board).
func (b *Bot) cmdLeaderboardTier(i *discordgo.InteractionCreate, g *GuildConfig, scope string, page int, tier string) {
	if tier == boardCombined {
		tier = ""
	}
	if tier != "" && !ValidFormatTier(tier) {
		b.replyEphemeral(i, "Pick a tier from the list.")
		return
	}
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	q := BoardQuery{Scope: scopeAll, Sort: SortRating, Page: page, Owner: i.Member.User.ID, Tier: tier}
	if scope == "here" {
		q.Scope = scopeHere
	}
	text, comps, err := b.boardMessage(ctx, g.GuildID, q, i.Member.User.ID, false)
	if err != nil {
		b.editReply(i, "Couldn't read the leaderboard. Try again in a minute.")
		return
	}
	b.editReplyComps(i, text, comps)
}

// messageOwner (batch 52, bot audit R6): who ran the command whose answer the button is on, from Discord's own
// interaction data on the message ("" for a message the bot posted itself, like the live board); the owner in the
// custom_id (a client can forge it) is used only when the message isn't known (fallback).
func messageOwner(i *discordgo.InteractionCreate, fallback string) string {
	if i.Message == nil {
		return fallback
	}
	if md := i.Message.InteractionMetadata; md != nil && md.User != nil {
		return md.User.ID
	}
	if mi := i.Message.Interaction; mi != nil && mi.User != nil {
		return mi.User.ID
	}
	return ""
}

// onBoardComponent: a leaderboard button ("lb:...") or the sort select ("lbs:...").
func (b *Bot) onBoardComponent(i *discordgo.InteractionCreate, g *GuildConfig, id string) {
	var q BoardQuery
	act := ""
	if strings.HasPrefix(id, boardTierSelect) { // batch 46: the tier select keeps the scope and sort
		parts := strings.Split(strings.TrimPrefix(id, boardTierSelect), ":")
		v := i.MessageComponentData().Values
		if len(parts) != 3 || len(v) != 1 {
			return
		}
		q = BoardQuery{Scope: parts[0], Sort: parts[1], Page: 1, Owner: parts[2]}
		if v[0] != "all" {
			q.Tier = v[0]
		}
		if !validQuery(q) {
			return
		}
	} else if strings.HasPrefix(id, boardSelect) {
		parts := strings.Split(strings.TrimPrefix(id, boardSelect), ":")
		v := i.MessageComponentData().Values
		if (len(parts) != 2 && len(parts) != 3) || len(v) != 1 {
			return
		}
		q = BoardQuery{Scope: parts[0], Sort: v[0], Page: 1, Owner: parts[1]}
		if len(parts) == 3 {
			q.Tier = parts[2] // batch 44
		}
		if !validQuery(q) {
			return
		}
	} else {
		var ok bool
		if q, act, ok = ParseBoardButton(id); !ok {
			return
		}
		switch act {
		case "prev":
			q.Page--
		case "next":
			q.Page++
		case "me":
		default:
			return
		}
	}
	viewer := i.Member.User.ID
	turn := messageOwner(i, q.Owner) == viewer || fromEphemeral(i)
	if turn {
		b.ackUpdate(i) // turn this message
	} else {
		b.defer_(i, true) // someone else's (or the live) board: a private copy
	}
	q.Owner = viewer
	ctx, cancel := b.ctx()
	defer cancel()
	text, comps, err := b.boardMessage(ctx, g.GuildID, q, viewer, act == "me")
	if err != nil {
		if !turn { // Batch 52 (bot audit R5): the private "thinking" answer is the one to fill in
			b.editReply(i, "Couldn't read the leaderboard. Try again in a minute.")
			return
		}
		b.followup(i, "Couldn't read the leaderboard. Try again in a minute.")
		return
	}
	b.editReplyComps(i, text, comps)
}
