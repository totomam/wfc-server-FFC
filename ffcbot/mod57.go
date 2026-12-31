package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Batch 57 (owner-approved "Do now" items of the 2026-12-17 audit: M29, M25 + M21 + M55): a stored record of every
// mod action and an Undo button for 24 hours.
//
//   - M29: every mod action is saved in mod_actions (who, what, when, which match / players / vivosaur, and the
//     "before" and "after" an undo needs) next to its mod-log line. The mod log in Discord is unchanged; the line of
//     an action that can be undone gets an [Undo] button.
//   - M25 (with M21 un-cancel, M55 tier undo): Undo works for 24 hours on: cancel a match (un-cancel), fix a score,
//     a score disagreement decided, cancel a pair's matches, allow / stop allowing a pair, mark / unmark one person,
//     take a player off the Looking for a battle board, tier set / remove. Undo first shows what changes back
//     (privately, with the rating effect for one match) and asks; nothing changes before Yes. Undo re-checks that the
//     presser is a mod (on both presses; the Yes button carries who asked), that it is still within 24 hours, that it
//     wasn't undone already (first press wins in the database), that nothing changed since (else it refuses) and that
//     it isn't the presser's own match, pair or board entry. The undo is a mod action itself: saved and logged.
//   - Not undoable here (logged and saved only): unlink (the game server has no re-link for the bot: the player links
//     again with /link), the account move (its own **Move it back**), adding a missed match, restores (their own Undo,
//     x57:ru), tier picture, error texts and setup.
//
//	x57:u:<action>           Undo on a mod-log line (any mod)
//	x57:uy:<action>:<mod>    Yes, undo it (only the mod who asked)
//	x57:uk:<mod>             Keep it

const b57Prefix = "x57:"

// UndoWindow: how long a mod action can be undone.
const UndoWindow = 24 * time.Hour

// Mod action kinds. The undoable ones are listed in undoableKinds.
const (
	ActCancel       = "cancel"          // /mod match cancel (Report.Void)
	ActScore        = "score"           // /mod match fix-score
	ActDecide       = "decide"          // a score disagreement decided (mod queue / dashboard)
	ActCancelPair   = "cancel_pair"     // /mod rating cancel-pair
	ActAllowPair    = "allow_pair"      // /mod rating allow-pair
	ActRemovePair   = "remove_pair"     // Remove on the list of pairs
	ActSamePerson   = "same_person"     // /mod rating same-person
	ActNotSame      = "not_same_person" // Remove on the list of pairs
	ActBoardRemove  = "board_remove"    // taken off the Looking for a battle board
	ActTierSet      = "tier_set"        // /mod tier-set
	ActTierRemove   = "tier_remove"     // /mod tier-remove
	ActUndo         = "undo"            // an undo of another action
	ActUnlink       = "unlink"          // Unlink a game… in the player lookup
	ActTransfer     = "transfer"        // a move in the player lookup
	ActEnter        = "enter"           // /mod match enter
	ActTierImage    = "tier_image"      // /mod tier-image
	ActErrorEdit    = "error_edit"      // /mod bot error-edit
	ActSetup        = "setup"           // /mod setup …
	ActRestore      = "restore"         // a friend code given back, refused, taken back, a proof asked for
	ActTournament   = "tournament"      // /mod tournament …
	undoKeepText    = "Nothing changed."
	undoExpiredText = "Undo is only possible for 24 hours."
)

var undoableKinds = map[string]bool{ActCancel: true, ActScore: true, ActDecide: true, ActCancelPair: true, ActAllowPair: true,
	ActRemovePair: true, ActSamePerson: true, ActNotSame: true, ActBoardRemove: true, ActTierSet: true, ActTierRemove: true}

// Undoable: actions of this kind get an Undo button.
func Undoable(kind string) bool { return undoableKinds[kind] }

const schema57 = `
-- 2026-12-17 batch 57 (M29): every mod action, next to its mod-log line. before/after: what an undo needs (JSON).
CREATE TABLE IF NOT EXISTS mod_actions (
	id bigserial PRIMARY KEY,
	at timestamptz NOT NULL DEFAULT now(),
	mod_id text NOT NULL,
	guild_id text NOT NULL DEFAULT '',
	kind text NOT NULL,
	target text NOT NULL DEFAULT '',  -- match ids ("12" or "12,13"), or a vivosaur name
	a text NOT NULL DEFAULT '',       -- the player(s) it was about (Discord ids)
	b text NOT NULL DEFAULT '',
	summary text NOT NULL DEFAULT '', -- the mod-log line
	before jsonb, after jsonb,
	undone_at timestamptz, undone_by text NOT NULL DEFAULT '',
	undo_of bigint NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS mod_actions_at_idx ON mod_actions (at);
`

// matchSnap: one match's report as an action left it (or found it).
type matchSnap struct {
	ID        int64  `json:"id"`
	Report    Report `json:"report"`
	DecidedIn string `json:"decided_in"`
	// The frozen rated status (elo.go) a final match had: a cancel clears "rated" but keeps "frozen", so an
	// un-cancel puts all three back (else the match would come back as frozen unrated).
	Frozen  bool   `json:"frozen,omitempty"`
	Rated   bool   `json:"rated,omitempty"`
	Capped  bool   `json:"capped,omitempty"`
	CapKind string `json:"cap_kind,omitempty"`
}

// RestoreFrozen puts a match's frozen rated status back (an undo to final).
func (s *Store) RestoreFrozen(ctx context.Context, id int64, frozen, rated, capped bool, capKind string) error {
	_, err := s.pool.Exec(ctx, `UPDATE matches SET frozen = $2, rated = $3, capped = $4, cap_kind = $5 WHERE id = $1`, id, frozen, rated, capped, capKind)
	return err
}

// ActSnap: the state an action changed: "before" (what an undo puts back) or "after" (what must still be there).
type ActSnap struct {
	Matches []matchSnap `json:"matches,omitempty"`
	On      *bool       `json:"on,omitempty"`    // pair kinds: on the list
	Board   *LFBEntry   `json:"board,omitempty"` // board_remove (before)
	Tier    *VivoTier   `json:"tier,omitempty"`  // tier kinds (nil = not on the tier list)
	HasTier bool        `json:"has_tier,omitempty"`
	// Batch 59 (tourn59.go): a tournament's settings, one of its players, one set's time.
	TConf *TConfSnap   `json:"t_conf,omitempty"`
	TP    *TPlayerSnap `json:"t_player,omitempty"`
	TSet  *TSetSnap    `json:"t_set,omitempty"`
	// Batch 198 (tournament_change.go): a set's result, the seeds, a whole tournament.
	TRes   *TResSnap   `json:"t_res,omitempty"`
	TSeeds *TSeedsSnap `json:"t_seeds,omitempty"`
	TFull  *TFullSnap  `json:"t_full,omitempty"`
}

// ModAction is one mod_actions row.
type ModAction struct {
	ID               int64
	At               time.Time
	Mod, Guild, Kind string
	Target, A, B     string
	Summary          string
	Before, After    *ActSnap
	UndoneAt         time.Time
	UndoneBy         string
	UndoOf           int64
}

func snapOf(ms ...*Match) *ActSnap {
	s := &ActSnap{}
	for _, m := range ms {
		s.Matches = append(s.Matches, matchSnap{ID: m.ID, Report: m.Report, DecidedIn: m.DecidedIn, Frozen: m.Frozen, Rated: m.Rated, Capped: m.Capped, CapKind: m.CapKind})
	}
	return s
}

func onSnap(on bool) *ActSnap { return &ActSnap{On: &on} }

func tierSnap(v *VivoTier) *ActSnap { return &ActSnap{Tier: v, HasTier: v != nil} }

func jsonOrNil(s *ActSnap) any {
	if s == nil {
		return nil
	}
	data, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	return string(data)
}

// AddModAction saves a and returns its id.
func (s *Store) AddModAction(ctx context.Context, a ModAction) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `INSERT INTO mod_actions (at, mod_id, guild_id, kind, target, a, b, summary, before, after, undo_of)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10::jsonb, $11) RETURNING id`,
		a.At, a.Mod, a.Guild, a.Kind, a.Target, a.A, a.B, a.Summary, jsonOrNil(a.Before), jsonOrNil(a.After), a.UndoOf).Scan(&id)
	return id, err
}

const modActionCols = `id, at, mod_id, guild_id, kind, target, a, b, summary, before::text, after::text, undone_at, undone_by, undo_of`

func scanModAction(r pgx.Row) (ModAction, error) {
	var a ModAction
	var before, after *string
	var undone *time.Time
	if err := r.Scan(&a.ID, &a.At, &a.Mod, &a.Guild, &a.Kind, &a.Target, &a.A, &a.B, &a.Summary, &before, &after, &undone,
		&a.UndoneBy, &a.UndoOf); err != nil {
		return a, err
	}
	for _, p := range []struct {
		src *string
		dst **ActSnap
	}{{before, &a.Before}, {after, &a.After}} {
		if p.src != nil {
			var s ActSnap
			if json.Unmarshal([]byte(*p.src), &s) == nil {
				*p.dst = &s
			}
		}
	}
	if undone != nil {
		a.UndoneAt = *undone
	}
	return a, nil
}

// ModActionByID: one action; ok=false when there is none.
func (s *Store) ModActionByID(ctx context.Context, id int64) (ModAction, bool, error) {
	a, err := scanModAction(s.pool.QueryRow(ctx, `SELECT `+modActionCols+` FROM mod_actions WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

// RecentModActions: the newest actions, at most limit (the Mod tools "Mod log").
func (s *Store) RecentModActions(ctx context.Context, limit int) ([]ModAction, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+modActionCols+` FROM mod_actions ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModAction
	for rows.Next() {
		a, err := scanModAction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ClaimUndo marks action id undone by mod, only while it isn't undone yet and was made at or after since (the first
// press wins). ok=false: already undone, too old, or not undoable.
func (s *Store) ClaimUndo(ctx context.Context, id int64, mod string, at, since time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE mod_actions SET undone_at = $3, undone_by = $2
		WHERE id = $1 AND undone_at IS NULL AND at >= $4 AND kind <> 'undo'`, id, mod, at, since)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ReleaseUndo takes a claim back (the undo was refused after the claim).
func (s *Store) ReleaseUndo(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE mod_actions SET undone_at = NULL, undone_by = '' WHERE id = $1`, id)
	return err
}

func init() {
	// /forget-me and /mod bot transfer: the actions follow the account (mod or player). For /forget-me the "before"
	// and "after" of actions about them are dropped (a board entry holds their in-game name and friend code), so
	// those can't be undone any more.
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		where := `mod_id = $1 OR a = $1 OR b = $1 OR undone_by = $1 OR strpos(summary, '<@' || $1 || '>') > 0
			OR strpos(COALESCE(before::text, ''), '"' || $1 || '"') > 0 OR strpos(COALESCE(after::text, ''), '"' || $1 || '"') > 0`
		snaps := `before = replace(before::text, '"' || $1 || '"', '"' || $2 || '"')::jsonb,
			after = replace(after::text, '"' || $1 || '"', '"' || $2 || '"')::jsonb`
		if forget {
			snaps = `before = NULL, after = NULL`
		}
		_, err := tx.Exec(ctx, `UPDATE mod_actions SET
			mod_id = CASE WHEN mod_id = $1 THEN $2 ELSE mod_id END, a = CASE WHEN a = $1 THEN $2 ELSE a END,
			b = CASE WHEN b = $1 THEN $2 ELSE b END, undone_by = CASE WHEN undone_by = $1 THEN $2 ELSE undone_by END,
			summary = replace(summary, '<@' || $1 || '>', '<@' || $2 || '>'), `+snaps+` WHERE `+where, from, to)
		return err
	})
}

// ---------------------------------------------------------------- recording

// UndoRow: the Undo button under a mod-log line.
func UndoRow(id int64) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{undoButton("Undo", id)}}}
}

// undoButton: [Undo] for action id: its prompt, privately.
func undoButton(lbl string, id int64) discordgo.MessageComponent {
	return discordgo.Button{Label: lbl, Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%su:%d", b57Prefix, id)}
}

// modAct records a mod action (M29) and posts text in the mod log: every server's when all (like modLogAll), else
// act.Guild's. An undoable action's line gets [Undo]. Returns the action's id (0 without a database or on an error:
// the line is posted anyway).
func (b *Bot) modAct(ctx context.Context, all bool, act ModAction, text string) int64 {
	act.Summary = text
	if act.At.IsZero() {
		act.At = b.now()
	}
	id := b.saveModAct(ctx, act)
	var comps []discordgo.MessageComponent
	if id > 0 && Undoable(act.Kind) && act.Before != nil {
		comps = UndoRow(id)
	}
	if all {
		for _, g := range b.guildList() {
			b.modLogC(ctx, g.GuildID, text, comps)
		}
	} else {
		b.modLogC(ctx, act.Guild, text, comps)
	}
	return id
}

// saveModAct saves act and returns its id (0 without a database or on an error).
func (b *Bot) saveModAct(ctx context.Context, act ModAction) int64 {
	if b.store == nil {
		return 0
	}
	id, err := b.store.AddModAction(ctx, act)
	if err != nil {
		log.Printf("mod action %s by %s: %v", act.Kind, act.Mod, err)
		return 0
	}
	return id
}

// ---------------------------------------------------------------- undo

// withModUndo: comps with the Undo button of action id for the mod's own answer: in its first row of buttons when that has
// room, else in a row below (id 0: the action wasn't saved, no button).
func withModUndo(comps []discordgo.MessageComponent, id int64) []discordgo.MessageComponent {
	if id <= 0 {
		return comps
	}
	undo := UndoRow(id)
	if len(comps) > 0 {
		if row, ok := comps[0].(discordgo.ActionsRow); ok && len(row.Components) < 5 {
			if _, ok := row.Components[0].(discordgo.Button); ok {
				row.Components = append(append([]discordgo.MessageComponent{}, row.Components...), undo[0].(discordgo.ActionsRow).Components...)
				return append([]discordgo.MessageComponent{row}, comps[1:]...)
			}
		}
	}
	if len(comps) >= 5 {
		return comps
	}
	return append(undo, comps...)
}

// undoAnswerComps: under an undo's answer: the Mod tools menu when the answer sends the mod there, else nothing.
func undoAnswerComps(msg string) []discordgo.MessageComponent {
	if msg == UndoChangedText {
		return withModMenu(nil, "")
	}
	return []discordgo.MessageComponent{}
}

// Undo refusals.
const (
	UndoChangedText = "That changed since, so it can't be undone. Fix it with **Mod tools**."
	UndoOwnText     = "That's your own match, pair or board entry, so another mod has to undo it."
	UndoNotFound    = "That action can't be found."
)

// undoMatchState: a match state in plain words, for the undo preview.
func undoMatchState(m *Match, r Report) string {
	switch r.State {
	case StateFinal:
		if r.takenOut() {
			return "final, doesn't count"
		}
		if r.Outcome == ClaimDNF {
			return "final, didn't finish"
		}
		return "final, " + claimText(m, r.Outcome)
	case StateVoid:
		return "doesn't count"
	case StateDisputed:
		if r.DisputedBy != "" {
			return "a mod decides (a player says the score is wrong)"
		}
		return "a mod decides (the players' scores differ)"
	case StateExpired:
		return "dropped"
	}
	return "waiting for scores"
}

// sameReport: the parts of a report an undo checks for "nothing changed since".
func sameReport(x, y Report) bool {
	return x.State == y.State && x.Outcome == y.Outcome && x.ClaimA == y.ClaimA && x.ClaimB == y.ClaimB && x.VoidedBy == y.VoidedBy &&
		x.FinalBy == y.FinalBy
}

// UndoPreviewHead: the first lines of the undo prompt (what changes back).
func UndoPreviewHead(a ModAction, cur []*Match) string {
	var sb strings.Builder
	sb.WriteString("**Undo this?** " + strings.TrimSpace(a.Summary))
	switch {
	case len(cur) == 1 && a.Before != nil && len(a.Before.Matches) == 1:
		fmt.Fprintf(&sb, "\nMatch `#%d` goes back to: %s.", cur[0].ID, undoMatchState(cur[0], a.Before.Matches[0].Report))
	case len(cur) > 1:
		fmt.Fprintf(&sb, "\n%s go back to how they were. Ratings are recalculated.", plural(len(cur), "match", "matches"))
	}
	switch a.Kind {
	case ActAllowPair:
		fmt.Fprintf(&sb, "\nMatches of %s and %s from one console or home Wi-Fi are no longer rated.", mention(a.A), mention(a.B))
	case ActRemovePair:
		fmt.Fprintf(&sb, "\nMatches of %s and %s from one console or home Wi-Fi are rated again.", mention(a.A), mention(a.B))
	case ActSamePerson:
		fmt.Fprintf(&sb, "\n%s and %s are no longer marked as one person.", mention(a.A), mention(a.B))
	case ActNotSame:
		fmt.Fprintf(&sb, "\n%s and %s are marked as one person again.", mention(a.A), mention(a.B))
	case ActBoardRemove:
		if a.Before != nil && a.Before.Board != nil {
			fmt.Fprintf(&sb, "\n%s goes back on the Looking for a battle board until %s.", mention(a.A), ts(a.Before.Board.ExpiresAt, "t"))
		}
	case ActTierSet, ActTierRemove:
		if a.Before != nil && a.Before.Tier != nil {
			fmt.Fprintf(&sb, "\n**%s** goes back to tier **%s**.", escapeName(a.Before.Tier.Name), escapeName(a.Before.Tier.Tier))
		} else {
			fmt.Fprintf(&sb, "\n**%s** comes off the tier list.", escapeName(a.Target))
		}
	default:
		if line := UndoTournamentLine(a); line != "" { // batch 59
			sb.WriteString("\n" + line)
		}
	}
	return sb.String()
}

// UndoButtons: the prompt's Yes / Keep it, for mod.
func UndoButtons(id int64, mod string) []discordgo.MessageComponent {
	return confirmRow("Yes, undo it", discordgo.DangerButton, fmt.Sprintf("%suy:%d:%s", b57Prefix, id, mod), "Keep it", b57Prefix+"uk:"+mod)
}

// undoCheck: why action a can't be undone by mod now ("" = it can; the state is checked again on Yes).
func (b *Bot) undoCheck(a ModAction, mod string) string {
	switch {
	case !Undoable(a.Kind) || a.Before == nil:
		return "That action can't be undone with a button."
	case !a.UndoneAt.IsZero():
		return fmt.Sprintf("Already undone by %s %s.", mention(a.UndoneBy), ts(a.UndoneAt, "R"))
	case b.now().Sub(a.At) > UndoWindow && !tournamentKind[a.Kind]: // batch 198: a tournament's changes can always be undone
		return fmt.Sprintf("%s This was %s.", undoExpiredText, ts(a.At, "R"))
	case PlayedIn(mod, a.A, a.B) && !tournamentKind[a.Kind]: // batch 198: mods run their own tournaments
		return UndoOwnText
	}
	return ""
}

// undoMatches: the current matches of a match action (nil for other kinds).
func (b *Bot) undoMatches(ctx context.Context, a ModAction) ([]*Match, error) {
	if a.After == nil {
		return nil, nil
	}
	var out []*Match
	for _, s := range a.After.Matches {
		m, err := b.store.Match(ctx, s.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// onUndo: Undo on a mod-log line (or in Mod tools → Mod log): the private prompt.
func (b *Bot) onUndo(i *discordgo.InteractionCreate, g *GuildConfig, id int64) {
	b.deferPrivate(i)
	none := []discordgo.MessageComponent{}
	if b.store == nil {
		b.editReplyComps(i, UndoNotFound, none)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	mod := i.Member.User.ID
	a, ok, err := b.store.ModActionByID(ctx, id)
	if err != nil || !ok {
		b.editReplyComps(i, UndoNotFound, none)
		return
	}
	if !undoFor(g, i.Member, a) {
		b.editReplyComps(i, onlyModsText(g), none)
		return
	}
	if msg := b.undoCheck(a, mod); msg != "" {
		b.editReplyComps(i, msg, undoneRow(g, a, mod))
		return
	}
	cur, err := b.undoMatches(ctx, a)
	if err != nil {
		b.editReplyComps(i, "Couldn't read the match. Try again.", none)
		return
	}
	for k, m := range cur {
		if PlayedIn(mod, m.A, m.B) {
			b.editReplyComps(i, UndoOwnText, none)
			return
		}
		if !sameReport(m.Report, a.After.Matches[k].Report) {
			b.editReplyComps(i, UndoChangedText, undoAnswerComps(UndoChangedText))
			return
		}
	}
	head := UndoPreviewHead(a, cur)
	var text string
	if len(cur) == 1 {
		cp := *cur[0]
		was := a.Before.Matches[0]
		cp.Report = was.Report
		if _, counted := was.Report.Result(); counted { // as undoDo puts it back (RestoreFrozen)
			cp.Frozen, cp.Rated, cp.Capped, cp.CapKind = was.Frozen, was.Rated, was.Capped, was.CapKind
		}
		var changes []RatingChange
		if finals, err := b.store.FinalMatches(ctx); err == nil {
			if rules, err := b.ratingRules(ctx); err == nil {
				changes = CorrectionEffectRules(finals, &cp, rules)
			}
		}
		text = CorrectionPreviewText(head, changes, cur[0].TID != 0, cur[0].A, cur[0].B)
	} else {
		lines, no := b.undoTournamentLines(ctx, g, a, mod)
		if no != "" {
			b.editReplyComps(i, no, undoneRow(g, a, mod))
			return
		}
		text = withLines(head, append(lines, "Nothing changes until you select **Yes**."))
	}
	b.editReplyComps(i, text, undoPrompt(g, a, mod))
}

// undoDo: Yes on the prompt. Returns the answer for the mod.
func (b *Bot) undoDo(g *GuildConfig, mod string, id int64) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	a, ok, err := b.store.ModActionByID(ctx, id)
	if err != nil || !ok {
		return UndoNotFound
	}
	if msg := b.undoCheck(a, mod); msg != "" {
		return msg
	}
	since := b.now().Add(-UndoWindow)
	if tournamentKind[a.Kind] {
		since = time.Time{}
	}
	won, err := b.store.ClaimUndo(ctx, id, mod, b.now(), since)
	if err != nil {
		return "Couldn't save that. Try again."
	}
	if !won {
		if cur, ok, _ := b.store.ModActionByID(ctx, id); ok {
			if msg := b.undoCheck(cur, mod); msg != "" {
				return msg
			}
		}
		return ChangedMeanwhileText
	}
	var msg string
	var redo *ModAction // batch 198: the undo of a tournament action can be undone too
	switch a.Kind {
	case ActCancel, ActScore, ActDecide, ActCancelPair:
		msg = b.undoMatchAction(ctx, a, mod)
	case ActAllowPair, ActRemovePair, ActSamePerson, ActNotSame:
		msg = b.undoPairAction(ctx, a)
	case ActBoardRemove:
		msg = b.undoBoardRemove(ctx, a)
	case ActTierSet, ActTierRemove:
		msg = b.undoTier(ctx, a, mod)
	case ActTEdit, ActTAdd, ActTRemove, ActTCheckIn, ActTMoreTime, ActTResult, ActTSeeds, ActTState: // tournament_change.go
		msg, redo = b.undoTournament(ctx, g, a, mod)
	default:
		msg = "That action can't be undone with a button."
	}
	if msg != "" {
		if err := b.store.ReleaseUndo(ctx, id); err != nil {
			log.Printf("release undo %d: %v", id, err)
		}
		return msg
	}
	line := fmt.Sprintf("%s undid this (in %s): %s", mention(mod), b.serverLabel(g.GuildID), strings.TrimSpace(a.Summary))
	if redo != nil {
		redo.Mod, redo.Guild, redo.UndoOf = mod, g.GuildID, a.ID
		b.modAct(ctx, false, *redo, truncRunes(line, 1900))
		return "Undone. The mod log says so."
	}
	b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActUndo, Target: a.Target, A: a.A, B: a.B, UndoOf: a.ID}, truncRunes(line, 1900))
	return "Undone. The mod log says so."
}

// undoMatchAction puts the matches of a back (all, or none when one changed since).
func (b *Bot) undoMatchAction(ctx context.Context, a ModAction, mod string) string {
	if a.Before == nil || a.After == nil || len(a.Before.Matches) != len(a.After.Matches) || len(a.Before.Matches) == 0 {
		return "That action can't be undone with a button."
	}
	b.mu.Lock()
	var restored []*Match
	prevs := map[int64]string{}
	for k, s := range a.After.Matches {
		m, err := b.store.Match(ctx, s.ID)
		if err != nil {
			b.mu.Unlock()
			return "Couldn't read the match. Try again."
		}
		if PlayedIn(mod, m.A, m.B) {
			b.mu.Unlock()
			return UndoOwnText
		}
		if !sameReport(m.Report, s.Report) || a.Before.Matches[k].ID != s.ID {
			b.mu.Unlock()
			return UndoChangedText
		}
		restored = append(restored, m)
	}
	var ids []int64
	for k, m := range restored {
		prev := m.Report.State
		prevs[m.ID] = prev
		m.Report = a.Before.Matches[k].Report
		m.DecidedIn = a.Before.Matches[k].DecidedIn
		won, err := b.store.SaveReportIf(ctx, m, prev)
		if err != nil || !won {
			if err != nil {
				log.Printf("undo %d: match %d: %v", a.ID, m.ID, err)
			}
			b.mu.Unlock()
			if len(ids) > 0 {
				b.rerenderLater("undo", append(ids, b.replayLocked(ctx)...))
			}
			return UndoChangedText
		}
		was := a.Before.Matches[k]
		if _, counted := was.Report.Result(); counted {
			if err := b.store.RestoreFrozen(ctx, m.ID, was.Frozen, was.Rated, was.Capped, was.CapKind); err != nil {
				log.Printf("undo %d: match %d frozen status: %v", a.ID, m.ID, err)
			}
		}
		ids = append(ids, m.ID)
	}
	changed := b.replay(ctx)
	for _, m := range restored {
		fresh, err := b.store.Match(ctx, m.ID)
		if err != nil {
			continue
		}
		if fresh.Report.State != prevs[m.ID] {
			switch fresh.Report.State {
			case StateFinal:
				b.event(ctx, EventFinal, m.ID, "")
			case StateDisputed:
				b.event(ctx, EventDisputed, m.ID, "")
			}
		}
		if fresh.Report.State == StateDisputed {
			b.postModQueue(ctx, fresh)
		}
		b.render(ctx, fresh)
		if fresh.TID != 0 {
			b.onTournamentSession(ctx, fresh, true)
		}
	}
	b.mu.Unlock()
	var others []int64
	for _, id := range changed {
		if prevs[id] == "" {
			others = append(others, id)
		}
	}
	b.rerenderLater("undo", others)
	log.Printf("mod %s undid action %d (%s): matches %v", mod, a.ID, a.Kind, ids)
	return ""
}

// replayLocked: a replay for a partial undo (b.mu taken here).
func (b *Bot) replayLocked(ctx context.Context) []int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.replay(ctx)
}

// undoPairAction flips a pair mark back (when it is still as the action left it).
func (b *Bot) undoPairAction(ctx context.Context, a ModAction) string {
	if a.After == nil || a.After.On == nil {
		return "That action can't be undone with a button."
	}
	same := a.Kind == ActSamePerson || a.Kind == ActNotSame
	key := pairKey(a.A, a.B)
	var list map[string]bool
	var err error
	if same {
		list, err = b.store.SamePersonPairs(ctx)
	} else {
		list, err = b.store.AllowedPairs(ctx)
	}
	if err != nil {
		return "Couldn't read the list. Try again."
	}
	if list[key] != *a.After.On {
		return UndoChangedText
	}
	on := !*a.After.On
	switch {
	case same && on:
		_, err = b.store.MarkSamePerson(ctx, a.A, a.B, a.Mod, b.now())
	case same:
		_, err = b.store.UnmarkSamePerson(ctx, a.A, a.B)
	case on:
		_, err = b.store.AllowPair(ctx, a.A, a.B, a.Mod, b.now())
	default:
		_, err = b.store.RemovePair(ctx, a.A, a.B)
	}
	if err != nil {
		return "Couldn't save that. Try again."
	}
	if same {
		b.rerenderPairAll(ctx, a.A, a.B)
	} else {
		b.rerenderPair(ctx, a.A, a.B)
	}
	return ""
}

// undoBoardRemove puts a player back on the board until their entry would have run out.
func (b *Bot) undoBoardRemove(ctx context.Context, a ModAction) string {
	if a.Before == nil || a.Before.Board == nil {
		return "That action can't be undone with a button."
	}
	e := *a.Before.Board
	if !e.ExpiresAt.After(b.now()) {
		return "Their time on the board ran out since, so there's nothing to put back."
	}
	es, err := b.store.LFBEntries(ctx, b.now())
	if err != nil {
		return "Couldn't read the board. Try again."
	}
	for _, x := range es {
		if x.DiscordID == e.DiscordID {
			return "They're on the board again already."
		}
	}
	// Batch 168: not a banned player, and not a game they unlinked since.
	ps, err := b.api.Profiles(ctx, e.DiscordID)
	if err != nil {
		return "The game server didn't answer. Try again."
	}
	linked := false
	for _, p := range ps {
		if p.Banned {
			return "They have a banned game, so they can't be on the board."
		}
		linked = linked || p.ProfileID == e.ProfileID
	}
	if !linked {
		return "That game isn't linked to them any more."
	}
	if _, err := b.store.SetLFB(ctx, e); err != nil {
		return "Couldn't save that. Try again."
	}
	b.lfbDirty()
	return ""
}

// undoTier puts a vivosaur's tier back.
func (b *Bot) undoTier(ctx context.Context, a ModAction, mod string) string {
	if a.Before == nil || a.After == nil {
		return "That action can't be undone with a button."
	}
	cur, ok, err := b.store.VivoTierByName(ctx, a.Target)
	if err != nil {
		return "Couldn't read the tier list. Try again."
	}
	want := a.After.Tier
	if ok != (want != nil) || (ok && (cur.Tier != want.Tier || cur.Note != want.Note)) {
		return UndoChangedText
	}
	if a.Before.Tier == nil {
		if _, _, err := b.store.RemoveVivoTier(ctx, a.Target); err != nil {
			return "Couldn't save that. Try again."
		}
		return ""
	}
	v := *a.Before.Tier
	if v.Tier == nigoTier { // an edit from before batch 198
		v.Tier = "S+"
	}
	v.UpdatedBy, v.UpdatedAt = mod, b.now()
	if _, err := b.store.SetVivoTier(ctx, v); err != nil {
		return "Couldn't save that. Try again."
	}
	return ""
}

// onB57Component: every batch 57 button, menu and form (custom id "x57:…").
func (b *Bot) onB57Component(i *discordgo.InteractionCreate, g *GuildConfig, id string) {
	rest := strings.TrimPrefix(id, b57Prefix)
	parts := strings.Split(rest, ":")
	user := i.Member.User.ID
	undo := parts[0] == "u" || parts[0] == "uy" || parts[0] == "uk" // also for who runs tournaments without the mod role: undoFor
	undo = undo || rest == "go:tournament"
	if !CanModerate(g, i.Member) && !(undo && CanRunTournament(g, i.Member)) { // every batch 57 tool is for mods; checked again on each press
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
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
	// want: the number of parts; the last one is the mod who asked (except those any mod may use, below).
	want := map[string]int{"u": 2, "uy": 3, "uk": 2, "mt": 1, "go": 2, "lu": 2, "lf": 2, "lm": 2, "lk": 3, "mv": 3, "ms": 3, "mi": 3, "mn": 3, "gu": 3,
		"pl": 4, "pr": 5, "br": 3, "mf": 2, "mc": 2, "hp": 2, "hu": 3, "hc": 4,
		"mp": 3, "pk": 2, "pa": 4, "ps": 4, "ma": 2, "mw": 4, "mb": 3, "to": 2, "ru": 2, "rp": 2, "rq": 3, "rw": 4, "rc": 5} // modtools198.go
	n, ok := want[parts[0]]
	if !ok || len(parts) != n {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	switch parts[0] {
	case "u", "mt", "go", "hp", "mb", "ru", "rp": // on a public post (Undo, Mod tools) or a shared page: any mod
	default:
		if parts[len(parts)-1] != user {
			b.replyEphemeral(i, NotYourButtonText)
			return
		}
	}
	switch parts[0] {
	case "u":
		if num(1) <= 0 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.onUndo(i, g, num(1))
	case "uk":
		b.updateComponentMessage(i, undoKeepText, nil)
	case "uy":
		if num(1) <= 0 || b.store == nil {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.updateComponentMessage(i, "Undoing…", nil) // the buttons go at once
		ctx, cancel := b.ctx()
		a, ok, err := b.store.ModActionByID(ctx, num(1))
		cancel()
		if err == nil && ok && !undoFor(g, i.Member, a) {
			b.editComponentMessage(i, onlyModsText(g), nil)
			return
		}
		msg := b.undoDo(g, user, num(1))
		comps := undoneRow(g, a, user)
		if len(comps) == 0 {
			comps = undoAnswerComps(msg)
		}
		b.editComponentMessage(i, msg, comps)
	default:
		b.onModTools(i, g, parts)
	}
}
