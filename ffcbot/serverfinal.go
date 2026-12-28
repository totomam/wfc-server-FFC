package main

import (
	"context"
	"errors"
	"log"
	"slices"
)

// Batch 177 (bot overhaul step 4): a match whose every battle ended in a knockout becomes final with the score the game server
// saw, without a press (Report.ServerFinal), once its results have settled. A player who already gave the same score, or only
// who won and it fits, agrees with it. Any other answer, a battle that ended by giving up, and a battle without a clear result
// leave the match to the players, as before.
//
// Config "server_finals":
//
//	"off"   never
//	"on"    always
//	"auto"  (default) once at least serverFinalsProof matches that the players or a mod decided have the score the server saw,
//	        and none has another one. A match that ends differently later stops it again, also a finished one that a mod
//	        corrected or cancelled after a player said it's wrong. Then only "on" starts it again (or a mod correcting the
//	        match that differed).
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
		count(*) FILTER (WHERE state = 'final' AND server_check LIKE 'differ %' OR state = 'void' AND disputed_by <> '' AND server_shown <> '')
		FROM matches`, FinalByServer).Scan(&agree, &differ)
	return agree, differ, err
}

// serverFinalsOn: whether matches may become final by the server's score now.
func (b *Bot) serverFinalsOn(ctx context.Context) bool {
	switch b.cfg().ServerFinals {
	case ServerFinalsOff:
		return false
	case ServerFinalsOn:
		return true
	}
	agree, differ, err := b.store.ServerProof(ctx)
	if err != nil {
		log.Printf("server finals: %v", err)
		return false
	}
	return agree >= serverFinalsProof && differ == 0
}

// AllKnockouts: every battle the server saw of match id ended in a knockout with a sure result.
func (s *Store) AllKnockouts(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(bool_and(end_type = 'ko' AND winner <> '' AND NOT guessed), false) FROM server_games WHERE match_id = $1`,
		id).Scan(&ok)
	return ok, err
}

// fitsServer: a player's answer doesn't speak against the server's claim: none, the same score, or only who won.
func fitsServer(m *Match, answer, claim string) bool {
	return answer == ClaimNone || SameScore(answer, claim) || saidWinner(m, answer, claim)
}

// serverFinal makes the open match m final with the server's score when it may, and gives a match that already is final that
// way the score of newer results. true = m.Report changed. Under b.mu, with m.ServerShown settled.
func (b *Bot) serverFinal(ctx context.Context, m *Match) bool {
	r := &m.Report
	mine := r.State == StateFinal && r.FinalBy == FinalByServer
	claim, guess, ok := ServerClaim(m, "")
	if !ok || guess || !mine && (!r.Open() || !fitsServer(m, r.ClaimA, claim) || !fitsServer(m, r.ClaimB, claim)) {
		return false
	}
	if ko, err := b.store.AllKnockouts(ctx, m.ID); err != nil || !ko {
		return false
	}
	if mine {
		was := r.Outcome
		r.Outcome = claim
		return was != claim
	}
	return b.serverFinalsOn(ctx) && r.ServerFinal(claim, b.now())
}

// ContestedText: a second press on "That's wrong".
const ContestedText = "The mods already have this match. Until they decide, the score stays."

// wrongLabel: the button on a result that finished by itself.
func wrongLabel(finalBy string) string {
	if finalBy == FinalByServer {
		return "That's wrong"
	}
	return "Score is wrong"
}

// autoScoreBy: whose score a result that finished by itself has, for "the ... score". Once it is contested its FinalBy is gone:
// a score the server saw is called the server's.
func autoScoreBy(m *Match) string {
	server := m.Report.FinalBy == FinalByServer
	if m.Report.DisputedBy != "" {
		s, ok := ParseServerSaw(m.ServerShown)
		server = ok && s.Unclear+s.GA+s.GB == 0 && SameScore(s.Score.Claim(), m.Report.ClaimA)
	}
	if server {
		return "game server"
	}
	return "modded ROM"
}
