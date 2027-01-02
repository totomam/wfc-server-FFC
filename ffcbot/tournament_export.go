package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Tournament progress line and export (batch 17c, owner-approved).
//
// The bracket post (the tournament's announcement in its channel) and /tournament bracket show where the event is:
// "Sign-ups → Check-in → **Round 2 of 4** → Finals" (Check-in only when the tournament has one; double
// elimination: the winners-bracket rounds, then "Losers bracket" while only losers sets are left, then Finals;
// Swiss and round robin: the rounds, then Final standings). /tournament-admin export sends the bracket and results
// privately to the mod as a JSON and a CSV file.

// ProgressLine: the stage line of tournament t (ms its sets; nil before the start).
func ProgressLine(t *Tournament, ms []*TMatch) string {
	type stage struct {
		name string
		cur  bool
	}
	st := []stage{{"Sign-ups", t.State == TStateSignup}}
	if t.SignupsOver {
		st[0].name = "Sign-ups closed"
	}
	if t.CheckInMinutes > 0 || t.State == TStateCheckIn {
		st = append(st, stage{"Check-in", t.State == TStateCheckIn})
	}
	running := t.State == TStateRunning
	rounds, cur, losers, finals := 0, 0, false, false
	switch t.Format {
	case FormatDoubleElim:
		var fin bool
		for _, m := range ms {
			switch m.Bracket {
			case BracketWinners:
				if m.Round > rounds {
					rounds = m.Round
				}
				if m.State != TMDone && (cur == 0 || m.Round < cur) {
					cur = m.Round
				}
			case BracketLosers:
				if m.State != TMDone {
					losers = true
				}
			case BracketFinal, BracketReset:
				if m.State != TMDone && !m.NotNeeded && m.A != "" && m.B != "" {
					fin = true
				}
			}
		}
		finals = fin
		if fin {
			cur, losers = 0, false
		} else if cur != 0 {
			losers = false
		}
	case FormatSwiss:
		rounds, cur = t.SwissRounds, t.Round
	case FormatRoundRobin:
		rounds, cur = RoundRobinRounds(ms), t.Round
	}
	roundName := "Rounds"
	switch {
	case running && cur > 0 && rounds > 0:
		roundName = fmt.Sprintf("Round %d of %d", cur, rounds)
	case rounds == 1:
		roundName = "1 round"
	case rounds > 1:
		roundName = fmt.Sprintf("%d rounds", rounds)
	}
	st = append(st, stage{roundName, running && cur > 0 && !finals})
	if t.Format == FormatDoubleElim {
		if running && losers {
			st = append(st, stage{"Losers bracket", true})
		}
		st = append(st, stage{"Finals", running && finals})
	} else {
		st = append(st, stage{"Final standings", false})
	}
	switch t.State {
	case TStateFinished:
		st = append(st, stage{"Finished", true})
	case TStateCancelled:
		st = append(st, stage{"Cancelled", true})
	}
	parts := make([]string, len(st))
	for k, s := range st {
		parts[k] = s.name
		if s.cur {
			parts[k] = "**" + s.name + "**"
		}
	}
	return strings.Join(parts, " → ")
}

// withProgress puts the progress line under the first line of a bracket text (kept under 2000 characters). Batch
// 51 (bot audit T2): when both don't fit, the line is left out (was: the end was cut, closing code fence included).
func withProgress(text, line string) string {
	head, rest, ok := strings.Cut(text, "\n")
	if !ok {
		return truncRunes(text+"\n"+line, 1990)
	}
	if out := head + "\n" + line + "\n" + rest; len([]rune(out)) <= 1990 {
		return out
	}
	return truncRunes(text, 1990)
}

// ---------------------------------------------------------------- export

// TExport is the JSON export of one tournament.
type TExport struct {
	Tournament struct {
		ID          int64      `json:"id"`
		Name        string     `json:"name"`
		Format      string     `json:"format"`
		BestOf      int        `json:"best_of"`
		State       string     `json:"state"`
		Round       int        `json:"round"`
		SwissRounds int        `json:"swiss_rounds,omitempty"`
		CreatedAt   time.Time  `json:"created_at"`
		StartedAt   *time.Time `json:"started_at,omitempty"`
		FinishedAt  *time.Time `json:"finished_at,omitempty"`
		Champion    string     `json:"champion,omitempty"`
		Progress    string     `json:"progress"`
		RoundHours  int        `json:"hours_per_set,omitempty"`
		Rules       TRules     `json:"rules"` // what isn't the usual rule
	} `json:"tournament"`
	Players   []TExportPlayer   `json:"players"`
	Sets      []TExportSet      `json:"sets"`
	Standings []TExportStanding `json:"standings,omitempty"`
}

type TExportPlayer struct {
	DiscordID string `json:"discord_id"`
	Name      string `json:"name"`
	Seed      int    `json:"seed"`
	Rating    int    `json:"rating_at_start"`
	Dropped   bool   `json:"dropped"`
	CheckedIn bool   `json:"checked_in"`
}

type TExportSet struct {
	Number    int    `json:"number"`
	Round     string `json:"round"`
	A         string `json:"a"`
	B         string `json:"b"`
	AName     string `json:"a_name"`
	BName     string `json:"b_name"`
	State     string `json:"state"`
	AWins     int    `json:"a_wins"`
	BWins     int    `json:"b_wins"`
	Winner    string `json:"winner,omitempty"`
	Forfeit   bool   `json:"forfeit"`
	DecidedBy string `json:"decided_by,omitempty"`
}

type TExportStanding struct {
	Place     int    `json:"place"`
	DiscordID string `json:"discord_id"`
	Name      string `json:"name"`
	Points    int    `json:"points"`
	Battles   int    `json:"battles_won,omitempty"`
	Buchholz  int    `json:"buchholz,omitempty"` // the opponents' points (decides nothing since batch 198)
	GameDiff  int    `json:"game_diff,omitempty"`
}

func optTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

// BuildExport: the export of tournament t (names: Discord id -> the name shown in that server). Byes and unneeded
// bracket resets are left out of the sets.
func BuildExport(t *Tournament, ps []TPlayer, ms []*TMatch, st []Standing, names map[string]string) TExport {
	var e TExport
	e.Tournament.ID, e.Tournament.Name, e.Tournament.Format, e.Tournament.BestOf = t.ID, t.Name, t.Format, t.BestOf
	e.Tournament.RoundHours, e.Tournament.Rules = t.RoundHours, t.Rules
	e.Tournament.State, e.Tournament.Round, e.Tournament.CreatedAt = t.State, t.Round, t.CreatedAt.UTC()
	if t.Format == FormatSwiss {
		e.Tournament.SwissRounds = t.SwissRounds
	}
	e.Tournament.StartedAt, e.Tournament.FinishedAt, e.Tournament.Champion = optTime(t.StartedAt), optTime(t.FinishedAt), t.Champion
	e.Tournament.Progress = strings.ReplaceAll(ProgressLine(t, ms), "**", "")
	name := func(id string) string {
		switch {
		case id == "":
			return ""
		case id == ByeID:
			return "(bye)"
		case IsTombstone(id):
			return "(deleted player)"
		}
		return names[id]
	}
	for _, p := range ps {
		e.Players = append(e.Players, TExportPlayer{DiscordID: p.ID, Name: name(p.ID), Seed: p.Seed, Rating: Shown(p.Rating), Dropped: p.Dropped, CheckedIn: p.CheckedIn})
	}
	for _, m := range shownOrder(ms) {
		if hiddenSet(t, m) && m.Bracket == BracketSwiss || m.NotNeeded || m.A == ByeID || m.B == ByeID || m.DecidedBy == "bye" {
			continue
		}
		e.Sets = append(e.Sets, TExportSet{Number: m.Key + 1, Round: RoundLabel(m), A: m.A, B: m.B, AName: name(m.A), BName: name(m.B),
			State: m.State, AWins: m.AWins, BWins: m.BWins, Winner: m.Winner, Forfeit: m.Forfeit, DecidedBy: m.DecidedBy})
	}
	for k, s := range st {
		e.Standings = append(e.Standings, TExportStanding{Place: k + 1, DiscordID: s.ID, Name: name(s.ID), Points: s.Points, Battles: s.Battles, Buchholz: s.Buchholz, GameDiff: s.GameDiff})
	}
	return e
}

// ExportSetsCSV: one row per set (spreadsheet-friendly).
func ExportSetsCSV(e TExport) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"tournament", "set", "round", "a_discord_id", "a_name", "b_discord_id", "b_name", "a_wins", "b_wins",
		"winner_discord_id", "winner_name", "state", "forfeit", "decided_by"})
	byID := map[string]string{}
	for _, p := range e.Players {
		byID[p.DiscordID] = p.Name
	}
	for _, s := range e.Sets {
		_ = w.Write([]string{csvSafe(e.Tournament.Name), strconv.Itoa(s.Number), s.Round, s.A, csvSafe(s.AName), s.B, csvSafe(s.BName),
			strconv.Itoa(s.AWins), strconv.Itoa(s.BWins), s.Winner, csvSafe(byID[s.Winner]), s.State, strconv.FormatBool(s.Forfeit), s.DecidedBy})
	}
	w.Flush()
	return buf.Bytes()
}

// csvSafe: names can't start a spreadsheet formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// exportFileName: "winter-cup-12.json".
func exportFileName(t *Tournament, ext string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(t.Name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "tournament"
	}
	if len(base) > 40 {
		base = strings.Trim(base[:40], "-")
	}
	return fmt.Sprintf("%s-%d.%s", base, t.ID, ext)
}

// tExport: /tournament-admin export [tournament] (this server's mods; default the newest tournament here).
func (b *Bot) tExport(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	t, err := b.pickedTournament(ctx, g, optString(opts, "tournament"))
	if errors.Is(err, errNoSuchTournament) {
		b.editReply(i, "There's no tournament of that name here.")
		return
	}
	if err == nil && t == nil {
		t, err = b.store.LatestTournament(ctx, g.GuildID)
	}
	if err != nil || t == nil {
		b.editReply(i, "No tournaments here yet.")
		return
	}
	e, grid, err := b.buildExport(ctx, t)
	if err != nil {
		b.editReply(i, "Couldn't read the tournament. Try again.")
		return
	}
	js, _ := json.MarshalIndent(e, "", "  ")
	text := fmt.Sprintf("Export of **%s**: %d players, %d sets (only you can see this). The .txt file is the whole bracket.", escapeName(t.Name), len(e.Players), len(e.Sets))
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, AllowedMentions: noMentions(),
		Files: []*discordgo.File{{Name: exportFileName(t, "json"), ContentType: "application/json", Reader: bytes.NewReader(js)},
			{Name: exportFileName(t, "csv"), ContentType: "text/csv", Reader: bytes.NewReader(ExportSetsCSV(e))},
			// Batch 59 (U21): the fixed-width grid left the bracket post (plain lines for phones); it stays here, whole.
			{Name: exportFileName(t, "txt"), ContentType: "text/plain", Reader: strings.NewReader(grid)}}}); err != nil {
		log.Printf("tournament export: %v", err)
	}
}

// buildExport reads tournament t for the export (names as shown in its server), with the whole fixed-width grid
// (batch 59, U21: TournamentGrid without a length limit, no code fence: it is a text file).
func (b *Bot) buildExport(ctx context.Context, t *Tournament) (TExport, string, error) {
	t.noteSignups(b.now())
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		return TExport{}, "", err
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		return TExport{}, "", err
	}
	names := map[string]string{}
	for _, p := range ps {
		names[p.ID] = b.displayName(t.GuildID, p.ID)
	}
	st := StandingsOf(t, ps, ms)
	return BuildExport(t, ps, ms, st, names), exportGrid(t, ms, st, names), nil
}

// exportGrid: the text file of the export: a plain first line (no markdown, names instead of mentions), then the grid.
func exportGrid(t *Tournament, ms []*TMatch, st []Standing, names map[string]string) string {
	head := fmt.Sprintf("%s · %s · %s · %s", t.Name, FormatLabel(t.Format), bestOfText(t.Format, t.BestOf, t.Rules), strings.ReplaceAll(ProgressLine(t, ms), "**", ""))
	if t.TierLimit != "" {
		head += "\nT" + tierLimitText(t.TierLimit)[1:]
	}
	if t.Champion != "" {
		head += "\nChampion: " + strings.TrimSpace(codeName(names, t.Champion, 40))
	}
	grid := strings.TrimPrefix(TournamentGrid(t, ms, st, names, 0), tournamentHead(t))
	return head + strings.ReplaceAll(grid, "```", "") + "\n"
}
