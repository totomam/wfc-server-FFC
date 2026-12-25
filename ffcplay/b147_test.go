package ffcplay

import (
	"testing"
	"time"
	"wwfc/database"
)

// Batch 147: a Battle with Anyone match against the bot is a matched search and match time, not a long failed search.
func TestBotMatchIsAMatch(t *testing.T) {
	tr, st, now := newStatsTracker()
	const pid, bot = 1000009147, 999000001
	tr.status(pid, "3")
	*now = now.Add(30 * time.Second)
	tr.botMatch(pid, bot, true)
	*now = now.Add(time.Second)
	tr.status(pid, "3") // the console says "searching" again after the reservation
	*now = now.Add(17 * time.Minute)
	tr.tick()
	tr.botMatch(pid, bot, false)
	*now = now.Add(5 * time.Second)
	tr.status(pid, "1")
	drain(tr) // what tick moved to the queue; the match time is still pending
	var match float64
	for _, d := range tr.pending[pid] {
		match += d.Match
	}
	if total := float64(st.play[pid]) + match; match < 17*60 || total < 30+17*60 || total > 40+17*60 {
		t.Fatalf("credited %v s, %v s of it as the match", total, match)
	}
	if len(st.searches) != 1 {
		t.Fatalf("%d search rows", len(st.searches))
	}
	s := st.searches[0]
	if s.Outcome != database.SearchMatched || s.WaitMS != 30000 || s.OpponentPID == nil || *s.OpponentPID != bot || s.MType == nil || *s.MType != database.MTypeAnyone {
		t.Fatalf("row %+v", s)
	}
	// The next search is a new one.
	tr.status(pid, "3")
	*now = now.Add(20 * time.Second)
	tr.status(pid, "1")
	drain(tr)
	if len(st.searches) != 2 || st.searches[1].Outcome != database.SearchCancelled || st.searches[1].WaitMS != 20000 {
		t.Fatalf("second row %+v", st.searches)
	}
}

// The console vanishes in the middle: nothing stays behind, and the late end of the match is harmless.
func TestBotMatchConsoleGone(t *testing.T) {
	tr, st, now := newStatsTracker()
	tr.status(5, "3")
	tr.botMatch(5, 999000001, true)
	*now = now.Add(time.Minute)
	tr.closed(5)
	tr.botMatch(5, 999000001, false)
	drain(tr)
	if len(tr.bots) != 0 || len(tr.play) != 0 || len(st.searches) != 1 {
		t.Fatalf("left behind: %v %v, %d rows", tr.bots, tr.play, len(st.searches))
	}
}
