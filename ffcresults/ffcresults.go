// Package ffcresults imports the replay results job's per-battle summaries into ffc_battle_results (batch 89).
// Since batch 198 the Discord bot decides Ranked matches with them.
//
// The job (/usr/local/sbin/ffc-replay-results, outside this repo) replays each relay record with the decomp's battle
// simulator and writes, per record, <record>.summary.json (record, legs [{leg, pid, region, role}], sim_exit, battles
// [{index, start_ms, end_ms, reason, winner, winner_guess, turns, sim, decomp, warnings, warning}]) and <record>.jsonl
// (the simulator's full output: a "battle" header per battle with each side's vivosaur rows, then hit / lp / end
// lines). Import reads the summary, and the .jsonl next to it when present for teams, KOs and damage. The simulator
// reports by battle SIDE (the side in each console's 0x100ba), which is NOT the relay leg: in about half the records
// leg 0 plays side 1. Each summary battle carries side_legs [leg of side 0, leg of side 1] (ffc-replay-export, batch
// 89); a battle without it gets no winner, quit, teams, KOs or damage and is flagged side_unknown.
//
// Batch 198: the job also settles what the simulator can't know (its comments say how) and writes it as the battle's reason:
// "quit" with a winner when the recording ends because one console vanished (the relay's rule), and, for a knockout the consoles
// didn't see (false_ko), what really ended the battle. A give-up whose message doesn't fit has give_up_ok false: no winner then.
// battles_total is the number of battles in the record; the ones the simulator gave nothing for are listed without a reason.
//
// Run as `wwfc import-battle-results [-dir DIR] [FILE.summary.json ...]`; importing a file again changes nothing unless
// its content changed (upsert on record_file + idx). A record with a battle bot leg is skipped: results against a bot
// never count for ranked, so they are kept out of this table altogether.
package ffcresults

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"wwfc/battlebot"
	"wwfc/database"
)

// Store is the database side (database.Connection satisfies it; tests use a fake).
type Store interface {
	BattleForRecordFile(file string) (database.BattleLink, bool, error)
	UpsertBattleResult(r database.BattleResult) (bool, error)
}

const summarySuffix = ".summary.json"

type summaryLeg struct {
	Leg    int    `json:"leg"`
	PID    uint32 `json:"pid"`
	Region string `json:"region"`
	Role   string `json:"role"`
}

type summaryBattle struct {
	Index       *int     `json:"index"`
	StartMS     *float64 `json:"start_ms"`
	EndMS       *float64 `json:"end_ms"`
	Reason      *string  `json:"reason"`
	Winner      *int     `json:"winner"`
	WinnerGuess *int     `json:"winner_guess"`
	Turns       *int     `json:"turns"`
	SideLegs    []int    `json:"side_legs"`
	Sim         string   `json:"sim"`
	Warnings    []any    `json:"warnings"`
	Warning     any      `json:"warning"`
	GiveUpOK    *bool    `json:"give_up_ok"` // false: the give-up message is missing, doubled or from the wrong console
	FalseKO     bool     `json:"false_ko"`   // the simulator said knockout, but the battle went on
}

// Summary is one <record>.summary.json.
type Summary struct {
	Record  string          `json:"record"`
	Legs    []summaryLeg    `json:"legs"`
	SimExit *int            `json:"sim_exit"`
	Battles []summaryBattle `json:"battles"`
	Total   *int            `json:"battles_total"` // batch 198
}

// detail is what the simulator output adds for one battle: each side's team, KOs scored and damage dealt.
//
// KOs: the output does not log every KO (a vivosaur can fall outside a logged hit, and the last blow is sometimes
// missing), so they are the vivosaurs the other side lost: the most of those counted from the lines and those no longer
// standing at the last turn_end, and all of them for the winner of a "ko" battle. dmg is only what the hit lines name,
// so it can be a little low.
type detail struct {
	teams [2]json.RawMessage
	kos   [2]int32
	dmg   [2]int32
	size  [2]int32 // vivosaurs fielded
	lost  [2]int32 // vivosaurs not standing at the last turn_end
}

// finish settles the KOs once every line of the battle is read.
func (d *detail) finish(end simLine) {
	for s := range d.kos {
		o := 1 - s
		d.kos[s] = min(max(d.kos[s], d.lost[o]), d.size[o])
		if end.Reason == "ko" && end.Winner != nil && *end.Winner == s {
			d.kos[s] = d.size[o]
		}
	}
}

// ReadSummary reads a summary file. The record name falls back to the file name.
func ReadSummary(path string) (Summary, error) {
	var s Summary
	b, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if s.Record == "" {
		s.Record = strings.TrimSuffix(filepath.Base(path), summarySuffix)
	}
	return s, nil
}

// readDetails reads the simulator output next to a summary (nil when it is missing or unreadable: the rows then have
// no teams, KOs or damage).
func readDetails(path string) []detail {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseDetails(f)
}

type simSide struct {
	Side      int `json:"side"`
	Rank      int `json:"rank"`
	Formation int `json:"formation"`
	Vivosaurs []struct {
		Slot int `json:"slot"`
		Row  int `json:"row"`
	} `json:"vivosaurs"`
}

type simLine struct {
	Type     string    `json:"type"`
	Sides    []simSide `json:"sides"`
	Attacker []int     `json:"attacker"`
	Target   []int     `json:"target"`
	Vivosaur []int     `json:"vivosaur"`
	Damage   int32     `json:"damage"`
	KO       bool      `json:"ko"`
	Reason   string    `json:"reason"`
	Winner   *int      `json:"winner"`
	State    struct {
		Vivosaurs [][]struct {
			LP int32 `json:"lp"`
		} `json:"vivosaurs"`
	} `json:"state"`
}

// team is the stored team of one side: vivosaur rows in slot order, formation and rank. No name, no seed.
type team struct {
	Rows      []int `json:"rows"`
	Formation int   `json:"formation"`
	Rank      int   `json:"rank"`
}

func parseDetails(r io.Reader) []detail {
	var out []detail
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var l simLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if l.Type == "battle" {
			var d detail
			for _, s := range l.Sides {
				if s.Side < 0 || s.Side > 1 {
					continue
				}
				vs := append(s.Vivosaurs[:0:0], s.Vivosaurs...)
				sort.Slice(vs, func(i, j int) bool { return vs[i].Slot < vs[j].Slot })
				t := team{Rows: []int{}, Formation: s.Formation, Rank: s.Rank}
				for _, v := range vs {
					t.Rows = append(t.Rows, v.Row)
				}
				d.teams[s.Side], _ = json.Marshal(t)
				d.size[s.Side] = int32(len(vs))
			}
			out = append(out, d)
			continue
		}
		if len(out) == 0 {
			continue
		}
		d := &out[len(out)-1]
		switch l.Type {
		case "hit":
			if len(l.Attacker) > 0 && (l.Attacker[0] == 0 || l.Attacker[0] == 1) {
				d.dmg[l.Attacker[0]] += l.Damage
				if l.KO {
					d.kos[l.Attacker[0]]++
				}
			}
		case "lp":
			// A KO outside a hit (poison, all-zone damage): credited to the other side.
			if l.KO && len(l.Vivosaur) > 0 && (l.Vivosaur[0] == 0 || l.Vivosaur[0] == 1) {
				d.kos[1-l.Vivosaur[0]]++
			}
		case "turn_end":
			if len(l.State.Vivosaurs) != 2 {
				continue
			}
			for s, vs := range l.State.Vivosaurs {
				d.lost[s] = d.size[s]
				for _, v := range vs {
					if v.LP > 0 {
						d.lost[s]--
					}
				}
			}
		case "end":
			d.finish(l)
		}
	}
	return out
}

// recordStart: the UTC start time at the front of a record name (relay writes "20060102-150405_<pid>_<pid>").
func recordStart(record string) (time.Time, bool) {
	if len(record) < 15 {
		return time.Time{}, false
	}
	t, err := time.Parse("20060102-150405", record[:15])
	return t, err == nil
}

// hasBot: a leg is a battle bot (its role, or a bot profile id).
func hasBot(s Summary) bool {
	for _, l := range s.Legs {
		if l.Role == "bot" || battlebot.ValidBotPID(l.PID) || battlebot.Listed(l.PID) {
			return true
		}
	}
	// Batch 91: a summary without legs (no battle exported) still names both profiles in the record name
	// (<date>-<time>_<pid>_<pid>).
	parts := strings.Split(s.Record, "_")
	for _, p := range parts[1:] {
		if v, err := strconv.ParseUint(p, 10, 32); err == nil && (battlebot.ValidBotPID(uint32(v)) || battlebot.Listed(uint32(v))) {
			return true
		}
	}
	return false
}

// endType maps the simulator's end reason (ko | draw | give_up | recording_end | desync | data_gap) to the table's
// end_type, with the flags it adds and whether the simulator decided the battle (sim_ok).
func endType(reason *string) (string, []string, bool) {
	if reason == nil {
		return database.EndIncomplete, []string{"no_end"}, false
	}
	switch *reason {
	case "ko":
		return database.EndKO, nil, true
	case "draw":
		return database.EndKO, []string{"draw"}, true
	case "give_up":
		return database.EndGiveUp, nil, true
	case "recording_end":
		return database.EndIncomplete, nil, false
	case "desync":
		return database.EndDesync, nil, false
	case "data_gap":
		return database.EndIncomplete, []string{"data_gap"}, false
	case "timeout", "quit":
		return *reason, nil, true
	}
	return database.EndIncomplete, []string{"reason_" + truncateFlag(*reason)}, false
}

func truncateFlag(s string) string {
	b := make([]byte, 0, 24)
	for i := 0; i < len(s) && len(b) < 24; i++ {
		if c := s[i]; c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' {
			b = append(b, c)
		}
	}
	return string(b)
}

func i64(f *float64) *int64 {
	if f == nil {
		return nil
	}
	v := int64(*f)
	return &v
}

// Build turns one summary (and its details, may be nil) into result rows. link is the ffc_battles row whose
// record_file is the record (nil when none). Host and guest come from the battle row; without one, leg 0 is written
// as the host and the row is flagged host_unknown.
func Build(s Summary, details []detail, link *database.BattleLink, now time.Time) ([]database.BattleResult, error) {
	if len(s.Legs) != 2 || s.Legs[0].PID == 0 || s.Legs[1].PID == 0 {
		return nil, fmt.Errorf("%s: need two legs with profile ids", s.Record)
	}
	file := s.Record + ".jsonl.gz"
	// legRole[leg] -> host (0) or guest (1)
	role := [2]int{0, 1}
	var common []string
	var sessionID, cookie *int64
	switch {
	case link == nil:
		common = append(common, "host_unknown")
	case link.HostPID == s.Legs[0].PID && link.GuestPID == s.Legs[1].PID:
		sessionID, cookie = &link.ID, link.NatnegCookie
	case link.HostPID == s.Legs[1].PID && link.GuestPID == s.Legs[0].PID:
		sessionID, cookie, role = &link.ID, link.NatnegCookie, [2]int{1, 0}
	default:
		common = append(common, "host_unknown", "link_mismatch")
	}
	var pids [2]uint32
	var regions [2]string
	for i := 0; i < 2; i++ {
		pids[role[i]], regions[role[i]] = s.Legs[i].PID, s.Legs[i].Region
	}
	legRole := role
	start, startOK := recordStart(s.Record)
	out := make([]database.BattleResult, 0, len(s.Battles))
	for i, b := range s.Battles {
		r := database.BattleResult{SessionID: sessionID, NatnegCookie: cookie, RecordFile: file, Idx: i + 1,
			HostPID: pids[0], HostRegion: regions[0], GuestPID: pids[1], GuestRegion: regions[1],
			TStartMS: i64(b.StartMS), TEndMS: i64(b.EndMS), Turns: b.Turns, SimVersion: b.Sim, ComputedAt: now, RecordBattles: s.Total}
		if b.Index != nil {
			r.Idx = *b.Index
		}
		if startOK && b.StartMS != nil {
			t := start.Add(time.Duration(*b.StartMS) * time.Millisecond)
			r.StartedAt = &t
		}
		var flags []string
		r.EndType, flags, r.SimOK = endType(b.Reason)
		if b.FalseKO {
			flags = append(flags, "false_ko")
		}
		if r.EndType == database.EndKO && (len(b.Warnings) > 0 || b.Warning != nil && b.Warning != "" || s.SimExit != nil && *s.SimExit != 0) {
			r.SimOK = false // batch 198: a knockout rests on the simulator alone, and it had a problem
		}
		if r.EndType == database.EndGiveUp && b.GiveUpOK != nil && !*b.GiveUpOK {
			r.SimOK, flags = false, append(flags, "give_up_unclear")
		}
		r.Flags = append(append([]string{}, common...), flags...)
		// sideRole[side] -> host (0) or guest (1), through the leg that played the side
		var sideRole [2]int
		sidesKnown := len(b.SideLegs) == 2 && b.SideLegs[0] != b.SideLegs[1] &&
			(b.SideLegs[0] == 0 || b.SideLegs[0] == 1) && (b.SideLegs[1] == 0 || b.SideLegs[1] == 1)
		if sidesKnown {
			sideRole = [2]int{legRole[b.SideLegs[0]], legRole[b.SideLegs[1]]}
		} else {
			r.Flags = append(r.Flags, "side_unknown")
		}
		side := -1 // the simulator side that won
		switch {
		case !r.SimOK: // nobody won: not known
		case b.Winner != nil:
			side = *b.Winner
		case b.WinnerGuess != nil && r.EndType == database.EndGiveUp:
			side = *b.WinnerGuess
			r.Flags = append(r.Flags, "winner_guess")
		}
		if sidesKnown && (side == 0 || side == 1) {
			w := pids[sideRole[side]]
			r.WinnerPID = &w
			if r.EndType == database.EndGiveUp || r.EndType == database.EndQuit {
				q := pids[sideRole[1-side]]
				r.QuitPID = &q
			}
		}
		if len(b.Warnings) > 0 || (b.Warning != nil && b.Warning != "") {
			r.Flags = append(r.Flags, "sim_warning")
		}
		if i < len(details) && sidesKnown {
			d := details[i]
			r.TeamHost, r.TeamGuest = d.teams[sideOf(sideRole, 0)], d.teams[sideOf(sideRole, 1)]
			r.KOs = []int32{d.kos[sideOf(sideRole, 0)], d.kos[sideOf(sideRole, 1)]}
			r.Dmg = []int32{d.dmg[sideOf(sideRole, 0)], d.dmg[sideOf(sideRole, 1)]}
		} else if i >= len(details) {
			r.Flags = append(r.Flags, "no_detail")
		}
		out = append(out, r)
	}
	if len(s.Battles) == 0 && s.Total != nil && *s.Total == 0 {
		out = append(out, database.BattleResult{SessionID: sessionID, NatnegCookie: cookie, RecordFile: file, HostPID: pids[0], HostRegion: regions[0],
			GuestPID: pids[1], GuestRegion: regions[1], EndType: database.EndIncomplete, Flags: append(append([]string{}, common...), "no_battle"),
			ComputedAt: now, RecordBattles: s.Total})
	}
	return out, nil
}

// sideOf: the simulator side that plays role (0 host, 1 guest), given sideRole[side] = role.
func sideOf(role [2]int, want int) int {
	if role[0] == want {
		return 0
	}
	return 1
}

// Stats counts one import run.
type Stats struct {
	Files, Battles, Changed, Linked, SkippedBot, SkippedEmpty, Failed int
}

// Import imports each summary file. A file that fails is reported on out and counted; the others still import.
//
// now is asked after a record's battle session was looked up: the bot takes computed_at as "the session was there by then".
func Import(st Store, paths []string, out io.Writer, now func() time.Time) Stats {
	var n Stats
	for _, p := range paths {
		n.Files++
		s, err := ReadSummary(p)
		if err != nil {
			n.Failed++
			fmt.Fprintln(out, "import-battle-results:", err)
			continue
		}
		if hasBot(s) {
			n.SkippedBot++
			continue
		}
		if len(s.Battles) == 0 && (s.Total == nil || len(s.Legs) == 0) {
			n.SkippedEmpty++ // batch 91: a session with no battle (e.g. a bot match whose AI never started): nothing to store
			continue
		}
		if err := importOne(st, s, readDetails(strings.TrimSuffix(p, summarySuffix)+".jsonl"), now, &n); err != nil {
			n.Failed++
			fmt.Fprintln(out, "import-battle-results:", err)
		}
	}
	return n
}

// importOne stores the battles of summary s. The session may be stored while this runs: it is looked up again after the battles
// were written without one. A session stored later finds them itself (database linkBattleResults), so none is missed.
func importOne(st Store, s Summary, details []detail, now func() time.Time, n *Stats) error {
	for try := 0; ; try++ {
		l, linked, err := st.BattleForRecordFile(s.Record + ".jsonl.gz")
		if err != nil {
			return fmt.Errorf("%s: %w", s.Record, err)
		}
		if try > 0 && !linked {
			return nil
		}
		var link *database.BattleLink
		if linked {
			link = &l
			n.Linked++
		}
		rows, err := Build(s, details, link, now())
		if err != nil {
			return err
		}
		for _, r := range rows {
			changed, err := st.UpsertBattleResult(r)
			if err != nil {
				return fmt.Errorf("%s battle %d: %w", s.Record, r.Idx, err)
			}
			if try == 0 {
				n.Battles++
			}
			if changed {
				n.Changed++
			}
		}
		if linked {
			return nil
		}
	}
}

// SummaryFiles lists dir's *.summary.json files, sorted.
func SummaryFiles(dir string) ([]string, error) {
	fs, err := filepath.Glob(filepath.Join(dir, "*"+summarySuffix))
	sort.Strings(fs)
	return fs, err
}
