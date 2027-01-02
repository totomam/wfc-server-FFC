package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Batch 124 (bot overhaul step 3): what the game server saw of a match. The server replays every recorded battle and
// keeps each battle's result (wwfc GET /api/ffc/bot/battle_results). The bot copies those of its own matches (both players
// linked). Since batch 198 they decide the match by themselves (serverfinal.go), seconds after the players left: the server says
// how many battles the match has, so the bot knows when it has all of them.

const schema124 = `
CREATE TABLE IF NOT EXISTS server_games (
	match_id bigint NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
	record_file text NOT NULL, idx int NOT NULL,
	seq bigint NOT NULL,
	started_at timestamptz,
	winner text NOT NULL,            -- a | b (the match's players) | d (draw) | '' (not clear)
	guessed boolean NOT NULL DEFAULT false, -- not used since batch 198: a give-up names its winner
	end_type text NOT NULL,
	turns int NOT NULL DEFAULT 0,
	team_a int[] NOT NULL DEFAULT '{}', team_b int[] NOT NULL DEFAULT '{}', -- the vivosaurs fielded
	computed_at timestamptz NOT NULL, -- when the server's replay stored it
	PRIMARY KEY (record_file, idx)
);
CREATE INDEX IF NOT EXISTS server_games_match_idx ON server_games (match_id);
-- server_saw: the sum of server_games ("" = nothing yet; ServerSaw.String). server_check: agree | differ and the outcome
-- it was compared with, so each final score is counted once.
ALTER TABLE matches ADD COLUMN IF NOT EXISTS server_saw text NOT NULL DEFAULT '';
ALTER TABLE matches ADD COLUMN IF NOT EXISTS server_check text NOT NULL DEFAULT '';
`

const (
	serverResultsEvery  = 5 * time.Second // batch 198: a result is ready a few seconds after the players left
	serverResultsPage   = 200
	serverResultsCursor = "server_results_cursor"
	// serverResultsSettle: the server stores a match's battles one by one. When it doesn't say how many there are (an older
	// server), or some never come, the score is taken once the newest is this old.
	serverResultsSettle = 5 * time.Minute
	// serverScoreWithin: when the score is on the post at the latest, after the match: the server's job by its timer alone.
	serverScoreWithin = 30 * time.Minute
	// sawNoBattle: the ServerSaw of a session in which no battle started.
	sawNoBattle = "0-0-0-0-0-0"
	noBattle    = "no_battle" // the server's flag for it

	EventServerAgree  = "server_agree"
	EventServerDiffer = "server_differ"
)

// ServerGame is one battle as the game server's replay saw it (the fields the bot uses).
type ServerGame struct {
	Seq        int64           `json:"seq"`
	SessionID  *int64          `json:"session_id"`
	Idx        int             `json:"idx"`
	RecordFile string          `json:"record_file"`
	HostPID    uint32          `json:"host_pid"`
	GuestPID   uint32          `json:"guest_pid"`
	StartedAt  *time.Time      `json:"started_at"`
	TeamHost   json.RawMessage `json:"team_host"`
	TeamGuest  json.RawMessage `json:"team_guest"`
	WinnerPID  *uint32         `json:"winner_pid"`
	EndType    string          `json:"end_type"`
	Turns      *int            `json:"turns"`
	Flags      []string        `json:"flags"`
	SimOK      bool            `json:"sim_ok"`
	ComputedAt time.Time       `json:"computed_at"`
	// RecordBattles (batch 198): how many battles the record has, nil = the server doesn't say.
	RecordBattles *int `json:"record_battles"`
}

// BattleResults: battle results with seq > after, oldest first.
func (a *ServerAPI) BattleResults(ctx context.Context, after int64, limit int) ([]ServerGame, error) {
	var out struct {
		Results []ServerGame `json:"results"`
	}
	err := a.do(ctx, "GET", fmt.Sprintf("/api/ffc/bot/battle_results?after=%d&limit=%d", after, limit), nil, &out)
	return out.Results, err
}

// ServerSaw sums up a match's battles as the server saw them.
type ServerSaw struct {
	Score
	Unclear int // battles without a result: nobody can tell who left, a problem in the replay, or not stored yet
}

// String is the stored form ("" when there is nothing). The last two numbers were the give-ups while they counted as a guess.
func (s ServerSaw) String() string {
	if s.Total()+s.Unclear == 0 {
		return ""
	}
	return fmt.Sprintf("%d-%d-%d-%d-0-0", s.A, s.B, s.D, s.Unclear)
}

func ParseServerSaw(v string) (s ServerSaw, ok bool) {
	p := strings.Split(v, "-")
	if len(p) != 6 {
		return s, false
	}
	var ga, gb int
	for i, to := range []*int{&s.A, &s.B, &s.D, &s.Unclear, &ga, &gb} {
		n, err := strconv.Atoi(p[i])
		if err != nil || n < 0 {
			return ServerSaw{}, false
		}
		*to = n
	}
	s.A, s.B = s.A+ga, s.B+gb
	return s, true
}

// ServerSawLine: the line on a score disagreement ("" when the server has nothing).
func ServerSawLine(m *Match) string {
	s, ok := ParseServerSaw(m.ServerSaw)
	if !ok {
		return ""
	}
	if m.ServerSaw == sawNoBattle {
		return "\n• The game server saw no battle"
	}
	a, b := mention(m.A), mention(m.B)
	var parts []string
	if s.Total() > 0 {
		sure := fmt.Sprintf("%s %d–%d %s", a, s.A, s.B, b)
		if s.D > 0 {
			sure += ", " + plural(s.D, "draw", "draws")
		}
		parts = append(parts, sure)
	}
	if s.Unclear > 0 {
		parts = append(parts, plural(s.Unclear, "battle", "battles")+" without a clear result")
	}
	return "\n• The game server saw " + strings.Join(parts, ", and ")
}

// CompareServer: "agree" or "differ", how a final outcome fits what the server saw; "" when it can't be told: nothing seen,
// a battle not clear, or an outcome without a score.
func CompareServer(outcome, saw string) string {
	s, ok := ParseServerSaw(saw)
	c, scored := ParseClaim(outcome)
	switch {
	case !ok || !scored || s.Unclear > 0 || saw == sawNoBattle:
		return ""
	case c == s.Score:
		return "agree"
	}
	return "differ"
}

// gameSide: who won g in m's terms (a, b, d = draw, "" = not clear), and whether g is a battle of m's two profiles.
func gameSide(m *Match, g ServerGame) (side string, same, ok bool) {
	switch {
	case g.HostPID == m.APID && g.GuestPID == m.BPID:
		same = true
	case g.HostPID == m.BPID && g.GuestPID == m.APID:
	default:
		return "", false, false
	}
	switch {
	case !g.SimOK:
	case g.WinnerPID == nil:
		if slices.Contains(g.Flags, "draw") { // both sides fell at once; a KO without it: the winner is unknown (batch 148)
			side = "d"
		}
	case *g.WinnerPID == m.APID:
		side = "a"
	case *g.WinnerPID == m.BPID:
		side = "b"
	}
	return side, same, true
}

func teamRows(raw json.RawMessage) []int32 {
	var t struct {
		Rows []int32 `json:"rows"`
	}
	if json.Unmarshal(raw, &t) != nil || t.Rows == nil {
		return []int32{}
	}
	return t.Rows
}

// SaveServerGame stores g for match m and updates m.ServerSaw; changed = the sum is another one now.
func (s *Store) SaveServerGame(ctx context.Context, m *Match, g ServerGame) (changed bool, err error) {
	side, same, ok := gameSide(m, g)
	if !ok {
		return false, nil
	}
	ta, tb, turns := teamRows(g.TeamHost), teamRows(g.TeamGuest), 0
	if !same {
		ta, tb = tb, ta
	}
	if g.Turns != nil {
		turns = *g.Turns
	}
	quit := ""
	if g.EndType == "quit" && side == "a" {
		quit = "b"
	} else if g.EndType == "quit" && side == "b" {
		quit = "a"
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err = tx.Exec(ctx, `INSERT INTO server_games (match_id, record_file, idx, seq, started_at, winner, end_type, turns, team_a, team_b,
			computed_at, total)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (record_file, idx) DO UPDATE SET match_id = EXCLUDED.match_id, seq = EXCLUDED.seq, started_at = EXCLUDED.started_at,
			winner = EXCLUDED.winner, end_type = EXCLUDED.end_type, turns = EXCLUDED.turns, team_a = EXCLUDED.team_a, team_b = EXCLUDED.team_b,
			guessed = false, computed_at = EXCLUDED.computed_at, total = EXCLUDED.total`,
		m.ID, g.RecordFile, g.Idx, g.Seq, g.StartedAt, side, g.EndType, turns, ta, tb,
		g.ComputedAt, g.RecordBattles); err != nil {
		return false, err
	}
	var saw ServerSaw
	n, total := 0, 0
	if err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE winner = 'a'), count(*) FILTER (WHERE winner = 'b'),
		count(*) FILTER (WHERE winner = 'd'), count(*) FILTER (WHERE winner = ''), count(*), COALESCE(max(total), 0)
		FROM server_games WHERE match_id = $1 AND idx > 0`, m.ID).Scan(&saw.A, &saw.B, &saw.D, &saw.Unclear, &n, &total); err != nil {
		return false, err
	}
	saw.Unclear += max(total-n, 0) // battles still to come: never a whole score without them
	sum := saw.String()
	if sum == "" && slices.Contains(g.Flags, noBattle) {
		sum = sawNoBattle
	}
	if _, err = tx.Exec(ctx, `UPDATE matches SET server_saw = $2, server_quit = CASE WHEN $3 <> '' THEN $3 ELSE server_quit END WHERE id = $1`,
		m.ID, sum, quit); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	changed = m.ServerSaw != sum
	m.ServerSaw = sum
	if quit != "" {
		m.ServerQuit = quit
	}
	return changed, nil
}

// settledSQL: the matches row has all its battles from the server: as many as the record has, or none stored after $1.
const settledSQL = `NOT EXISTS (SELECT 1 FROM server_games g WHERE g.match_id = matches.id AND g.computed_at > $1
		AND (g.total IS NULL OR g.total > (SELECT count(*) FROM server_games x WHERE x.record_file = g.record_file)))`

// UncheckedFinals: final matches with a server score that hasn't been compared with this outcome yet and is settled
// (settledSQL).
func (s *Store) UncheckedFinals(ctx context.Context, settled time.Time) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'final' AND server_saw <> '' AND server_check NOT IN ('agree ' || outcome || ' ' || server_saw,
		'differ ' || outcome || ' ' || server_saw, 'none ' || outcome || ' ' || server_saw)
		AND `+settledSQL+` ORDER BY id LIMIT 100`, settled)
}

func (s *Store) SetServerCheck(ctx context.Context, m *Match, check string) error {
	_, err := s.pool.Exec(ctx, `UPDATE matches SET server_check = $2 WHERE id = $1`, m.ID, check+" "+m.Report.Outcome+" "+m.ServerSaw)
	return err
}

// pollServerResults copies new battle results. Once all are read (no error, nothing waiting) it compares final scores with
// them.
func (b *Bot) pollServerResults() {
	for {
		more, clean := b.serverResultsPage()
		if !clean {
			return
		}
		if !more {
			break
		}
	}
	b.checkServerResults()
	b.showSettledSaw() // batch 172
	b.pastTick()       // batch 177
}

// serverResultsPage handles one page: more = there may be another one, clean = it was handled to its end.
func (b *Bot) serverResultsPage() (more, clean bool) {
	ctx, cancel := b.ctx()
	defer cancel()
	cur, err := b.store.Meta(ctx, serverResultsCursor)
	if err != nil {
		log.Printf("server results: cursor: %v", err)
		return false, false
	}
	after, _ := strconv.ParseInt(cur, 10, 64)
	gs, err := b.api.BattleResults(ctx, after, serverResultsPage)
	if err != nil {
		if !b.resultsDown.Swap(true) { // once: it asks every few seconds
			log.Printf("server results: %v (after a minute posts don't wait for them until they work again)", err)
		}
		return false, false
	}
	now := b.now()
	b.resultsRead.Store(&now)
	b.resultsDown.Store(false)
	for _, g := range gs {
		// The match must be stored first. A result is made after its session ended, so every battle poll that started later
		// and read all there was has seen that session (ids say nothing: sessions overlap, and Battle with Anyone is never
		// in the poll).
		if g.SessionID != nil && !g.ComputedAt.Before(b.battlesReadAt()) {
			return false, false // the same result is asked for again
		}
		if g.SessionID != nil {
			if err := b.serverResult(g); err != nil {
				log.Printf("server result %d: %v (retried next poll)", g.Seq, err)
				return false, false
			}
		}
		sctx, scancel := b.ctx()
		err := b.store.SetMeta(sctx, serverResultsCursor, strconv.FormatInt(g.Seq, 10))
		scancel()
		if err != nil {
			log.Printf("server results: cursor save: %v", err)
			return false, false
		}
	}
	return len(gs) == serverResultsPage, true
}

// battlesReadAt: the start of the last battle poll that read every ended session there was (zero before the first).
func (b *Bot) battlesReadAt() time.Time {
	if t := b.battlesRead.Load(); t != nil {
		return *t
	}
	return time.Time{}
}

// serverResult stores one result if its match is the bot's. The posts follow once the results have settled (settleSaw).
func (b *Bot) serverResult(g ServerGame) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, *g.SessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // not both linked: the bot keeps nothing of it
	}
	if err != nil {
		return err
	}
	_, err = b.store.SaveServerGame(ctx, m, g)
	return err
}

// checkServerResults counts, for /stats, whether each final score is what the server saw (once per score).
func (b *Bot) checkServerResults() {
	ctx, cancel := b.ctx()
	defer cancel()
	ms, err := b.store.UncheckedFinals(ctx, b.now().Add(-serverResultsSettle))
	if err != nil {
		log.Printf("server results: check: %v", err)
		return
	}
	for _, m := range ms {
		check := CompareServer(m.Report.Outcome, m.ServerSaw)
		if check == "" {
			check = "none"
		}
		if err := b.store.SetServerCheck(ctx, m, check); err != nil {
			log.Printf("server results: check %d: %v", m.ID, err)
			return
		}
		switch check {
		case "agree":
			b.event(ctx, EventServerAgree, m.ID, "")
		case "differ":
			b.event(ctx, EventServerDiffer, m.ID, "")
			log.Printf("match %d: final %s, the game server saw %s", m.ID, m.Report.Outcome, m.ServerSaw)
		}
	}
}
