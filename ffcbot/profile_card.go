package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// /profile (batch 17a, owner: simpler): one card (an embed) with the headline: the level with a progress bar, the
// rating with its leaderboard place, "New: on the leaderboard after rated games vs 5 different players (3/5)" while a
// player isn't established (batch 42, rules42.go; was "Provisional (n/10 matches)"), and the record in one line
// ("12 rated matches won · 31 battles won"). A "More stats" button answers privately with everything else (the full
// match and battle records, playtime, season XP, past seasons, streak, best rating, rival, in-game names). Your own
// /profile still lists your last matches under the card; a mod (any approved server, batch 21) looking at someone else's gets them
// privately (batch 16).

const morePrefix = uxPrefix + "pm:" // "More stats" of a player: ux:pm:<discord id>

// barCells: the length of the level progress bar.
const barCells = 10

// LevelProgress: the progress bar to the next level for season XP, e.g. "▰▰▰▰▰▰▱▱▱▱ 62%", and the XP still needed
// (0 at the top level, where the bar is full).
func LevelProgress(xp int) (bar string, pct, toNext int) {
	r := RankFor(xp)
	if r >= MaxRank {
		return strings.Repeat("▰", barCells) + " 100%", 100, 0
	}
	lo, hi := RankXP[r-1], RankXP[r]
	pct = (xp - lo) * 100 / (hi - lo)
	if pct < 0 {
		pct = 0
	}
	if pct > 99 {
		pct = 99 // 100% only at the next level
	}
	filled := pct * barCells / 100
	return strings.Repeat("▰", filled) + strings.Repeat("▱", barCells-filled) + " " + strconv.Itoa(pct) + "%", pct, hi - xp
}

// ProfileCard: what the /profile headline shows.
type ProfileCard struct {
	Name       string
	Level      int
	XP         int
	PlaytimeOK bool // false: the game server didn't answer, XP counts matches only
	HideXP     bool // batch 149: the player is hidden, and XP (or how full the bar is) tells their playtime
	Rating     int
	Rated      int    // matches that counted for rating
	Place      int    // leaderboard place, 0 = not on it
	MinN, Days int    // what it takes to be on the leaderboard (batch 42: MinN = different opponents to be established)
	MinS       int    // … in matches of at least this many seconds
	Opponents  int    // batch 42: different qualifying opponents so far
	Mode       string // cardRanked or cardCasual ("" = the modes are off, or not known)
	MatchesWon int    // rated matches won
	BattlesWon int    // battles won in every final match
	Inactive   bool
	TiersLine  string   // batch 44: "Tiers: A 1032 · B 1010 (new 2/5)" ("" = no tier match yet)
	Season     Season   // batch 56 (P29): "Season 1 ends <in 104 days>" under the level (zero = no line)
	Lines      []string // extra lines under the headline
	AvatarURL  string   // the thumbnail ("" = none)
}

const (
	cardRanked = "ranked"
	cardCasual = "casual"
)

// cardSeparator: the line between the card's parts (short enough for a phone screen).
const cardSeparator = "━━━━━━━━━━━━"

// Headline: the card's text: the level, the rating and record, the extra lines; a separator between the parts.
func (c ProfileCard) Headline() string {
	var level, rating strings.Builder
	fmt.Fprintf(&level, "**Level %d**\n", c.Level)
	bar, _, toNext := LevelProgress(c.XP)
	if c.HideXP {
		level.Reset()
		fmt.Fprintf(&level, "**Level %d** · XP private", c.Level)
	} else if c.Level >= MaxRank {
		fmt.Fprintf(&level, "%s · top level", bar)
	} else {
		fmt.Fprintf(&level, "%s · %d XP to Level %d", bar, toNext, c.Level+1)
	}
	if l := SeasonEndsLine(c.Season); l != "" {
		level.WriteString("\n-# " + l)
	}
	if !c.PlaytimeOK && !c.HideXP {
		level.WriteString("\n-# Playtime unavailable right now: XP counts matches only.")
	}
	if c.Mode == cardRanked {
		rating.WriteString("**Ranked** · ")
	}
	casual := c.Mode == cardCasual && c.Rated == 0
	switch { // batch 20: how to get on the leaderboard is explained in /help Rating only
	case casual:
		rating.WriteString("**Casual** · matches aren't rated")
	case c.Rated == 0:
		fmt.Fprintf(&rating, "**Rating %d** · no rated match yet", c.Rating)
	case c.HideXP: // hidden from the leaderboards
		fmt.Fprintf(&rating, "**Rating %d**", c.Rating)
	case c.Place > 0:
		fmt.Fprintf(&rating, "**Rating %d** · #%d on the leaderboard", c.Rating, c.Place)
	case c.Inactive && c.Opponents >= c.MinN: // was on it before
		fmt.Fprintf(&rating, "**Rating %d** · inactive: play a rated match to get back on the leaderboard", c.Rating)
	default:
		fmt.Fprintf(&rating, "**Rating %d** · not on the leaderboard yet", c.Rating)
	}
	if l := NewPlayerLine(c.Opponents, c.MinN, c.MinS); l != "" && !casual && !c.HideXP { // batch 42: rules42.go (was "Provisional (n/10 matches)")
		rating.WriteString("\n" + l)
	}
	if !casual || c.BattlesWon > 0 { // casual battles aren't in these numbers
		fmt.Fprintf(&rating, "\n%s won · %s won", plural(c.MatchesWon, "rated match", "rated matches"), plural(c.BattlesWon, "battle", "battles"))
	}
	if c.Mode == cardCasual && !casual {
		rating.WriteString("\n-# **Casual** now: new matches aren't rated.")
	}
	if c.TiersLine != "" {
		rating.WriteString("\n" + c.TiersLine)
	}
	parts := []string{level.String(), rating.String()}
	if len(c.Lines) > 0 {
		parts = append(parts, strings.Join(c.Lines, "\n"))
	}
	return strings.Join(parts, "\n"+cardSeparator+"\n")
}

// Embed: the /profile card: the player's name, their avatar as the thumbnail, the headline, a footer.
func (c ProfileCard) Embed() *discordgo.MessageEmbed {
	e := &discordgo.MessageEmbed{Title: truncRunes(c.Name, 250), Description: truncRunes(c.Headline(), 4000), Color: 0xC8873A,
		Footer: &discordgo.MessageEmbedFooter{Text: profileFooter}}
	if c.AvatarURL != "" {
		e.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: c.AvatarURL}
	}
	return e
}

// profileFooter: the card's footer (batch 20: the missing-battle pointer moved here from the card's lines; footers
// show no markdown).
var profileFooter = "Missing a battle? /help → " + helpLabel(HelpBattles)

// moreStatsButton: "More stats" for target (private answer).
func moreStatsButton(target string) discordgo.MessageComponent {
	return discordgo.Button{Label: "More stats", Style: discordgo.SecondaryButton, CustomID: morePrefix + target}
}

// profileData: what /profile and More stats both need.
type profileData struct {
	ps     []Profile
	pt     PlaytimeAll
	ptOK   bool
	p      *PlayerRating
	season Season
	xp     int
	rank   int
	board  []*PlayerRating
}

// errProfileDB: loadProfile couldn't read the bot's own database (batch 52, bot audit R7).
var errProfileDB = errors.New("profile: database read failed")

// profileErrText: the answer when loadProfile failed (batch 52).
func profileErrText(err error) string {
	if errors.Is(err, errProfileDB) {
		return "Couldn't read the ratings. Try again in a minute."
	}
	return "The game server didn't answer. Try again in a minute."
}

// loadProfile reads target's profiles, playtime, rating and season XP. err = the game server didn't answer (a failed
// playtime lookup doesn't fail it, batch 16: XP then counts matches only).
func (b *Bot) loadProfile(ctx context.Context, guildID, target string) (profileData, error) {
	var d profileData
	var err error
	if d.ps, err = b.api.Profiles(ctx, target); err != nil {
		return d, err
	}
	if len(d.ps) == 0 {
		return d, nil
	}
	d.pt, err = b.api.Playtime(ctx, target)
	d.ptOK = err == nil
	if err != nil {
		log.Printf("profile playtime %s: %v", target, err)
	}
	// Batch 52 (bot audit R7): a failed read fails the card (it showed a fresh 1000 and "no rated match yet").
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		log.Printf("profile ratings: %v", err)
		return d, errProfileDB
	}
	d.p = ratings[target]
	d.season = b.cfg().SeasonRule().At(b.now())
	counts, err := b.store.RatedSessionXP(ctx, d.season.Start, d.season.End)
	if err != nil {
		log.Printf("profile xp: %v", err)
		return d, errProfileDB
	}
	d.xp = b.cfg().SeasonRule().SeasonXP(d.season, d.pt.Days, counts[target])
	d.rank = RankFor(d.xp)
	d.board, _ = b.visibleBoardFrom(ctx, guildID, false, ratings) // batch 51 (bot audit R1): no board on an error
	return d, nil
}

// card: the headline card of target from d.
func (b *Bot) card(guildID, target string, d profileData) ProfileCard {
	cfg := b.cfg()
	c := ProfileCard{Name: b.displayName(guildID, target), Level: d.rank, XP: d.xp, PlaytimeOK: d.ptOK, Season: d.season,
		Rating: Shown(StartRating), MinN: cfg.RatingRules().EstOpponents, MinS: cfg.RatingRules().EstMinS, Days: cfg.InactiveDays()}
	if p := d.p; p != nil {
		c.Rating, c.Rated, c.MatchesWon, c.BattlesWon, c.Opponents = Shown(p.Rating), p.Rated, p.Wins, p.BattleWins, p.Opponents
		c.Place = RankOf(d.board, target)
		c.Inactive = p.Rated > 0 && InactiveText(p, b.now(), cfg.InactiveWindow()) != ""
		c.TiersLine = TiersLine(p, c.MinN)
	}
	return c
}

func (b *Bot) cmdProfile(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	target := i.Member.User.ID
	if id := optUserID(opts, "player"); id != "" { // batch 29: was "user"
		target = id
	}
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	d, err := b.loadProfile(ctx, g.GuildID, target)
	if err != nil {
		b.replyPrivateAfterPublicDefer(i, profileErrText(err)) // Batch 52 (bot audit R8): was a public answer
		return
	}
	if len(d.ps) == 0 {
		if target != i.Member.User.ID {
			b.replyPrivateAfterPublicDefer(i, escapeName(b.displayName(g.GuildID, target))+" hasn't linked a game yet.")
			return
		}
		if err := b.s.InteractionResponseDelete(i.Interaction); err != nil { // the deferred answer is public
			log.Printf("delete deferred answer: %v", err)
		}
		b.followupComps(i, LinkFirstText("use `/profile` again"), linkFirstButtons())
		return
	}
	c := b.card(g.GuildID, target, d)
	c.HideXP = b.playtimeHidden(ctx, target) // also on their own card: it is posted for everybody
	c.AvatarURL = b.avatarURL(g.GuildID, target, i.Member)
	c.Mode = b.cardMode(ctx, target)
	if l := strings.TrimSuffix(b.profileBadgesLine(ctx, target), "\n"); l != "" { // batch 17b: achievements.go
		c.Lines = append(c.Lines, l)
	}
	row := []discordgo.MessageComponent{moreStatsButton(target)}
	viewer := i.Member.User.ID
	if viewer != target {
		b.editReplyCard(i, "", c.Embed(), []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}})
		// Batch 56 (U19): the private parts in one reply: your record against them, and (mods) their matches.
		var parts []string
		comps := []discordgo.MessageComponent{}
		if line := b.h2hLine(ctx, g, viewer, target); line != "" { // batch 29 (was /h2h): your record against them
			parts = append(parts, line)
		}
		if CanModerate(g, i.Member) {
			hist, more := b.historyBlock(ctx, g.GuildID, target)
			if hist != "" {
				parts = append(parts, hist)
			}
			if more {
				comps = historyButton(target, 1)
			}
		}
		// Batch 60 (P8): [Challenge Tyra] (the challenge card checks everything when selected).
		name := b.displayName(g.GuildID, target)
		comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{ChallengePlayerButton(target, name)}})
		if len(parts) == 0 {
			parts = append(parts, "Want a battle with **"+escapeName(name)+"**?")
		}
		b.followupComps(i, fitLines(strings.Join(parts, "\n"), 1990), comps)
	} else {
		// Batch 56 (U2, U19): the public card has one more button for its owner; the rated matches left today, the matches waiting
		// for your score and your last matches are one private reply (they were public under the card).
		mine, links := b.waitingMatches(ctx, g.GuildID, target)
		if b.cfg().RatingModes { // batch 198: what My matches shows is in the private message below
			row = append(row, rankedOrCasualButton())
		} else {
			row = append(row, myMatchesButton())
		}
		b.editReplyCard(i, "", c.Embed(), []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}})
		var parts []string
		if t := WaitingText(mine, links); t != "" { // batch 29 (was /reports)
			parts = append(parts, t)
		}
		if c.Mode != cardCasual { // nothing of a Casual player is posted or rated
			if t := b.capsLine(ctx, g.GuildID, target); t != "" { // batch 17a: capnote.go
				parts = append(parts, t)
			}
			parts = append(parts, b.shortLines(ctx, target)...) // shortnote.go
		}
		hist, more := b.historyBlock(ctx, g.GuildID, target) // batch 16: /history folded in
		if hist != "" {
			parts = append(parts, hist)
		}
		comps := ReportButtonsVs(mine, target, func(id string) string { return b.displayName(g.GuildID, id) })
		if more {
			comps = append(comps, historyButton(target, 1)...)
		}
		if comps == nil {
			comps = []discordgo.MessageComponent{}
		}
		if len(parts) > 0 {
			// Batch 53 (wording audit W52): Discord already labels these "Only you can see this".
			b.followupComps(i, fitLines(strings.Join(parts, "\n"), 1990), comps)
		}
	}
}

// cardMode: target's Ranked or Casual for the card ("" while the modes are off or when it can't be read).
func (b *Bot) cardMode(ctx context.Context, target string) string {
	if !b.cfg().RatingModes || b.store == nil {
		return ""
	}
	ranked, err := b.store.RankedAt(ctx, target, b.now())
	switch {
	case err != nil:
		log.Printf("mode of %s: %v", target, err)
		return ""
	case ranked:
		return cardRanked
	}
	return cardCasual
}

// editReplyCard fills in a deferred answer with text, one embed and components (no pings).
func (b *Bot) editReplyCard(i *discordgo.InteractionCreate, content string, e *discordgo.MessageEmbed, comps []discordgo.MessageComponent) {
	embeds := []*discordgo.MessageEmbed{e}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &content, Embeds: &embeds, Components: &comps,
		AllowedMentions: noMentions()}); err != nil {
		log.Printf("edit reply: %v", err)
	}
}

// onMoreStats: "More stats" of a player, privately. Someone else's playtime stays private when that player hid from
// the leaderboard (batch 16).
func (b *Bot) onMoreStats(i *discordgo.InteractionCreate, g *GuildConfig, target string) {
	if target == "" {
		return
	}
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	d, err := b.loadProfile(ctx, g.GuildID, target)
	if err != nil {
		b.editReply(i, profileErrText(err))
		return
	}
	if len(d.ps) == 0 {
		b.editReply(i, escapeName(b.displayName(g.GuildID, target))+" hasn't linked a game yet.")
		return
	}
	hidePlaytime := target != i.Member.User.ID && b.playtimeHidden(ctx, target)
	b.editReply(i, truncRunes(b.moreStatsText(ctx, g.GuildID, target, d, hidePlaytime), 1990))
}

// playtimeHidden: target chose to be hidden, so nobody else sees their playtime or XP. Hidden too when that can't be read.
func (b *Bot) playtimeHidden(ctx context.Context, target string) bool {
	st, err := b.store.Settings(ctx, target)
	return err != nil || st.HideBoard
}

// moreStatsText: everything /profile's card leaves out.
func (b *Bot) moreStatsText(ctx context.Context, guildID, target string, d profileData, hidePlaytime bool) string {
	cfg := b.cfg()
	var sb strings.Builder
	// Batch 20: one short "label: value" line each.
	fmt.Fprintf(&sb, "**More stats: %s**\n", escapeName(b.displayName(guildID, target)))
	if p := d.p; p != nil && p.Rated > 0 {
		fmt.Fprintf(&sb, "• Rated matches won–lost–drawn: %d–%d–%d\n", p.Wins, p.Losses, p.Draws)
	} else {
		sb.WriteString("• Rated matches won–lost–drawn: none yet\n")
	}
	if p := d.p; p != nil && p.BattleWins+p.BattleLosses+p.BattleDraws > 0 {
		fmt.Fprintf(&sb, "• Battles won–lost–drawn: %d–%d–%d\n", p.BattleWins, p.BattleLosses, p.BattleDraws)
	}
	switch {
	case hidePlaytime:
		sb.WriteString("• Playtime: private\n")
	case d.ptOK:
		fmt.Fprintf(&sb, "• Playtime: %.1f h (%.1f h this week)\n", float64(d.pt.All.ActiveS)/3600, float64(d.pt.Week.ActiveS)/3600)
	default:
		sb.WriteString("• Playtime: unavailable right now (XP counts matches only)\n")
	}
	if hidePlaytime {
		fmt.Fprintf(&sb, "• Season %d: Level %d · XP private\n", d.season.N, d.rank)
	} else if d.rank < MaxRank {
		fmt.Fprintf(&sb, "• Season %d: Level %d · %d XP (%d XP to Level %d)\n", d.season.N, d.rank, d.xp, XPToNext(d.xp), d.rank+1)
	} else {
		fmt.Fprintf(&sb, "• Season %d: Level %d · %d XP (top level)\n", d.season.N, d.rank, d.xp)
	}
	if past, err := b.store.SeasonResultsOf(ctx, target); err == nil && len(past) > 0 {
		var ps []string
		for _, r := range past {
			ps = append(ps, fmt.Sprintf("S%d Level %d", r.Season, r.Rank))
		}
		fmt.Fprintf(&sb, "• Past seasons: %s\n", strings.Join(ps, " · "))
	}
	if t := InactiveText(d.p, b.now(), cfg.InactiveWindow()); t != "" && cfg.RatingRules().EstablishedPlayer(d.p) && !hidePlaytime {
		sb.WriteString("• " + t + "\n")
	}
	if fin, err := b.store.FinalOf(ctx, target); err == nil {
		x := Extras(fin, target)
		rival := ""
		if x.Rival != "" { // batch 31: no name lookup without a rival
			rival = b.displayName(guildID, x.Rival)
		}
		if t := ExtrasText(x, rival); t != "" {
			sb.WriteString("• " + strings.ReplaceAll(t, "\n", "\n• ") + "\n")
		}
	}
	var names []string
	for _, pr := range d.ps {
		names = append(names, escapeName(pr.Name))
	}
	fmt.Fprintf(&sb, "• In-game names: %s", strings.Join(names, ", "))
	return sb.String()
}

// avatarURL: target's avatar in the server (their server avatar, else their own), "" when unknown. The viewer's own
// member data comes with the interaction; anyone else's is one lookup.
func (b *Bot) avatarURL(guildID, target string, viewer *discordgo.Member) string {
	var m discordgo.Member
	if viewer != nil && viewer.User != nil && viewer.User.ID == target {
		m = *viewer
	} else if mem, err := b.s.GuildMember(guildID, target); err == nil && mem != nil {
		m = *mem
	}
	if m.User == nil || m.User.ID != target {
		return ""
	}
	m.GuildID = guildID
	return m.AvatarURL("128")
}
