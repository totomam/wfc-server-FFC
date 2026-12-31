package main

import (
	"context"
	"log"
	"time"
)

// recountOpenSets (once, at the start): an open set whose matches say something else than the set does gets their result. A stop
// between saving a match and updating its set left that behind, and nothing else looks at a set again (batch 198).
func (b *Bot) recountOpenSets() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ts, err := b.store.RunningTournaments(ctx)
	if err != nil {
		log.Printf("open sets: %v", err)
		return
	}
	for _, t := range ts {
		ms, err := b.store.TMatches(ctx, t.ID)
		if err != nil {
			log.Printf("open sets of tournament %d: %v", t.ID, err)
			continue
		}
		for _, m := range ms {
			if m.State == TMPlayable {
				b.recountOpenSet(ctx, t.ID, m.Key)
			}
		}
	}
}

func (b *Bot) recountOpenSet(ctx context.Context, tid int64, key int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, err := b.store.Tournament(ctx, tid)
	if err != nil || t.State != TStateRunning {
		return
	}
	st, err := b.loadT(ctx, t)
	if err != nil || key >= len(st.Ms) || st.Ms[key].State != TMPlayable {
		return
	}
	set := st.Ms[key]
	all, err := b.store.SetSessions(ctx, tid, key)
	if err != nil {
		log.Printf("tournament %d set %d: matches: %v", tid, key+1, err)
		return
	}
	var last *Match
	for _, m := range all {
		if len(setSessions(set.A, set.B, set.CountsFrom, []*Match{m})) > 0 {
			last = m
		}
	}
	if last == nil {
		return
	}
	aw, bw, winner, tie, _ := RecomputeSet(t.bo(set), set.A, setSessions(set.A, set.B, set.CountsFrom, all))
	if winner == "" && aw == set.AWins && bw == set.BWins && (!tie || set.TieFlagged) {
		return
	}
	log.Printf("tournament %d set %d: its matches say %d–%d, the set %d–%d: counted again", tid, key+1, aw, bw, set.AWins, set.BWins)
	b.onTournamentSession(ctx, last, false)
}
