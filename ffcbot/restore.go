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

// Restore reviews (batch 13; owner: Discord mods should handle R-codes without the admin secret). When the game
// server's restore page finds more than one fresh profile under the typed name, it keeps the attempt as a pending
// review and gives the player an R-code to post in the Discord (wwfc FFC.md "Self-service restore: mod review").
// Mods of any approved server (batch 21; CanModerate, the gate of disputes and /void) list them with /restore list and
// act with /restore resolve/dismiss/undo/check; every check is the game server's (the same code as the admin route),
// the bot only asks. Batch 21: the first mod to resolve or dismiss an R-code (or to undo its restore) claims it in
// restore_decisions before the game server is asked; a later attempt from any server is told "Already decided by
// <mod> in <server>".
//
// Everything is ephemeral: the typed friend code and the candidate profiles are mod-only data and never go into a
// public channel. Resolve and undo need a confirm button; every resolve, dismiss and undo is posted in every server's
// mod log with the R-code only (no friend code, no profile ids). No DMs, as everywhere in the bot.
//
// There is no "new review" note in the mod log: the bot reads no game-server events (it polls battles and its own
// link requests only), so that would be a new poll of its own; mods list the queue when a player posts a code.

// restoreCommand: /restore list|resolve|dismiss|undo|check (batch 16: was /restore-reviews and /restore-review).
var restoreCommand = &discordgo.ApplicationCommand{
	Name: "restore", Description: "Lost friend codes: list, give back, close, undo, check", DefaultMemberPermissions: &permModOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "list", Description: "Restore requests waiting for a mod"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "resolve", Description: "Give the old friend code to the new save (asks first)",
			Options: []*discordgo.ApplicationCommandOption{restoreRefOption, restoreProfileOption}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "dismiss", Description: "Not theirs: close a request without restoring",
			Options: []*discordgo.ApplicationCommandOption{restoreRefOption}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "undo", Description: "Take back a restore (asks first)",
			Options: []*discordgo.ApplicationCommandOption{restoreUndoRefOption}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "check", Description: "The player proves which new save is theirs", // batch 14, ownercheck.go
			Options: []*discordgo.ApplicationCommandOption{restoreRefOption, restoreProfileOption,
				{Type: discordgo.ApplicationCommandOptionUser, Name: "player", Description: "The player who asked (the steps are posted in this channel)", Required: true}}},
	},
}

var (
	restoreRefOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: "ref",
		Description: "The request (pick from the list)", Required: true, Autocomplete: true}
	restoreUndoRefOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: "ref",
		Description: "The restore to take back: pick it, or type its R number from the mod log (R-12)", Required: true, Autocomplete: true}
	restoreProfileOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionInteger, Name: "profile",
		Description: "The new save (pick from the list)", Required: true, MinValue: ptrF(1), Autocomplete: true}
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

// restoreConfirmPrefix: confirm buttons, "rrv:<resolve|undo>:<ref>:<profile>:<mod id>:<unix time>" (batch 36: the
// time the prompt was made; the button works for restoreConfirmTTL, like the other confirms).
const restoreConfirmPrefix = "rrv:"

// restoreConfirmTTL: how long a restore confirm button works (the correction previews' 15 minutes).
const restoreConfirmTTL = correctionTTL

// restoreConfirmID: the confirm button's custom id, made now.
func restoreConfirmID(action string, ref int64, pid uint32, mod string, now time.Time) string {
	return fmt.Sprintf("%s%s:%d:%d:%s:%d", restoreConfirmPrefix, action, ref, pid, mod, now.Unix())
}

// RestoreConfirmText is the reminder a mod must see before a resolve (owner's wording).
// Batch 43: plain words (was "Confirm this player really owns the friend code before resolving ...").
const RestoreConfirmText = "Only if you're sure it's theirs: ask them something only the owner would know, or check with their friends. " +
	"The old friend code moves onto this save."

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

// RestoreReasonLine: why the game server left request r to a mod, "" when it doesn't say. The reasons are those of
// database/restore_requests.go; the first ones can mean that somebody asks for another player's code.
func RestoreReasonLine(r RestoreReview) string {
	switch r.Reason {
	case "":
		return ""
	case "old_profile_recently_active":
		return iconPrefix("ui_warn") + "**Careful:** this friend code was used on our server in the last 30 days, so it may belong to someone else."
	case "other_network":
		return iconPrefix("ui_warn") + "**Careful:** the request came from another internet connection than the console's, so it may be someone else asking."
	case "profile_already_playing":
		return iconPrefix("ui_warn") + "**Careful:** this save has already played online, so the name alone doesn't show who is asking."
	case "device_limit":
		return iconPrefix("ui_warn") + "**Careful:** this console already got several friend codes back."
	case "ambiguous_profile":
		return "Why it needs you: more than one new save has this name."
	}
	return "Why it needs you: the game server wasn't sure."
}

// restoreReason: RestoreReasonLine of request ref for a confirm prompt, on its own line ("" when it can't be read).
func (b *Bot) restoreReason(ctx context.Context, ref int64) string {
	rs, err := b.api.RestoreReviews(ctx, restoreReviewsShown)
	if err != nil {
		return ""
	}
	for _, r := range rs {
		if line := RestoreReasonLine(r); r.ID == ref && line != "" {
			return "\n" + line
		}
	}
	return ""
}

// RestoreReviewsText: the pending reviews for the ephemeral /restore list reply.
func RestoreReviewsText(rs []RestoreReview) string { return RestoreReviewsTextChecks(rs, nil) }

// RestoreReviewsTextChecks: the same with each candidate's ownership checks (batch 14, ownercheck.go) under it.
func RestoreReviewsTextChecks(rs []RestoreReview, checks []OwnerCheck) string {
	if len(rs) == 0 {
		return "No restore requests are waiting."
	}
	// Batch 52 (bot audit M17): the usage lines come first and the reviews are added whole, newest first, until
	// the next one wouldn't fit; then "… and N more" (was: one cut at 1900 that silently lost the older reviews and
	// the usage lines).
	const limit = 1900
	var b strings.Builder
	fmt.Fprintf(&b, "**Restore requests** (%d, newest first)\n", len(rs))
	b.WriteString("• Give the code back: `/mod restore resolve ref:R-n profile:<save>`\n• Close without giving it: `/mod restore dismiss ref:R-n`\n" +
		"• Not sure: `/mod restore check ref:R-n profile:<save> player:@user`")
	for k, r := range rs {
		var rb strings.Builder
		fmt.Fprintf(&rb, "\n**%s** · typed name **%s** · friend code `%s` (as typed) · asked %s",
			r.Ref, escapeName(r.InGameName), strings.ReplaceAll(fmtFC(r.FriendCode), "`", ""), ts(r.CreatedAt, "R"))
		if line := RestoreReasonLine(r); line != "" {
			rb.WriteString("\n" + line)
		}
		for _, c := range r.Candidates {
			rb.WriteString("\n" + RestoreCandidateLine(c))
			for _, o := range checksFor(checks, r.Ref, c.ThrowawayProfileID) {
				rb.WriteString("\n  ↳ " + OwnerCheckLine(o))
			}
		}
		more := fmt.Sprintf("\n… and %d more (decide the newest first)", len(rs)-k)
		reserve := 0 // room for the "more" line after this review, when others follow
		if k < len(rs)-1 {
			reserve = runeLen(more)
		}
		block := rb.String()
		room := limit - reserve - runeLen(b.String())
		if k == 0 && runeLen(block) > room { // the newest review is always shown, cut if it must be
			block = truncRunes(block, room)
		}
		if runeLen(block) > room {
			b.WriteString(more)
			break
		}
		b.WriteString(block)
	}
	return b.String()
}

// runeLen: the length of s in runes (Discord counts characters). Batch 52.
func runeLen(s string) int { return len([]rune(s)) }

// RestoreCandidateLine: one candidate, everything that helps a mod decide.
func RestoreCandidateLine(c RestoreCandidate) string {
	parts := []string{fmt.Sprintf("· save `%d`", c.ThrowawayProfileID)}
	if c.ProfileCreatedAt == nil {
		parts = append(parts, "gone (already given back, or deleted)")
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
		parts = append(parts, plural(int(c.BattleSessions), "battle", "battles"))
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
		return "The game server didn't answer in time, so it may or may not have worked. Check with `/mod restore list` before you try again."
	}
	if ae.Status == 404 && ae.Code == "" {
		return "The game server can't do this yet. Nothing changed. Tell @totomam."
	}
	r := refText(ref)
	switch ae.Code {
	case "review_not_found":
		return "There is no restore request " + r + "."
	case "review_closed":
		return r + " isn't waiting any more (the code was given back, or a mod closed it)."
	case "not_a_candidate":
		return fmt.Sprintf("Save `%d` isn't one of %s's saves. `/mod restore list` shows them.", pid, r)
	case "candidate_gone":
		return fmt.Sprintf("Save `%d` is gone (already given back, or deleted). Pick another or close %s.", pid, r)
	case "candidate_has_played":
		return fmt.Sprintf("Save `%d` has played matches, so it can't get an old friend code. Pick another or close %s.", pid, r)
	case "candidate_already_restored":
		return fmt.Sprintf("Save `%d` (or its console) already got a friend code back. Pick another or close %s.", pid, r)
	case "invalid_friend_code":
		return fmt.Sprintf("The friend code typed for %s isn't a real one for save `%d`'s game. Pick another or close the request.", r, pid)
	case "invalid_profile":
		return fmt.Sprintf("Save `%d` can't get an old friend code.", pid)
	case "friend_code_in_reserved_range":
		return "That friend code is in this server's own range and can't be given back. Close " + r + "."
	case "friend_code_in_use":
		return "That friend code is in use by another save on this server. Nothing changed. Tell @totomam."
	case "friend_code_has_leftover_data":
		return "That friend code still has data on this server from an earlier save. Nothing changed. Tell @totomam."
	case "restore_conflict":
		return "That save changed at the same moment. Nothing was done; try again."
	case "review_not_resolved":
		return "No code was given back for " + r + ", so there is nothing to undo."
	case "already_undone":
		return r + " was already undone."
	case "restore_has_activity":
		return "The player has played or saved data with that friend code since. The bot doesn't undo that. Tell @totomam."
	case "restore_request_not_found":
		return "The game server can't find what was given back for " + r + ". Tell @totomam."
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
		b.replyEphemeral(i, "That isn't a request number. Use the one the player got, e.g. `R-12`.")
		return
	}
	mod := i.Member.User.ID
	switch action {
	case "resolve":
		pid := optInt(opts, "profile")
		if pid <= 0 || pid > 0xFFFFFFFF {
			b.replyEphemeral(i, "Pick the save in `profile:` (`/mod restore list` shows them).")
			return
		}
		b.defer_(i, true) // the ownership checks come from the game server
		// Batch 52 (bot audit M3): the mod check runs after the defer; batch 54: the mod check (no head mods).
		if !b.headModDeferred(i, g) {
			return
		}
		ctx, cancel := b.ctx()
		cs, offered := b.reviewChecks(ctx, []int64{ref})
		if msg := b.ownRestoreRefusal(ctx, g, i.Member, cs, ref, uint32(pid)); msg != "" {
			cancel()
			b.editReply(i, msg)
			return
		}
		why := b.restoreReason(ctx, ref)
		cancel()
		b.confirmRestoreDeferred(i, fmt.Sprintf("**Give the old friend code of %s to save `%d`?**%s\n%s%s", refText(ref), pid, why, RestoreConfirmText,
			restoreCheckSummary(cs, ref, uint32(pid), offered)),
			"Yes, give it", restoreConfirmID("resolve", ref, uint32(pid), mod, b.now()))
	case "undo":
		b.confirmRestore(i, fmt.Sprintf("**Take back the friend code given for %s?** That save gets its "+
			"temporary friend code again. The game server refuses if the player has played or saved data since (then tell @totomam).", refText(ref)),
			"Yes, take it back", restoreConfirmID("undo", ref, 0, mod, b.now()))
	case "dismiss":
		b.defer_(i, true)
		ctx, cancel := b.ctx()
		defer cancel()
		b.editReply(i, b.dismissRestore(ctx, g, mod, ref))
	case "check":
		b.restoreCheck(i, ref, opts)
	default:
		b.replyEphemeral(i, StaleButtonText)
	}
}

// dismissRestore closes request ref without restoring (/mod restore dismiss and the dashboard's "Not theirs") and
// returns the answer for the mod.
func (b *Bot) dismissRestore(ctx context.Context, g *GuildConfig, mod string, ref int64) string {
	if msg := b.claimRestore(ctx, ref, RestoreKindClose, "dismiss", mod, g.GuildID); msg != "" {
		return msg
	}
	if err := b.api.DismissRestoreReview(ctx, ref, mod); err != nil {
		b.releaseRestore(ctx, ref, RestoreKindClose, mod)
		return restoreErrorText(err, ref, 0)
	}
	log.Printf("mod %s dismissed restore review %s", mod, refText(ref))
	b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActRestore, Target: refText(ref)}, fmt.Sprintf("%s closed restore request `%s` in %s (nothing given back).", mention(mod), refText(ref), b.serverLabel(g.GuildID)))
	return fmt.Sprintf("Closed %s: nothing was given back. If the player still needs their old code, they can ask again.", refText(ref))
}

// confirmRestore answers with the prompt and its two buttons (ephemeral, like /forget-me).
func (b *Bot) confirmRestore(i *discordgo.InteractionCreate, text, label, customID string) {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions(), Content: text,
			Components: restoreConfirmRow(i, label, customID)},
	})
	if err != nil {
		log.Printf("restore review prompt: %v", err)
	}
}

// confirmRestoreDeferred is confirmRestore after a defer: the deferred (ephemeral) answer becomes the prompt.
func (b *Bot) confirmRestoreDeferred(i *discordgo.InteractionCreate, text, label, customID string) {
	b.editReplyComps(i, text, restoreConfirmRow(i, label, customID))
}

// restoreConfirmRow: the action and the way out (confirm55.go answers "Nothing changed.").
func restoreConfirmRow(i *discordgo.InteractionCreate, yes, yesID string) []discordgo.MessageComponent {
	return confirmRow(yes, discordgo.DangerButton, yesID, "Don't change it", b17Prefix+"mx:"+i.Member.User.ID)
}

// parseRestoreConfirm: "rrv:<action>:<ref>:<profile>:<mod>:<unix time>". A button from before batch 36 (no time)
// parses with a zero time: expired.
func parseRestoreConfirm(id string) (action string, ref int64, pid uint32, mod string, at time.Time, ok bool) {
	parts := strings.Split(strings.TrimPrefix(id, restoreConfirmPrefix), ":")
	if !strings.HasPrefix(id, restoreConfirmPrefix) || (len(parts) != 4 && len(parts) != 5) {
		return "", 0, 0, "", time.Time{}, false
	}
	r, err1 := strconv.ParseInt(parts[1], 10, 64)
	p, err2 := strconv.ParseUint(parts[2], 10, 32)
	if err1 != nil || err2 != nil || r <= 0 || (parts[0] != "resolve" && parts[0] != "undo") || (parts[0] == "resolve" && p == 0) {
		return "", 0, 0, "", time.Time{}, false
	}
	if len(parts) == 5 {
		unix, err := strconv.ParseInt(parts[4], 10, 64)
		if err != nil {
			return "", 0, 0, "", time.Time{}, false
		}
		at = time.Unix(unix, 0)
	}
	return parts[0], r, uint32(p), parts[3], at, true
}

// onRestoreConfirm: the confirm button. Only the mod who asked (and still a mod) can press it; the prompt is replaced
// by the outcome, so it can't be pressed twice. Batch 21: the first decision on an R-code wins (claimRestore).
func (b *Bot) onRestoreConfirm(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	action, ref, pid, mod, at, ok := parseRestoreConfirm(customID)
	if !ok {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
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
	if b.now().Sub(at) > restoreConfirmTTL { // batch 36 (red team): the confirm expires like the others
		b.replaceComponentMessage(i, "This question has expired: nothing changed. Open the request again.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	var text string
	switch action {
	case "resolve":
		if msg := b.ownRestoreRefusal(ctx, g, i.Member, nil, ref, pid); msg != "" {
			text = msg
			break
		}
		if msg := b.claimRestore(ctx, ref, RestoreKindClose, "resolve", mod, g.GuildID); msg != "" {
			text = msg
			break
		}
		res, err := b.api.ResolveRestoreReview(ctx, ref, pid, mod)
		if err != nil {
			b.releaseRestore(ctx, ref, RestoreKindClose, mod)
			text = restoreErrorText(err, ref, pid)
			break
		}
		log.Printf("mod %s resolved restore review %s onto profile %d (request %d)", mod, refText(ref), pid, res.RequestID)
		b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActRestore, Target: refText(ref)}, iconPrefix("ui_restore")+fmt.Sprintf("%s gave the old friend code of restore request `%s` back in %s (undo: `/mod restore undo ref:%s`).",
			mention(mod), refText(ref), b.serverLabel(g.GuildID), refText(ref)))
		text = fmt.Sprintf("Done: the save has the friend code %s again. The player just connects again.\nTake it back: `/mod restore undo ref:%s`.",
			fmtFC(res.FriendCode), refText(ref))
	case "undo":
		if msg := b.claimRestore(ctx, ref, RestoreKindUndo, "undo", mod, g.GuildID); msg != "" {
			text = msg
			break
		}
		if err := b.api.UndoRestoreReview(ctx, ref, mod); err != nil {
			b.releaseRestore(ctx, ref, RestoreKindUndo, mod)
			text = restoreErrorText(err, ref, 0)
			break
		}
		log.Printf("mod %s undid the restore of review %s", mod, refText(ref))
		b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActRestore, Target: refText(ref)}, iconPrefix("ui_restore")+fmt.Sprintf("%s took back the friend code given for restore request `%s` in %s.", mention(mod), refText(ref), b.serverLabel(g.GuildID)))
		text = fmt.Sprintf("Undone: %s's code was taken back, and that save has its temporary friend code again.", refText(ref))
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

// claimRestore (batch 21): the first mod to decide R-code ref (kind: close = resolve or dismiss; undo) claims it
// before the game server is asked. Returns "" when this mod has it, else the answer: who decided where. Without a
// database (tests) nothing is claimed and the game server decides alone, as before.
func (b *Bot) claimRestore(ctx context.Context, ref int64, kind, action, mod, guild string) string {
	if b.store == nil {
		return ""
	}
	d, ok, err := b.store.ClaimRestoreDecision(ctx, ref, kind, action, mod, guild)
	switch {
	case err != nil:
		log.Printf("restore decision %d: %v", ref, err)
		return "Couldn't save that. Try again."
	case ok:
		return ""
	}
	what := map[string]string{"resolve": "given back", "dismiss": "closed", "undo": "undone"}[d.Action]
	if what == "" {
		what = "decided"
	}
	return fmt.Sprintf("Already decided by %s in %s: %s was %s.", mention(d.ModID), b.serverLabel(d.GuildID), refText(ref), what)
}

// releaseRestore drops this mod's claim after the game server refused (nothing was decided).
// Batch 52 (bot audit M4): with its own fresh context; the caller's may be what ran out and made the game server
// call fail, and a release on it failed too, which left the R-code claimed for good.
func (b *Bot) releaseRestore(_ context.Context, ref int64, kind, mod string) {
	if b.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.store.ReleaseRestoreDecision(ctx, ref, kind, mod); err != nil {
		log.Printf("restore decision release %d: %v", ref, err)
	}
}

// ownRestoreRefusal: batch 36 (red team) kept plain mods from resolving their OWN restore; batch 38 (owner-approved):
// every resolve was head mods only (the command, its Confirm button and the dashboard's "Resolve onto" path). Batch
// 54 (owner: "There are no owner and head mods, just mods"): every mod resolves, but never their own restore (as a mod
// never decides their own match, PlayedIn): a check of the R-code names them as the player, or the target profile is
// linked to their account. Dismiss, undo, list and check stay open to every mod. "" = go ahead; else the answer.
// cs: the R-code's checks (nil = read them here).
func (b *Bot) ownRestoreRefusal(ctx context.Context, g *GuildConfig, member *discordgo.Member, cs []OwnerCheck, ref int64, pid uint32) string {
	if !b.isHeadMod(g, member) {
		return HeadModActionText
	}
	mod := member.User.ID
	if cs == nil {
		cs, _ = b.reviewChecks(ctx, []int64{ref})
	}
	for _, c := range cs {
		if c.Ref == refText(ref) && c.DiscordID == mod {
			return OwnRestoreText
		}
	}
	ps, err := b.api.Profiles(ctx, mod)
	if err != nil {
		log.Printf("restore resolve %s: profiles of mod %s: %v", refText(ref), mod, err)
		return "The game server didn't answer. Nothing changed."
	}
	for _, p := range ps {
		if p.ProfileID == pid {
			return OwnRestoreText
		}
	}
	return ""
}

// OwnRestoreText (batch 54): why a mod can't resolve their own restore.
const OwnRestoreText = "That's your own restore, so another mod has to decide it."
