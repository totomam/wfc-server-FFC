package ffcplay

import (
	"sync"
	"testing"
	"time"
	"wwfc/database"
)

var t0 = time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)

func sec(n float64) float64 { return n }

func TestPlaytimeLobbyGraceAndKeepAlive(t *testing.T) {
	s := &playState{status: "1"}
	s.advance(t0, false)                        // login-ish command
	c := s.advance(t0.Add(2*time.Minute), true) // ka at +2 min: lobby within grace
	if c.Lobby != 120 || c.Active != 120 {
		t.Fatal("first ka", c)
	}
	c = s.advance(t0.Add(4*time.Minute), true) // ka at +4: only up to +3 min counts
	if c.Lobby != 60 {
		t.Fatal("second ka", c)
	}
	c = s.advance(t0.Add(6*time.Minute), true) // idle
	if c.Active != 0 || !c.Day.IsZero() {
		t.Fatal("idle credited", c)
	}
	c = s.advance(t0.Add(7*time.Minute), false) // a real command: interval still idle (grace counts from last real)
	if c.Active != 0 {
		t.Fatal("idle before real command credited", c)
	}
	c = s.advance(t0.Add(8*time.Minute), true)
	if c.Lobby != 60 {
		t.Fatal("after real command", c)
	}
}

func TestPlaytimeMatchCapAndGap(t *testing.T) {
	s := &playState{status: "1"}
	s.advance(t0, false)
	s.setStatus("2")
	total := 0.0
	for i := 1; i <= 30; i++ { // 60 min of keep-alives every 2 min in a match
		total += s.advance(t0.Add(time.Duration(i)*2*time.Minute), true).Match
	}
	if total != matchCap.Seconds() {
		t.Fatal("match cap", total)
	}
	// Leaving and re-entering a match starts a new stretch.
	s.setStatus("1")
	s.setStatus("6")
	c := s.advance(t0.Add(62*time.Minute), true)
	if c.Match != 120 {
		t.Fatal("new stretch", c)
	}
	// A 15-minute gap is not counted and resets the stretch.
	c = s.advance(t0.Add(77*time.Minute), true)
	if c.Active != 0 {
		t.Fatal("gap credited", c)
	}
}

func TestPlaytimeSearchCap(t *testing.T) {
	s := &playState{status: "1"}
	s.advance(t0, false)
	s.setStatus("3")
	total := 0.0
	for i := 1; i <= 7; i++ {
		total += s.advance(t0.Add(time.Duration(i)*2*time.Minute), true).Search
	}
	if total != searchCap.Seconds() {
		t.Fatal("search cap", total)
	}
}

func TestPlaytimeDayIsUTCOfEnd(t *testing.T) {
	s := &playState{status: "2"}
	end := time.Date(2026, 12, 7, 0, 0, 30, 0, time.UTC)
	s.advance(end.Add(-time.Minute), false)
	c := s.advance(end, true)
	if c.Day != time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC) || c.Match != 60 {
		t.Fatal(c)
	}
}

type fakeStore struct {
	mu       sync.Mutex
	battles  []database.Battle
	play     map[uint32]int
	links    [][2]uint32
	devices  []string
	linkFunc func(pid, ch uint32) bool
}

func (f *fakeStore) InsertBattle(b database.Battle) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.battles = append(f.battles, b)
	return int64(len(f.battles)), nil
}
func (f *fakeStore) AddPlaytime(pid uint32, day time.Time, a, m, s, l int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.play == nil {
		f.play = map[uint32]int{}
	}
	f.play[pid] += a
	return nil
}
func (f *fakeStore) CompleteDiscordLink(pid, ch uint32, device string, now time.Time) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links = append(f.links, [2]uint32{pid, ch})
	f.devices = append(f.devices, device)
	return true, "123", nil
}

// newTestTracker: enabled, with a manual clock and a synchronous queue drain.
func newTestTracker(st *fakeStore) (*tracker, *time.Time) {
	tr := newTracker()
	now := t0
	tr.now = func() time.Time { return now }
	tr.enabled = true
	tr.store = st
	tr.queue = make(chan func(Store), queueSize)
	return tr, &now
}

func drain(tr *tracker) {
	for {
		select {
		case f := <-tr.queue:
			f(tr.store)
		default:
			return
		}
	}
}

func TestBattleLifecycle(t *testing.T) {
	st := &fakeStore{}
	tr, now := newTestTracker(st)
	const host, guest = 603706559, 1000000059
	tr.status(guest, "5")
	tr.reserved(host, guest, 3)
	tr.status(guest, "2")
	tr.status(host, "6")
	*now = now.Add(time.Second)
	tr.natnegResult(guest, host, 1) // either order
	*now = now.Add(3 * time.Second)
	tr.status(host, "1") // flicker inside endSettle: ignored
	tr.status(host, "6")
	*now = now.Add(12 * time.Minute)
	tr.status(guest, "1")
	drain(tr)
	if len(st.battles) != 1 {
		t.Fatal(st.battles)
	}
	b := st.battles[0]
	if b.HostPID != host || b.GuestPID != guest || b.MType != 3 || !b.Connected || b.EndReason != "left_match" ||
		b.NatnegResult == nil || *b.NatnegResult != 1 || b.EndedAt.Sub(*b.NatnegAt) != 12*time.Minute+3*time.Second {
		t.Fatalf("%+v", b)
	}
	if len(tr.battles) != 0 {
		t.Fatal("battle still open")
	}
}

func TestBattleNatnegFailNoNatnegDisconnectSuperseded(t *testing.T) {
	st := &fakeStore{}
	tr, now := newTestTracker(st)
	tr.reserved(1, 2, 0)
	tr.natnegResult(1, 2, 0)
	tr.reserved(3, 4, 0)
	*now = now.Add(61 * time.Second)
	tr.tick()
	tr.reserved(5, 6, 3)
	tr.natnegResult(5, 6, 1)
	tr.closed(6)
	tr.reserved(7, 8, 3)
	tr.reserved(8, 9, 3) // 8 starts another: 7-8 superseded
	drain(tr)
	got := map[uint32]string{}
	for _, b := range st.battles {
		got[b.HostPID] = b.EndReason
	}
	want := map[uint32]string{1: "natneg_failed", 3: "no_natneg", 5: "disconnect", 7: "superseded"}
	for k, v := range want {
		if got[k] != v {
			t.Fatal(k, got)
		}
	}
	if len(tr.battles) != 1 {
		t.Fatal(tr.battles)
	}
	tr.shutdownForTest()
	drain(tr)
	if st.battles[len(st.battles)-1].EndReason != "server_restart" {
		t.Fatal(st.battles)
	}
}

func (tr *tracker) shutdownForTest() {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for k, b := range tr.battles {
		tr.finishBattle(k, b, tr.now(), "server_restart")
	}
}

func TestPlaytimeFlushAndClose(t *testing.T) {
	st := &fakeStore{}
	tr, now := newTestTracker(st)
	tr.command(42, false)
	tr.status(42, "2")
	for i := 0; i < 5; i++ {
		*now = now.Add(2 * time.Minute)
		tr.command(42, true)
	}
	tr.tick()
	drain(tr)
	if st.play[42] != 600 {
		t.Fatal(st.play)
	}
	*now = now.Add(90 * time.Second)
	tr.closed(42)
	tr.tick()
	drain(tr)
	if st.play[42] != 690 {
		t.Fatal(st.play)
	}
	if _, ok := tr.play[42]; ok {
		t.Fatal("clock kept after close")
	}
	if _, ok := tr.pending[42]; ok {
		t.Fatal("pending kept after flush of a closed profile")
	}
}

func TestFriendChallengeAndDevice(t *testing.T) {
	st := &fakeStore{}
	tr, _ := newTestTracker(st)
	tr.noteDevice(77, "melonDS")
	tr.noteDevice(78, "Bill Nye")
	tr.friend(1000000001, 77, 603000000) // ordinary friend: ignored
	tr.friend(1000000001, 77, database.ChallengePIDMin+5)
	tr.friend(1000000002, 78, database.ChallengePIDMax)
	drain(tr)
	if len(st.links) != 2 || st.devices[0] != "melonDS" || st.devices[1] != "DS" {
		t.Fatal(st.links, st.devices)
	}
}

func TestDisabledIsNoop(t *testing.T) {
	tr := newTracker()
	tr.command(1, false)
	tr.status(1, "2")
	tr.reserved(1, 2, 3)
	tr.friend(1, 1, database.ChallengePIDMin)
	tr.closed(1)
	if len(tr.play) != 0 || len(tr.battles) != 0 {
		t.Fatal("disabled tracker recorded something")
	}
}

func TestQueueFullDoesNotBlock(t *testing.T) {
	st := &fakeStore{}
	tr, _ := newTestTracker(st)
	tr.queue = make(chan func(Store), 1)
	done := make(chan struct{})
	go func() {
		for i := uint32(0); i < 10; i++ {
			tr.reserved(100+2*i, 101+2*i, 0)
			tr.natnegResult(100+2*i, 101+2*i, 0)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("hook blocked on a full queue")
	}
}

var _ = sec
