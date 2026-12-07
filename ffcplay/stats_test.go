package ffcplay

import (
	"sync"
	"testing"
	"time"
	"wwfc/database"
)

// statsStore adds InsertSearch to the fake (the tracker finds it with a type assertion).
type statsStore struct {
	fakeStore
	smu      sync.Mutex
	searches []database.Search
}

func (f *statsStore) InsertSearch(s database.Search) error {
	f.smu.Lock()
	defer f.smu.Unlock()
	f.searches = append(f.searches, s)
	return nil
}

func newStatsTracker() (*tracker, *statsStore, *time.Time) {
	st := &statsStore{}
	tr := newTracker()
	now := t0
	tr.now = func() time.Time { return now }
	tr.enabled = true
	tr.stats = true
	tr.store = st
	tr.queue = make(chan func(Store), queueSize)
	return tr, st, &now
}

func TestSearchOutcomes(t *testing.T) {
	tr, st, now := newStatsTracker()
	// 1: searches, reserves (5), the RESV_OK matches it with 2 (who was also searching).
	tr.status(1, "3")
	tr.status(2, "3")
	*now = now.Add(6 * time.Second)
	tr.status(1, "5")
	*now = now.Add(time.Second)
	tr.reserved(2, 1, 0)
	// 3: searches and goes back to the menu after 80 s.
	tr.status(3, "3")
	*now = now.Add(80 * time.Second)
	tr.status(3, "1")
	// 4: searches and disconnects; 5: searches for 16 minutes (timeout); 6: re-sends 3 (still one search).
	tr.status(4, "3")
	tr.closed(4)
	tr.status(5, "3")
	tr.status(6, "3")
	tr.status(6, "3")
	*now = now.Add(16 * time.Minute)
	tr.tick()
	// A player who never searched: no row.
	tr.status(7, "1")
	tr.status(7, "2")
	drain(tr)
	got := map[uint32]database.Search{}
	for _, s := range st.searches {
		if _, dup := got[s.ProfileID]; dup {
			t.Fatal("two rows for", s.ProfileID)
		}
		got[s.ProfileID] = s
	}
	if len(got) != 6 {
		t.Fatal(st.searches)
	}
	if s := got[1]; s.Outcome != database.SearchMatched || s.WaitMS != 7000 || s.OpponentPID == nil || *s.OpponentPID != 2 || s.MType == nil || *s.MType != 0 {
		t.Fatalf("1: %+v", s)
	}
	if s := got[2]; s.Outcome != database.SearchMatched || *s.OpponentPID != 1 {
		t.Fatalf("2: %+v", s)
	}
	if s := got[3]; s.Outcome != database.SearchCancelled || s.WaitMS != 80000 {
		t.Fatalf("3: %+v", s)
	}
	if got[4].Outcome != database.SearchDisconnect || got[5].Outcome != database.SearchTimeout || got[6].Outcome != database.SearchTimeout {
		t.Fatalf("%+v %+v %+v", got[4], got[5], got[6])
	}
	if len(tr.searches) != 0 {
		t.Fatal(tr.searches)
	}
}

func TestSearchMatchedByStatusAndStatsOff(t *testing.T) {
	tr, st, now := newStatsTracker()
	// A host found by someone else: 3 -> 6 after the other player's RESERVATION reached it (the RESV_OK leg is
	// the host's own, so the status may arrive first).
	tr.status(10, "3")
	*now = now.Add(20 * time.Second)
	tr.status(10, "6")
	drain(tr)
	if len(st.searches) != 1 || st.searches[0].Outcome != database.SearchMatched || st.searches[0].OpponentPID != nil {
		t.Fatal(st.searches)
	}
	// Stats off: no search rows, no who_left.
	tr2, st2, now2 := newStatsTracker()
	tr2.stats = false
	tr2.status(1, "3")
	tr2.reserved(1, 2, 0)
	tr2.natnegResult(1, 2, 1)
	*now2 = now2.Add(time.Minute)
	tr2.status(2, "1")
	drain(tr2)
	if len(st2.searches) != 0 || len(st2.battles) != 1 || st2.battles[0].WhoLeft != "" {
		t.Fatal(st2.searches, st2.battles)
	}
}

func TestBattleWhoLeft(t *testing.T) {
	tr, st, now := newStatsTracker()
	// Guest leaves while the host is still in the match.
	tr.reserved(1, 2, 3)
	tr.status(1, "2")
	tr.status(2, "6")
	tr.natnegResult(1, 2, 1)
	*now = now.Add(time.Minute)
	tr.status(2, "1")
	// Host leaves after the guest already left the match status: both.
	tr.reserved(3, 4, 3)
	tr.status(3, "2")
	tr.status(4, "6")
	tr.natnegResult(3, 4, 1)
	*now = now.Add(time.Minute)
	tr.play[4].setStatus("1") // guest's status changed without ending (e.g. a status the battle code skipped)
	tr.status(3, "1")
	// Host disconnects.
	tr.reserved(5, 6, 3)
	tr.natnegResult(5, 6, 1)
	tr.closed(5)
	// NATNEG failure: unknown.
	tr.reserved(7, 8, 3)
	tr.natnegResult(7, 8, 0)
	drain(tr)
	got := map[uint32]string{}
	for _, b := range st.battles {
		got[b.HostPID] = b.WhoLeft
	}
	want := map[uint32]string{1: "guest", 3: "both", 5: "host", 7: "unknown"}
	for k, v := range want {
		if got[k] != v {
			t.Fatal(k, got)
		}
	}
}
