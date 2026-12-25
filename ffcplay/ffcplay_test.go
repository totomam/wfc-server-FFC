package ffcplay

import (
	"sync"
	"testing"
	"time"
	"wwfc/common"
	"wwfc/database"
)

var t0 = time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)

func sec(n float64) float64 { return n }

func TestPlaytimeLobbyGraceAndKeepAlive(t *testing.T) {
	s := &playState{status: "1"}
	s.advance(t0, false)                             // login-ish command
	c := sum(s.advance(t0.Add(2*time.Minute), true)) // ka at +2 min: lobby within grace
	if c.Lobby != 120 || c.Active != 120 {
		t.Fatal("first ka", c)
	}
	c = sum(s.advance(t0.Add(4*time.Minute), true)) // ka at +4: only up to +3 min counts
	if c.Lobby != 60 {
		t.Fatal("second ka", c)
	}
	c = sum(s.advance(t0.Add(6*time.Minute), true)) // idle
	if c.Active != 0 || !c.Day.IsZero() {
		t.Fatal("idle credited", c)
	}
	c = sum(s.advance(t0.Add(7*time.Minute), false)) // a real command: interval still idle (grace counts from last real)
	if c.Active != 0 {
		t.Fatal("idle before real command credited", c)
	}
	c = sum(s.advance(t0.Add(8*time.Minute), true))
	if c.Lobby != 60 {
		t.Fatal("after real command", c)
	}
}

func TestPlaytimeMatchLongAndGap(t *testing.T) {
	s := &playState{status: "1"}
	s.advance(t0, false)
	s.setStatus("2")
	total := 0.0
	for i := 1; i <= 30; i++ { // 60 min of keep-alives every 2 min in a match: all counted (under the 2 h cap)
		total += sum(s.advance(t0.Add(time.Duration(i)*2*time.Minute), true)).Match
	}
	if total != 3600 {
		t.Fatal("match time", total)
	}
	// Leaving and re-entering a match starts a new stretch.
	s.setStatus("1")
	s.setStatus("6")
	c := sum(s.advance(t0.Add(62*time.Minute), true))
	if c.Match != 120 {
		t.Fatal("new stretch", c)
	}
	// Batch 37: in a match a 15-minute gap is play (a battle sends nothing but keep-alives) and is counted.
	c = sum(s.advance(t0.Add(77*time.Minute), true))
	if c.Match != 15*60 {
		t.Fatal("in-match gap", c)
	}
	// In the menu a 15-minute gap is still not counted.
	s.setStatus("1")
	s.advance(t0.Add(78*time.Minute), false)
	c = sum(s.advance(t0.Add(93*time.Minute), false))
	if c.Active != 0 {
		t.Fatal("menu gap credited", c)
	}
}

// Batch 37 (data review 2026-12-15, "Playtime fix"): a 50-minute battle in which the console sends nothing at all is
// credited about 50 minutes of match time, whether the player goes back to the menu or the connection closes; the
// minute ticks in between must not forget the clock. The 2 h cap still holds.
func TestPlaytimeSilentBattle50Min(t *testing.T) {
	for _, end := range []string{"menu", "close"} {
		st := &fakeStore{}
		tr, now := newTestTracker(st)
		const pid = 1900000437
		tr.command(pid, false)
		tr.status(pid, "2")
		for i := 0; i < 50; i++ { // the server's minute ticks during the silent battle
			*now = now.Add(time.Minute)
			tr.tick()
		}
		if end == "menu" {
			tr.status(pid, "1")
		} else {
			tr.closed(pid)
		}
		tr.tick()
		drain(tr)
		if st.play[pid] < 49*60 || st.play[pid] > 50*60 {
			t.Fatalf("%s: silent 50-minute battle credited %d s, want about 3000", end, st.play[pid])
		}
	}

	// Silent for longer than the cap: the clock is credited the 2 h and forgotten.
	st := &fakeStore{}
	tr, now := newTestTracker(st)
	tr.command(7, false)
	tr.status(7, "6")
	for i := 0; i < 130; i++ {
		*now = now.Add(time.Minute)
		tr.tick()
	}
	drain(tr)
	if _, kept := tr.play[7]; kept || st.play[7] != int(matchCap.Seconds()) {
		t.Fatalf("over the cap: credited %d s, clock kept %v", st.play[7], kept)
	}
}

func TestPlaytimeMatchCap2h(t *testing.T) {
	s := &playState{status: "1"}
	s.advance(t0, false)
	s.setStatus("6")
	total := 0.0
	for i := 1; i <= 90; i++ { // 3 h of keep-alives in one unbroken match stretch: only 2 h count
		total += sum(s.advance(t0.Add(time.Duration(i)*2*time.Minute), true)).Match
	}
	if total != matchCap.Seconds() {
		t.Fatal("match cap", total)
	}
}

func TestPlaytimeSearchCap(t *testing.T) {
	s := &playState{status: "1"}
	s.advance(t0, false)
	s.setStatus("3")
	total := 0.0
	for i := 1; i <= 7; i++ {
		total += sum(s.advance(t0.Add(time.Duration(i)*2*time.Minute), true)).Search
	}
	if total != searchCap.Seconds() {
		t.Fatal("search cap", total)
	}
}

func TestPlaytimeServerDaySplit(t *testing.T) {
	ny := common.CurrentServerDay() // default 06:00 America/New_York
	if ny.Hour != common.DefaultDayResetHour || ny.Loc.String() != common.DefaultDayResetZone {
		t.Fatal(ny)
	}
	day := func(s string) time.Time { d, _ := time.Parse("2006-01-02", s); return d }
	// Winter: the reset is 11:00 UTC. 10 min in a match from 10:55 to 11:05 UTC: 5 min each side.
	s := &playState{status: "2"}
	s.advance(time.Date(2026, 12, 7, 10, 55, 0, 0, time.UTC), false)
	cs := s.advance(time.Date(2026, 12, 7, 11, 5, 0, 0, time.UTC), true)
	if len(cs) != 2 || cs[0].Day != day("2026-12-06") || cs[0].Match != 300 || cs[1].Day != day("2026-12-07") || cs[1].Match != 300 {
		t.Fatal(cs)
	}
	// UTC midnight is NOT a boundary any more: 23:59 -> 00:01 UTC is all one server day (Dec 6 in New York).
	s = &playState{status: "2"}
	s.advance(time.Date(2026, 12, 6, 23, 59, 0, 0, time.UTC), false)
	cs = s.advance(time.Date(2026, 12, 7, 0, 1, 0, 0, time.UTC), true)
	if len(cs) != 1 || cs[0].Day != day("2026-12-06") || cs[0].Match != 120 {
		t.Fatal(cs)
	}
	// Spring-forward Sunday 2027-03-14: the reset is 10:00 UTC (06:00 EDT); 09:58 -> 10:02 UTC splits 2+2 min.
	s = &playState{status: "3"}
	s.advance(time.Date(2027, 3, 14, 9, 58, 0, 0, time.UTC), false)
	cs = s.advance(time.Date(2027, 3, 14, 10, 2, 0, 0, time.UTC), true)
	if len(cs) != 2 || cs[0].Day != day("2027-03-13") || cs[0].Search != 120 || cs[1].Day != day("2027-03-14") || cs[1].Search != 120 {
		t.Fatal(cs)
	}
	// Fall-back Sunday 2026-11-01: the reset is 11:00 UTC (06:00 EST). Menu grace 10:59 -> 11:02 (3 min) splits 1+2.
	s = &playState{status: "1"}
	s.advance(time.Date(2026, 11, 1, 10, 59, 0, 0, time.UTC), false)
	cs = s.advance(time.Date(2026, 11, 1, 11, 5, 0, 0, time.UTC), true)
	if len(cs) != 2 || cs[0].Day != day("2026-10-31") || cs[0].Lobby != 60 || cs[1].Day != day("2026-11-01") || cs[1].Lobby != 120 {
		t.Fatal(cs)
	}
	// A match stretch across the reset (winter: 11:00 UTC) is split 5+5 min, with no stretch cap.
	s = &playState{status: "6", stretch: 50 * time.Minute}
	s.advance(time.Date(2026, 12, 7, 10, 55, 0, 0, time.UTC), false)
	if cs = s.advance(time.Date(2026, 12, 7, 11, 5, 0, 0, time.UTC), true); len(cs) != 2 || cs[0].Match != 300 || cs[1].Match != 300 {
		t.Fatal(cs)
	}
}

func TestServerDayRule(t *testing.T) {
	ny, err := common.NewServerDay("America/New_York", 6)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ at, day, next string }{
		{"2026-12-07T10:59:59Z", "2026-12-06", "2026-12-07T11:00:00Z"},
		{"2026-12-07T11:00:00Z", "2026-12-07", "2026-12-08T11:00:00Z"},
		{"2027-03-13T11:00:00Z", "2027-03-13", "2027-03-14T10:00:00Z"}, // the next reset is already EDT
		{"2027-07-01T09:59:00Z", "2027-06-30", "2027-07-01T10:00:00Z"},
		{"2026-10-31T10:00:00Z", "2026-10-31", "2026-11-01T11:00:00Z"}, // the next reset is already EST
	} {
		at, _ := time.Parse(time.RFC3339, c.at)
		if got := ny.Date(at).Format("2006-01-02"); got != c.day {
			t.Errorf("%s: day %s, want %s", c.at, got, c.day)
		}
		if got := ny.NextReset(at).UTC().Format(time.RFC3339); got != c.next {
			t.Errorf("%s: next %s, want %s", c.at, got, c.next)
		}
	}
	if _, err := common.NewServerDay("Nowhere/X", 6); err == nil {
		t.Fatal("bad zone")
	}
	if _, err := common.NewServerDay("UTC", -1); err == nil {
		t.Fatal("bad hour")
	}
	// A configured rule replaces the default process-wide (and can be put back).
	old := common.CurrentServerDay()
	utc, _ := common.NewServerDay("UTC", 0)
	common.SetServerDay(utc)
	defer common.SetServerDay(old)
	s := &playState{status: "2"}
	s.advance(time.Date(2026, 12, 6, 23, 59, 0, 0, time.UTC), false)
	if cs := s.advance(time.Date(2026, 12, 7, 0, 1, 0, 0, time.UTC), true); len(cs) != 2 {
		t.Fatal("UTC rule", cs)
	}
}

// sum adds up the credits of one advance (tests that don't care about the day split).
func sum(cs []Credit) Credit {
	var c Credit
	for _, x := range cs {
		c.Active += x.Active
		c.Match += x.Match
		c.Search += x.Search
		c.Lobby += x.Lobby
		if c.Day.IsZero() {
			c.Day = x.Day
		}
	}
	return c
}

type fakeStore struct {
	mu      sync.Mutex
	battles []database.Battle
	play    map[uint32]int
	links   [][2]uint32
	devices []string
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
	const host, guest = 600000559, 1900000059
	tr.status(guest, "5")
	tr.reserved(host, guest, 3)
	tr.status(guest, "2")
	tr.status(host, "6")
	*now = now.Add(time.Second)
	tr.natnegResult(0, guest, host, 1) // either order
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
	tr.natnegResult(0, 1, 2, 0)
	tr.reserved(3, 4, 0)
	*now = now.Add(61 * time.Second)
	tr.tick()
	tr.reserved(5, 6, 3)
	tr.natnegResult(0, 5, 6, 1)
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
	tr.friend(1900000001, 77, 603000000) // ordinary friend: ignored
	tr.friend(1900000001, 77, database.ChallengePIDMin+5)
	tr.friend(1900000002, 78, database.ChallengePIDMax)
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
			tr.natnegResult(0, 100+2*i, 101+2*i, 0)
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
