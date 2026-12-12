package main

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Restore reviews (batch 13; owner: Discord mods should handle R-codes without the admin secret). When the game
// server's restore page finds more than one fresh profile under the typed name, it keeps the attempt as a pending
// review and gives the player an R-code to post in the Discord (wwfc FFC.md "Self-service restore: mod review").
// Main-server mods (CanModerate, the gate of disputes and /void) list them with /restore list and act with
// /restore resolve/dismiss/undo/check; every check is the game server's (the same code as the admin route), the bot only asks.
//
// Everything is ephemeral: the typed friend code and the candidate profiles are mod-only data and never go into a
// public channel. Resolve and undo need a confirm button; every resolve, dismiss and undo is posted in the main mod
// log with the R-code only (no friend code, no profile ids). No DMs, as everywhere in the bot.
//
// There is no "new review" note in the mod log: the bot reads no game-server events (it polls battles and its own
// link requests only), so that would be a new poll of its own; mods list the queue when a player posts a code.

// restoreCommand: /restore list|resolve|dismiss|undo|check (batch 16: was /restore-reviews and /restore-review).
var restoreCommand = &discordgo.ApplicationCommand{
	Name: "restore", Description: "Main-server mods: friend-code restore reviews (R-codes)", DefaultMemberPermissions: &permModOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "list", Description: "The pending reviews, newest first"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "resolve", Description: "Give the old friend code to one profile (confirm button)",
			Options: []*discordgo.ApplicationCommandOption{restoreRefOption, restoreProfileOption}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "dismiss", Description: "Close a review without restoring",
			Options: []*discordgo.ApplicationCommandOption{restoreRefOption}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "undo", Description: "Take back a resolved restore (confirm button)",
			Options: []*discordgo.ApplicationCommandOption{restoreRefOption}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "check", Description: "The player proves which profile is their console", // batch 14, ownercheck.go
			Options: []*discordgo.ApplicationCommandOption{restoreRefOption, restoreProfileOption,
				{Type: discordgo.ApplicationCommandOptionUser, Name: "player", Description: "The player who asked (the steps are posted in this channel)", Required: true}}},
	},
}

var (
	restoreRefOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: "ref",
		Description: "The player's R-code, e.g. R-12", Required: true}
	restoreProfileOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionInteger, Name: "profile",
		Description: "The candidate's profile id (from /restore list)", Required: true, MinValue: ptrF(1)}
)

// cmdRestore: /restore <sub>.
func (b *Bot) cmdRestore(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData) {
	sub, opts := subOpts(d)
	if sub == "list" {
		b.cmdRestoreReviews(i, g)
		return
	}
	b.cmdRestoreReview(i, g, sub, opts)
}

// restoreReviewsShown: how many reviews /restore list asks for (the reply is cut to one message anyway).
const restoreReviewsShown = 25

// restoreConfirmPrefix: confirm buttons, "rrv:<resolve|undo>:<ref>:<profile>:<mod id>".
const restoreConfirmPrefix = "rrv:"

// RestoreConfirmText is the reminder a mod must see before a resolve (owner's wording).
const RestoreConfirmText = "Confirm this player really owns the friend code before resolving (ask them something only the owner would know, " +
	"or check with their friends). Resolving moves the old friend code onto this profile."

// ParseRestoreRef accepts "R-12", "r-12", "R12" or "12".
func ParseRestoreRef(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if len(s) > 1 && (s[0] == 'R' || s[0] == 'r') {
		s = strings.TrimPrefix(s[1:], "-")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

func refText(ref int64) string { return "R-" + strconv.FormatInt(ref, 10) }

// RestoreReviewsText: the pending reviews for the ephemeral /restore list reply.
func RestoreReviewsText(rs []RestoreReview) string { return RestoreReviewsTextChecks(rs, nil) }

// RestoreReviewsTextChecks: the same with each candidate's ownership checks (batch 14, ownercheck.go) under it.
func RestoreReviewsTextChecks(rs []RestoreReview, checks []OwnerCheck) string {
	if len(rs) == 0 {
		return "No pending restore reviews."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**Pending restore reviews** (%d, newest first; only you can see this)\n", len(rs))
	for _, r := range rs {
		fmt.Fprintf(&b, "**%s** · typed name **%s** · friend code `%s` (as typed) · filed %s\n",
			r.Ref, escapeName(r.InGameName), strings.ReplaceAll(fmtFC(r.FriendCode), "`", ""), ts(r.CreatedAt, "R"))
		for _, c := range r.Candidates {
			b.WriteString(RestoreCandidateLine(c))
			b.WriteByte('\n')
			for _, o := range checksFor(checks, r.Ref, c.ThrowawayProfileID) {
				b.WriteString("  ↳ " + OwnerCheckLine(o) + "\n")
			}
		}
	}
	b.WriteString("Resolve: `/restore resolve ref:R-n profile:<id>` · Dismiss: `/restore dismiss ref:R-n` · Check: `/restore check ref:R-n profile:<id> player:@user`")
	return truncRunes(b.String(), 1900)
}

// RestoreCandidateLine: one candidate, everything that helps a mod decide.
func RestoreCandidateLine(c RestoreCandidate) string {
	parts := []string{fmt.Sprintf("· profile `%d`", c.ThrowawayProfileID)}
	if c.ProfileCreatedAt == nil {
		parts = append(parts, "gone (restored elsewhere or deleted)")
	} else {
		name := "(no name)"
		if c.InGameName != nil && strings.TrimSpace(*c.InGameName) != "" {
			name = escapeName(*c.InGameName)
		}
		parts = append(parts, name, "created "+ts(*c.ProfileCreatedAt, "f"))
	}
	switch {
	case c.FirstSeenDay != nil && c.LastSeenDay != nil && *c.FirstSeenDay != *c.LastSeenDay:
		parts = append(parts, "played "+*c.FirstSeenDay+" to "+*c.LastSeenDay)
	case c.LastSeenDay != nil:
		parts = append(parts, "played "+*c.LastSeenDay)
	default:
		parts = append(parts, "no playtime recorded")
	}
	if c.BattleSessions > 0 {
		parts = append(parts, fmt.Sprintf("%d battle session(s)", c.BattleSessions))
	}
	if c.HasPlayed {
		parts = append(parts, "**has played matches: can't be picked**")
	}
	return strings.Join(parts, " · ")
}

// restoreErrorText: the server's refusal, for the mod.
func restoreErrorText(err error, ref int64, pid uint32) string {
	var ae *APIError
	if !errors.As(err, &ae) {
		return "The game server didn't answer. Nothing changed; try again in a minute."
	}
	if ae.Status == 404 && ae.Code == "" {
		return "The game server doesn't offer restore reviews yet (it needs its batch 13 update). Nothing changed."
	}
	r := refText(ref)
	switch ae.Code {
	case "review_not_found":
		return "There is no restore review " + r + "."
	case "review_closed":
		return r + " isn't pending any more (already resolved or dismissed)."
	case "not_a_candidate":
		return fmt.Sprintf("Profile `%d` isn't one of %s's candidates. `/restore list` lists them.", pid, r)
	case "candidate_gone":
		return fmt.Sprintf("Profile `%d` no longer exists on its console (restored elsewhere or deleted). Pick another or dismiss %s.", pid, r)
	case "candidate_has_played":
		return fmt.Sprintf("Profile `%d` has played matches, so it can't take an old friend code. Pick another or dismiss %s.", pid, r)
	case "candidate_already_restored":
		return fmt.Sprintf("Profile `%d` (or its console) already had a friend code restored. Pick another or dismiss %s.", pid, r)
	case "invalid_friend_code":
		return fmt.Sprintf("The friend code typed for %s doesn't fit profile `%d`'s game (checksum). Pick another or dismiss it.", r, pid)
	case "invalid_profile":
		return fmt.Sprintf("Profile `%d` can't take a restored friend code.", pid)
	case "friend_code_in_reserved_range":
		return "That friend code is in this server's own range and can't be restored. Dismiss " + r + "."
	case "friend_code_in_use":
		return "That friend code is in use by another profile on this server. Nothing changed; ask an admin."
	case "friend_code_has_leftover_data":
		return "That friend code still has data on this server from an earlier profile. Nothing changed; ask an admin."
	case "restore_conflict":
		return "Something changed that profile at the same moment. Nothing changed; try again."
	case "review_not_resolved":
		return r + " wasn't resolved with a restore, so there is nothing to undo."
	case "already_undone":
		return "The restore of " + r + " was already undone."
	case "restore_has_activity":
		return "The player has played or saved data under the restored friend code since. The bot doesn't undo that; ask an admin (undo with force)."
	case "restore_request_not_found":
		return "The game server can't find the restore of " + r + ". Ask an admin."
	}
	return "The game server refused that (" + ae.Code + "). Nothing changed."
}

func (b *Bot) cmdRestoreReviews(i *discordgo.InteractionCreate, g *GuildConfig) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	rs, err := b.api.RestoreReviews(ctx, restoreReviewsShown)
	if err != nil {
		b.editReply(i, restoreErrorText(err, 0, 0))
		return
	}
	var checks []OwnerCheck
	if len(rs) > 0 {
		refs := make([]int64, len(rs))
		for k, r := range rs {
			refs[k] = r.ID
		}
		checks, _ = b.reviewChecks(ctx, refs)
	}
	b.editReply(i, RestoreReviewsTextChecks(rs, checks))
}

func (b *Bot) cmdRestoreReview(i *discordgo.InteractionCreate, g *GuildConfig, action string, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	ref, ok := ParseRestoreRef(optString(opts, "ref"))
	if !ok {
		b.replyEphemeral(i, "That isn't an R-code. Use the code the player got, e.g. `R-12`.")
		return
	}
	mod := i.Member.User.ID
	switch action {
	case "resolve":
		pid := optInt(opts, "profile")
		if pid <= 0 || pid > 0xFFFFFFFF {
			b.replyEphemeral(i, "Resolve needs `profile:` - the candidate's profile id from `/restore list`.")
			return
		}
		b.defer_(i, true) // the ownership checks come from the game server
		ctx, cancel := b.ctx()
		cs, offered := b.reviewChecks(ctx, []int64{ref})
		cancel()
		b.confirmRestoreDeferred(i, fmt.Sprintf("**Resolve %s onto profile `%d`?**\n%s%s", refText(ref), pid, RestoreConfirmText,
			restoreCheckSummary(cs, ref, uint32(pid), offered)),
			"Resolve", fmt.Sprintf("%sresolve:%d:%d:%s", restoreConfirmPrefix, ref, pid, mod))
	case "undo":
		b.confirmRestore(i, fmt.Sprintf("**Undo the restore of %s?** The friend code goes back off that profile, which gets its "+
			"throwaway code again. The game server refuses if the player has played or saved data since (then ask an admin).", refText(ref)),
			"Undo", fmt.Sprintf("%sundo:%d:0:%s", restoreConfirmPrefix, ref, mod))
	case "dismiss":
		b.defer_(i, true)
		ctx, cancel := b.ctx()
		defer cancel()
		if err := b.api.DismissRestoreReview(ctx, ref, mod); err != nil {
			b.editReply(i, restoreErrorText(err, ref, 0))
			return
		}
		log.Printf("mod %s dismissed restore review %s", mod, refText(ref))
		b.modLogMain(ctx, fmt.Sprintf("🗃️ %s dismissed restore review `%s` (nothing restored).", mention(mod), refText(ref)))
		b.editReply(i, fmt.Sprintf("Dismissed %s: nothing was restored. If the player still needs their old code, they can ask again.", refText(ref)))
	case "check":
		b.restoreCheck(i, ref, opts)
	default:
		b.replyEphemeral(i, "Pick an action: resolve, dismiss, undo or check.")
	}
}

// confirmRestore answers with the prompt and one confirm button (ephemeral, like /forget-me).
func (b *Bot) confirmRestore(i *discordgo.InteractionCreate, text, label, customID string) {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions(), Content: text,
			Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{Label: label, Style: discordgo.DangerButton, CustomID: customID},
			}}}},
	})
	if err != nil {
		log.Printf("restore review prompt: %v", err)
	}
}

// confirmRestoreDeferred is confirmRestore after a defer: the deferred (ephemeral) answer becomes the prompt.
func (b *Bot) confirmRestoreDeferred(i *discordgo.InteractionCreate, text, label, customID string) {
	b.editReplyComps(i, text, []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: label, Style: discordgo.DangerButton, CustomID: customID},
	}}})
}

// parseRestoreConfirm: "rrv:<action>:<ref>:<profile>:<mod>".
func parseRestoreConfirm(id string) (action string, ref int64, pid uint32, mod string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(id, restoreConfirmPrefix), ":")
	if !strings.HasPrefix(id, restoreConfirmPrefix) || len(parts) != 4 {
		return "", 0, 0, "", false
	}
	r, err1 := strconv.ParseInt(parts[1], 10, 64)
	p, err2 := strconv.ParseUint(parts[2], 10, 32)
	if err1 != nil || err2 != nil || r <= 0 || (parts[0] != "resolve" && parts[0] != "undo") || (parts[0] == "resolve" && p == 0) {
		return "", 0, 0, "", false
	}
	return parts[0], r, uint32(p), parts[3], true
}

// onRestoreConfirm: the confirm button. Only the mod who asked (and still a main-server mod) can press it; the
// prompt is replaced by the outcome, so it can't be pressed twice.
func (b *Bot) onRestoreConfirm(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	action, ref, pid, mod, ok := parseRestoreConfirm(customID)
	if !ok {
		return
	}
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	if mod != i.Member.User.ID {
		b.replyEphemeral(i, "That button isn't yours.")
		return
	}
	b.ackUpdate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	var text string
	switch action {
	case "resolve":
		res, err := b.api.ResolveRestoreReview(ctx, ref, pid, mod)
		if err != nil {
			text = restoreErrorText(err, ref, pid)
			break
		}
		log.Printf("mod %s resolved restore review %s onto profile %d (request %d)", mod, refText(ref), pid, res.RequestID)
		b.modLogMain(ctx, fmt.Sprintf("♻️ %s resolved restore review `%s`: the old friend code was restored (undo: `/restore undo ref:%s`).",
			mention(mod), refText(ref), refText(ref)))
		text = fmt.Sprintf("Resolved %s: profile `%d` now has the friend code %s. The player just connects again. Undo: `/restore undo ref:%s`.",
			refText(ref), pid, fmtFC(res.FriendCode), refText(ref))
	case "undo":
		if err := b.api.UndoRestoreReview(ctx, ref, mod); err != nil {
			text = restoreErrorText(err, ref, 0)
			break
		}
		log.Printf("mod %s undid the restore of review %s", mod, refText(ref))
		b.modLogMain(ctx, fmt.Sprintf("↩️ %s undid the restore of review `%s`.", mention(mod), refText(ref)))
		text = fmt.Sprintf("Undone: the restore of %s is reversed; that profile has its throwaway friend code again.", refText(ref))
	}
	b.replaceComponentMessage(i, text)
}

// replaceComponentMessage edits the message a button is on (after ackUpdate): new text, no buttons.
func (b *Bot) replaceComponentMessage(i *discordgo.InteractionCreate, text string) {
	comps := []discordgo.MessageComponent{}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, Components: &comps, AllowedMentions: noMentions()}); err != nil {
		log.Printf("restore review edit: %v", err)
	}
}
