package ffcresults

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"wwfc/database"
)

const rec = "20261220-043257_600000201_600000202"

var now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

// fakeStore keeps rows by (record_file, idx) and reports changed like the database's upsert.
type fakeStore struct {
	links map[string]database.BattleLink
	rows  map[string]database.BattleResult
}

func key(r database.BattleResult) string { return r.RecordFile + "#" + string(rune('0'+r.Idx)) }

func (f *fakeStore) BattleForRecordFile(file string) (database.BattleLink, bool, error) {
	l, ok := f.links[file]
	return l, ok, nil
}

func (f *fakeStore) UpsertBattleResult(r database.BattleResult) (bool, error) {
	if f.rows == nil {
		f.rows = map[string]database.BattleResult{}
	}
	old, ok := f.rows[key(r)]
	r.ComputedAt = time.Time{}
	f.rows[key(r)] = r
	return !ok || !reflect.DeepEqual(old, r), nil
}

// Batch 89: a summary and its simulator output become one row per battle: end types, winner and quitter by profile,
// teams (rows only), KOs and damage per side, host/guest from the linked battle session.
func TestBuildLinked(t *testing.T) {
	s, err := ReadSummary(filepath.Join("testdata", rec+".summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := readDetails(filepath.Join("testdata", rec+".jsonl"))
	if len(d) != 2 {
		t.Fatal("details", len(d))
	}
	cookie := int64(0xabc)
	// The battle row has the JP player as host: sides are swapped onto host/guest.
	link := &database.BattleLink{ID: 42, HostPID: 600000202, GuestPID: 600000201, NatnegCookie: &cookie}
	rows, err := Build(s, d, link, now)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	r := rows[0]
	if r.SessionID == nil || *r.SessionID != 42 || r.NatnegCookie == nil || *r.NatnegCookie != 0xabc || r.RecordFile != rec+".jsonl.gz" || r.Idx != 1 ||
		r.HostPID != 600000202 || r.HostRegion != "JP" || r.GuestPID != 600000201 || r.GuestRegion != "US" {
		t.Fatalf("%+v", r)
	}
	if r.EndType != database.EndKO || r.WinnerPID == nil || *r.WinnerPID != 600000202 || r.QuitPID != nil || !r.SimOK || *r.Turns != 10 ||
		r.SimVersion != "ffc-replay 1.0" || len(r.Flags) != 0 {
		t.Fatalf("%+v", r)
	}
	if want := time.Date(2026, 12, 20, 4, 33, 38, 626e6, time.UTC); r.StartedAt == nil || !r.StartedAt.Equal(want) || *r.TStartMS != 41626 || *r.TEndMS != 781013 {
		t.Fatal(r.StartedAt, *r.TStartMS)
	}
	// Host = sim side 1: its team; it won by KO, so all three of the other side count (batch 102); damage per side.
	if string(r.TeamHost) != `{"rows":[75,61,80],"formation":1,"rank":18}` || string(r.TeamGuest) != `{"rows":[106,96,139],"formation":0,"rank":20}` {
		t.Fatal(string(r.TeamHost), string(r.TeamGuest))
	}
	if !reflect.DeepEqual(r.KOs, []int32{3, 0}) || !reflect.DeepEqual(r.Dmg, []int32{313, 134}) {
		t.Fatal(r.KOs, r.Dmg)
	}
	if strings.Contains(string(r.TeamHost)+string(r.TeamGuest), "P0") {
		t.Fatal("a name in a team")
	}
	g := rows[1]
	if g.EndType != database.EndGiveUp || *g.WinnerPID != 600000201 || g.QuitPID == nil || *g.QuitPID != 600000202 || !g.SimOK ||
		!reflect.DeepEqual(g.Flags, []string{"winner_guess", "sim_warning"}) {
		t.Fatalf("%+v", g)
	}
	x := rows[2]
	if x.EndType != database.EndDesync || x.WinnerPID != nil || x.SimOK || x.TeamHost != nil || !reflect.DeepEqual(x.Flags, []string{"sim_warning", "no_detail"}) {
		t.Fatalf("%+v", x)
	}
}

func TestBuildUnlinkedAndEndTypes(t *testing.T) {
	s, _ := ReadSummary(filepath.Join("testdata", rec+".summary.json"))
	rows, err := Build(s, nil, nil, now)
	if err != nil || rows[0].SessionID != nil || rows[0].HostPID != 600000201 || rows[0].Flags[0] != "host_unknown" || *rows[0].WinnerPID != 600000202 {
		t.Fatalf("%+v %v", rows[0], err)
	}
	rows, _ = Build(s, nil, &database.BattleLink{ID: 1, HostPID: 5, GuestPID: 6}, now)
	if rows[0].SessionID != nil || !reflect.DeepEqual(rows[0].Flags[:2], []string{"host_unknown", "link_mismatch"}) {
		t.Fatalf("%+v", rows[0])
	}
	str := func(s string) *string { return &s }
	for _, c := range []struct {
		in    *string
		want  string
		flags []string
		ok    bool
	}{
		{str("ko"), "ko", nil, true}, {str("draw"), "ko", []string{"draw"}, true}, {str("give_up"), "giveup", nil, true},
		{str("recording_end"), "incomplete", nil, false}, {str("desync"), "desync", nil, false},
		{str("data_gap"), "incomplete", []string{"data_gap"}, false}, {nil, "incomplete", []string{"no_end"}, false},
		{str("Weird!"), "incomplete", []string{"reason_eird"}, false},
	} {
		got, flags, ok := endType(c.in)
		if got != c.want || !reflect.DeepEqual(flags, c.flags) || ok != c.ok {
			t.Fatal(c, got, flags, ok)
		}
	}
	if _, err := Build(Summary{Record: "x", Legs: []summaryLeg{{PID: 1}}}, nil, nil, now); err == nil {
		t.Fatal("one leg accepted")
	}
}

// Batch 89: Import is idempotent, links through record_file, skips battle bot records and reports bad files.
func TestImport(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{rec + ".summary.json", rec + ".jsonl"} {
		b, _ := os.ReadFile(filepath.Join("testdata", n))
		_ = os.WriteFile(filepath.Join(dir, n), b, 0o600)
	}
	bot := Summary{Record: "20261220-050000_600000201_999000001", Legs: []summaryLeg{{PID: 600000201}, {Leg: 1, PID: 999000001, Role: "bot"}},
		Battles: []summaryBattle{{}}}
	bb, _ := json.Marshal(bot)
	_ = os.WriteFile(filepath.Join(dir, bot.Record+".summary.json"), bb, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "broken.summary.json"), []byte("{"), 0o600)
	// Batch 91: a bot record with no battle exported has no legs, only the record name; and a human session with no
	// battle. Both are skipped, not failed.
	_ = os.WriteFile(filepath.Join(dir, "20261221-234517_600000201_999000001.summary.json"), []byte(`{"battles":[]}`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "20261221-235000_600000201_600000202.summary.json"), []byte(`{"battles":[]}`), 0o600)

	st := &fakeStore{links: map[string]database.BattleLink{rec + ".jsonl.gz": {ID: 7, HostPID: 600000201, GuestPID: 600000202}}}
	paths, err := SummaryFiles(dir)
	if err != nil || len(paths) != 5 {
		t.Fatal(paths, err)
	}
	var out bytes.Buffer
	n := Import(st, paths, &out, at(now))
	if n != (Stats{Files: 5, Battles: 3, Changed: 3, Linked: 1, SkippedBot: 2, SkippedEmpty: 1, Failed: 1}) || !strings.Contains(out.String(), "broken.summary.json") {
		t.Fatalf("%+v %s", n, out.String())
	}
	for _, r := range st.rows {
		if r.SessionID == nil || *r.SessionID != 7 || r.HostPID != 600000201 {
			t.Fatalf("%+v", r)
		}
	}
	n = Import(st, paths[:2], &out, at(now.Add(time.Hour)))
	if n.Battles != 3 || n.Changed != 0 || len(st.rows) != 3 {
		t.Fatalf("re-import changed rows: %+v", n)
	}
}

// Batch 89 (ops review): the simulator reports by battle side, and relay leg 0 often plays side 1. With side_legs
// [1, 0] the winner of side 1 is leg 0's player, and the teams swap; without side_legs nothing is credited.
func TestBuildMapsSidesThroughLegs(t *testing.T) {
	s, _ := ReadSummary(filepath.Join("testdata", rec+".summary.json"))
	base, _ := Build(s, nil, nil, now)
	for i := range s.Battles {
		s.Battles[i].SideLegs = []int{1, 0}
	}
	rows, err := Build(s, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	// battle 1: the simulator's winner is side 1; side 1 is leg 0 = the first leg's pid
	if rows[0].WinnerPID == nil || *rows[0].WinnerPID != s.Legs[0].PID || *base[0].WinnerPID != s.Legs[1].PID {
		t.Fatalf("swapped sides: winner %v (identity %v)", rows[0].WinnerPID, base[0].WinnerPID)
	}
	// battle 2: give-up, winner_guess side 0 = leg 1; the quitter is leg 0
	if *rows[1].WinnerPID != s.Legs[1].PID || *rows[1].QuitPID != s.Legs[0].PID {
		t.Fatalf("swapped give-up: winner %v quit %v", *rows[1].WinnerPID, *rows[1].QuitPID)
	}
	for i := range s.Battles {
		s.Battles[i].SideLegs = nil
	}
	rows, _ = Build(s, nil, nil, now)
	for _, r := range rows {
		if r.WinnerPID != nil || r.QuitPID != nil || r.TeamHost != nil {
			t.Fatalf("no side_legs but credited: %+v", r)
		}
		found := false
		for _, f := range r.Flags {
			found = found || f == "side_unknown"
		}
		if !found {
			t.Fatalf("no side_unknown flag: %v", r.Flags)
		}
	}
}

func at(t time.Time) func() time.Time { return func() time.Time { return t } }
