package ffcplay

import (
	"errors"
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
	maxSearches   = 4096             // open Battle with Anyone searches kept in memory (stats)
	searchMaxOpen = 15 * time.Minute // still searching after this: logged as a timeout
	flushEvery    = time.Minute
	queueSize     = 2048
)

type battle struct {
	b        database.Battle
	natnegOK bool
	started  time.Time // NATNEG success
	inMatch  [2]bool   // host, guest seen in 2/6 after start
	vanished uint32    // the profile whose console vanished, from the relay (batch 150)
}

type tracker struct {
	mu       sync.Mutex
	enabled  bool
	stats    bool               // <ffcStats><enabled>: also log searches and battle end details
	searches map[uint32]*search // profile -> open Battle with Anyone search (stats)
	bots     map[uint32]uint32  // profile -> the bot of its running Battle with Anyone match (batch 147)
	now      func() time.Time
	play     map[uint32]*playState
	pending  map[uint32]map[time.Time]*Credit // profile -> day -> unflushed credit
	battles  map[[2]uint32]*battle            // ordered pair (host, guest)
	devices  map[uint64]deviceNote            // user id -> device kind seen at NAS login
	queue    chan func(Store)
	store    Store
	swept    time.Time // last link-request sweep
	stop     chan struct{}
	done     chan struct{}
}

// search: one Battle with Anyone search (GPCM status 3) until it matches, goes back to the menu, disconnects or
// times out. reserving: the player moved on to 5 (sending a RESERVATION) and the search ends with the RESV_OK.
type search struct {
	start     time.Time
	reserving bool
}

type deviceNote struct {
	kind string
	at   time.Time
}

var t = newTracker()

func newTracker() *tracker {
	return &tracker{
		now:      time.Now,
		play:     map[uint32]*playState{},
		pending:  map[uint32]map[time.Time]*Credit{},
		battles:  map[[2]uint32]*battle{},
		devices:  map[uint64]deviceNote{},
		searches: map[uint32]*search{},
		bots:     map[uint32]uint32{},
	}
}

// SetStats turns the stats extras on (matchmaking search rows, battle who_left). Call before Configure; they only
// run while the tracker itself is enabled.
func SetStats(on bool) {
	t.mu.Lock()
	t.stats = on
	t.mu.Unlock()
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
	for pid, s := range tr.searches {
		tr.finishSearch(pid, s, now, database.SearchDisconnect, nil, nil)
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
	for pid, s := range tr.searches {
		if now.Sub(s.start) >= searchMaxOpen {
			tr.finishSearch(pid, s, now, database.SearchTimeout, nil, nil)
		}
	}
	for pid, s := range tr.play {
		idle := now.Sub(s.lastEvent)
		if inMatch(s.status) {
			// Batch 37: a silent battle keeps its clock (it is credited when the player leaves the match or the
			// connection closes). Past the match cap nothing more can be credited: credit it now and forget it.
			if idle >= matchCap {
				tr.addCredit(pid, s.advance(now, true)...)
				delete(tr.play, pid)
			}
			continue
		}
		if idle >= gapReset {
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
			// Batch 28: ownership checks are kept for good (no sweep).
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
	hosting := status == "3" && (tr.inBattle(pid) || tr.bots[pid] != 0)
	if hosting {
		status = "6"
	}
	if s := tr.clock(pid); s != nil {
		tr.addCredit(pid, s.advance(now, false)...)
		s.setStatus(status)
		s.hosting = hosting
	}
	tr.battleStatus(pid, status, now)
	if tr.stats {
		tr.searchStatus(pid, status, now)
	}
}

// BotMatch (batch 147): pid's Battle with Anyone match against the battle bot started or ended. Such a match has no battle row
// and the console stays at status 3, so it looked like one long search that failed.
func BotMatch(pid, bot uint32, playing bool) { t.botMatch(pid, bot, playing) }

func (tr *tracker) botMatch(pid, bot uint32, playing bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled || pid == 0 {
		return
	}
	now := tr.now()
	if !playing {
		delete(tr.bots, pid)
		if s := tr.play[pid]; s != nil && s.hosting {
			tr.addCredit(pid, s.advance(now, true)...)
			s.hosting = false
			s.setStatus("1")
		}
		return
	}
	tr.bots[pid] = bot
	if s := tr.play[pid]; s != nil && s.status == "3" {
		tr.addCredit(pid, s.advance(now, true)...)
		s.setStatus("6")
		s.hosting = true
	}
	if s := tr.searches[pid]; s != nil {
		mtype := database.MTypeAnyone
		tr.finishSearch(pid, s, now, database.SearchMatched, &bot, &mtype)
	}
}

// inBattle (batch 97): pid has an open battle. The player found by a Battle with Anyone search stays at status 3 for the
// whole match and sends it again right after the RESV_OK; that is a match, not another search.
func (tr *tracker) inBattle(pid uint32) bool {
	for k := range tr.battles {
		if k[0] == pid || k[1] == pid {
			return true
		}
	}
	return false
}

// searchStatus: 3 opens a search; 5 marks it reserving (the RESV_OK ends it as matched); 2/6 ends it as matched;
// anything else (the menu) ends it as cancelled.
func (tr *tracker) searchStatus(pid uint32, status string, now time.Time) {
	s := tr.searches[pid]
	switch {
	case status == "3":
		if s == nil && len(tr.searches) < maxSearches {
			tr.searches[pid] = &search{start: now}
		} else if s != nil {
			s.reserving = false
		}
	case s == nil:
	case status == "5":
		s.reserving = true
	case inMatch(status):
		var opp *uint32
		var mtype *int
		for k, b := range tr.battles {
			if k[0] == pid || k[1] == pid {
				o := k[0]
				if o == pid {
					o = k[1]
				}
				m := b.b.MType
				opp, mtype = &o, &m
				break
			}
		}
		tr.finishSearch(pid, s, now, database.SearchMatched, opp, mtype)
	default:
		tr.finishSearch(pid, s, now, database.SearchCancelled, nil, nil)
	}
}

// finishSearch removes pid's search and queues its row.
func (tr *tracker) finishSearch(pid uint32, s *search, now time.Time, outcome string, opp *uint32, mtype *int) {
	delete(tr.searches, pid)
	row := database.Search{ProfileID: pid, StartedAt: s.start, EndedAt: now, Outcome: outcome, WaitMS: int(now.Sub(s.start) / time.Millisecond),
		MType: mtype, OpponentPID: opp}
	tr.enqueue(func(st Store) {
		if ins, ok := st.(interface{ InsertSearch(database.Search) error }); ok {
			if err := ins.InsertSearch(row); err != nil {
				logging.Error("FFCPLAY", "Search write failed:", err)
			}
		}
	})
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
			b.b.WhoLeft = side(k, pid)
			tr.finishBattle(k, b, now, "disconnect")
		}
	}
	delete(tr.bots, pid)
	if s := tr.searches[pid]; s != nil {
		tr.finishSearch(pid, s, now, database.SearchDisconnect, nil, nil)
	}
}

// side: "host" or "guest" for pid in the ordered pair k.
func side(k [2]uint32, pid uint32) string {
	if k[0] == pid {
		return "host"
	}
	return "guest"
}

// Reserved: host answered guest's RESERVATION with RESV_OK. mtype is the reservation's match type.
func Reserved(host, guest uint32, mtype byte) { t.reserved(host, guest, mtype) }

// ReservedWith is Reserved with the batch 42 same-console / same-network flags (gpcm works them out; only the
// booleans reach the battle row).
func ReservedWith(host, guest uint32, mtype byte, origin database.BattleOrigin) {
	t.reservedWith(host, guest, mtype, origin)
}

// Batch 89: Battle with Anyone. Those reservations go over QR2 (qr2/message.go), where nothing knows the GP sessions
// the batch 42 flags come from; gpcm installs originLookup (by profile id, under its own lock) at start.
var (
	originMu     sync.Mutex
	originLookup func(a, b uint32) database.BattleOrigin
)

// SetOriginLookup installs the same-console / same-network lookup ReservedAnyone uses (gpcm, at start).
func SetOriginLookup(f func(a, b uint32) database.BattleOrigin) {
	originMu.Lock()
	originLookup = f
	originMu.Unlock()
}

// ReservedAnyone (batch 89): host answered guest's Battle with Anyone RESERVATION with RESV_OK over QR2. Like
// ReservedWith, with the origin flags looked up here; a repeat of the RESV_OK while the pair is still waiting for its
// NATNEG result does not end and restart the battle. The caller must not hold a lock the origin lookup could need
// (qr2 calls it on its own goroutine).
func ReservedAnyone(host, guest uint32, mtype byte) { t.reservedAnyone(host, guest, mtype) }

func (tr *tracker) reservedAnyone(host, guest uint32, mtype byte) {
	tr.mu.Lock()
	on := tr.enabled
	tr.mu.Unlock()
	if !on {
		return
	}
	originMu.Lock()
	f := originLookup
	originMu.Unlock()
	var origin database.BattleOrigin
	if f != nil {
		origin = f(host, guest) // outside tr.mu: it takes the gpcm lock
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if b := tr.battles[[2]uint32{host, guest}]; b != nil && !b.natnegOK && b.b.NatnegResult == nil {
		return
	}
	tr.reservedLocked(host, guest, mtype, origin)
}

func (tr *tracker) reserved(host, guest uint32, mtype byte) {
	tr.reservedWith(host, guest, mtype, database.BattleOrigin{})
}

func (tr *tracker) reservedWith(host, guest uint32, mtype byte, origin database.BattleOrigin) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.reservedLocked(host, guest, mtype, origin)
}

func (tr *tracker) reservedLocked(host, guest uint32, mtype byte, origin database.BattleOrigin) {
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
	tr.battles[[2]uint32{host, guest}] = &battle{b: database.Battle{HostPID: host, GuestPID: guest, MType: int(mtype), ReservedAt: now,
		SameConsole: origin.SameConsole, SameNetwork: origin.SameNetwork}}
	if tr.stats {
		for _, p := range [2]uint32{host, guest} {
			if s := tr.searches[p]; s != nil {
				o, m := host, int(mtype)
				if o == p {
					o = guest
				}
				tr.finishSearch(p, s, now, database.SearchMatched, &o, &m)
			}
		}
	}
}

// NatnegResult: the NATNEG pair of profiles a and b finished with result (1 = connected).
func NatnegResult(a, b uint32, result byte) { t.natnegResult(0, a, b, result) }

// NatnegResultAddr is NatnegResult with the profile ids as the decimal strings qr2.ProfileIDByAddr returns.
// cookie names the NATNEG session, for a battle whose row is already written.
func NatnegResultAddr(cookie uint32, a, b string, result byte) {
	pa, errA := strconv.ParseUint(a, 10, 32)
	pb, errB := strconv.ParseUint(b, 10, 32)
	if errA != nil || errB != nil {
		return
	}
	t.natnegResult(cookie, uint32(pa), uint32(pb), result)
}

// LateResultStore: the optional Store side of a failed result that comes after its battle ended (database.Connection).
type LateResultStore interface {
	SetBattleNatnegFailed(cookie, a, b uint32, result int, at time.Time) (int64, error)
}

func (tr *tracker) natnegResult(cookie, a, b uint32, result byte) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled {
		return
	}
	k, bt := tr.findBattle(a, b)
	now := tr.now()
	if bt != nil && cookie != 0 && bt.b.NatnegCookie != cookie && (result != 1 || bt.b.NatnegCookie != 0) {
		bt = nil // the result of an earlier session; this pair has reserved again since
	}
	if bt == nil && result != 1 && cookie != 0 {
		// A console hangs up as soon as the connection fails, so the battle is often closed before the result is known.
		tr.enqueue(func(st Store) {
			if ls, ok := st.(LateResultStore); ok {
				if _, err := ls.SetBattleNatnegFailed(cookie, a, b, int(result), now); err != nil {
					logging.Error("FFCPLAY", "Late match failure write failed:", err)
				}
			}
		})
	}
	if bt == nil || bt.b.NatnegResult != nil {
		return
	}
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
		s := tr.play[pid]
		if s != nil && s.status == "3" { // it did not send its status again
			tr.addCredit(pid, s.advance(now, true)...)
			s.setStatus("6")
			s.hosting = true
		}
		if s != nil && inMatch(s.status) {
			bt.inMatch[i] = true
		}
	}
}

// NatnegRelay (batch 89): natneg decided how the open battle of profiles a and b connects: its session cookie, the
// relay state (database.RelayState*) and, for a fallback, why the pair was sent direct. A later NATNEG attempt for
// the same reservation overwrites it. No open battle (a bot match, recording off): nothing.
func NatnegRelay(a, b, cookie uint32, state, why string) { t.natnegRelay(a, b, cookie, state, why) }

func (tr *tracker) natnegRelay(a, b, cookie uint32, state, why string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled {
		return
	}
	_, bt := tr.findBattle(a, b)
	if bt == nil {
		return
	}
	if cookie != bt.b.NatnegCookie {
		bt.b.RecordFile, bt.vanished = "", 0 // a record names its own session's cookie (RecordWritten)
	}
	bt.b.NatnegCookie, bt.b.RelayState = cookie, state
	bt.b.FallbackWhy = ""
	if state == database.RelayStateFallback {
		bt.b.FallbackWhy = why
	}
}

// RecordWritten (batch 89): the relay wrote file, the record of the session with NATNEG cookie between profiles a and b.
// The battle is usually still open (the record is written when the relayed link closes); if its row was already
// queued, the row is updated through the same write queue, so after its INSERT.
// vanished (batch 150): the profile whose console went silent well before the other one, 0 = none. Then that side left, whichever
// GameSpy connection ended first: the one who stayed often leaves before the server notices the other is gone.
func RecordWritten(cookie, a, b uint32, file string, vanished uint32) {
	t.recordWritten(cookie, a, b, file, vanished)
}

// RecordFileStore: the optional Store side of RecordWritten (database.Connection has it).
type RecordFileStore interface {
	SetBattleRecordFile(cookie, a, b uint32, file string, vanished uint32) (int64, error)
}

func (tr *tracker) recordWritten(cookie, a, b uint32, file string, vanished uint32) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled || cookie == 0 || file == "" {
		return
	}
	if _, bt := tr.findBattle(a, b); bt != nil && bt.b.NatnegCookie == cookie {
		bt.b.RecordFile, bt.vanished = file, vanished
		return
	}
	tr.enqueue(func(st Store) {
		rs, ok := st.(RecordFileStore)
		if !ok {
			return
		}
		if _, err := rs.SetBattleRecordFile(cookie, a, b, file, vanished); err != nil {
			logging.Error("FFCPLAY", "Battle record file write failed:", err)
		}
	})
}

// InMatch: pid is in an open battle that connected.
func InMatch(pid uint32) bool { return t.inMatch(pid) }

func (tr *tracker) inMatch(pid uint32) bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for k, b := range tr.battles {
		if b.natnegOK && (k[0] == pid || k[1] == pid) {
			return true
		}
	}
	return false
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
		b.b.WhoLeft = side(k, pid)
		if other := tr.play[k[1-i]]; other == nil || !inMatch(other.status) {
			b.b.WhoLeft = "both"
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
	for _, pid := range k {
		if s := tr.play[pid]; s != nil && s.hosting {
			tr.addCredit(pid, s.advance(now, true)...)
			s.hosting = false
			if b.natnegOK {
				s.setStatus("1")
			} else {
				s.setStatus("3") // never connected: it goes on searching
			}
		}
	}
	end := now
	b.b.EndedAt = &end
	b.b.EndReason = reason
	if b.vanished != 0 {
		b.b.WhoLeft = side(k, b.vanished)
	}
	if !tr.stats {
		b.b.WhoLeft = ""
	} else if b.b.WhoLeft == "" {
		b.b.WhoLeft = "unknown"
	}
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
		case errors.Is(err, database.ErrLinkConsoleOtherAccount):
			// Batch 37: the console is already linked to another Discord account (database.CompleteDiscordLink).
			logging.Warn("FFCPLAY", "Discord link: profile", aurora.Cyan(pid), "NOT linked to", aurora.Cyan(discordID), "- its console belongs to another Discord account")
			logging.Event("ffc_discord_link", map[string]any{"profile_id": pid, "discord_id": discordID, "result": "refused_other_console"})
		case err != nil:
			logging.Error("FFCPLAY", "Discord link for", aurora.Cyan(pid), "failed:", err)
		case linked:
			logging.Notice("FFCPLAY", "Discord link: profile", aurora.Cyan(pid), "linked to Discord account", aurora.Cyan(discordID))
			logging.Event("ffc_discord_link", map[string]any{"profile_id": pid, "discord_id": discordID, "result": "linked"})
		}
		// Batch 14: the same friend-bot add can answer an ownership check (restore reviews).
		if oc, ok := st.(OwnerCheckStore); ok {
			id, kind, err := oc.CompleteOwnerCheckFriend(pid, newPID, now)
			switch {
			case err != nil:
				logging.Error("FFCPLAY", "Ownership check for", aurora.Cyan(pid), "failed:", err)
			case id != 0:
				logging.Notice("FFCPLAY", "Ownership check", aurora.Cyan(id), "("+kind+"): profile", aurora.Cyan(pid), "added the check code")
			}
		}
	})
}

// OwnerCheckStore: the ownership checks (database/ffc_owner_checks.go, batch 14). Optional, so a Store without them
// (the tests' fakes) still works.
type OwnerCheckStore interface {
	CompleteOwnerCheckFriend(pid, challenge uint32, now time.Time) (int64, string, error)
	NoteOwnerCheckLogin(pid, presented uint32, now time.Time) (int64, error)
}

// Login: profile pid completed a GPCM login; presented = the profile id the console's save sent (0 = none). An open
// restore-review ownership check of pid counts it (a console stuck in error 60000 gets this far and no further).
// One small UPDATE per login, through the write queue; nothing about the connection (no IP) is passed on.
func Login(pid, presented uint32) { t.login(pid, presented) }

func (tr *tracker) login(pid, presented uint32) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if !tr.enabled {
		return
	}
	now := tr.now()
	tr.enqueue(func(st Store) {
		oc, ok := st.(OwnerCheckStore)
		if !ok {
			return
		}
		if n, err := oc.NoteOwnerCheckLogin(pid, presented, now); err != nil {
			logging.Error("FFCPLAY", "Ownership check login for", aurora.Cyan(pid), "failed:", err)
		} else if n > 0 {
			logging.Notice("FFCPLAY", "Ownership check: profile", aurora.Cyan(pid), "connected during", aurora.Cyan(n), "open restore check(s)")
		}
	})
}
