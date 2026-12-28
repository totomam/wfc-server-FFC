package main

import (
	"context"
	"log"
	"strconv"
	"time"
)

// Batch 177 (owner 2026-12-21: "backfill results when a player links Discord later"): once both players of an older match are
// linked, the match is added to their match list and casual record, with what the game server saw. Like every casual match it
// is not posted, asks for no score, pings nobody and gives no rating or XP. Only matches the server recorded and replayed.
//
// The server's battle list names both players' accounts as they are linked now, so the older part of it is read again after a
// link and at the start. Running it twice changes nothing.

const pastPage = 100

// pastTick runs pastBattles when it is due (a new link, or the start); a failed run is due again.
func (b *Bot) pastTick() {
	if !b.pastDue.Swap(false) {
		return
	}
	n, err := b.pastBattles()
	if err != nil {
		log.Printf("older battles: %v (tried again)", err)
		b.pastDue.Store(true)
	}
	if n > 0 {
		log.Printf("older battles: %d match(es) added to the players' lists", n)
	}
}

// pastBattles adds the older matches of linked players that the bot doesn't have; n = matches added.
func (b *Bot) pastBattles() (n int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	want, err := b.pastWanted(ctx)
	if err != nil || len(want) == 0 {
		return 0, err
	}
	games := map[int64][]ServerGame{}
	for after := int64(0); ; {
		gs, err := b.api.BattleResults(ctx, after, serverResultsPage)
		if err != nil {
			return 0, err
		}
		for _, g := range gs {
			if g.SessionID != nil && want[*g.SessionID] != nil {
				games[*g.SessionID] = append(games[*g.SessionID], g)
			}
			after = max(after, g.Seq)
		}
		if len(gs) < serverResultsPage {
			break
		}
	}
	for id, gs := range games {
		if err := b.addPast(want[id], gs); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// pastWanted: the sessions the battle poll has passed whose two players are linked to different accounts and that the bot
// doesn't have (or has as a casual match without the server's results).
func (b *Bot) pastWanted(ctx context.Context) (map[int64]*Match, error) {
	cur, err := b.store.Meta(ctx, "battle_cursor")
	if err != nil {
		return nil, err
	}
	end, _ := strconv.ParseInt(cur, 10, 64)
	want := map[int64]*Match{}
	for after := int64(0); after < end; {
		bs, err := b.api.Battles(ctx, after, pastPage)
		if err != nil {
			return nil, err
		}
		for _, sb := range bs {
			after = max(after, sb.ID)
			if sb.ID > end || sb.HostDiscord == "" || sb.GuestDiscord == "" || sb.HostDiscord == sb.GuestDiscord {
				continue
			}
			if m := NewMatch(sb); m.Report.State != StateSkipped { // not too short, nobody banned
				m.Report.State, m.SkipReason = StateSkipped, SkipCasual
				want[sb.ID] = m
			}
		}
		if len(bs) < pastPage {
			break
		}
	}
	rows, err := b.store.pool.Query(ctx, `SELECT id FROM matches WHERE NOT (skip_reason = $1 AND server_saw = '')`, SkipCasual)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		delete(want, id)
	}
	return want, rows.Err()
}

// addPast stores m (casual) with the server's battles gs.
func (b *Bot) addPast(m *Match, gs []ServerGame) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	if _, err := b.store.InsertMatch(ctx, m); err != nil {
		return err
	}
	for _, g := range gs {
		if _, err := b.store.SaveServerGame(ctx, m, g); err != nil {
			return err
		}
	}
	return nil
}
