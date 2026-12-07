// Package ffccollect keeps the ops dashboard's aggregate counters (FFC.md "Stats collection"; tables in
// database/ffc_stats.go): Bonus Data / news / mail / boot / package downloads per server day and item, the restore
// page funnel, daily login totals per country (only with an offline country database), and the daily snapshot
// (logins and peak online counted here; distinct players, battle sessions, disk use and the newest backup's age
// filled in hourly and once more after each day's reset).
//
// Everything is off unless config.xml <ffcStats><enabled> is true (Configure). Hooks only touch memory under a short
// mutex; database writes go through one writer goroutine with a bounded queue (a full queue drops the write with a
// warning, it never blocks a hook). No IP address is stored: a login's address is looked up in memory and only the
// country's daily count is kept; download uniqueness uses a random per-day salt and a hash of the player's id, and
// only the count of distinct hashes is written.
package ffccollect

import (
	"crypto/rand"
	"crypto/sha256"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
	"wwfc/common"
	"wwfc/database"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Store is the database side (database.Connection satisfies it; tests use a fake).
type Store interface {
	AddDownloads(day time.Time, kind, item string, count, unique int) error
	AddRestoreFunnel(day time.Time, f database.RestoreFunnel) error
	AddCountryLogins(day time.Time, cc string, n int) error
	AddSnapshotCounters(day time.Time, logins, peak int) error
	SnapshotCounts(day, from, to time.Time) (players, sessions int, err error)
	SetSnapshotDerived(day time.Time, d database.SnapshotDerived) error
}

// Countries looks up an IP's ISO country code ("" = unknown). mmdb.go implements it for MaxMind-format files.
type Countries interface {
	Country(ip net.IP) string
}

// Options for Configure. WorkDir is the filesystem whose use is reported (default: the working directory).
type Options struct {
	BackupDir, BackupGlob string
	WorkDir               string
	Countries             Countries
}

const (
	flushEvery     = time.Minute
	derivedEvery   = time.Hour
	queueSize      = 1024
	maxItemsPerDay = 512   // distinct (kind, item) keys per day
	maxSeenPerItem = 20000 // distinct player hashes per item and day
)

type dlKey struct {
	day        time.Time
	kind, item string
}

type dlAgg struct {
	count       int // not yet written
	seen        map[[8]byte]struct{}
	uniqWritten int
}

type collector struct {
	mu      sync.Mutex
	enabled bool
	now     func() time.Time
	opts    Options
	store   Store
	queue   chan func(Store)
	stop    chan struct{}
	done    chan struct{}
	online  func() int

	salts       map[time.Time][32]byte
	downloads   map[dlKey]*dlAgg
	funnel      map[time.Time]*database.RestoreFunnel
	countries   map[time.Time]map[string]int
	logins      map[time.Time]int
	peak        map[time.Time]int
	peakWritten map[time.Time]int
	curDay      time.Time
	lastDerived time.Time
}

var c = newCollector()

func newCollector() *collector {
	return &collector{
		now:         time.Now,
		salts:       map[time.Time][32]byte{},
		downloads:   map[dlKey]*dlAgg{},
		funnel:      map[time.Time]*database.RestoreFunnel{},
		countries:   map[time.Time]map[string]int{},
		logins:      map[time.Time]int{},
		peak:        map[time.Time]int{},
		peakWritten: map[time.Time]int{},
	}
}

// Configure turns collection on (enabled false or store nil: every hook is a no-op). Called once at start.
func Configure(enabled bool, store Store, opts Options) {
	c.configure(enabled, store, opts)
}

func (cl *collector) configure(enabled bool, store Store, opts Options) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if !enabled || store == nil || cl.enabled {
		return
	}
	if opts.WorkDir == "" {
		if wd, err := os.Getwd(); err == nil {
			opts.WorkDir = wd
		}
	}
	cl.enabled = true
	cl.opts = opts
	cl.store = store
	cl.queue = make(chan func(Store), queueSize)
	cl.stop = make(chan struct{})
	cl.done = make(chan struct{})
	cl.curDay = cl.day(cl.now())
	go cl.writer()
	go cl.ticker()
	country := "off"
	if opts.Countries != nil {
		country = "on"
	}
	logging.Notice("FFCSTATS", "Collecting dashboard stats; country totals", aurora.Cyan(country))
}

// SetOnline registers the "players online now" counter sampled for the daily peak (gpcm's logged-in sessions).
func SetOnline(f func() int) {
	c.mu.Lock()
	c.online = f
	c.mu.Unlock()
}

// Shutdown flushes pending counters and waits (bounded) for the writer.
func Shutdown() { c.shutdown() }

func (cl *collector) shutdown() {
	cl.mu.Lock()
	if !cl.enabled {
		cl.mu.Unlock()
		return
	}
	cl.flushLocked()
	cl.enabled = false
	close(cl.stop)
	cl.mu.Unlock()
	select {
	case <-cl.done:
	case <-time.After(8 * time.Second):
		logging.Warn("FFCSTATS", "Writer did not finish in time")
	}
}

func (cl *collector) day(t time.Time) time.Time { return common.CurrentServerDay().Date(t) }

func (cl *collector) enqueue(f func(Store)) {
	select {
	case cl.queue <- f:
	default:
		logging.Warn("FFCSTATS", "Write queue full, dropping a write")
	}
}

func (cl *collector) writer() {
	defer close(cl.done)
	for {
		select {
		case f := <-cl.queue:
			f(cl.store)
		case <-cl.stop:
			for {
				select {
				case f := <-cl.queue:
					f(cl.store)
				default:
					return
				}
			}
		}
	}
}

func (cl *collector) ticker() {
	tk := time.NewTicker(flushEvery)
	defer tk.Stop()
	for {
		select {
		case <-tk.C:
			cl.tick()
		case <-cl.stop:
			return
		}
	}
}

// tick: sample online for the peak, flush counters, refresh the snapshot's derived fields hourly and finalize the
// previous day right after a reset.
func (cl *collector) tick() {
	cl.mu.Lock()
	online := cl.online
	cl.mu.Unlock()
	n := -1
	if online != nil {
		n = online() // outside our lock: the callback takes gpcm's own mutex
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if !cl.enabled {
		return
	}
	now := cl.now()
	today := cl.day(now)
	if n >= 0 {
		cl.notePeak(today, n)
	}
	cl.flushLocked()
	if !today.Equal(cl.curDay) {
		cl.derivedLocked(cl.curDay, now, true)
		cl.curDay = today
		cl.lastDerived = time.Time{}
		for d := range cl.salts {
			if d.Before(today) {
				delete(cl.salts, d)
			}
		}
	}
	if now.Sub(cl.lastDerived) >= derivedEvery {
		cl.lastDerived = now
		cl.derivedLocked(today, now, false)
	}
}

func (cl *collector) notePeak(day time.Time, n int) {
	if n > cl.peak[day] {
		cl.peak[day] = n
	}
}

// flushLocked queues every pending counter delta.
func (cl *collector) flushLocked() {
	for k, a := range cl.downloads {
		uniq := len(a.seen)
		if a.count == 0 && uniq == a.uniqWritten {
			if !k.day.Equal(cl.curDay) {
				delete(cl.downloads, k)
			}
			continue
		}
		cnt := a.count
		a.count = 0
		a.uniqWritten = uniq
		k := k
		cl.enqueue(func(st Store) {
			if err := st.AddDownloads(k.day, k.kind, k.item, cnt, uniq); err != nil {
				logging.Error("FFCSTATS", "Download counts write failed:", err)
			}
		})
	}
	for day, f := range cl.funnel {
		if !f.Zero() {
			v := *f
			day := day
			cl.enqueue(func(st Store) {
				if err := st.AddRestoreFunnel(day, v); err != nil {
					logging.Error("FFCSTATS", "Restore funnel write failed:", err)
				}
			})
		}
		delete(cl.funnel, day)
	}
	for day, m := range cl.countries {
		for cc, n := range m {
			day, cc, n := day, cc, n
			cl.enqueue(func(st Store) {
				if err := st.AddCountryLogins(day, cc, n); err != nil {
					logging.Error("FFCSTATS", "Country totals write failed:", err)
				}
			})
		}
		delete(cl.countries, day)
	}
	days := map[time.Time]bool{}
	for d := range cl.logins {
		days[d] = true
	}
	for d, p := range cl.peak {
		if p > cl.peakWritten[d] {
			days[d] = true
		}
	}
	for d := range days {
		logins, peak := cl.logins[d], cl.peak[d]
		delete(cl.logins, d)
		cl.peakWritten[d] = peak
		d := d
		cl.enqueue(func(st Store) {
			if err := st.AddSnapshotCounters(d, logins, peak); err != nil {
				logging.Error("FFCSTATS", "Snapshot counters write failed:", err)
			}
		})
	}
	for d := range cl.peak {
		if d.Before(cl.curDay) {
			delete(cl.peak, d)
			delete(cl.peakWritten, d)
		}
	}
}

// derivedLocked queues the snapshot's derived fields for day (final: the day is over).
func (cl *collector) derivedLocked(day, now time.Time, final bool) {
	from, to := common.CurrentServerDay().Bounds(day.Add(12 * time.Hour))
	if !final {
		from, to = common.CurrentServerDay().Bounds(now)
	}
	disk := diskPct(cl.opts.WorkDir)
	age := backupAgeHours(cl.opts.BackupDir, cl.opts.BackupGlob, now)
	cl.enqueue(func(st Store) {
		players, sessions, err := st.SnapshotCounts(day, from, to)
		if err != nil {
			logging.Error("FFCSTATS", "Snapshot counts failed:", err)
			return
		}
		if err := st.SetSnapshotDerived(day, database.SnapshotDerived{Players: players, Sessions: sessions, DiskPct: disk, BackupAgeH: age}); err != nil {
			logging.Error("FFCSTATS", "Snapshot write failed:", err)
		}
	})
}

// backupAgeHours: hours since the newest file matching glob in dir was modified (nil: none or unreadable).
func backupAgeHours(dir, glob string, now time.Time) *float64 {
	if dir == "" || glob == "" {
		return nil
	}
	names, err := filepath.Glob(filepath.Join(dir, glob))
	if err != nil || len(names) == 0 {
		return nil
	}
	var newest time.Time
	for _, n := range names {
		if fi, err := os.Lstat(n); err == nil && fi.Mode().IsRegular() && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	if newest.IsZero() {
		return nil
	}
	h := now.Sub(newest).Hours()
	if h < 0 {
		h = 0
	}
	h = float64(int(h*10+0.5)) / 10
	return &h
}

// ---------------------------------------------------------------- hooks

// Download kinds.
const (
	KindBonus   = "bonus"
	KindNews    = "news"
	KindMail    = "mail"
	KindBoot    = "boot"
	KindPackage = "package"
)

// Download: one served download of item (kind above). player is the request's player id (DWC userid), only used
// hashed with today's salt to count distinct players; empty = counted, not distinct.
func Download(kind, item string, player []byte) { c.download(kind, item, player) }

func (cl *collector) download(kind, item string, player []byte) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if !cl.enabled || item == "" {
		return
	}
	day := cl.day(cl.now())
	k := dlKey{day: day, kind: kind, item: item}
	a := cl.downloads[k]
	if a == nil {
		if cl.itemsOn(day) >= maxItemsPerDay {
			return
		}
		a = &dlAgg{seen: map[[8]byte]struct{}{}}
		cl.downloads[k] = a
	}
	a.count++
	if len(player) > 0 && len(a.seen) < maxSeenPerItem {
		a.seen[cl.playerHash(day, player)] = struct{}{}
	}
}

func (cl *collector) itemsOn(day time.Time) int {
	n := 0
	for k := range cl.downloads {
		if k.day.Equal(day) {
			n++
		}
	}
	return n
}

func (cl *collector) playerHash(day time.Time, player []byte) [8]byte {
	salt, ok := cl.salts[day]
	if !ok {
		if _, err := rand.Read(salt[:]); err != nil {
			salt = sha256.Sum256([]byte(day.String()))
		}
		cl.salts[day] = salt
	}
	h := sha256.New()
	h.Write(salt[:])
	h.Write(player)
	var out [8]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Restore funnel categories (api/ffc_restore_fc.go's player-facing categories).
const (
	RestoreNotFound   = "not_found"
	RestoreCheckCode  = "check_code"
	RestoreNeedsAdmin = "needs_admin"
)

// RestorePageView: GET of the restore page.
func RestorePageView() { c.funnelAdd(func(f *database.RestoreFunnel) { f.PageViews++ }) }

// RestoreRateLimited: a submit refused by the rate limit (counted as a submit too).
func RestoreRateLimited() {
	c.funnelAdd(func(f *database.RestoreFunnel) { f.Submits++; f.RateLimited++ })
}

// RestoreSucceeded: a submit that restored a save.
func RestoreSucceeded() { c.funnelAdd(func(f *database.RestoreFunnel) { f.Submits++; f.Success++ }) }

// RestoreRejected: a submit rejected with category; ambiguous: the reason was ambiguous_profile with candidates
// fresh profiles under the name.
func RestoreRejected(category string, ambiguous bool, candidates int) {
	c.funnelAdd(func(f *database.RestoreFunnel) {
		f.Submits++
		switch category {
		case RestoreNotFound:
			f.RejectedNotFound++
		case RestoreCheckCode:
			f.RejectedCheckCode++
		default:
			f.RejectedNeedsAdmin++
		}
		if ambiguous {
			f.Ambiguous++
			f.AmbiguousCandidates += candidates
		}
	})
}

func (cl *collector) funnelAdd(fn func(*database.RestoreFunnel)) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if !cl.enabled {
		return
	}
	day := cl.day(cl.now())
	f := cl.funnel[day]
	if f == nil {
		f = &database.RestoreFunnel{}
		cl.funnel[day] = f
	}
	fn(f)
}

// Login: a GPCM login completed from remoteAddr ("ip:port"). Counts the day's logins and, with a country database,
// the country's login total. The address itself is not kept.
func Login(remoteAddr string) { c.login(remoteAddr) }

func (cl *collector) login(remoteAddr string) {
	cl.mu.Lock()
	if !cl.enabled {
		cl.mu.Unlock()
		return
	}
	day := cl.day(cl.now())
	cl.logins[day]++
	countries := cl.opts.Countries
	cl.mu.Unlock()
	if countries == nil {
		return
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	cc := "ZZ" // unknown
	if ip := net.ParseIP(host); ip != nil {
		if v := countries.Country(ip); validCC(v) {
			cc = v
		}
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	m := cl.countries[day]
	if m == nil {
		m = map[string]int{}
		cl.countries[day] = m
	}
	if len(m) < 300 {
		m[cc]++
	}
}

func validCC(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}
