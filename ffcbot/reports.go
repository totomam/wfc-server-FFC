package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Reports waiting for a player (batch 16, owner): a player who isn't a member of their home server is never pinged
// (batch 21: only the home server's copy pings), so they may not know a match waits for their score. /profile (your
// own), /link, /code and /reports tell them, with links to the posts: the copy in the server they asked in, else
// the one in their home server, else any copy. A report waits for a player when it is still open and they haven't answered, or their answer
// differs from the other player's and they haven't stood by it yet (report.go ConfirmA/B).

// waitingShown: at most this many links in one line.
const waitingShown = 10

var reportsCommand = &discordgo.ApplicationCommand{Name: "reports", Description: "Matches that are waiting for your score"}

// WaitsFor: match m waits for player id's answer.
func WaitsFor(m *Match, id string) bool {
	r := m.Report
	if !r.Open() {
		return false
	}
	switch id {
	case m.A:
		return r.ClaimA == ClaimNone || (r.Mismatch() && !r.ConfirmA)
	case m.B:
		return r.ClaimB == ClaimNone || (r.Mismatch() && !r.ConfirmB)
	}
	return false
}

// ContestAsks: match m waits for player id's word on what the other player contests.
func ContestAsks(m *Match, id string) bool {
	return m.Report.ContestOpen() && id != m.Report.ContestBy && SideOf(m, id) != ""
}

// postLink: a Discord message link.
func postLink(p Post) string {
	return fmt.Sprintf("https://discord.com/channels/%s/%s/%s", p.GuildID, p.ChannelID, p.MessageID)
}

// WaitingText: "You have N reports waiting: [#12](link) · …" ("" when none). links[match id] = the post's link
// ("" = no post to link: the number alone).
func WaitingText(ms []*Match, links map[int64]string) string {
	if len(ms) == 0 {
		return ""
	}
	var parts []string
	for k, m := range ms {
		if k == waitingShown {
			parts = append(parts, fmt.Sprintf("and %d more", len(ms)-k))
			break
		}
		if l := links[m.ID]; l != "" {
			parts = append(parts, fmt.Sprintf("[#%d](%s)", m.ID, l))
		} else {
			parts = append(parts, fmt.Sprintf("#%d", m.ID))
		}
	}
	// Batch 53 (wording audit W53): they are matches, not reports.
	return needsAnswer(len(ms)) + ": " + strings.Join(parts, " · ")
}

// needsAnswer: "1 match needs your answer", "2 matches need your answer" (a score, or a word on a contest).
func needsAnswer(n int) string { return plural(n, "match needs", "matches need") + " your answer" }

// waitingLine: WaitingText for player id, linking the posts in guildID (else their home server's, else any).
func (b *Bot) waitingLine(ctx context.Context, guildID, id string) string {
	mine, links := b.waitingMatches(ctx, guildID, id)
	return WaitingText(mine, links)
}

// waitingMatches: the matches waiting for player id: open ones, then those the other player contests. With links to their posts in
// guildID (else their home server's, else any copy).
func (b *Bot) waitingMatches(ctx context.Context, guildID, id string) ([]*Match, map[int64]string) {
	if b.store == nil {
		return nil, nil // tests without a database
	}
	open, err := b.store.OpenMatches(ctx)
	if err != nil {
		log.Printf("waiting reports: %v", err)
		return nil, nil
	}
	var mine []*Match
	for _, m := range open {
		if WaitsFor(m, id) && !b.holdPost(ctx, m) { // it may be over in a moment
			mine = append(mine, m)
		}
	}
	contests, err := b.store.OpenContests(ctx, b.now())
	if err != nil {
		log.Printf("waiting contests: %v", err)
	}
	for _, m := range contests {
		if ContestAsks(m, id) {
			mine = append(mine, m)
		}
	}
	return mine, b.matchLinks(ctx, guildID, id, mine)
}

// matchLinks: the posts of ms for player id: in guildID, else in their home server, else any copy.
func (b *Bot) matchLinks(ctx context.Context, guildID, id string, ms []*Match) map[int64]string {
	links := map[int64]string{}
	if len(ms) == 0 {
		return links
	}
	home := b.homeOf(ctx, id)
	for _, m := range ms {
		posts, _ := b.store.Posts(ctx, m.ID)
		rank := 0 // 3 = this server, 2 = home server, 1 = any other copy
		for _, p := range posts {
			if p.Kind != "battle" || p.MessageID == "" || b.guild(p.GuildID) == nil {
				continue
			}
			r := 1
			switch p.GuildID {
			case guildID:
				r = 3
			case home:
				r = 2
			}
			if r > rank {
				rank, links[m.ID] = r, postLink(p)
			}
		}
	}
	return links
}

// waitingButton: the button for a match waiting for viewer: its who-won card, or the other player's contest with Agree and No.
// name = a display name; nil = the number only.
func waitingButton(m *Match, viewer string, name func(id string) string) discordgo.MessageComponent {
	what, id := "Report", fmt.Sprintf("%sq:%d:%s", uxPrefix, m.ID, pickCard)
	if m.Report.ContestOpen() {
		what, id = "Answer", fmt.Sprintf("%sans:%d", uxPrefix, m.ID)
	}
	lbl := fmt.Sprintf("%s #%d", what, m.ID)
	if name != nil {
		lbl = label(lbl + " vs " + truncRunes(name(OtherPlayer(m, SideOf(m, viewer))), 40))
	}
	return discordgo.Button{Label: lbl, Style: discordgo.PrimaryButton, CustomID: id}
}

// ReportButtons (batch 17a, owner): one "Report #n" button per waiting match (the first waitingShown), opening the
// who-won card of that match directly, as a new private message so the list stays (quickreport.go pickCard).
func ReportButtons(ms []*Match) []discordgo.MessageComponent { return ReportButtonsVs(ms, "", nil) }

// ReportButtonsVs (batch 53, wording audit W54): the buttons name viewer's opponent, "Report #12 vs Tyra" (name =
// a display name; nil = the number only).
func ReportButtonsVs(ms []*Match, viewer string, name func(id string) string) []discordgo.MessageComponent {
	var rows []discordgo.MessageComponent
	var row []discordgo.MessageComponent
	for k, m := range ms {
		if k == waitingShown {
			break
		}
		row = append(row, waitingButton(m, viewer, name))
		if len(row) == 3 { // batch 56: phone-width rows of three
			rows = append(rows, discordgo.ActionsRow{Components: row})
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, discordgo.ActionsRow{Components: row})
	}
	return rows
}

// cmdReports: /reports, privately, with a Report button per waiting match.
func (b *Bot) cmdReports(i *discordgo.InteractionCreate) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	mine, links := b.waitingMatches(ctx, i.GuildID, i.Member.User.ID)
	t := WaitingText(mine, links)
	if t == "" {
		t = "**Nothing needs your answer right now.**"
	}
	t += "\n" + iconPrefix("ui_info") + ShortNote // batch 17a: shortnote.go
	comps := ReportButtonsVs(mine, i.Member.User.ID, func(id string) string { return b.displayName(i.GuildID, id) })
	if comps == nil {
		comps = []discordgo.MessageComponent{}
	}
	b.editReplyComps(i, t, comps)
}
