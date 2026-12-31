package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Changes of a tournament that has started (batch 198, owner: everything can be edited and undone by mods at any time).
// tournament_settle.go works out what a change does; here it is shown to the mod (one Yes / No when more than the picked
// thing changes), saved, posted and logged with Undo. Tournament undos have no time limit, and an undo can be undone.

// Mod action kinds of batch 198 (undoable).
const (
	ActTResult = "t_result" // a set's result set, corrected or opened again
	ActTSeeds  = "t_seeds"  // the seeds changed
	ActTState  = "t_state"  // check-in opened, started or cancelled; also the undo of these
)

// tournamentKind: actions on tournaments: no 24-hour limit for Undo, and only in the tournament's own server.
var tournamentKind = map[string]bool{ActTEdit: true, ActTAdd: true, ActTRemove: true, ActTCheckIn: true, ActTMoreTime: true,
	ActTResult: true, ActTSeeds: true, ActTState: true}

func init() {
	for k := range tournamentKind {
		undoableKinds[k] = true
	}
}

// TResSnap: a set's result (Winner "" = open).
type TResSnap struct {
	TID int64      `json:"tid"`
	Key int        `json:"key"`
	Res PastResult `json:"res"`
}

// TSeedsSnap: the seeding and the players in seed order.
type TSeedsSnap struct {
	TID     int64    `json:"tid"`
	Seeding string   `json:"seeding"`
	IDs     []string `json:"ids"`
}

// TFullSnap: a whole tournament. Detached: matches that were taken off its sets when its start was undone.
type TFullSnap struct {
	T        Tournament `json:"t"`
	Players  []TPlayer  `json:"players"`
	Sets     []*TMatch  `json:"sets,omitempty"`
	StartsAt time.Time  `json:"starts_at"`
	Detached []int64    `json:"detached,omitempty"`
	Finish   string     `json:"finish,omitempty"` // its end, when it had one before (finishKey)
}

func resSnap(t *Tournament, m *TMatch) *ActSnap {
	p := pastOf(m)
	if p.Winner != "" {
		p.Bo = t.bo(m) // the setting may be another one when it is put back
	}
	p.MsgChannel, p.MsgID = "", "" // its post stays
	return &ActSnap{TRes: &TResSnap{TID: t.ID, Key: m.Key, Res: p}}
}

// loadT reads t's players and sets. A double elimination that started without a second grand final gets it, unless it has
// already ended once.
func (b *Bot) loadT(ctx context.Context, t *Tournament) (TState, error) {
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		return TState{}, err
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		return TState{}, err
	}
	if t.Format == FormatDoubleElim && t.State == TStateRunning && t.reopened == nil && b.firstFinish(ctx, t.ID) == nil {
		ms = AddSecondFinal(ms)
	}
	return TState{T: *t, Ps: ps, Ms: ms}, nil
}

// startedT: tournament tid of server g, running or finished (msg != "" = why not).
func (b *Bot) startedT(ctx context.Context, g *GuildConfig, tid int64) (TState, string) {
	t, err := b.store.Tournament(ctx, tid)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || err == nil && t.GuildID != g.GuildID:
		return TState{}, "That tournament can't be found."
	case err != nil:
		return TState{}, "Couldn't read the tournament. Try again."
	case t.State == TStateCancelled:
		return TState{}, "**" + escapeName(t.Name) + "** was cancelled. To bring it back, select **Undo** under its mod log line."
	case t.State != TStateRunning && t.State != TStateFinished:
		return TState{}, "**" + escapeName(t.Name) + "** hasn't started yet."
	}
	st, err := b.loadT(ctx, t)
	if err != nil {
		return TState{}, "Couldn't read the tournament. Try again."
	}
	return st, ""
}

// applyChange saves a planned change and brings the posts, threads, roles and the champion in line. A finished tournament
// runs again until advance finds its champion, at once when nothing is left to play. msg != "" = nothing was saved. Caller
// holds b.mu.
func (b *Bot) applyChange(ctx context.Context, before, after TState) (msg string) {
	if before.T.State == TStateFinished && after.T.State == TStateRunning {
		if b.firstFinish(ctx, before.T.ID) == nil { // it ended before its end was saved: a set opened now may be decided hours later
			if err := b.saveFinish(ctx, &before.T); err != nil {
				log.Printf("tournament %d: save its end: %v", before.T.ID, err)
			}
		}
		after.T.reopened = &finishedAs{champion: before.T.Champion, at: before.T.FinishedAt}
	}
	if err := b.store.SaveTState(ctx, after); err != nil {
		log.Printf("tournament %d: save a change: %v", before.T.ID, err)
		return "Couldn't save that. Try again."
	}
	b.markChanged(changedPosts(before.Ms, after.Ms))
	t := after.T
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute) // the posts of a big change take longer than an answer
	defer cancel()
	b.advance(actx, &t)
	b.pokeDashboard()
	return ""
}

// tName: a player's name in server gid, plain text.
func (b *Bot) tName(gid string) func(string) string {
	return func(id string) string { return escapeName(b.quickName(gid, id)) }
}

// withLines: text, then what else a change does.
func withLines(text string, lines []string) string {
	if len(lines) == 0 {
		return text
	}
	return truncRunes(text+"\n"+strings.Join(lines, "\n"), 1900)
}

// ---------------------------------------------------------------- results

// setResult: mod sets set key of tournament tid to aw–bw. hash: what the mod has agreed to change besides (planHash; "0" =
// nothing else): when it is something else, the prompt comes (again) and nothing changes. Caller holds b.mu.
func (b *Bot) setResult(ctx context.Context, g *GuildConfig, mod string, tid int64, key, aw, bw int, hash string) (string, []discordgo.MessageComponent) {
	row := tcardRowT(tid, mod)
	st, m, msg := b.changeableSet(ctx, g, mod, tid, key)
	if msg != "" {
		return msg, row
	}
	after, msg := PlanChange(st, b.now(), opResult(key, aw, bw, "mod:"+mod))
	if msg != "" {
		return msg, row
	}
	name, now := b.tName(g.GuildID), after.Ms[key]
	if sameResult(m, now) {
		return fmt.Sprintf("Set %d is %s already.", key+1, setResultText(m, name)), row
	}
	lines := PlanLines(st, after, key, name)
	if planHash(lines) != hash {
		return SetScorePrompt(&st.T, m, name(m.A), name(m.B), aw, bw, mod, lines)
	}
	after.T.why = "a match was fixed"
	if msg := b.applyChange(ctx, st, after); msg != "" {
		return msg, row
	}
	log.Printf("tournament %d: mod %s set match %d to %d-%d", tid, mod, key+1, aw, bw)
	id := b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTResult, Target: strconv.FormatInt(tid, 10), A: m.A, B: m.B,
		Before: resSnap(&st.T, m), After: resSnap(&after.T, now)},
		withLines(fmt.Sprintf("%s set **%s** set %d to %s %d–%d %s.", mention(mod), escapeName(st.T.Name), key+1, mention(m.A), aw, bw, mention(m.B)), lines))
	return fmt.Sprintf("Set %d is now %s %d–%d %s.", key+1, mention(m.A), aw, bw, mention(m.B)), withUndo(row, id)
}

// replaySet: mod opens set key again, to be played from the start. As setResult; any other hash = ask first.
func (b *Bot) replaySet(ctx context.Context, g *GuildConfig, mod string, tid int64, key int, hash string) (string, []discordgo.MessageComponent) {
	row := tcardRowT(tid, mod)
	st, m, msg := b.changeableSet(ctx, g, mod, tid, key)
	if msg != "" {
		return msg, row
	}
	after, msg := PlanChange(st, b.now(), opReplay(key))
	if msg != "" {
		return msg, row
	}
	name := b.tName(g.GuildID)
	lines := PlanLines(st, after, key, name)
	if h := planHash(lines); h != hash {
		return withLines(fmt.Sprintf("**Play set %d again?** %s: this result goes, and only battles from now on count.", key+1, setResultText(m, name)), lines),
			confirmRow("Yes, play it again", discordgo.DangerButton, fmt.Sprintf("%ssg:%d:%d:%s:%s", b59Prefix, tid, key, h, mod), "Don't change it", keepT(tid, mod))
	}
	after.T.why = "a match was fixed"
	if msg := b.applyChange(ctx, st, after); msg != "" {
		return msg, row
	}
	if ms, err := b.store.TMatches(ctx, tid); err == nil && ms[key].State == TMPlayable {
		_, _ = b.sendTo(b.setChannel(ctx, &st.T, ms[key]), iconPrefix("ui_restore")+fmt.Sprintf("%s %s a mod opened set %d again: please play it from the start.",
			mention(m.A), mention(m.B), key+1), nil, []string{m.A, m.B})
	}
	id := b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTResult, Target: strconv.FormatInt(tid, 10), A: m.A, B: m.B,
		Before: resSnap(&st.T, m), After: resSnap(&after.T, after.Ms[key])},
		withLines(fmt.Sprintf("%s opened **%s** set %d again (was %s).", mention(mod), escapeName(st.T.Name), key+1, setResultText(m, mention)), lines))
	return fmt.Sprintf("Set %d is open again.", key+1), withUndo(row, id)
}

// changeableSet: set key of a started tournament, for mod.
func (b *Bot) changeableSet(ctx context.Context, g *GuildConfig, mod string, tid int64, key int) (TState, *TMatch, string) {
	st, msg := b.startedT(ctx, g, tid)
	if msg != "" {
		return st, nil, msg
	}
	m, msg := setAt(&st, key)
	return st, m, msg
}

// onTournamentSession: a match attached to a set has a result, or another one than before. The set's score is worked out
// again from all its matches (RecomputeSet) and the bracket goes on at once. A set decided by play whose result changes is
// corrected whatever came after it. Sets decided by a mod or a forfeit are left alone.
//
// byMod: the result was there and somebody changed it (a mod, or both players after a contest). Only that reaches a tournament
// that has finished (batch 100): a first result that comes in late doesn't change a champion, the mods get a note.
func (b *Bot) onTournamentSession(ctx context.Context, m *Match, byMod bool) {
	t, err := b.store.Tournament(ctx, m.TID)
	if err != nil || t.State != TStateRunning && t.State != TStateFinished {
		return
	}
	st, err := b.loadT(ctx, t)
	if err != nil || m.TKey < 0 || m.TKey >= len(st.Ms) {
		return
	}
	set := st.Ms[m.TKey]
	all, err := b.store.SetSessions(ctx, t.ID, set.Key)
	if err != nil {
		return
	}
	if !samePair(set.A, set.B, m.A, m.B) { // the set has other players since: the old result in its history follows
		for k, p := range set.History {
			if samePair(p.A, p.B, m.A, m.B) && (p.DecidedBy == "play" || p.DecidedBy == "") {
				old := TMatch{Bracket: set.Bracket, A: p.A, B: p.B, State: TMPlayable, CountsFrom: p.CountsFrom, Bo: p.Bo}
				old.count(t.bo(&old), all, b.now(), 0)
				set.History[k].Winner, set.History[k].AWins, set.History[k].BWins, set.History[k].DecidedBy = old.Winner, old.AWins, old.BWins, old.DecidedBy
				if err := b.store.SaveTMatches(ctx, t.ID, st.Ms); err != nil {
					log.Printf("tournament %d set %d: save its history: %v", t.ID, set.Key+1, err)
				}
			}
		}
		return
	}
	if set.State == TMDone && set.DecidedBy != "play" {
		return
	}
	ss := setSessions(set.A, set.B, set.CountsFrom, all)
	aw, bw, winner, tie, _ := RecomputeSet(t.bo(set), set.A, ss)
	cur := ""
	if set.State == TMDone {
		cur = (map[bool]string{true: ClaimA, false: ClaimB})[set.Winner == set.A]
	}
	if t.State == TStateFinished && !byMod {
		if winner != cur {
			b.modQueueNote(ctx, t.GuildID, iconPrefix("ui_warn")+fmt.Sprintf("**%s** set %d (%s vs %s): a result came in after the tournament ended. With it the set would be %d–%d. Nothing was changed. Should it count? Select **Decide set**.",
				escapeName(t.Name), set.Key+1, mention(set.A), mention(set.B), aw, bw), decideSetRow(t.ID, set.Key))
		}
		return
	}
	if set.State == TMDone && winner == cur && aw == set.AWins && bw == set.BWins {
		return // looked at again, and it was right
	}
	// A set that a correction opened and another one decides: later sets take their old results back.
	if set.State == TMDone || byMod && winner != "" && slices.ContainsFunc(st.Ms, func(x *TMatch) bool { return len(x.History) > 0 }) {
		b.correctPlayedSet(ctx, st, set, m.ID, all, winner == cur)
		return
	}
	set.SessionID = m.ID
	var notes []string
	modNote, decided := "", false
	prevA, prevB := set.AWins, set.BWins
	set.AWins, set.BWins = aw, bw
	switch {
	case winner != "":
		SetResult(set, aw, bw, "play")
		decided = true
	case tie && !set.TieFlagged:
		set.TieFlagged = true
		modNote = tieModNote(t, set)
		notes = append(notes, fmt.Sprintf("Set %d: %s vs %s is tied %d–%d. Play on: %s",
			set.Key+1, mention(set.A), mention(set.B), aw, bw, lowerFirst(SetGoal(t.bo(set), aw, bw))))
	case (aw != prevA || bw != prevB) && aw+bw > 0:
		notes = append(notes, fmt.Sprintf("Set %d: %s vs %s is %d–%d. %s Keep playing: your next match counts too.",
			set.Key+1, mention(set.A), mention(set.B), aw, bw, SetGoal(t.bo(set), aw, bw)))
	}
	if err := b.store.SaveTMatches(ctx, t.ID, st.Ms); err != nil {
		log.Printf("tournament %d set %d: %v", t.ID, set.Key+1, err)
		return
	}
	if decided { // batch 38: a set decided by play (games, sessions, seconds played, minutes since it opened)
		games, playS := 0, 0
		for _, x := range all {
			if sc, ok := sessionResult(x); ok && samePair(x.A, x.B, set.A, set.B) {
				games, playS = games+sc.Total(), playS+x.DurationS
			}
		}
		d := map[string]any{"tournament": t.ID, "set": set.Key, "games": games, "sessions": len(ss), "play_s": playS}
		if !set.PlayableAt.IsZero() {
			d["open_min"] = waitMinutes(set.PlayableAt, b.now())
		}
		b.eventData(ctx, EventTSetDone, 0, t.GuildID, d)
	}
	for _, n := range notes {
		_, _ = b.sendTo(b.setChannel(ctx, t, set), n, nil, []string{set.A, set.B}) // batch 17c: the set's thread while open
	}
	if modNote != "" {
		b.modQueueNote(ctx, t.GuildID, modNote, decideSetRow(t.ID, set.Key))
	}
	b.advance(ctx, t)
}

// correctPlayedSet: a match of set changed: the set is worked out from all its matches, and may be open again.
func (b *Bot) correctPlayedSet(ctx context.Context, st TState, set *TMatch, matchID int64, all []*Match, same bool) {
	after, msg := PlanChange(st, b.now(), opPlayed(set.Key, matchID, all))
	if msg != "" {
		log.Printf("tournament %d set %d: %s", st.T.ID, set.Key+1, msg)
		return
	}
	lines := PlanLines(st, after, set.Key, mention)
	after.T.why = "a match was fixed"
	if b.applyChange(ctx, st, after) != "" {
		return
	}
	now := after.Ms[set.Key]
	aw, bw := now.AWins, now.BWins
	if now.State == TMPlayable {
		_, _ = b.sendTo(b.setChannel(ctx, &st.T, now), iconPrefix("ui_restore")+fmt.Sprintf("**%s** set %d: one of its matches was corrected, so the set is open again at %d–%d. %s",
			escapeName(st.T.Name), set.Key+1, aw, bw, SetGoal(st.T.bo(now), aw, bw)), nil, []string{set.A, set.B})
		if now.TieFlagged { // Batch 52 (bot audit T6)
			b.modQueueNote(ctx, st.T.GuildID, tieModNote(&st.T, now), decideSetRow(st.T.ID, set.Key))
		}
	}
	if !same {
		b.modLog(ctx, st.T.GuildID, withLines(fmt.Sprintf("**%s** set %d was updated after one of its matches changed: %s %d–%d %s.",
			escapeName(st.T.Name), set.Key+1, mention(set.A), aw, bw, mention(set.B)), lines))
	}
}

// ---------------------------------------------------------------- players and seeds after the start

// memberPrompt: a player joins (or comes back into) a tournament that has started: what it means, and Yes with the hash.
func memberPrompt(before, after TState, player, mod string, name func(string) string) (string, string, []discordgo.MessageComponent) {
	lines := PlanLines(before, after, -1, name)
	who, t := name(player), &after.T
	head, yes := fmt.Sprintf("**Add %s to %s?** ", who, escapeName(t.Name)), "Yes, add them"
	if before.player(player) != nil {
		head = fmt.Sprintf("**Put %s back into %s?** Their sets that were lost by leaving are open again where possible.", who, escapeName(t.Name))
		yes = "Yes, put them back"
	} else {
		var sets []string
		for _, m := range after.Ms {
			if (m.A == player || m.B == player) && !m.NotNeeded {
				other := m.A
				if other == player {
					other = m.B
				}
				sets = append(sets, fmt.Sprintf("set %d vs %s", m.Key+1, name(other)))
			}
		}
		switch {
		case t.Format == FormatRoundRobin:
			head += "They play everybody: " + plural(len(sets), "set", "sets") + "."
		case len(sets) > 0:
			head += "Their first set: " + sets[0] + "."
		case t.Round >= t.SwissRounds:
			head += "The last round is already played, so give the tournament one more Swiss round (**Edit**) if they should play."
		default:
			head += "They play from the next round on."
		}
	}
	h := planHash(lines)
	return withLines(head, lines), h, confirmRow(yes, discordgo.PrimaryButton,
		fmt.Sprintf("%spb:%d:%s:%s:%s", b59Prefix, t.ID, player, h, mod), "Don't change it", keepT(t.ID, mod))
}

// addStarted: mod adds player to (or puts them back into) started tournament tid; hash as in setResult ("" = ask first). The
// caller has checked their game link. Caller holds b.mu.
func (b *Bot) addStarted(ctx context.Context, g *GuildConfig, mod string, tid int64, player, hash string) (string, []discordgo.MessageComponent) {
	row := tcardRowT(tid, mod)
	st, msg := b.startedT(ctx, g, tid)
	if msg != "" {
		return msg, row
	}
	before := TPlayerSnap{TID: tid, Player: TPlayer{ID: player}}
	op := opBack(player)
	if p := st.player(player); p != nil {
		before.Player, before.In = *p, true
	} else {
		rating := StartRating
		if r, err := b.store.RatingOf(ctx, player); err == nil && r != nil {
			rating = r.Rating
		}
		op = opAdd(TPlayer{ID: player, Rating: rating, CheckedIn: true})
	}
	after, msg := PlanChange(st, b.now(), op)
	if msg != "" {
		return msg, row
	}
	text, h, comps := memberPrompt(st, after, player, mod, b.tName(g.GuildID))
	if h != hash {
		return text, comps
	}
	after.T.why = mention(player) + " is in it"
	if msg := b.applyChange(ctx, st, after); msg != "" {
		return msg, row
	}
	what := "added %s to"
	if before.In {
		what = "put %s back into"
	}
	id := b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTAdd, Target: strconv.FormatInt(tid, 10), A: player,
		Before: &ActSnap{TP: &before}, After: &ActSnap{TP: &TPlayerSnap{TID: tid, Player: *after.player(player), In: true}}},
		withLines(fmt.Sprintf("%s "+what+" **%s** (after the start).", mention(mod), mention(player), escapeName(st.T.Name)), PlanLines(st, after, -1, mention)))
	return mention(player) + " is in **" + escapeName(st.T.Name) + "** now.", withUndo(row, id)
}

// swapSeeds: two players of a running bracket change places; hash as in setResult ("" = ask first). Caller holds b.mu.
func (b *Bot) swapSeeds(ctx context.Context, g *GuildConfig, mod string, tid int64, x, y, hash string) (string, []discordgo.MessageComponent) {
	row := tcardRowT(tid, mod)
	st, msg := b.startedT(ctx, g, tid)
	if msg == "" && st.T.Format != FormatDoubleElim {
		msg = "After the start, seeds only matter in a double elimination."
	}
	if msg != "" {
		return msg, row
	}
	after, msg := PlanChange(st, b.now(), opSwapSeeds(x, y))
	if msg != "" {
		return msg, row
	}
	name := b.tName(g.GuildID)
	lines := PlanLines(st, after, -1, name)
	if h := planHash(lines); h != hash {
		return withLines(fmt.Sprintf("**Swap the places of %s and %s in the bracket?**", name(x), name(y)), lines),
			confirmRow("Yes, swap them", discordgo.PrimaryButton, fmt.Sprintf("%ssw:%d:%s:%s:%s:%s", b59Prefix, tid, x, y, h, mod), "Don't change it", keepT(tid, mod))
	}
	after.T.why = "two players swapped places"
	if msg := b.applyChange(ctx, st, after); msg != "" {
		return msg, row
	}
	id := b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTSeeds, Target: strconv.FormatInt(tid, 10), A: x, B: y,
		Before: seedSnap(&st.T, st.Ps), After: seedSnap(&after.T, after.Ps)},
		withLines(fmt.Sprintf("%s swapped the places of %s and %s in **%s**.", mention(mod), mention(x), mention(y), escapeName(st.T.Name)), PlanLines(st, after, -1, mention)))
	return fmt.Sprintf("%s and %s have swapped places.", mention(x), mention(y)), withUndo(row, id)
}

func seedSnap(t *Tournament, ps []TPlayer) *ActSnap {
	s := &TSeedsSnap{TID: t.ID, Seeding: t.Seeding}
	for _, p := range SeedPlayers(ps, "manual", nil) {
		s.IDs = append(s.IDs, p.ID)
	}
	return &ActSnap{TSeeds: s}
}

// setSeeding: before the start: how the players are seeded; ids = the order for "manual". undo: the mod action. Caller holds b.mu.
func (b *Bot) setSeeding(ctx context.Context, g *GuildConfig, mod string, tid int64, seeding string, move string, place int) (note string, undo int64) {
	t, msg := b.cardTournament(ctx, g, tid, TStateSignup, TStateCheckIn)
	if msg != "" {
		return msg, 0
	}
	ps, err := b.store.Players(ctx, tid)
	if err != nil {
		return "Couldn't read the tournament. Try again.", 0
	}
	before := seedSnap(t, ps)
	what := map[string]string{"elo": "seeded by rating", "random": "random seeds"}[seeding]
	if seeding == "manual" {
		order := SeedPlayers(ps, t.Seeding, nil)
		if t.Seeding == "random" {
			order = SeedPlayers(ps, "elo", nil)
		}
		from := -1
		for k, p := range order {
			if p.ID == move {
				from = k
			}
		}
		if from < 0 || place < 1 || place > len(order) {
			return "Pick a player and a place.", 0
		}
		p := order[from]
		order = append(order[:from:from], order[from+1:]...)
		order = append(order[:place-1:place-1], append([]TPlayer{p}, order[place-1:]...)...)
		for k := range order {
			order[k].Seed = k + 1
		}
		ps = order
		what = fmt.Sprintf("%s is seed %d", mention(move), place)
	}
	t.Seeding = seeding
	st, err := b.loadT(ctx, t)
	if err != nil {
		return "Couldn't read the tournament. Try again.", 0
	}
	st.Ps = ps
	if err := b.store.SaveTState(ctx, st); err != nil {
		log.Printf("tournament %d seeds: %v", tid, err)
		return "Couldn't save that. Try again.", 0
	}
	undo = b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTSeeds, Target: strconv.FormatInt(tid, 10), A: move, Before: before, After: seedSnap(t, ps)},
		fmt.Sprintf("%s changed the seeds of **%s**: %s.", mention(mod), escapeName(t.Name), what))
	return "Saved: " + what + ".", undo
}

// ---------------------------------------------------------------- the whole tournament: undo of start, check-in and cancel

// fullSnap: t as it is now, before a change of its state (nil = it can't be read; the change then has no Undo).
func (b *Bot) fullSnap(ctx context.Context, t *Tournament) *ActSnap {
	st, err := b.loadT(ctx, t)
	if err != nil {
		log.Printf("tournament %d: read for undo: %v", t.ID, err)
		return nil
	}
	fin, _ := b.store.Meta(ctx, finishKey(t.ID))
	return &ActSnap{TFull: &TFullSnap{T: st.T, Players: st.Ps, Sets: st.Ms, StartsAt: b.startsAt(ctx, t), Finish: fin}}
}

// sameBracket: cur and the snapshot want are of the same start (or both of before it).
func sameBracket(cur *Tournament, want TFullSnap) bool {
	return cur.StartedAt.Truncate(time.Microsecond).Equal(want.T.StartedAt.Truncate(time.Microsecond))
}

// undoStateRefusal: why the undo of a start, a check-in or a cancel can't do anything ("" = it can).
func undoStateRefusal(cur *Tournament, want TFullSnap) string {
	name := "**" + escapeName(cur.Name) + "**"
	switch {
	case !sameBracket(cur, want):
		return ""
	case cur.State == want.T.State:
		return name + " is already how it was then (" + stateWord(cur.State) + "), so there's nothing to undo."
	case cur.State == TStateFinished:
		return name + " has ended since, so this can't be undone."
	}
	return ""
}

// backBefore: cur as it is before its start, in the state of want: the bracket goes. Who left since stays out; people and settings
// that were added or changed since stay. The start left out who hadn't checked in: they are on the list again.
func backBefore(cur TState, want TFullSnap, now time.Time) TState {
	st := cur.clone()
	t, w := &st.T, &want.T
	started := !cur.T.StartedAt.IsZero()
	st.Ms, st.Ps, st.Champ = nil, nil, ""
	t.State, t.Round, t.StartedAt, t.FinishedAt, t.Champion = w.State, w.Round, time.Time{}, w.FinishedAt, ""
	t.AutoFrom = now // it doesn't start by itself again at a time that has passed
	t.CheckInEnds, t.CheckInChannel, t.CheckInMsg = w.CheckInEnds, w.CheckInChannel, w.CheckInMsg
	if n := len(want.Players); started && w.SwissRounds == 0 {
		if w.State == TStateCheckIn {
			n = len(CheckedIn(want.Players))
		}
		if t.SwissRounds == SwissRounds(n) {
			t.SwissRounds = 0 // the start worked it out
		}
	}
	seed, listed := map[string]int{}, map[string]bool{}
	for _, p := range want.Players {
		seed[p.ID] = p.Seed
	}
	for _, p := range cur.Ps {
		listed[p.ID] = true
		if p.Dropped {
			continue
		}
		if started {
			p.Seed = seed[p.ID]
		}
		p.CheckedIn = p.CheckedIn && w.State != TStateSignup
		st.Ps = append(st.Ps, p)
	}
	for _, p := range want.Players {
		if started && w.State == TStateCheckIn && !p.CheckedIn && !listed[p.ID] {
			st.Ps = append(st.Ps, p)
		}
	}
	return st
}

// sinceThen: base, a bracket that is back after its start was undone, with what changed in cur meanwhile: who left is out, who came
// is in, and the settings are the ones of now.
func sinceThen(base, cur TState, now time.Time, sessions map[int][]*Match) (TState, bool) {
	st, changed := base, false
	do := func(op TOp) {
		if x, msg := PlanChange(st, now, op); msg == "" {
			st, changed = x, true
		}
	}
	in := map[string]bool{}
	for _, p := range cur.Ps {
		in[p.ID] = !p.Dropped
	}
	for _, p := range base.Ps {
		if !p.Dropped && !in[p.ID] {
			do(opDrop(p.ID))
		}
	}
	for _, p := range cur.Ps {
		if !p.Dropped && st.player(p.ID) == nil {
			do(opAdd(TPlayer{ID: p.ID, Rating: p.Rating, CheckedIn: true}))
		}
	}
	c := confOf(&cur.T, time.Time{})
	if c.SwissRounds == 0 {
		c.SwissRounds = st.T.SwissRounds
	}
	if x, msg := PlanChange(st, now, opConf(c, sessions)); msg == "" && !SameConf(confOf(&x.T, time.Time{}), confOf(&st.T, time.Time{})) {
		st, changed = x, true
	}
	return st, changed
}

// restoreFull takes a start, a check-in or a cancel back (cur = as it is now, want = as it was): the bracket and the state only.
// Matches of a bracket that goes are kept in det. Its bracket post stays. Caller holds b.mu.
func (b *Bot) restoreFull(ctx context.Context, cur TState, want TFullSnap) (det []int64, msg string) {
	now, same := b.now(), sameBracket(&cur.T, want)
	st := TState{T: want.T, Ps: want.Players, Ms: want.Sets}.clone()
	switch {
	case want.T.StartedAt.IsZero():
		st = backBefore(cur, want, now)
	case same:
		st = cur.clone()
		st.T.State, st.T.FinishedAt, st.T.Champion = want.T.State, want.T.FinishedAt, want.T.Champion
	}
	t := &st.T
	t.ID, t.GuildID, t.BracketChannel, t.BracketMsg = cur.T.ID, cur.T.GuildID, cur.T.BracketChannel, cur.T.BracketMsg
	if t.State == TStateCheckIn && !t.CheckInEnds.After(now) {
		t.CheckInEnds = now.Add(time.Duration(max(t.CheckInMinutes, 5)) * time.Minute)
	}
	if t.State == TStateRunning { // it stood still
		for _, m := range st.Ms {
			m.MsgHash = "" // the post is written again
			if m.State == TMPlayable {
				m.PlayableAt, m.Deadline, m.Flagged, m.NoShowFlagged, m.RemindHalf, m.RemindHour, m.ReadyA, m.ReadyB = time.Time{}, time.Time{}, false, false, false, false, false, false
			}
		}
	}
	if err := b.store.SaveTState(ctx, st); err != nil {
		log.Printf("tournament %d: restore: %v", t.ID, err)
		return nil, "Couldn't save that. Try again."
	}
	if !same {
		var err error
		if det, err = b.store.DetachSessions(ctx, t.ID); err != nil {
			log.Printf("tournament %d: take its matches off: %v", t.ID, err)
		}
		if len(want.Detached) > 0 {
			if err := b.store.AttachSessions(ctx, t.ID, want.Detached); err != nil {
				log.Printf("tournament %d: put its matches back: %v", t.ID, err)
			}
		}
		// The other bracket's end and champion go with it.
		b.dropCancelledChampion(ctx, &cur.T)
		if want.Finish == "" {
			err = b.store.DeleteMeta(ctx, finishKey(t.ID))
		} else {
			err = b.store.SetMeta(ctx, finishKey(t.ID), want.Finish)
		}
		if err != nil {
			log.Printf("tournament %d: its end: %v", t.ID, err)
		}
		if t.State == TStateFinished {
			b.giveChampionIfNewest(ctx, t)
		}
	}
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	b.markChanged(changedPosts(cur.Ms, st.Ms))
	if cur.T.CheckInMsg != "" && t.State != TStateCheckIn { // no Check in button any more
		b.closeCheckInPost(&cur.T, st.Ps, t.State)
	}
	switch t.State {
	case TStateRunning:
		if !same {
			ss, err := b.store.TournamentSessions(ctx, t.ID)
			if err != nil {
				log.Printf("tournament %d: its matches: %v", t.ID, err)
			}
			if x, changed := sinceThen(st, cur, now, ss); changed && b.applyChange(bctx, st, x) == "" {
				return det, ""
			}
		}
		b.advance(bctx, t)
	case TStateCancelled:
		b.closeCancelled(bctx, t)
		if same {
			b.dropCancelledChampion(bctx, t)
		}
		b.renderTournament(bctx, t)
	default:
		for key, at := range map[string]time.Time{"signups_closed": t.SignupDeadline, "start_due": b.startsAt(ctx, t)} {
			if b.timeCame(ctx, key, t.ID, at) { // no note for what the mod has just undone
				b.timeSeen(ctx, key, t.ID, at)
			}
		}
		b.refreshTournamentPosts(bctx, t)
	}
	return det, ""
}

// closeCheckInPost: t's check-in post in state, without its button.
func (b *Bot) closeCheckInPost(t *Tournament, ps []TPlayer, state string) {
	cp := *t
	cp.State = state
	text, empty := CheckInText(&cp, ps), []discordgo.MessageComponent{}
	if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.CheckInMsg, Channel: t.CheckInChannel, Content: &text,
		Components: &empty, AllowedMentions: noMentions()}); err != nil {
		log.Printf("check-in edit %d: %v", t.ID, err)
	}
}

// ---------------------------------------------------------------- Undo

// undoFor: whether member may undo a: a mod, or for a tournament everybody who may run one.
func undoFor(g *GuildConfig, member *discordgo.Member, a ModAction) bool {
	return CanModerate(g, member) || tournamentKind[a.Kind] && CanRunTournament(g, member)
}

// undoneRow: the way back to the tournament an undo was about (nil = another kind of action, or another server's).
func undoneRow(g *GuildConfig, a ModAction, mod string) []discordgo.MessageComponent {
	tid, _ := strconv.ParseInt(a.Target, 10, 64)
	if !tournamentKind[a.Kind] || a.Guild != g.GuildID || tid <= 0 {
		return nil
	}
	return tcardRowT(tid, mod)
}

// undoPrompt: UndoButtons for a; Keep it leads back to a's tournament.
func undoPrompt(g *GuildConfig, a ModAction, mod string) []discordgo.MessageComponent {
	comps := UndoButtons(a.ID, mod)
	if undoneRow(g, a, mod) != nil {
		tid, _ := strconv.ParseInt(a.Target, 10, 64)
		row := comps[0].(discordgo.ActionsRow)
		keep := row.Components[1].(discordgo.Button)
		keep.CustomID = keepT(tid, mod)
		row.Components[1] = keep
	}
	return comps
}

func stateWord(s string) string {
	return map[string]string{TStateSignup: "sign-ups", TStateCheckIn: "check-in", TStateRunning: "running", TStateFinished: "finished", TStateCancelled: "cancelled"}[s]
}

// wasIn: the player was playing in the tournament (not out).
func (p *TPlayerSnap) wasIn() bool { return p.In && !p.Player.Dropped }

// undoneConf: cur with the settings that an edit changed (before → after) put back; what was changed since otherwise stays.
func undoneConf(cur, before, after TConfSnap) TConfSnap {
	str := func(c *string, b, a string) {
		if a != b {
			*c = b
		}
	}
	str(&cur.Name, before.Name, after.Name)
	str(&cur.Format, before.Format, after.Format)
	str(&cur.TierLimit, before.TierLimit, after.TierLimit)
	if after.BestOf != before.BestOf {
		cur.BestOf = before.BestOf
	}
	for _, o := range tOptions {
		if was := o.get(&before); was != o.get(&after) {
			o.set(&cur, was)
		}
	}
	if !sameTime(before.Deadline, after.Deadline) {
		cur.Deadline = before.Deadline
	}
	if !sameTime(before.StartsAt, after.StartsAt) {
		cur.StartsAt = before.StartsAt
	}
	return cur
}

// undoStarted: the operation that undoes a in started tournament st (key: the set it is about, -1 = none). op nil: not that kind
// of action.
func (b *Bot) undoStarted(ctx context.Context, a ModAction, st TState, mod string) (op TOp, key int, msg string) {
	if a.Before == nil {
		return nil, -1, ""
	}
	switch s := a.Before; {
	case a.Kind == ActTResult && s.TRes != nil:
		all, err := b.store.SetSessions(ctx, st.T.ID, s.TRes.Key)
		if err != nil {
			return nil, -1, "Couldn't read the matches. Try again."
		}
		return opPut(s.TRes.Key, s.TRes.Res, all), s.TRes.Key, ""
	case (a.Kind == ActTAdd || a.Kind == ActTRemove) && s.TP != nil:
		switch p := st.player(a.A); {
		case s.TP.wasIn() && p == nil:
			return opAdd(s.TP.Player), -1, ""
		case s.TP.wasIn():
			return opBack(a.A), -1, ""
		case s.TP.In:
			return opDrop(a.A), -1, ""
		}
		return opUnadd(a.A), -1, ""
	case a.Kind == ActTEdit && s.TConf != nil && a.After != nil && a.After.TConf != nil:
		ss, err := b.store.TournamentSessions(ctx, st.T.ID)
		if err != nil {
			return nil, -1, "Couldn't read the matches. Try again."
		}
		return opConf(undoneConf(confOf(&st.T, b.startsAt(ctx, &st.T)), *s.TConf, *a.After.TConf), ss), -1, ""
	case a.Kind == ActTSeeds && s.TSeeds != nil:
		if st.T.Format != FormatDoubleElim || a.B == "" {
			return nil, -1, "**" + escapeName(st.T.Name) + "** has started since. Undo its start first, or swap players on the tournament card."
		}
		return opSwapSeeds(a.A, a.B), -1, ""
	}
	return nil, -1, ""
}

// undoEditRefusal: why the undo of an edit can't do anything: cur the settings of now, want what it would put back, got what of that
// can still change ("" = something does).
func undoEditRefusal(t *Tournament, cur, want, got TConfSnap) string {
	switch {
	case SameConf(cur, want):
		return "**" + escapeName(t.Name) + "** has those settings already, so there's nothing to undo."
	case SameConf(cur, got):
		return "**" + escapeName(t.Name) + "** has started since, so those settings stay. Undo its start first."
	}
	return ""
}

// moreTimeRefusal: why the undo of more time isn't possible any more.
func moreTimeRefusal(st TState, a ModAction) string {
	s, now := a.Before.TSet, a.After.TSet
	if s == nil || now == nil || s.Key < 0 || s.Key >= len(st.Ms) || st.T.State != TStateRunning || st.Ms[s.Key].State != TMPlayable {
		return "That set isn't open any more, so its time no longer matters."
	}
	if m := st.Ms[s.Key]; !samePair(m.A, m.B, a.A, a.B) || !sameTime(m.Deadline, now.Deadline) || m.MoreTime != now.MoreTime {
		return "That set has other players or another time by now, so this can't be undone."
	}
	return ""
}

// undoTournamentLines: what else an undo of a changes, for its prompt; no != "": it can't be undone, and why.
func (b *Bot) undoTournamentLines(ctx context.Context, g *GuildConfig, a ModAction, mod string) (lines []string, no string) {
	if !tournamentKind[a.Kind] || a.Guild != g.GuildID || a.Before == nil || a.After == nil {
		return nil, ""
	}
	tid, _ := strconv.ParseInt(a.Target, 10, 64)
	t, err := b.store.Tournament(ctx, tid)
	if err != nil {
		return nil, "That tournament can't be found."
	}
	st, err := b.loadT(ctx, t)
	if err != nil {
		return nil, "Couldn't read the tournament. Try again."
	}
	if a.Kind == ActTState {
		if a.Before.TFull == nil {
			return nil, "That action can't be undone with a button."
		}
		want := *a.Before.TFull
		if s := want.T.State; g.TournamentsOff && s != TStateFinished && s != TStateCancelled { // it would be open again
			return nil, TournamentsOffText
		}
		if no = undoStateRefusal(t, want); no != "" {
			return nil, no
		}
		n := 0
		for _, m := range st.Ms {
			if m.played() {
				n++
			}
		}
		if n > 0 && !sameBracket(t, want) {
			lines = append(lines, plural(n, "result goes", "results go")+" with the bracket. To get them back, undo the undo in the mod log.")
		}
		if want.T.StartedAt.IsZero() && t.State != TStateCancelled {
			lines = append(lines, plural(len(backBefore(st, want, b.now()).Ps), "player stays", "players stay")+" on the list. Who left since stays out.")
		}
		return lines, ""
	}
	if t.State == TStateCancelled {
		return nil, "**" + escapeName(t.Name) + "** was cancelled. Undo that first."
	}
	if a.Kind == ActTMoreTime {
		return nil, moreTimeRefusal(st, a)
	}
	edit := a.Kind == ActTEdit && a.Before.TConf != nil && a.After.TConf != nil
	cur := confOf(t, b.startsAt(ctx, t))
	var want TConfSnap
	if edit {
		want = undoneConf(cur, *a.Before.TConf, *a.After.TConf)
	}
	if t.State != TStateRunning && t.State != TStateFinished {
		if edit {
			no = undoEditRefusal(t, cur, want, want)
		}
		return nil, no
	}
	op, key, no := b.undoStarted(ctx, a, st, mod)
	if no != "" || op == nil {
		if no == "" {
			no = "**" + escapeName(t.Name) + "** has started since, so that no longer matters."
		}
		return nil, no
	}
	after, no := PlanChange(st, b.now(), op)
	if no != "" {
		return nil, no
	}
	if a.Kind == ActTResult && a.After.TRes != nil { // PlanLines leaves this set out: it is the one that is asked about
		m, _ := setAt(&st, key)
		was := *m
		was.put(a.After.TRes.Res)
		if !sameResult(m, &was) {
			lines = append(lines, fmt.Sprintf("Set %d was changed again since. That newer result goes too: %s.", key+1, setResultText(m, b.tName(g.GuildID))))
		}
	}
	if edit {
		got := confOf(&after.T, cur.StartsAt)
		if no = undoEditRefusal(t, cur, want, got); no != "" {
			return nil, no
		}
		if !SameConf(want, got) {
			lines = append(lines, "What only counts before the start stays as it is.")
		}
	}
	return append(lines, PlanLines(st, after, key, b.tName(g.GuildID))...), ""
}

// undoTournament puts a tournament action back (msg "" = done, else why not) and returns the undo as an action that can itself
// be undone. Only in the tournament's own server. What was changed since otherwise stays.
func (b *Bot) undoTournament(ctx context.Context, g *GuildConfig, a ModAction, mod string) (string, *ModAction) {
	if a.Before == nil || a.After == nil {
		return "That action can't be undone with a button.", nil
	}
	if a.Guild != g.GuildID {
		return "That's another server's tournament: undo it there.", nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	tid, _ := strconv.ParseInt(a.Target, 10, 64)
	t, err := b.store.Tournament(ctx, tid)
	if err != nil {
		return "That tournament can't be found.", nil
	}
	redo := &ModAction{Kind: a.Kind, Target: a.Target, A: a.A, B: a.B, Before: a.After, After: a.Before}
	st, err := b.loadT(ctx, t)
	if err != nil {
		return "Couldn't read the tournament. Try again.", nil
	}
	if _, no := b.undoTournamentLines(ctx, g, a, mod); no != "" {
		return no, nil
	}
	if a.Kind == ActTState {
		if a.Before.TFull == nil {
			return "That action can't be undone with a button.", nil
		}
		now := b.fullSnap(ctx, t)
		det, msg := b.restoreFull(ctx, st, *a.Before.TFull)
		if msg != "" || now == nil {
			return msg, nil
		}
		now.TFull.Detached = det
		redo.Before, redo.After = now, &ActSnap{}
		return "", redo
	}
	if a.Kind == ActTMoreTime {
		return b.undoMoreTime(ctx, st, a), redo
	}
	if t.State == TStateRunning || t.State == TStateFinished {
		op, key, msg := b.undoStarted(ctx, a, st, mod)
		if msg != "" {
			return msg, nil
		}
		if op == nil {
			return "**" + escapeName(t.Name) + "** has started since, so that no longer matters.", nil
		}
		after, msg := PlanChange(st, b.now(), op)
		if msg != "" {
			return msg, nil
		}
		after.T.why = map[string]string{ActTResult: "a match was fixed", ActTRemove: mention(a.A) + " is in it again", ActTAdd: mention(a.A) + " was taken off",
			ActTEdit: "its settings were changed", ActTSeeds: "two players swapped places"}[a.Kind]
		if msg := b.applyChange(ctx, st, after); msg != "" {
			return msg, nil
		}
		switch a.Kind {
		case ActTResult:
			redo.Before, redo.After = resSnap(&st.T, st.Ms[key]), resSnap(&after.T, after.Ms[key])
		case ActTAdd, ActTRemove:
			redo.Before, redo.After = &ActSnap{TP: playerSnap(st, a.A)}, &ActSnap{TP: playerSnap(after, a.A)}
		}
		return "", redo
	}
	if msg := b.undoBeforeStart(ctx, st, a, mod); msg != "" {
		return msg, nil
	}
	if cur, err := b.store.Tournament(ctx, t.ID); err == nil {
		t = cur
	}
	b.refreshTournamentPosts(ctx, t)
	return "", redo
}

func playerSnap(s TState, id string) *TPlayerSnap {
	if p := s.player(id); p != nil {
		return &TPlayerSnap{TID: s.T.ID, Player: *p, In: true}
	}
	return &TPlayerSnap{TID: s.T.ID, Player: TPlayer{ID: id}}
}

// undoBeforeStart: a settings, player, check-in or seeds action of a tournament that hasn't started.
func (b *Bot) undoBeforeStart(ctx context.Context, st TState, a ModAction, mod string) string {
	t := &st.T
	const failed = "Couldn't save that. Try again."
	switch a.Kind {
	case ActTEdit:
		if a.Before.TConf == nil || a.After.TConf == nil {
			return "That action can't be undone with a button."
		}
		e, err := b.store.TournamentEvent(ctx, t.ID)
		if err != nil {
			return "Couldn't read the tournament. Try again."
		}
		was := undoneConf(confOf(t, e.StartsAt), *a.Before.TConf, *a.After.TConf)
		t.AutoFrom = autoFrom(confOf(t, e.StartsAt), was, b.now())
		was.apply(t)
		if err := b.store.UpdateTournamentSettings(ctx, t); err != nil {
			return failed
		}
		if !sameTime(e.StartsAt, was.StartsAt) {
			e.StartsAt = was.StartsAt
			_ = b.store.SaveTournamentEvent(ctx, e)
		}
	case ActTSeeds:
		if a.Before.TSeeds == nil {
			return "That action can't be undone with a button."
		}
		at := map[string]int{}
		for k, id := range a.Before.TSeeds.IDs {
			at[id] = k + 1
		}
		for k := range st.Ps {
			st.Ps[k].Seed = at[st.Ps[k].ID]
		}
		t.Seeding = a.Before.TSeeds.Seeding
		if err := b.store.SaveTState(ctx, st); err != nil {
			return failed
		}
	case ActTAdd, ActTRemove, ActTCheckIn:
		if a.Before.TP == nil {
			return "That action can't be undone with a button."
		}
		cur, was := st.player(a.A), a.Before.TP
		var err error
		switch {
		case a.Kind == ActTCheckIn && cur == nil:
			return mention(a.A) + " isn't in this tournament any more."
		case a.Kind == ActTCheckIn:
			_, err = b.store.SetCheckedIn(ctx, t.ID, a.A, was.Player.CheckedIn)
		case was.wasIn() == (cur != nil):
			return mention(a.A) + " is " + map[bool]string{true: "in", false: "off"}[cur != nil] + " the list already."
		case was.wasIn():
			_, err = b.store.AddPlayerChecked(ctx, t.ID, a.A, was.Player.Rating, was.Player.CheckedIn && t.State == TStateCheckIn)
		default:
			_, err = b.store.RemovePlayer(ctx, t.ID, a.A)
		}
		if err != nil {
			log.Printf("tournament %d undo: %v", t.ID, err)
			return failed
		}
	default:
		return "**" + escapeName(t.Name) + "** hasn't started any more, so that no longer matters."
	}
	return ""
}

// undoMoreTime: a set's old time comes back (moreTimeRefusal has been asked).
func (b *Bot) undoMoreTime(ctx context.Context, st TState, a ModAction) string {
	s := a.Before.TSet
	m := st.Ms[s.Key]
	m.Deadline, m.Flagged, m.NoShowFlagged, m.TieFlagged = s.Deadline, s.Flagged, s.NoShowFlagged, s.TieFlagged
	m.RemindHalf, m.RemindHour, m.MoreTime = s.RemindHalf, s.RemindHour, s.MoreTime
	if err := b.store.SaveTMatches(ctx, st.T.ID, st.Ms); err != nil {
		return "Couldn't save that. Try again."
	}
	b.postPairings(ctx, &st.T, st.Ms)
	b.pokeDashboard()
	return ""
}
