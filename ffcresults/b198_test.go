package ffcresults

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
	"wwfc/database"
)

// Batch 198: what the job settled besides the simulator: who left, a knockout that wasn't one, a give-up that doesn't fit, and
// a simulator that had a problem. Every row says how many battles the record has.
func TestB198Settled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "20261220-043257_5_6.summary.json")
	if err := os.WriteFile(path, []byte(`{"record":"20261220-043257_5_6","legs":[{"leg":0,"pid":5},{"leg":1,"pid":6}],"sim_exit":0,"battles_total":8,"battles":[
		{"index":1,"reason":"ko","winner":0,"side_legs":[1,0]},
		{"index":2,"reason":"give_up","winner_guess":1,"give_up_ok":true,"false_ko":true,"side_legs":[1,0]},
		{"index":3,"reason":"give_up","winner_guess":1,"give_up_ok":false,"side_legs":[1,0]},
		{"index":4,"reason":"ko","winner":1,"side_legs":[1,0],"warnings":["x"]},
		{"index":5,"reason":"recording_end","winner":null,"side_legs":[1,0]},
		{"index":6,"reason":"quit","winner":1,"side_legs":[1,0]},
		{"index":8,"reason":"data_gap"},
		{"index":7,"reason":null,"side_legs":[1,0]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := ReadSummary(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := Build(s, nil, &database.BattleLink{ID: 3, HostPID: 6, GuestPID: 5}, now)
	if err != nil || len(rows) != 8 {
		t.Fatal(rows, err)
	}
	for i, want := range []struct {
		idx          int
		end          string
		winner, quit uint32
		ok           bool
	}{{1, "ko", 6, 0, true}, {2, "giveup", 5, 6, true}, {3, "giveup", 0, 0, false}, {4, "ko", 0, 0, false}, {5, "incomplete", 0, 0, false},
		{6, "quit", 5, 6, true}, {8, "incomplete", 0, 0, false}, {7, "incomplete", 0, 0, false}} {
		r, pid := rows[i], func(p *uint32) uint32 {
			if p == nil {
				return 0
			}
			return *p
		}
		if r.Idx != want.idx || r.EndType != want.end || pid(r.WinnerPID) != want.winner || pid(r.QuitPID) != want.quit || r.SimOK != want.ok ||
			r.RecordBattles == nil || *r.RecordBattles != 8 {
			t.Errorf("battle %d: %+v", want.idx, r)
		}
	}
	if !reflect.DeepEqual(rows[1].Flags[0], "false_ko") {
		t.Error(rows[1].Flags)
	}
	one := 1
	s.SimExit = &one
	if rows, _ = Build(s, nil, nil, now); rows[0].SimOK || rows[0].WinnerPID != nil || !rows[1].SimOK {
		t.Errorf("failed replay: %+v", rows[0])
	}
}

// A session in which no battle started is one row that says so.
func TestB198NoBattle(t *testing.T) {
	zero := 0
	s := Summary{Record: "20261220-043257_5_6", Legs: []summaryLeg{{PID: 5}, {Leg: 1, PID: 6}}, Total: &zero}
	rows, err := Build(s, nil, &database.BattleLink{ID: 3, HostPID: 5, GuestPID: 6}, now)
	if err != nil || len(rows) != 1 || rows[0].Idx != 0 || rows[0].SimOK || !reflect.DeepEqual(rows[0].Flags, []string{"no_battle"}) || *rows[0].RecordBattles != 0 || *rows[0].SessionID != 3 {
		t.Fatalf("%+v %v", rows, err)
	}
}

// lateStore: the battle session is stored while the results are written.
type lateStore struct {
	fakeStore
	asked int
	link  database.BattleLink
}

func (f *lateStore) BattleForRecordFile(string) (database.BattleLink, bool, error) {
	f.asked++
	return f.link, f.asked > 1, nil
}

// The session stored in between is found, and computed_at is asked after it was.
func TestB198LateSession(t *testing.T) {
	st := &lateStore{link: database.BattleLink{ID: 9, HostPID: 600000201, GuestPID: 600000202}}
	asked := []int{}
	n := Import(st, []string{filepath.Join("testdata", rec+".summary.json")}, io.Discard, func() time.Time { asked = append(asked, st.asked); return now })
	if n.Battles != 3 || n.Linked != 1 || n.Failed != 0 || !reflect.DeepEqual(asked, []int{1, 2}) {
		t.Fatalf("%+v %v", n, asked)
	}
	for _, r := range st.rows {
		if r.SessionID == nil || *r.SessionID != 9 {
			t.Fatalf("%+v", r)
		}
	}
}
