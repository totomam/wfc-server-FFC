package main

import (
	"fmt"
	"hash/fnv"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Correction preview (batch 17c, owner-approved): /match set-score and /match void first replay the ratings with the
// change on a copy and show the effect privately ("This changes 6 players' ratings: @A 1032→1018 …") with Confirm and
// Cancel buttons that only the acting mod can press. Nothing is saved before Confirm; Confirm runs the same checks
// again (applySetScore), so a match that changed in between is refused or set as asked, never twice.
//
// Batch 198 (owner: yes): a mod has one choice for "no result", **It doesn't count**, in the words players have in Contest: the
// score is set to ClaimDNF. It works at any age, can be set to a score again later, and Undo takes it back for 24 hours. The
// ratings replay, XP, badges and tournament sets read only scores, so it is out of all of them. Before, "Didn't finish" did this
// and "Cancel the match" put the match in StateVoid, for 7 days and for good.

const (
	CorrSetScore = "s"
	CorrVoid     = "v" // a prompt from before batch 198: the same as ClaimDNF
	CorrVoidPair = "p" // batch 48: /mod rating void-pair (claim = "a-b")
)

// correctionTTL: how long a preview can be confirmed (Discord's interaction token lasts 15 minutes too).
const correctionTTL = 15 * time.Minute

// RatingChange: one player's shown rating before and after a correction.
type RatingChange struct {
	ID            string
	Before, After int
}

// CorrectionEffect replays the ratings without and with `changed` (a modified copy of one session; it counts when
// it has a Result) and returns the players whose shown rating moves, biggest change first (ties by id).
func CorrectionEffect(finals []*Match, changed *Match, dayOf DayFunc) []RatingChange {
	return CorrectionEffectRules(finals, changed, DefaultRatingRules(dayOf))
}

// CorrectionEffectRules is CorrectionEffect with the configured rating rules (batch 42).
func CorrectionEffectRules(finals []*Match, changed *Match, rules RatingRules) []RatingChange {
	var with []*Match
	for _, m := range finals {
		if m.ID != changed.ID {
			with = append(with, m)
		}
	}
	if claim, ok := changed.Result(); ok {
		cp := *changed
		cp.Report.Outcome = claim // as FinalMatches gives a contested one
		with = append(with, &cp)
	}
	before, _ := ReplayRules(ratedInputs(finals), rules)
	after, _ := ReplayRules(ratedInputs(with), rules)
	shown := func(ps map[string]*PlayerRating, id string) int {
		if p := ps[id]; p != nil {
			return Shown(p.Rating)
		}
		return Shown(StartRating)
	}
	ids := map[string]bool{}
	for id := range before {
		ids[id] = true
	}
	for id := range after {
		ids[id] = true
	}
	var out []RatingChange
	for id := range ids {
		if c := (RatingChange{ID: id, Before: shown(before, id), After: shown(after, id)}); c.Before != c.After {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		di, dj := abs(out[i].After-out[i].Before), abs(out[j].After-out[j].Before)
		if di != dj {
			return di > dj
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// correctionShown: how many players the preview names (the rest are counted).
const correctionShown = 2

// CorrectionPreviewText: the private preview for the mod. players: the match's two, named first (none of them changes: the
// biggest changes).
func CorrectionPreviewText(head string, changes []RatingChange, tournament bool, players ...string) string {
	named := slices.DeleteFunc(slices.Clone(changes), func(c RatingChange) bool { return !slices.Contains(players, c.ID) })
	if len(named) == 0 {
		named = changes[:min(correctionShown, len(changes))]
	}
	var b strings.Builder
	b.WriteString(head + "\n")
	switch len(changes) {
	case 0:
		b.WriteString("No player's rating changes.")
	default:
		parts := make([]string, 0, correctionShown)
		for _, c := range named {
			parts = append(parts, fmt.Sprintf("%s %d→%d", mention(c.ID), c.Before, c.After))
		}
		fmt.Fprintf(&b, "This changes %s: %s", plural(len(changes), "player's rating", "players' ratings"), strings.Join(parts, ", "))
		if n := len(changes) - len(named); n > 0 {
			b.WriteString(" and " + plural(n, "other", "others"))
		}
		b.WriteString(".")
	}
	if tournament {
		b.WriteString("\nIt's a tournament match: its set result is updated too, and later sets follow.")
	}
	b.WriteString("\nNothing changes until you select **Yes**.") // batch 53: the button says "Yes, …" since batch 50
	return truncRunes(b.String(), 1900)
}

// CorrectionButtons: Confirm / Cancel ("x17:cf:<kind>:<mod>:<unix>:<id>:<claim>[~<resultMark>]", "x17:cx:<mod>"). claim can carry the
// mark of the result that the preview shows, so an old "Yes" doesn't replace a newer decision (changedSince).
func CorrectionButtons(kind, mod string, id int64, claim string, now time.Time) []discordgo.MessageComponent {
	// Batch 50 (wording audit P1): no "Cancel" button next to cancelling a match; the labels say what happens.
	style, label, keep := discordgo.PrimaryButton, "Yes, change it", "Don't change it"
	if shown, _, _ := strings.Cut(claim, "~"); shown == ClaimDNF {
		style, label = discordgo.DangerButton, takeOutYes
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: label, Style: style, CustomID: fmt.Sprintf("%scf:%s:%s:%d:%d:%s", b17Prefix, kind, mod, now.Unix(), id, claim)},
		discordgo.Button{Label: keep, Style: discordgo.SecondaryButton, CustomID: b17Prefix + "cx:" + mod},
	}}}
}

// takeOutYes and takeOutHead: the question before a match is taken out.
const takeOutYes = "Yes, it doesn't count"

func takeOutHead(m *Match) string {
	return fmt.Sprintf("**Match `#%d` (%s vs %s) doesn't count?** Nobody wins it and ratings are recalculated.", m.ID, mention(m.A), mention(m.B))
}

// AlreadyOutText: a match that doesn't count can't be taken out.
const AlreadyOutText = "That match doesn't count already."

// canTakeOut: "It doesn't count" would change something.
func canTakeOut(m *Match, now time.Time) bool {
	return canSetNow(m, now) && m.Report.State != StateExpired && !(m.Report.State == StateFinal && m.Report.Outcome == ClaimDNF)
}

// parseCorrection: the Confirm button's fields.
func parseCorrection(customID string) (kind, mod string, at time.Time, id int64, claim string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(customID, b17Prefix+"cf:"), ":")
	if !strings.HasPrefix(customID, b17Prefix+"cf:") || len(parts) != 5 || (parts[0] != CorrSetScore && parts[0] != CorrVoid && parts[0] != CorrVoidPair) {
		return "", "", time.Time{}, 0, "", false
	}
	unix, err1 := strconv.ParseInt(parts[2], 10, 64)
	id, err2 := strconv.ParseInt(parts[3], 10, 64)
	if err1 != nil || err2 != nil || parts[1] == "" {
		return "", "", time.Time{}, 0, "", false
	}
	return parts[0], parts[1], time.Unix(unix, 0), id, parts[4], true
}

// previewCorrection answers the deferred /match set-score or cancel with the preview (or the refusal). Batch 21: a
// match that is already final needs a head mod (isHeadMod); a live dispute doesn't.
func (b *Bot) previewCorrection(i *discordgo.InteractionCreate, g *GuildConfig, kind string, id int64, claim string) {
	b.previewCorrectionTier(i, g, kind, id, claim, "")
}

// FixTier: the tier a mod's fix-score gives match m (batch 44). opt is the command's tier option: tierNone = no
// tier, a format tier = that one, "" (left out) = keep the match's tier: its result's, else the tier both reports
// name, else none.
func FixTier(m *Match, opt string) string {
	if t, ok := parseTierCode(opt); ok && opt != "" {
		return t
	}
	if _, ok := ParseClaim(m.Report.Outcome); ok {
		return ClaimTier(m.Report.Outcome)
	}
	if t, known := m.TeamTier(); known { // batch 177
		return t
	}
	if ta := ClaimTier(m.Report.ClaimA); ta != "" && ta == ClaimTier(m.Report.ClaimB) {
		return ta
	}
	return ""
}

// previewCorrectionTier is previewCorrection with fix-score's tier option (FixTier).
func (b *Bot) previewCorrectionTier(i *discordgo.InteractionCreate, g *GuildConfig, kind string, id int64, claim, tierOpt string) {
	mod := i.Member.User.ID
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.editReply(i, "No match with that number.")
		return
	}
	if PlayedIn(mod, m.A, m.B) {
		b.editReply(i, OwnMatchText)
		return
	}
	if m.Report.State == StateFinal && !b.isHeadMod(g, i.Member) {
		b.editReply(i, HeadModOnlyText)
		return
	}
	if b.otherServersSet(ctx, m, g.GuildID) && !b.isHeadMod(g, i.Member) {
		b.editReply(i, onlyModsText(g))
		return
	}
	if kind == CorrSetScore {
		claim = ClaimWithTier(claim, FixTier(m, tierOpt)) // batch 44 (didn't finish stays as it is)
	}
	cp := *m
	var head string
	if claim == ClaimDNF && !canTakeOut(m, b.now()) {
		b.editReplyComps(i, AlreadyOutText, nil)
		return
	}
	if !cp.Report.SetScore(claim, mod, b.now()) {
		b.editReplyComps(i, SetScoreRefusedText, nil)
		return
	}
	if claim == ClaimDNF {
		head = takeOutHead(m)
	} else {
		head = fmt.Sprintf("**Set match `#%d` (%s vs %s) to %s?**", m.ID, mention(m.A), mention(m.B), claimText(m, claim))
	}
	finals, err := b.store.FinalMatches(ctx)
	if err != nil {
		b.editReply(i, "Couldn't read the matches. Try again.")
		return
	}
	rules, err := b.ratingRules(ctx)
	if err != nil {
		b.editReply(i, "Couldn't read the matches. Try again.")
		return
	}
	text := CorrectionPreviewText(head, CorrectionEffectRules(finals, &cp, rules), m.TID != 0, m.A, m.B)
	b.editReplyComps(i, text, CorrectionButtons(kind, mod, id, claim+"~"+resultMark(m), b.now()))
}

// onCorrectionButton: Confirm (cf) or Cancel (cx) of a preview. Only the mod who asked (still a mod; a head mod
// when the match is final by then).
func (b *Bot) onCorrectionButton(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	if strings.HasPrefix(customID, b17Prefix+"cx:") {
		if strings.TrimPrefix(customID, b17Prefix+"cx:") != i.Member.User.ID {
			b.replyEphemeral(i, "That button isn't yours.")
			return
		}
		b.ackUpdate(i)
		b.replaceComponentMessage(i, "Nothing changed.") // batch 50: "Cancelled" read as the match being cancelled
		return
	}
	kind, mod, at, id, claim, ok := parseCorrection(customID)
	if !ok {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	if mod != i.Member.User.ID {
		b.replyEphemeral(i, "That button isn't yours.")
		return
	}
	b.ackUpdate(i)
	if b.now().Sub(at) > correctionTTL {
		b.replaceComponentMessage(i, "This preview has expired: nothing changed. Start again.")
		return
	}
	var text string
	var undo int64
	head := b.isHeadMod(g, i.Member)
	switch kind {
	case CorrVoidPair: // batch 48
		pa, pb, ok := parseVoidPairClaim(claim)
		if !ok {
			text = StaleButtonText // Batch 52 (bot audit M14): the Confirm buttons stayed after the ack
			break
		}
		text, undo = b.applyVoidPair(mod, g.GuildID, head, pa, pb)
	default:
		claim, seen, _ := strings.Cut(claim, "~")
		if kind == CorrVoid {
			claim = ClaimDNF
		}
		if text = b.changedSince(id, mod, at, seen); text == "" {
			text, undo = b.applySetScore(mod, g.GuildID, head, id, claim)
		}
	}
	b.editComponentMessage(i, text, withModUndo(nil, undo))
}

// resultMark: a short mark of the result of m and who decided it. A player's answer alone doesn't change it.
func resultMark(m *Match) string {
	claim, _ := m.Result()
	h := fnv.New32a()
	fmt.Fprintf(h, "%s|%s", claim, deciderOf(m))
	return strconv.FormatUint(uint64(h.Sum32()), 36)
}

// CorrectionOutdatedText: a "Yes" on a preview of a result that has changed since, but not by a mod.
const CorrectionOutdatedText = "The match has another result than when you opened this. Nothing was saved. Look at it again."

// changedSince: the refusal when match id has another result, or another mod decided it, since mod's preview ("" = no). Without it an
// old "Yes" would replace that decision unseen. seen: the preview's resultMark; "" on a button from before there was one, which only
// has its time.
func (b *Bot) changedSince(id int64, mod string, preview time.Time, seen string) string {
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return matchReadText(err)
	}
	by := deciderOf(m)
	switch {
	case seen == resultMark(m):
		return ""
	case seen == "" && (by == "" || by == mod || m.Report.FinalAt.Before(preview.Add(time.Second))): // the button's time has no fractions
		return ""
	case by == "" || by == mod:
		return CorrectionOutdatedText
	}
	return AlreadyDecidedText(m, b.serverLabel(m.DecidedIn))
}
