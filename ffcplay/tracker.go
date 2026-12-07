package ffcplay

import (
	"strconv"
	"sync"
	"time"
	"wwfc/database"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Store is the database side (database.Connection satisfies it; tests use a fake).
type Store interface {
	InsertBattle(b database.Battle) (int64, error)
	AddPlaytime(pid uint32, day time.Time, active, match, search, lobby int) error
	CompleteDiscordLink(pid, challenge uint32, device string, now time.Time) (bool, string, error)
}

const (
	// Battle lifecycle.
	natnegWait    = 60 * time.Second // no NATNEG result this long after RESV_OK: not connected
	endSettle     = 10 * time.Second // statuses flicker right after NATNEG; ignore leaving 2/6 this early
	battleMaxOpen = 3 * time.Hour    // still "in a match" after this: closed as timeout
	maxBattles    = 4096             // open battles kept in memory
	maxPlayers    = 20000            // profiles with a play clock
	flushEvery    = time.Minute
	queueSize     = 2048
)

type battle struct {
	b        database.Battle
	natnegOK bool
	started  time.Time // NATNEG success
	inMatch  [2]bool   // host, guest seen in 2/6 after start
}

type tracker struct {
	mu      sync.Mutex
	enabled bool
	now     func() time.Time
	play    map[uint32]*playState
	pending map[uint32]map[time.Time]*Credit // profile -> day -> unflushed credit
	battles map[[2]uint32]*battle            // ordered pair (host, guest)
	devices map[uint64]deviceNote            // user id -> device kind seen at NAS login
	queue   chan func(Store)
	store   Store
	swept   time.Time // last link-request sweep
	stop    chan struct{}
	done    chan struct{}
}

type deviceNote struct {
	kind string
	at   time.Time
}

var t = newTracker()

func newTracker() *tracker {
	return &tracker{
		now:     time.Now,
		play:    map[uint32]*playState{},
		pending: map[uint32]map[time.Time]*Credit{},
		battles: map[[2]uint32]*battle{},
		devices: map[uint64]deviceNote{},
	}
}

// Configure turns recording on with store (nil or enabled=false: every hook is a no-op). Called once at start.
func Configure(enabled bool, store Store) {
	t.configure(enabled, store)
}

func (tr *tracker) configure(enabled bool, store Store) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !enabled || store == nil || tr.enabled {
		return
	}
	tr.enabled = true
	tr.store = store
	tr.queue = make(chan func(Store), queueSize)
	tr.stop = make(chan struct{})
	tr.done = make(chan struct{})
	go tr.writer()
	go tr.ticker()
	logging.Notice("FFCPLAY", "Recording battles, playtime and Discord links")
}

// Shutdown flushes pending playtime and battles and waits (bounded) for the writer.
func Shutdown() {
	t.shutdown()
}

func (tr *tracker) shutdown() {
	tr.mu.Lock()
	if !tr.enabled {
		tr.mu.Unlock()
		return
	}
	now := tr.now()
	for pid, s := range tr.play {
		tr.addCredit(pid, s.advance(now, true)...)
	}
	for k, b := range tr.battles {
		tr.finishBattle(k, b, now, "server_restart")
	}
	tr.flushLocked()
	tr.enabled = false
	close(tr.stop)
	tr.mu.Unlock()
	select {
	case <-tr.done:
	case <-time.After(8 * time.Second):
		logging.Warn("FFCPLAY", "Writer did not finish in time")
	}
}

func (tr *tracker) enqueue(f func(Store)) {
	select {
	case tr.queue <- f:
	default:
		logging.Warn("FFCPLAY", "Write queue full, dropping a write")
	}
}

func (tr *tracker) writer() {
	defer close(tr.done)
	for {
		select {
		case f := <-tr.queue:
			f(tr.store)
		case <-tr.stop:
			for {
				select {
				case f := <-tr.queue:
					f(tr.store)
				default:
					return
				}
			}
		}
	}
}

func (tr *tracker) ticker() {
	tk := time.NewTicker(flushEvery)
	defer tk.Stop()
	for {
		select {
		case <-tk.C:
			tr.tick()
		case <-tr.stop:
			return
		}
	}
}

// tick: flush playtime, time out battles, forget idle clocks.
func (tr *tracker) tick() {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled {
		return
	}
	now := tr.now()
	tr.expireBattles(now)
	for pid, s := range tr.play {
		if now.Sub(s.lastEvent) >= gapReset {
			delete(tr.play, pid)
		}
	}
	for uid, d := range tr.devices {
		if now.Sub(d.at) > 24*time.Hour {
			delete(tr.devices, uid)
		}
	}
	tr.flushLocked()
	if now.Sub(tr.swept) >= 24*time.Hour {
		tr.swept = now
		tr.enqueue(func(st Store) {
			if sw, ok := st.(interface {
				SweepLinkRequests(now time.Time) (int64, error)
			}); ok {
				if n, err := sw.SweepLinkRequests(now); err != nil {
					logging.Error("FFCPLAY", "Link request sweep failed:", err)
				} else if n > 0 {
					logging.Info("FFCPLAY", "Swept", aurora.Cyan(n), "old Discord link requests")
				}
			}
		})
	}
}

func (tr *tracker) addCredit(pid uint32, cs ...Credit) {
	for _, c := range cs {
		tr.addOne(pid, c)
	}
}

func (tr *tracker) addOne(pid uint32, c Credit) {
	if c.Day.IsZero() {
		return
	}
	days := tr.pending[pid]
	if days == nil {
		days = map[time.Time]*Credit{}
		tr.pending[pid] = days
	}
	p := days[c.Day]
	if p == nil {
		p = &Credit{Day: c.Day}
		days[c.Day] = p
	}
	p.Active += c.Active
	p.Match += c.Match
	p.Search += c.Search
	p.Lobby += c.Lobby
}

// flushLocked queues every pending whole second. Fractions stay pending.
func (tr *tracker) flushLocked() {
	for pid, days := range tr.pending {
		for day, c := range days {
			a, m, s, l := int(c.Active), int(c.Match), int(c.Search), int(c.Lobby)
			if a == 0 && m == 0 && s == 0 && l == 0 {
				continue
			}
			c.Active -= float64(a)
			c.Match -= float64(m)
			c.Search -= float64(s)
			c.Lobby -= float64(l)
			pid, day := pid, day
			tr.enqueue(func(st Store) {
				if err := st.AddPlaytime(pid, day, a, m, s, l); err != nil {
					logging.Error("FFCPLAY", "Playtime write for", aurora.Cyan(pid), "failed:", err)
				}
			})
		}
		if _, ok := tr.play[pid]; !ok {
			delete(tr.pending, pid)
		}
	}
}

func (tr *tracker) clock(pid uint32) *playState {
	s := tr.play[pid]
	if s == nil {
		if len(tr.play) >= maxPlayers {
			return nil
		}
		s = &playState{status: "1"}
		tr.play[pid] = s
	}
	return s
}

// Command: profile pid sent GPCM commands (keepAliveOnly: nothing but "ka"). Call before the commands run.
func Command(pid uint32, keepAliveOnly bool) { t.command(pid, keepAliveOnly) }

func (tr *tracker) command(pid uint32, keepAliveOnly bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled || pid == 0 {
		return
	}
	if s := tr.clock(pid); s != nil {
		tr.addCredit(pid, s.advance(tr.now(), keepAliveOnly)...)
	}
}

// Status: profile pid set GPCM status.
func Status(pid uint32, status string) { t.status(pid, status) }

func (tr *tracker) status(pid uint32, status string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled || pid == 0 {
		return
	}
	now := tr.now()
	if s := tr.clock(pid); s != nil {
		tr.addCredit(pid, s.advance(now, false)...)
		s.setStatus(status)
	}
	tr.battleStatus(pid, status, now)
}

// Closed: profile pid's GPCM connection closed.
func Closed(pid uint32) { t.closed(pid) }

func (tr *tracker) closed(pid uint32) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled || pid == 0 {
		return
	}
	now := tr.now()
	if s := tr.play[pid]; s != nil {
		tr.addCredit(pid, s.advance(now, true)...)
		delete(tr.play, pid)
	}
	for k, b := range tr.battles {
		if k[0] == pid || k[1] == pid {
			tr.finishBattle(k, b, now, "disconnect")
		}
	}
}

// Reserved: host answered guest's RESERVATION with RESV_OK. mtype is the reservation's match type.
func Reserved(host, guest uint32, mtype byte) { t.reserved(host, guest, mtype) }

func (tr *tracker) reserved(host, guest uint32, mtype byte) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled || host == 0 || guest == 0 || host == guest {
		return
	}
	now := tr.now()
	// One open battle per player: a new reservation ends whatever either player was in.
	for k, b := range tr.battles {
		if k[0] == host || k[1] == host || k[0] == guest || k[1] == guest {
			tr.finishBattle(k, b, now, "superseded")
		}
	}
	if len(tr.battles) >= maxBattles {
		logging.Warn("FFCPLAY", "Too many open battles, not recording", aurora.Cyan(host), aurora.Cyan(guest))
		return
	}
	tr.battles[[2]uint32{host, guest}] = &battle{b: database.Battle{HostPID: host, GuestPID: guest, MType: int(mtype), ReservedAt: now}}
}

// NatnegResult: the NATNEG pair of profiles a and b finished with result (1 = connected).
func NatnegResult(a, b uint32, result byte) { t.natnegResult(a, b, result) }

// NatnegResultAddr is NatnegResult with the profile ids as the decimal strings qr2.ProfileIDByAddr returns.
func NatnegResultAddr(a, b string, result byte) {
	pa, errA := strconv.ParseUint(a, 10, 32)
	pb, errB := strconv.ParseUint(b, 10, 32)
	if errA != nil || errB != nil {
		return
	}
	t.natnegResult(uint32(pa), uint32(pb), result)
}

func (tr *tracker) natnegResult(a, b uint32, result byte) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled {
		return
	}
	k, bt := tr.findBattle(a, b)
	if bt == nil || bt.b.NatnegResult != nil {
		return
	}
	now := tr.now()
	r := int(result)
	bt.b.NatnegResult = &r
	at := now
	bt.b.NatnegAt = &at
	if result != 1 {
		tr.finishBattle(k, bt, now, "natneg_failed")
		return
	}
	bt.natnegOK = true
	bt.b.Connected = true
	bt.started = now
	for i, pid := range k {
		if s := tr.play[pid]; s != nil && inMatch(s.status) {
			bt.inMatch[i] = true
		}
	}
}

func (tr *tracker) findBattle(a, b uint32) ([2]uint32, *battle) {
	if bt := tr.battles[[2]uint32{a, b}]; bt != nil {
		return [2]uint32{a, b}, bt
	}
	if bt := tr.battles[[2]uint32{b, a}]; bt != nil {
		return [2]uint32{b, a}, bt
	}
	return [2]uint32{}, nil
}

func (tr *tracker) battleStatus(pid uint32, status string, now time.Time) {
	for k, b := range tr.battles {
		i := -1
		if k[0] == pid {
			i = 0
		} else if k[1] == pid {
			i = 1
		}
		if i < 0 || !b.natnegOK {
			continue
		}
		if inMatch(status) {
			b.inMatch[i] = true
			continue
		}
		if now.Sub(b.started) < endSettle {
			continue
		}
		tr.finishBattle(k, b, now, "left_match")
	}
}

func (tr *tracker) expireBattles(now time.Time) {
	for k, b := range tr.battles {
		switch {
		case !b.natnegOK && now.Sub(b.b.ReservedAt) >= natnegWait:
			tr.finishBattle(k, b, now, "no_natneg")
		case b.natnegOK && now.Sub(b.started) >= battleMaxOpen:
			tr.finishBattle(k, b, now, "timeout")
		}
	}
}

// finishBattle removes b and queues its row.
func (tr *tracker) finishBattle(k [2]uint32, b *battle, now time.Time, reason string) {
	delete(tr.battles, k)
	end := now
	b.b.EndedAt = &end
	b.b.EndReason = reason
	row := b.b
	tr.enqueue(func(st Store) {
		if _, err := st.InsertBattle(row); err != nil {
			logging.Error("FFCPLAY", "Battle write failed:", err)
		}
	})
}

// NoteDevice: NAS login of console userID with device name devname (the console owner's nickname, or "melonDS").
// Only the kind is kept ("melonDS" or "DS"), never the nickname.
func NoteDevice(userID uint64, devname string) { t.noteDevice(userID, devname) }

func (tr *tracker) noteDevice(userID uint64, devname string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled {
		return
	}
	kind := "DS"
	if devname == "melonDS" {
		kind = "melonDS"
	}
	if len(tr.devices) >= maxPlayers {
		return
	}
	tr.devices[userID] = deviceNote{kind: kind, at: tr.now()}
}

// Friend: profile pid (console userID) sent addbuddy for newPID. A Discord link challenge completes the link.
func Friend(pid uint32, userID uint64, newPID uint32) { t.friend(pid, userID, newPID) }

func (tr *tracker) friend(pid uint32, userID uint64, newPID uint32) {
	if !database.IsChallengePID(newPID) {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled {
		return
	}
	device := tr.devices[userID].kind
	now := tr.now()
	tr.enqueue(func(st Store) {
		linked, discordID, err := st.CompleteDiscordLink(pid, newPID, device, now)
		switch {
		case err != nil:
			logging.Error("FFCPLAY", "Discord link for", aurora.Cyan(pid), "failed:", err)
		case linked:
			logging.Notice("FFCPLAY", "Discord link: profile", aurora.Cyan(pid), "linked to Discord account", aurora.Cyan(discordID))
		}
	})
}
