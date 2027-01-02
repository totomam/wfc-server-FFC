package main

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"
)

// Batch 177 (bot overhaul step 4), batch 198: a match becomes final by itself with the score the game server saw, as soon as all its
// battles are there: knockouts, give-ups and a console that vanished (Report.ServerFinal). What the players answered before doesn't
// matter. A player who doesn't agree contests the result (contest.go). A match in which no battle was played ends without a post.
//
// The players are asked for the score only when the server can't tell it: a battle without a result (both left at the same
// moment, a problem in the replay), or no recording. The post waits for the result (holdPost), so normally it is the result.
//
// Config "server_finals":
//
//	"on"    (default) always
//	"off"   never: the players answer, and see the server's score (serverclaim.go)
//	"auto"  once at least serverFinalsProof matches that the players or a mod decided have the score the server saw,
//	        and none has another one. A match that ends differently later stops it again, also a finished one that was
//	        corrected or cancelled after a player contested it. Then only "on" starts it again (or a mod correcting the
//	        match that differed). Until then as "off".
type Batch177 struct {
	ServerFinals string `json:"server_finals,omitempty"`
}

const (
	ServerFinalsOff  = "off"
	ServerFinalsAuto = "auto"
	ServerFinalsOn   = "on"

	serverFinalsProof = 10

	FinalByServer = "server" // the game server's replay decided the score

	EventServerFinal = "server_final"
)

func (c *Config) validateBatch177() []error {
	if c.ServerFinals != "" && !slices.Contains([]string{ServerFinalsOff, ServerFinalsAuto, ServerFinalsOn}, c.ServerFinals) {
		return []error{errors.New(`server_finals must be "off", "auto" or "on"`)}
	}
	return nil
}

// ServerProof: how many decided matches agree with the server's score, and how many don't (see the top of this file). Its own
// finals prove nothing, so they only count when a mod changed them.
func (s *Store) ServerProof(ctx context.Context) (agree, differ int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'final' AND final_by <> $1 AND server_check LIKE 'agree %'),
		count(*) FILTER (WHERE state = 'final' AND server_check LIKE 'differ %' OR (state = 'void' OR state = 'final' AND outcome = 'dnf' AND final_by LIKE 'mod:%')
			AND disputed_by <> '' AND server_shown <> '')
		FROM matches`, FinalByServer).Scan(&agree, &differ)
	return agree, differ, err
}

// serverFinalsOn: whether matches may become final by the server's score now.
func (b *Bot) serverFinalsOn(ctx context.Context) bool {
	switch b.cfg().ServerFinals {
	case ServerFinalsOff:
		return false
	case ServerFinalsOn, "":
		return true
	}
	agree, differ, err := b.store.ServerProof(ctx)
	if err != nil {
		log.Printf("server finals: %v", err)
		return false
	}
	return agree >= serverFinalsProof && differ == 0
}

// serverFinal makes match m final with the server's result when it may, and gives a match that already is final that
// way the score of newer results. true = m.Report changed. Under b.mu, with m.ServerShown settled.
func (b *Bot) serverFinal(ctx context.Context, m *Match) bool {
	r := &m.Report
	claim, ok := ServerClaim(m, "")
	if m.ServerShown == sawNoBattle && m.ServerSaw == sawNoBattle {
		claim, ok = ClaimDNF, true
	}
	if !ok {
		return false
	}
	if r.State == StateFinal && r.FinalBy == FinalByServer {
		was := r.Outcome
		r.Outcome = claim
		if r.ContestOpen() && (claim == r.ContestClaim || SameScore(claim, r.ContestClaim)) {
			r.ContestState = ContestAgreed // the player was right
		}
		return was != claim
	}
	return r.State != StateFinal && b.serverFinalsOn(ctx) && r.ServerFinal(claim, b.now())
}

// noBattlePlayed: the server saw that no battle started in m.
func noBattlePlayed(m *Match) bool {
	return m.Report.State == StateFinal && m.Report.FinalBy == FinalByServer && m.Report.Outcome == ClaimDNF
}

// postHold: how long after a match its post waits for the server's result. startHold: how long after the bot's start every new post
// waits: nothing was read yet, and the results of matches from while it was away follow within seconds.
const (
	postHold  = 3 * time.Minute
	startHold = time.Minute
)

// holdPost: the post of m waits for the server's result. Not when there is no recording, when the server's results couldn't be
// read for a minute, or when they are there.
func (b *Bot) holdPost(ctx context.Context, m *Match) bool {
	if m.Report.State != StatePending || m.ID < 0 || m.NoRecord || m.ServerSaw != "" && m.ServerShown == m.ServerSaw {
		return false
	}
	if !m.Posted && !b.started.IsZero() && b.now().Before(b.started.Add(startHold)) {
		return b.serverFinalsOn(ctx)
	}
	if !b.now().Before(m.EndedAt.Add(postHold)) {
		return false
	}
	read := b.resultsRead.Load()
	return read != nil && b.now().Sub(*read) < time.Minute && b.serverFinalsOn(ctx)
}

// autoScoreBy: whose score a result that finished by itself has, for "the ... score". Once it is contested its FinalBy is gone;
// then only a match without a server score is surely the modded ROM's (the server's score may have changed since). Players read this:
// the modded ROM is just "the game" for them.
func autoScoreBy(m *Match) string {
	server := m.Report.FinalBy == FinalByServer
	if m.Report.DisputedBy != "" {
		server = m.ServerShown != ""
	}
	if server {
		return "game server"
	}
	return "game"
}
