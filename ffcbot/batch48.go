package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Batch 48 (owner @totomam, "All sound good" / "do all outstanding work now"; ideas review 2026-12-16):
//
//   - "Same person" list (ideas 6.1): /mod rating same-person a b marks two accounts as one player. Their matches
//     never count for rating again (CapSamePerson; sessions already shown as rated keep that, as every rule does:
//     use void-pair for those) and they never count as each other's opponent for "established". Overrides the
//     allow-list. /mod rating not-same-person takes it back. Logged in the mod log. The weekly integrity summary
//     leaves these pairs out (already handled).
//   - Void a pair (ideas 6.2): /mod rating void-pair a b (head mods) voids every match of the pair that can still be
//     voided (open, or final within VoidWindow) after a preview with Confirm, in one mod-log line.
//   - Gains-only scaling (ideas 1.3): vs a player who isn't established yet, only the established player's GAINS are
//     scaled down; a loss counts whole, so losing on purpose to a new account no longer feeds it cheaply. From the
//     first replay after the deploy (meta rules48_gains_from), so no change players already saw is rewritten.
//   - Badges (ideas 1.4, achievements.go): skill badges only from rated matches; no badge from a same console /
//     network match that mods haven't allowed, or from a "same person" pair.

// CapSamePerson: mods marked the two accounts as the same player (batch 48).
const CapSamePerson = "same_person"

const schema48 = `
CREATE TABLE IF NOT EXISTS rating_same_person (
	a text NOT NULL, b text NOT NULL,
	added_by text NOT NULL DEFAULT '', added_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (a, b), CHECK (a < b)
);
`

// rules48GainsFromKey: meta key of RatingRules.GainsOnlyFrom (set at the first replay after the deploy).
const rules48GainsFromKey = "rules48_gains_from"

// MarkSamePerson adds a and b to the list; added=false when they were on it already.
func (s *Store) MarkSamePerson(ctx context.Context, a, b, by string, at time.Time) (bool, error) {
	a, b = orderedPair(a, b)
	tag, err := s.pool.Exec(ctx, `INSERT INTO rating_same_person (a, b, added_by, added_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (a, b) DO NOTHING`, a, b, by, at)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// UnmarkSamePerson takes a and b off the list; removed=false when they weren't on it.
func (s *Store) UnmarkSamePerson(ctx context.Context, a, b string) (bool, error) {
	a, b = orderedPair(a, b)
	tag, err := s.pool.Exec(ctx, `DELETE FROM rating_same_person WHERE a = $1 AND b = $2`, a, b)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SamePersonPairs: the list as pairKey keys.
func (s *Store) SamePersonPairs(ctx context.Context) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT a, b FROM rating_same_person`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out[pairKey(a, b)] = true
	}
	return out, rows.Err()
}

func init() {
	// The list follows a transfer; forget_me keeps it (batch 100, owner).
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if !forget {
			if _, err := tx.Exec(ctx, `INSERT INTO rating_same_person (a, b, added_by, added_at)
				SELECT LEAST(CASE WHEN a = $1 THEN $2 ELSE a END, CASE WHEN b = $1 THEN $2 ELSE b END),
					GREATEST(CASE WHEN a = $1 THEN $2 ELSE a END, CASE WHEN b = $1 THEN $2 ELSE b END), added_by, added_at
				FROM rating_same_person WHERE (a = $1 OR b = $1) AND a <> $2 AND b <> $2
				ON CONFLICT (a, b) DO NOTHING`, from, to); err != nil {
				return err
			}
		} else {
			return nil // batch 100 (owner): a mod's mark stays with the Discord id, or it could be shed with forget_me
		}
		_, err := tx.Exec(ctx, `DELETE FROM rating_same_person WHERE a = $1 OR b = $1`, from)
		return err
	})
}

func (r RatingRules) samePerson(a, b string) bool { return r.SamePerson != nil && r.SamePerson(a, b) }

// gainsOnly: the 25% scaling applies to gains only for a session that started at or after GainsOnlyFrom.
func (r RatingRules) gainsOnly(at time.Time) bool {
	return r.GainsOnlyFrom.IsZero() || !at.Before(r.GainsOnlyFrom)
}

// metaTime: a time stored in meta key, set to now on first use.
func (b *Bot) metaTime(ctx context.Context, key string) (time.Time, error) {
	v, err := b.store.Meta(ctx, key)
	if err != nil {
		return time.Time{}, err
	}
	t, perr := time.Parse(time.RFC3339Nano, v)
	if v == "" || perr != nil {
		t = b.now().UTC()
		if err := b.store.SetMeta(ctx, key, t.Format(time.RFC3339Nano)); err != nil {
			return time.Time{}, err
		}
	}
	return t, nil
}

// SamePersonNote: the battle post's first line for a pair on the "same person" list.
func SamePersonNote() string {
	return iconPrefix("ui_warn") + "**Won't be rated** for you two. A mod can tell you why."
}

// ---------------------------------------------------------------- mod commands

const (
	ratingSameSub    = "same-person"
	ratingNotSameSub = "not-same-person"
	ratingVoidSub    = "cancel-pair" // batch 53 (wording audit M41): was void-pair
)

// SamePersonReply: the mod's reply. mark: same-person; changed: the list changed.
func SamePersonReply(a, b string, mark, changed bool) string {
	switch {
	case mark && changed:
		// Batch 55 (U16, wording audit M43): a button instead of the typed cancel-pair (SamePersonButtons).
		return fmt.Sprintf("%s and %s are marked as one person: their matches won't be rated.\nTheir past matches stay rated. To take the last 7 days of them out, select **Take out their recent matches**.", mention(a), mention(b))
	case mark:
		return fmt.Sprintf("%s and %s were already marked.", mention(a), mention(b))
	case changed:
		return fmt.Sprintf("%s and %s are no longer marked as one person.", mention(a), mention(b))
	}
	return fmt.Sprintf("%s and %s weren't marked.", mention(a), mention(b))
}

// cmdSamePerson: /mod rating same-person|not-same-person a b (any mod; mod log). Deferred by cmdRatingPair (batch
// 51, bot audit M2).
func (b *Bot) cmdSamePerson(i *discordgo.InteractionCreate, g *GuildConfig, sub string, pa, pb string) {
	if b.store == nil {
		b.editReplyComps(i, "Couldn't save that. Try again.", nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	mod := i.Member.User.ID
	if PlayedIn(mod, pa, pb) {
		b.editReplyComps(i, OwnMatchText, nil)
		return
	}
	mark := sub == ratingSameSub
	var changed bool
	var err error
	if mark {
		changed, err = b.store.MarkSamePerson(ctx, pa, pb, mod, b.now())
	} else {
		changed, err = b.store.UnmarkSamePerson(ctx, pa, pb)
	}
	if err != nil {
		log.Printf("same person: %v", err)
		b.editReplyComps(i, "Couldn't save that. Try again.", nil)
		return
	}
	var undo int64
	if changed {
		verb, kind := "marked %s and %s as one person (their matches won't be rated)", ActSamePerson
		if !mark {
			verb, kind = "took %s and %s off the one-person list", ActNotSame
		}
		undo = b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: kind, A: pa, B: pb, Before: onSnap(!mark), After: onSnap(mark)}, // batch 57
			fmt.Sprintf("%s "+verb+" (in %s).", mention(mod), mention(pa), mention(pb), b.serverLabel(g.GuildID)))
		b.rerenderPairAll(ctx, pa, pb)
	}
	var comps []discordgo.MessageComponent
	if mark && changed {
		comps = SamePersonButtons(pa, pb, mod)
	}
	b.editReplyComps(i, SamePersonReply(pa, pb, mark, changed), withModUndo(comps, undo))
}

// SamePersonButtons: "Take out their recent matches" after a same-person mark (batch 55, U16): it opens the cancel-pair
// preview (its own Yes / Keep them), for the mod who marked them.
func SamePersonButtons(a, b, mod string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Take out their recent matches", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%scp:%s:%s:%s", b17Prefix, a, b, mod)},
	}}}
}

// rerenderPairAll edits every open post of the pair (their note follows the lists).
func (b *Bot) rerenderPairAll(ctx context.Context, pa, pb string) {
	open, err := b.store.OpenMatches(ctx)
	if err != nil {
		return
	}
	for _, m := range open {
		if pairKey(m.A, m.B) == pairKey(pa, pb) {
			b.render(ctx, m)
		}
	}
}

// pairVoidable: the pair's matches that `/mod rating cancel-pair` takes out (open, or with a score that is at most VoidWindow
// old), oldest first.
func (b *Bot) pairVoidable(ctx context.Context, pa, pb string) ([]*Match, error) {
	now := b.now()
	var out []*Match
	seen := map[int64]bool{}
	open, err := b.store.OpenMatches(ctx)
	if err != nil {
		return nil, err
	}
	fin, err := b.store.FinalOf(ctx, pa)
	if err != nil {
		return nil, err
	}
	for _, m := range append(open, fin...) {
		if seen[m.ID] || pairKey(m.A, m.B) != pairKey(pa, pb) {
			continue
		}
		r := m.Report
		if !r.Open() && !(r.State == StateFinal && now.Sub(r.FinalAt) <= VoidWindow && r.Outcome != ClaimDNF) {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// VoidPairPreview: the preview of a void-pair (ids shown as `#n`, at most 20).
func VoidPairPreview(a, b string, ms []*Match) string {
	if len(ms) == 0 {
		return fmt.Sprintf("No match of %s and %s to take out (only open ones, and results from the last 7 days).", mention(a), mention(b))
	}
	var ids []string
	for k, m := range ms {
		if k == 20 {
			ids = append(ids, "…")
			break
		}
		ids = append(ids, "`#"+strconv.FormatInt(m.ID, 10)+"`")
	}
	return fmt.Sprintf("**Take out %s of %s and %s?** (open ones and results from the last 7 days)\n%s\nThey won't count and ratings are recalculated.",
		plural(len(ms), "match", "matches"), mention(a), mention(b), strings.Join(ids, " "))
}

// voidPairButtons: Confirm / Cancel, through the correction buttons (kind CorrVoidPair; claim = "a-b").
func voidPairButtons(mod, a, b string, now time.Time) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Yes, take them out", Style: discordgo.DangerButton, // batch 50 (wording audit P1)
			CustomID: fmt.Sprintf("%scf:%s:%s:%d:0:%s-%s", b17Prefix, CorrVoidPair, mod, now.Unix(), a, b)},
		discordgo.Button{Label: "Keep them", Style: discordgo.SecondaryButton, CustomID: b17Prefix + "cx:" + mod},
	}}}
}

// cmdVoidPair: /mod rating void-pair a b (head mods: it reaches final matches). Deferred by cmdRatingPair (batch
// 51, bot audit M2).
func (b *Bot) cmdVoidPair(i *discordgo.InteractionCreate, g *GuildConfig, pa, pb string) {
	none := []discordgo.MessageComponent{} // batch 55: also opened by a button (SamePersonButtons), whose button goes
	if !b.isHeadMod(g, i.Member) {
		b.editReplyComps(i, HeadModOnlyText, none)
		return
	}
	if PlayedIn(i.Member.User.ID, pa, pb) {
		b.editReplyComps(i, OwnMatchText, none)
		return
	}
	if b.store == nil {
		b.editReplyComps(i, "Couldn't read the matches. Try again.", none)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	ms, err := b.pairVoidable(ctx, pa, pb)
	if err != nil {
		log.Printf("void pair: %v", err)
		b.editReplyComps(i, "Couldn't read the matches. Try again.", none)
		return
	}
	text := VoidPairPreview(pa, pb, ms)
	if len(ms) == 0 {
		b.editReplyComps(i, text, none)
		return
	}
	b.editReplyComps(i, text, voidPairButtons(i.Member.User.ID, pa, pb, b.now()))
}

// applyVoidPair voids the pair's voidable matches (after Confirm) and returns the answer for the mod.
func (b *Bot) applyVoidPair(mod, guildID string, head bool, pa, pb string) (string, int64) {
	if !head {
		return HeadModOnlyText, 0
	}
	if PlayedIn(mod, pa, pb) {
		return OwnMatchText, 0
	}
	// Batch 51 (bot audit M5): every void is saved first, then ONE replay, all under b.mu; the voided sessions and
	// those whose numbers changed are re-rendered afterwards in the background (rerenderLater: b.mu per session,
	// paced, its own long context). Was: a full replay and re-render per match, all under b.mu with a 2-min budget.
	b.mu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ms, err := b.pairVoidable(ctx, pa, pb)
	if err != nil {
		b.mu.Unlock()
		return "Couldn't read the matches. Try again.", 0
	}
	var done, skipped []string
	var ids []int64
	before, after := &ActSnap{}, &ActSnap{} // batch 57 (M29): what Undo puts back
	for _, m := range ms {
		prev := m.Report.State
		was := snapOf(m).Matches[0]
		if !m.Report.SetScore(ClaimDNF, mod, b.now()) {
			skipped = append(skipped, "`#"+strconv.FormatInt(m.ID, 10)+"`") // Batch 52 (bot audit M5 follow-up): named in the answer
			continue
		}
		m.DecidedIn = guildID
		won, err := b.store.SaveReportIf(ctx, m, prev)
		if err != nil || !won {
			if err != nil {
				log.Printf("void-pair %d: %v", m.ID, err)
			}
			skipped = append(skipped, "`#"+strconv.FormatInt(m.ID, 10)+"`")
			continue
		}
		log.Printf("mod %s voided match %d in %s (void-pair)", mod, m.ID, guildID)
		b.event(ctx, EventVoided, m.ID, "")
		if m.TID != 0 {
			b.onTournamentSession(ctx, m, true)
		}
		done = append(done, "`#"+strconv.FormatInt(m.ID, 10)+"`")
		ids = append(ids, m.ID)
		before.Matches = append(before.Matches, was)
		after.Matches = append(after.Matches, snapOf(m).Matches[0])
	}
	if len(done) > 0 {
		ids = append(ids, b.replay(ctx)...)
		slices.Sort(ids)
		ids = slices.Compact(ids)
	}
	b.mu.Unlock()
	if len(done) == 0 {
		return "Someone changed those matches just now, so nothing happened. Try again.", 0
	}
	b.rerenderLater("void-pair", ids)
	var target []string
	for _, s := range after.Matches {
		target = append(target, strconv.FormatInt(s.ID, 10))
	}
	undo := b.modAct(ctx, true, ModAction{Mod: mod, Guild: guildID, Kind: ActCancelPair, Target: strings.Join(target, ","), A: pa, B: pb,
		Before: before, After: after}, // batch 57 (M29, M25)
		fmt.Sprintf("%s took out %s of %s and %s in %s: %s.", mention(mod), plural(len(done), "match", "matches"),
			mention(pa), mention(pb), b.serverLabel(guildID), strings.Join(done, " ")))
	return fmt.Sprintf("Took out %s; ratings recalculated.", plural(len(done), "match", "matches")) + skippedLine(skipped), undo
}

// skippedLine (batch 52, batch 51's open item): the matches void-pair left alone (changed meanwhile, or the save
// failed), so the mod knows which to check; "" when none.
func skippedLine(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}
	return "\nNot taken out (changed just now or couldn't be saved): " + strings.Join(skipped, " ") + "."
}

// parseVoidPairClaim: "a-b" from the Confirm button.
func parseVoidPairClaim(claim string) (string, string, bool) {
	a, b, ok := strings.Cut(claim, "-")
	if !ok || a == "" || b == "" || a == b || !digitsOnly(a) || !digitsOnly(b) {
		return "", "", false
	}
	return a, b, true
}

func digitsOnly(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
