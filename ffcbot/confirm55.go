package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Batch 55 (owner-approved audit items U5, U14, U16, U26, WR-W82): a short private "Are you sure?" with two clear
// buttons before anything that can't be undone, and a button for the obvious next step after a mod action.
//
// Every confirm is a private prompt; its buttons carry the id of the member who asked (re-checked on the press, like
// the correction preview) and the action runs its checks again under b.mu, so a prompt that went stale is refused
// ("Someone changed that just now…"), never applied twice. The keep button never says "Cancel".
//
//	x17:mq:<match>:<a|b|void>:<mod>   a score disagreement decided (mod queue post, or the dashboard's private copy)
//	x17:mx:<mod>                      … not decided
//	x17:ts:<tournament>:<state>:<mod> the tournament card's Start… (or Open check-in…)
//	x17:tc:<tournament>:<mod>         its Cancel tournament…
//	x17:tf:<tournament>:<player>:<mod> its Remove a player…
//	x17:tk:<mod>                      any of the three: not now (older prompts; now x59:kt:<tournament>:<mod>, tourn59.go)
//	x17:lv:<tournament>:<player>      /tournament leave once sign-ups are closed (check-in or running)
//	x17:ls:<player>                   … stay
//	x17:ul:<player>:<profile|0>:<mod> /mod unlink-player (0 = all their games)
//	x17:uk:<mod>                      … don't unlink
//	x17:cp:<a>:<b>:<mod>              "Cancel their recent matches" after /mod rating same-person (opens the cancel-pair preview)

// ChangedMeanwhileText: a confirm whose subject changed after the prompt was shown.
const ChangedMeanwhileText = "Someone changed that just now, so nothing happened. Open it again."

// NotYourButtonText: a confirm pressed by someone else than who asked.
const NotYourButtonText = "That button isn't yours."

// confirmRow: the two buttons of a confirm prompt: the action and the way out (grey).
func confirmRow(yes string, style discordgo.ButtonStyle, yesID, keep, keepID string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: label(yes), Style: style, CustomID: yesID},
		discordgo.Button{Label: label(keep), Style: discordgo.SecondaryButton, CustomID: keepID},
	}}}
}

// linkRow: one link button (U16: "Open match post", "Open sign-up post").
func linkRow(text, url string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{linkButton(text, url)}}}
}

func linkButton(text, url string) discordgo.MessageComponent {
	return discordgo.Button{Label: label(text), Style: discordgo.LinkButton, URL: url}
}

// isConfirm55: a batch 55 component (after the x17: prefix).
func isConfirm55(rest string) bool {
	for _, p := range []string{"mq:", "mx:", "ts:", "tc:", "tf:", "tk:", "lv:", "ls:", "ul:", "uk:", "cp:"} {
		if strings.HasPrefix(rest, p) {
			return true
		}
	}
	return false
}

// onConfirm55: the batch 55 prompts' buttons (rest = the custom id after "x17:").
func (b *Bot) onConfirm55(i *discordgo.InteractionCreate, g *GuildConfig, rest string) {
	parts := strings.Split(rest, ":")
	user := i.Member.User.ID
	last := parts[len(parts)-1]
	num := func(k int) int64 {
		if k >= len(parts) {
			return -1
		}
		n, err := strconv.ParseInt(parts[k], 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	// Players' own prompts first (no mod check).
	switch parts[0] {
	case "lv", "ls":
		if (parts[0] == "lv" && (len(parts) != 3 || num(1) <= 0)) || (parts[0] == "ls" && len(parts) != 2) {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		if last != user {
			b.replyEphemeral(i, NotYourButtonText)
			return
		}
		if parts[0] == "ls" {
			b.updateComponentMessage(i, "You're still in.", nil)
			return
		}
		b.updateComponentMessage(i, "Leaving…", nil)
		b.leaveDo(i, g, num(1))
		return
	}
	gate, refusal := CanModerate(g, i.Member), onlyModsText(g)
	switch parts[0] {
	case "ts", "tc", "tf", "tk":
		gate, refusal = CanRunTournament(g, i.Member), onlyModsText(g)
	}
	if !gate {
		b.replyEphemeral(i, refusal)
		return
	}
	want := map[string]int{"mq": 4, "mx": 2, "ts": 4, "tc": 3, "tf": 4, "tk": 2, "ul": 4, "uk": 2, "cp": 4}[parts[0]]
	if parts[0] == "tf" && len(parts) == 5 { // with what else changes (planHash)
		want = 5
	}
	if len(parts) != want || last == "" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if last != user {
		b.replyEphemeral(i, NotYourButtonText)
		return
	}
	switch parts[0] {
	case "mx", "tk", "uk":
		b.updateComponentMessage(i, "Nothing changed.", nil)
	case "mq":
		pick := parts[2]
		if num(1) <= 0 || (pick != ClaimA && pick != ClaimB && pick != StateVoid) {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.updateComponentMessage(i, "Saving…", nil) // the buttons go at once (a second press can't decide twice)
		b.settleConfirmed(i, g, num(1), pick)
	case "ts":
		if num(1) <= 0 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.updateComponentMessage(i, "Starting…", nil)
		b.tStartDo(i, g, num(1), parts[2])
	case "tc":
		if num(1) <= 0 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.updateComponentMessage(i, "Cancelling…", nil)
		b.tCancelDo(i, g, num(1))
	case "tf":
		if num(1) <= 0 || parts[2] == "" {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.updateComponentMessage(i, "Removing…", nil)
		hash := "0"
		if len(parts) == 5 {
			hash = parts[3]
		}
		b.tForfeitDo(i, g, num(1), parts[2], hash)
	case "ul":
		if parts[1] == "" || num(2) < 0 || num(2) > 0xFFFFFFFF {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.updateComponentMessage(i, "Unlinking…", nil)
		b.unlinkPlayerDo(i, g, parts[1], uint32(num(2)))
	case "cp":
		if parts[1] == "" || parts[2] == "" || parts[1] == parts[2] {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.ackUpdate(i)
		b.cmdVoidPair(i, g, parts[1], parts[2])
	}
}

// ---------------------------------------------------------------- score disagreements (U5)

// SettlePromptHead: the first line of the prompt for deciding disputed match m with pick.
func SettlePromptHead(m *Match, pick string) string {
	switch {
	case pick == StateVoid:
		return takeOutHead(m)
	case m.Report.DisputedBy != "" && pick == ClaimB:
		return fmt.Sprintf("**Is %s right: %s?** It becomes final.", mention(m.Report.DisputedBy), contestText(m, m.Report.ClaimB))
	case m.Report.DisputedBy != "":
		return fmt.Sprintf("**Is the %s score right: %s?** It becomes final.", autoScoreBy(m), claimText(m, m.Report.ClaimA))
	}
	who, claim := m.A, m.Report.ClaimA
	if pick == ClaimB {
		who, claim = m.B, m.Report.ClaimB
	}
	return fmt.Sprintf("**Is %s's score right: %s?** It becomes final.", mention(who), claimText(m, claim))
}

// SettleButtons: the prompt's buttons for mod.
func SettleButtons(id int64, pick, mod string) []discordgo.MessageComponent {
	yes := fmt.Sprintf("%smq:%d:%s:%s", b17Prefix, id, pick, mod)
	if pick == StateVoid {
		return confirmRow(takeOutYes, discordgo.DangerButton, yes, "Don't change it", b17Prefix+"mx:"+mod)
	}
	return confirmRow("Yes, it's right", discordgo.PrimaryButton, yes, "Don't change it", b17Prefix+"mx:"+mod)
}

// promptSettle: a choice on a mod-queue post ("mod:<match>:<pick>") or on the dashboard's private copy
// ("x17:ds:…") shows the effect first, privately (on the dashboard copy: in place), with Yes and a keep button.
func (b *Bot) promptSettle(i *discordgo.InteractionCreate, g *GuildConfig, id int64, pick string) {
	if fromEphemeral(i) {
		b.ackUpdate(i)
	} else {
		b.defer_(i, true)
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.editReplyComps(i, matchReadText(err), []discordgo.MessageComponent{})
		return
	}
	mod := i.Member.User.ID
	if PlayedIn(mod, m.A, m.B) {
		b.editReplyComps(i, OwnMatchText, []discordgo.MessageComponent{})
		return
	}
	if m.Report.State != StateDisputed {
		b.editReplyComps(i, AlreadyDecidedText(m, b.serverLabel(m.DecidedIn)), []discordgo.MessageComponent{})
		return
	}
	cp := *m
	if !cp.Report.ModResolve(pick, mod, b.now()) {
		b.editReplyComps(i, AlreadyDecidedText(m, b.serverLabel(m.DecidedIn)), []discordgo.MessageComponent{})
		return
	}
	var changes []RatingChange
	if finals, err := b.store.FinalMatches(ctx); err == nil {
		if rules, err := b.ratingRules(ctx); err == nil {
			changes = CorrectionEffectRules(finals, &cp, rules)
		}
	}
	b.editReplyComps(i, CorrectionPreviewText(SettlePromptHead(m, pick), changes, m.TID != 0, m.A, m.B), SettleButtons(id, pick, mod))
}

// settleConfirmed: Yes on the prompt: the decision (settleDispute), then the outcome in place of the prompt with an
// "Open match post" link (U16).
func (b *Bot) settleConfirmed(i *discordgo.InteractionCreate, g *GuildConfig, id int64, pick string) {
	m, undo, msg := b.settleDispute(g, i.Member.User.ID, id, pick)
	if msg != "" {
		b.editComponentMessage(i, msg, nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	b.editComponentMessage(i, ModQueueText(m), withModUndo(b.matchPostRow(ctx, m.ID, g.GuildID), undo))
}

// settleDispute decides disputed match id with pick for mod, acting in g (batch 21: the first decision wins in the
// database); undo: the action for the Undo button; msg != "" is the refusal.
func (b *Bot) settleDispute(g *GuildConfig, mod string, id int64, pick string) (m *Match, undo int64, msg string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return nil, 0, matchReadText(err)
	}
	if PlayedIn(mod, m.A, m.B) {
		return nil, 0, OwnMatchText
	}
	prev := m.Report.State
	before := snapOf(m) // batch 57 (M29): what Undo puts back
	if !m.Report.ModResolve(pick, mod, b.now()) {
		return nil, 0, AlreadyDecidedText(m, b.serverLabel(m.DecidedIn))
	}
	m.DecidedIn = g.GuildID
	won, err := b.store.SaveReportIf(ctx, m, StateDisputed)
	if err != nil {
		return nil, 0, "Couldn't save that. Try again."
	}
	if !won {
		if cur, err := b.store.Match(ctx, id); err == nil {
			return nil, 0, AlreadyDecidedText(cur, b.serverLabel(cur.DecidedIn))
		}
		return nil, 0, ChangedMeanwhileText
	}
	log.Printf("mod %s settled match %d in %s: %s", mod, id, g.GuildID, pick)
	after := snapOf(m)
	b.afterChange(ctx, m, prev)
	what := "it doesn't count"
	if pick != StateVoid {
		what = "kept " + claimText(m, m.Report.Outcome)
	}
	undo = b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActDecide, Target: strconv.FormatInt(id, 10), A: m.A, B: m.B,
		Before: before, After: after}, // batch 57 (M29, M25)
		fmt.Sprintf("%s decided the score disagreement of match `#%d` (%s vs %s) in %s: %s.", mention(mod), id,
			mention(m.A), mention(m.B), b.serverLabel(g.GuildID), what))
	return m, undo, ""
}

// matchPostRow: an "Open match post" link to match id's battle post in guildID (else any copy); none without a post.
func (b *Bot) matchPostRow(ctx context.Context, id int64, guildID string) []discordgo.MessageComponent {
	if b.store == nil {
		return nil
	}
	ps, err := b.store.Posts(ctx, id)
	if err != nil {
		return nil
	}
	var pick *Post
	for k := range ps {
		if ps[k].Kind != "battle" || ps[k].MessageID == "" {
			continue
		}
		if pick == nil || (ps[k].GuildID == guildID && pick.GuildID != guildID) {
			pick = &ps[k]
		}
	}
	if pick == nil {
		return nil
	}
	return linkRow("Open match post", postLink(*pick))
}

// ---------------------------------------------------------------- tournaments (U5, U14)

// StartPrompt: the start prompt for t with players ps, and its Yes label ("" = no prompt: text is
// the refusal).
func StartPrompt(t *Tournament, ps []TPlayer) (text, yes string) {
	name := escapeName(t.Name)
	switch {
	case t.State == TStateCheckIn:
		in := len(CheckedIn(ps))
		if in < 2 {
			return "Fewer than 2 players have checked in.", ""
		}
		return fmt.Sprintf("**Start %s now with %d checked-in players?** Players who didn't check in are left out.", name, in), "Start"
	case t.CheckInMinutes > 0:
		return fmt.Sprintf("**Open check-in for %s?** %d players signed up. Check-in runs %d minutes, then it starts.", name, len(ps),
			t.CheckInMinutes), "Open check-in"
	}
	return fmt.Sprintf("**Start %s with %d players?** Sign-ups close and the bracket is posted.", name, len(ps)), "Start"
}

// CancelPromptText: the cancel prompt for t with n players.
func CancelPromptText(t *Tournament, n int) string {
	where := plural(n, "player", "players") + " signed up"
	if t.State == TStateRunning {
		where = fmt.Sprintf("%s, round %d", plural(n, "player", "players"), t.Round)
	}
	return fmt.Sprintf("**Cancel %s?** %s. You can undo it.", escapeName(t.Name), where)
}

// LeavePromptText: the /tournament leave prompt once sign-ups are closed.
func LeavePromptText(t *Tournament) string {
	if t.State == TStateRunning {
		return "**Leave " + escapeName(t.Name) + "?** You lose your remaining sets."
	}
	return "**Leave " + escapeName(t.Name) + "?** Sign-ups are closed, so you can't join again."
}
