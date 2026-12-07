package ffccollect

import (
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"wwfc/database"
)

type fakeStore struct {
	mu        sync.Mutex
	downloads map[string][2]int // "day kind item" -> count, unique
	funnel    map[string]database.RestoreFunnel
	countries map[string]int
	logins    map[string]int
	peak      map[string]int
	derived   map[string]database.SnapshotDerived
	countArgs [][3]time.Time
}

func newFake() *fakeStore {
	return &fakeStore{downloads: map[string][2]int{}, funnel: map[string]database.RestoreFunnel{}, countries: map[string]int{},
		logins: map[string]int{}, peak: map[string]int{}, derived: map[string]database.SnapshotDerived{}}
}

func d(t time.Time) string { return t.Format("2006-01-02") }

func (f *fakeStore) AddDownloads(day time.Time, kind, item string, count, unique int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := d(day) + " " + kind + " " + item
	v := f.downloads[k]
	v[0] += count
	v[1] = max(v[1], unique)
	f.downloads[k] = v
	return nil
}
func (f *fakeStore) AddRestoreFunnel(day time.Time, x database.RestoreFunnel) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.funnel[d(day)]
	v.PageViews += x.PageViews
	v.Submits += x.Submits
	v.Success += x.Success
	v.RejectedNotFound += x.RejectedNotFound
	v.RejectedCheckCode += x.RejectedCheckCode
	v.RejectedNeedsAdmin += x.RejectedNeedsAdmin
	v.RateLimited += x.RateLimited
	v.Ambiguous += x.Ambiguous
	v.AmbiguousCandidates += x.AmbiguousCandidates
	f.funnel[d(day)] = v
	return nil
}
func (f *fakeStore) AddCountryLogins(day time.Time, cc string, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.countries[d(day)+" "+cc] += n
	return nil
}
func (f *fakeStore) AddSnapshotCounters(day time.Time, logins, peak int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins[d(day)] += logins
	f.peak[d(day)] = max(f.peak[d(day)], peak)
	return nil
}
func (f *fakeStore) SnapshotCounts(day, from, to time.Time) (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.countArgs = append(f.countArgs, [3]time.Time{day, from, to})
	return 7, 3, nil
}
func (f *fakeStore) SetSnapshotDerived(day time.Time, x database.SnapshotDerived) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.derived[d(day)] = x
	return nil
}

type fixedCountries map[string]string

func (m fixedCountries) Country(ip net.IP) string { return m[ip.String()] }

// t0: 2026-12-07 15:00 UTC = 10:00 ET, server day 2026-12-07.
var t0 = time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

func newTest(st *fakeStore, opts Options) (*collector, *time.Time) {
	cl := newCollector()
	now := t0
	cl.now = func() time.Time { return now }
	cl.enabled = true
	cl.store = st
	cl.opts = opts
	cl.queue = make(chan func(Store), queueSize)
	cl.curDay = cl.day(now)
	return cl, &now
}

func drain(cl *collector) {
	for {
		select {
		case f := <-cl.queue:
			f(cl.store)
		default:
			return
		}
	}
}

func TestDownloadsCountAndDistinct(t *testing.T) {
	st := newFake()
	cl, now := newTest(st, Options{})
	for i := 0; i < 3; i++ {
		cl.download(KindBonus, "3", []byte("player-a"))
	}
	cl.download(KindBonus, "3", []byte("player-b"))
	cl.download(KindNews, "65", nil) // counted, not distinct
	cl.download(KindBonus, "", []byte("x"))
	cl.tick()
	drain(cl)
	if v := st.downloads["2026-12-07 bonus 3"]; v != [2]int{4, 2} {
		t.Fatal(v)
	}
	if v := st.downloads["2026-12-07 news 65"]; v != [2]int{1, 0} {
		t.Fatal(v)
	}
	if len(st.downloads) != 2 {
		t.Fatal(st.downloads)
	}
	// Same players later in the day: count grows, distinct stays 2; a flush with nothing new writes nothing.
	cl.download(KindBonus, "3", []byte("player-a"))
	cl.tick()
	cl.tick()
	drain(cl)
	if v := st.downloads["2026-12-07 bonus 3"]; v != [2]int{5, 2} {
		t.Fatal(v)
	}
	// After the 06:00 ET reset (11:00 UTC next day) the same player counts again on the new day, with a new salt.
	*now = time.Date(2026, 12, 8, 11, 0, 1, 0, time.UTC)
	cl.download(KindBonus, "3", []byte("player-a"))
	cl.tick()
	drain(cl)
	if v := st.downloads["2026-12-08 bonus 3"]; v != [2]int{1, 1} {
		t.Fatal(v, st.downloads)
	}
	if _, ok := cl.salts[time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)]; ok {
		t.Fatal("old salt kept")
	}
}

func TestRestoreFunnel(t *testing.T) {
	st := newFake()
	cl, _ := newTest(st, Options{})
	c = cl // hooks use the package collector
	defer func() { c = newCollector() }()
	RestorePageView()
	RestorePageView()
	RestoreRateLimited()
	RestoreSucceeded()
	RestoreRejected(RestoreNotFound, false, 0)
	RestoreRejected(RestoreCheckCode, false, 0)
	RestoreRejected(RestoreNeedsAdmin, true, 4)
	RestoreRejected("future_category", false, 0)
	cl.tick()
	drain(cl)
	want := database.RestoreFunnel{PageViews: 2, Submits: 6, Success: 1, RejectedNotFound: 1, RejectedCheckCode: 1, RejectedNeedsAdmin: 2,
		RateLimited: 1, Ambiguous: 1, AmbiguousCandidates: 4}
	if got := st.funnel["2026-12-07"]; got != want {
		t.Fatalf("%+v", got)
	}
}

func TestLoginsPeakCountriesAndSnapshot(t *testing.T) {
	st := newFake()
	dir := t.TempDir()
	old := filepath.Join(dir, "wwfc-2026-12-06.sql.gz")
	newest := filepath.Join(dir, "wwfc-2026-12-07.sql.gz")
	for _, p := range []string{old, newest, filepath.Join(dir, "other.txt")} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	os.Chtimes(old, t0.Add(-30*time.Hour), t0.Add(-30*time.Hour))
	os.Chtimes(newest, t0.Add(-5*time.Hour), t0.Add(-5*time.Hour))
	os.Chtimes(filepath.Join(dir, "other.txt"), t0, t0)
	cl, now := newTest(st, Options{BackupDir: dir, BackupGlob: "wwfc-*.sql.gz", WorkDir: dir,
		Countries: fixedCountries{"66.42.113.101": "US", "190.1.1.1": "PE"}})
	online := 2
	cl.online = func() int { return online }
	cl.login("66.42.113.101:5000")
	cl.login("66.42.113.101:5001")
	cl.login("190.1.1.1:1")
	cl.login("10.0.0.1:1") // unknown -> ZZ
	cl.login("garbage")
	online = 5
	cl.tick()
	online = 3
	cl.tick()
	drain(cl)
	if st.logins["2026-12-07"] != 5 || st.peak["2026-12-07"] != 5 {
		t.Fatal(st.logins, st.peak)
	}
	if st.countries["2026-12-07 US"] != 2 || st.countries["2026-12-07 PE"] != 1 || st.countries["2026-12-07 ZZ"] != 2 {
		t.Fatal(st.countries)
	}
	der := st.derived["2026-12-07"]
	if der.Players != 7 || der.Sessions != 3 || der.BackupAgeH == nil || *der.BackupAgeH != 5 {
		t.Fatalf("%+v", der)
	}
	if der.DiskPct != nil && (*der.DiskPct < 0 || *der.DiskPct > 100) {
		t.Fatal(*der.DiskPct)
	}
	// SnapshotCounts gets the server day's bounds: 11:00 UTC to 11:00 UTC (winter).
	a := st.countArgs[0]
	if !a[1].Equal(time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC)) || !a[2].Equal(time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)) {
		t.Fatal(a)
	}
	// Day change: the previous day is finalized with its own bounds, the new day starts fresh.
	*now = time.Date(2026, 12, 8, 11, 30, 0, 0, time.UTC)
	cl.login("66.42.113.101:5000")
	cl.tick()
	drain(cl)
	last := st.countArgs[len(st.countArgs)-1]
	prev := st.countArgs[len(st.countArgs)-2]
	if d(prev[0]) != "2026-12-07" || !prev[2].Equal(time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)) || d(last[0]) != "2026-12-08" {
		t.Fatal(st.countArgs)
	}
	if st.logins["2026-12-08"] != 1 || st.logins["2026-12-07"] != 5 {
		t.Fatal(st.logins)
	}
}

func TestDisabledHooksAreNoOps(t *testing.T) {
	cl := newCollector()
	cl.download(KindBonus, "1", []byte("a"))
	cl.login("1.2.3.4:5")
	cl.funnelAdd(func(f *database.RestoreFunnel) { f.PageViews++ })
	if len(cl.downloads) != 0 || len(cl.logins) != 0 || len(cl.funnel) != 0 {
		t.Fatal("recorded while off")
	}
	cl.configure(false, newFake(), Options{})
	if cl.enabled {
		t.Fatal("enabled")
	}
	if backupAgeHours("", "x", t0) != nil || backupAgeHours(t.TempDir(), "wwfc-*", t0) != nil {
		t.Fatal("backup age without files")
	}
}
