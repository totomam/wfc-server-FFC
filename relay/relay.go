package relay

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/rand"
	"net"
	"sync"
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"
	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

// Package relay is the server-side relay (docs/online/CROSS_REGION_RELAY.md). For a relayed match natneg
// rewrites each NN_CONNECT so both consoles aim at this relay instead of each other. The relay runs a GT2
// connection with each console (link.go / relay/gt2), pairs the two links by profile id and forwards application
// traffic between them. Between a US (VDEE) and a JP (VDEJ) console it also transcodes the messages whose layout
// differs (relay/xplay). Matches between consoles of one version are relayed when relay_all is on. Nothing is
// ever sent to a console except standard GT2.

type netAddr = *net.UDPAddr

// pair is one registered cross-region match: the two profile ids, their regions, the two links as they
// connect, and any app payloads that arrived for a link before it finished its handshake.
type pair struct {
	pidA, pidB uint32
	regA, regB xplay.Region
	links      [2]*link
	pendingFor [2][]queuedMsg
	created    time.Time
	rec        *recorder // batch 75: timing + message log for this match
	judged     bool      // batch 76: counted once by the safety switch (connected or failed)
	over       bool      // batch 162: it was up and one of its connections has ended
	superseded bool      // a newer registration for the same profiles replaced this one before it connected
	// Batch 78: dial fallback. cookie is the natneg session's (its pings carry it), firstAccept when the first
	// console finished its handshake, dialed once the relay has connected out to the other console.
	cookie      uint32
	hasCookie   bool
	firstAccept time.Time
	dialed      bool
	fellBack    bool         // batch 79: this pair was marked to go direct next time
	ipA, ipB    net.IP       // batch 82: the public IP natneg saw for each profile (nil = not known)
	bot         *botSession  // batch 83: the relay itself plays slot 1 (pidB, a battle bot); nil for two consoles
	checks      matchChecks  // batch 92: message checks (msgcheck.go)
	loginClosed [2]time.Time // batch 187: when each player's login connection closed (left.go)
}

// Batch 76 safety switch for relay_all. Same-region matches only go through the relay to be recorded, so if
// relayed matches stop connecting, same-region pairs go back to direct P2P by themselves: after breakerTrips
// relayed matches in a row fail to connect, same-region relaying pauses for breakerPause. Cross-region pairs
// always relay (direct, they crash). A success resets the count.
var (
	connectGrace = 90 * time.Second // a registered match not up (both consoles through the handshake and talking) by then failed
	breakerTrips = 3
	breakerPause = 30 * time.Minute
)

// Bounds for the public relay port. idleTimeout drops a link that has gone quiet (a live GT2 battle sends
// keepalives well within this); pairTTL forgets a registered match the consoles never connected for;
// maxLinks caps concurrent links so a spoofed-source flood cannot exhaust memory. FFC's real cross-region
// volume is a handful at once, so these never limit real play.
// vars (not consts) so tests can shrink them.
var (
	idleTimeout = 90 * time.Second
	pairTTL     = 5 * time.Minute
	maxLinks    = 4096
)

// Relay owns the UDP endpoint and all live links. A single mutex guards every map and all link state;
// network writes are collected while held and flushed after unlocking, so no I/O happens under the lock.
type Relay struct {
	mu    sync.Mutex
	outq  []outPacket // batch 107: to be sent, in order (under mu)
	send  sync.Mutex  // held while sending outq; taken before mu, never while holding it
	conn  *net.UDPConn
	pairs map[uint32]*pair
	links map[string]*link
	rng   *rand.Rand

	active    map[*pair]bool // every registered match not yet finished, for recording (batch 75)
	finishing sync.WaitGroup // match records being written (batch 78)
	arrival   time.Time      // when the datagram being dispatched was read (relay processing time)

	natPings        int                       // natneg connect pings answered (batch 78)
	heardDone       map[uint32]time.Time      // natneg cookie -> when a match that was heard from was removed
	pingAddrs       map[uint32][]*net.UDPAddr // natneg cookie -> the consoles' game sockets, from their pings (batch 78)
	lastPingReply   map[string]time.Time      // per socket, to break the ping echo loop (batch 78, natping.go)
	lastClosedReply map[string]time.Time      // batch 81: Closed replies to unknown addresses, rate-limited
	epoch           time.Time                 // batch 81: the relay's clock origin for its own Ping payloads
	// unrecognised-datagram log rate limit (batch 78, natping.go noteUnknown)
	unknownWindow time.Time
	unknownLogged int
	fails         int             // relayed matches in a row that failed to connect (batch 76), each with other players
	failedPIDs    map[uint32]bool // batch 96: the players of those matches
	pauseUntil    time.Time       // same-region relaying paused until then

	endpoint string // public ip:port natneg hands the consoles as the peer address
	timeout  time.Duration
	tickEvy  time.Duration
	stop     chan struct{}
	wg       sync.WaitGroup
}

// NewRelay creates a relay. publicEndpoint is the ip:port consoles will be told to connect to (what
// natneg substitutes into NN_CONNECT); it is informational to the relay itself.
func NewRelay(publicEndpoint string) *Relay {
	return &Relay{
		pairs:           map[uint32]*pair{},
		links:           map[string]*link{},
		active:          map[*pair]bool{},
		heardDone:       map[uint32]time.Time{},
		pingAddrs:       map[uint32][]*net.UDPAddr{},
		lastClosedReply: map[string]time.Time{},
		epoch:           time.Now(),
		lastPingReply:   map[string]time.Time{},
		rng:             rand.New(rand.NewSource(time.Now().UnixNano())),
		endpoint:        publicEndpoint,
		timeout:         time.Second,           // batch 80: as the DS does; 250 ms fired before its 100 ms-delayed acks came back
		tickEvy:         20 * time.Millisecond, // batch 81: resends and the dial go out within 20 ms of their time
		stop:            make(chan struct{}),
	}
}

// Endpoint is the ip:port natneg substitutes into NN_CONNECT for a relayed match.
func (r *Relay) Endpoint() string { return r.endpoint }

// ExpectPair registers a cross-region match so the relay will pair the two links when the consoles
// connect. natneg calls this when it marks a session for relay (both profiles resolved via
// qr2.GameCodeOf). Safe to call again for the same match.
func (r *Relay) ExpectPair(pidA uint32, regA xplay.Region, pidB uint32, regB xplay.Region) {
	r.expect(&pair{pidA: pidA, pidB: pidB, regA: regA, regB: regB, created: time.Now()})
}

// ExpectPairCookie is ExpectPair with the natneg session cookie, which lets the relay find each console's game
// socket from its natneg pings and connect out to a console that waits for an incoming connection (batch 78).
func (r *Relay) ExpectPairCookie(cookie uint32, pidA uint32, regA xplay.Region, pidB uint32, regB xplay.Region) {
	r.ExpectPairFrom(cookie, pidA, nil, regA, pidB, nil, regB)
}

// ExpectPairFrom is ExpectPairCookie with the public IP natneg saw for each profile (batch 82). A console may then
// claim a profile on the relay only from that IP, or from a game socket that sent this session's natneg pings
// (whose cookie only the two players know). Profile ids are public, so the connect string alone proves nothing.
func (r *Relay) ExpectPairFrom(cookie uint32, pidA uint32, ipA net.IP, regA xplay.Region, pidB uint32, ipB net.IP, regB xplay.Region) {
	r.expect(&pair{pidA: pidA, pidB: pidB, regA: regA, regB: regB, created: time.Now(), cookie: cookie, hasCookie: true,
		ipA: ipA, ipB: ipB})
}

func (r *Relay) expect(p *pair) {
	pidA, pidB, regA, regB := p.pidA, p.pidB, p.regA, p.regB
	p.rec = newRecorder(p)
	p.rec.cookie = p.cookie
	p.rec.sameRegion = regA == regB
	r.mu.Lock()
	for _, old := range []*pair{r.pairs[pidA], r.pairs[pidB]} {
		if old != nil && !old.judged && old.links[0] == nil && old.links[1] == nil {
			old.superseded = true // a retry of the same match: the old registration never counts as a failure
		}
	}
	r.active[p] = true
	r.pairs[pidA] = p
	if p.bot == nil {
		r.pairs[pidB] = p // batch 83: a bot plays several hosts at once; its id never selects a match (botPairFor)
	}
	r.mu.Unlock()
}

// dropLink removes a link from the table and from its match's slot, only if they still hold this link
// (batch 78: an old link must not clear the slot of the link that replaced it). Called under the lock.
func (r *Relay) dropLink(l *link) {
	if r.links[l.addrKey] == l {
		delete(r.links, l.addrKey)
	}
	if l.pr != nil && l.idx >= 0 && l.idx < 2 && l.pr.links[l.idx] == l {
		l.pr.links[l.idx] = nil
	}
}

// isNewChallenge reports whether a datagram is a ClientChallenge different from the one this link started with.
func isNewChallenge(d []byte, l *link) bool {
	f, ok := gt2.ParseControl(d, l.prefixLen)
	if !ok || !f.Reliable || f.Type != gt2.TypeClientChallenge || len(f.Payload) < gt2.ChallengeLen {
		return false
	}
	return l.firstChallenge == nil || !bytes.Equal(f.Payload[:gt2.ChallengeLen], l.firstChallenge)
}

// isGT2Type reports whether a datagram is a GT2 control message of type t.
func isGT2Type(d []byte, t byte) bool {
	return len(d) >= 3 && d[0] == 0xfe && d[1] == 0xfe && d[2] == t
}

// closedReplyAllowed limits Closed replies to one per address per closedReplyGap. Under the lock.
var closedReplyGap = 500 * time.Millisecond

func (r *Relay) closedReplyAllowed(addr *net.UDPAddr, now time.Time) bool {
	k := addr.String()
	if t, ok := r.lastClosedReply[k]; ok && now.Sub(t) < closedReplyGap {
		return false
	}
	if len(r.lastClosedReply) >= 4096 {
		for key, t := range r.lastClosedReply {
			if now.Sub(t) > time.Minute {
				delete(r.lastClosedReply, key)
			}
		}
		if len(r.lastClosedReply) >= 4096 {
			return false
		}
	}
	r.lastClosedReply[k] = now
	return true
}

// Batch 95: a console of a match has one connection, plus old ones until they are dropped; players behind one router
// share an address. A handshake takes a few round trips.
var (
	maxLinksPerIP  = 32
	handshakeLimit = 20 * time.Second
)

// mayConnect reports whether addr belongs to a console of a registered match: the rule bindToPair applies (mayClaim),
// asked before anything is stored or sent. natneg registers a match before it tells the consoles to connect, and a
// console pings the relay from the same socket first. Under the lock.
func (r *Relay) mayConnect(addr *net.UDPAddr) bool {
	for p := range r.active {
		if r.mayClaim(p, p.pidA, addr) || r.mayClaim(p, p.pidB, addr) {
			return true
		}
	}
	return false
}

// linksFrom counts the links from one address. Under the lock.
func (r *Relay) linksFrom(ip net.IP) (n int) {
	for _, l := range r.links {
		if l.addr != nil && l.addr.IP.Equal(ip) {
			n++
		}
	}
	return n
}

// looksGT2 reports whether a datagram carries the GT2 magic at its start (the DS uses no prefix).
func looksGT2(d []byte) bool { return len(d) >= 3 && d[0] == 0xfe && d[1] == 0xfe }

// isClientChallenge reports whether a datagram is a reliable GT2 ClientChallenge (a console starting a connection).
func isClientChallenge(d []byte, prefixLen int) bool {
	f, ok := gt2.ParseControl(d, prefixLen)
	return ok && f.Reliable && f.Type == gt2.TypeClientChallenge
}

// SameRegionAllowed reports whether same-region pairs may be relayed now (the batch 76 safety switch is not
// paused).
func (r *Relay) SameRegionAllowed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !time.Now().Before(r.pauseUntil) || ffcmatch.GetConfig().RelayFallbackMode() == ffcmatch.RelayFallbackOff
}

// judge counts a match's outcome once for the safety switch. Called under the lock from tick.
func (r *Relay) judge(p *pair, now time.Time) {
	if p.judged || p.superseded || p.bot != nil { // batch 83: bot matches never count for the safety switch
		return
	}
	rc := p.rec
	up := rc != nil && rc.legs[0].msgsIn > 0 && rc.legs[1].msgsIn > 0
	if up {
		p.judged = true
		r.fails, r.failedPIDs = 0, nil
		return
	}
	if now.Sub(p.created) < connectGrace {
		return
	}
	p.judged = true
	if !failureCounts(r.heardPair(p)) {
		return // batch 92, relay_fallback
	}
	if r.failedPIDs[p.pidA] || r.failedPIDs[p.pidB] {
		return // batch 96: one player's connection trouble says nothing about the relay
	}
	if r.failedPIDs == nil {
		r.failedPIDs = map[uint32]bool{}
	}
	r.failedPIDs[p.pidA], r.failedPIDs[p.pidB] = true, true
	r.fails++
	logging.Warn("RELAY", "a relayed match did not connect", r.fails, "in a row")
	if r.fails >= breakerTrips {
		r.fails, r.failedPIDs = 0, nil
		r.pauseUntil = now.Add(breakerPause)
		logging.Error("RELAY", "safety switch: relayed matches keep failing; same-region matches go direct for", breakerPause)
	}
}

// Listen binds the UDP endpoint and starts the read and retransmit loops.
func (r *Relay) Listen(listenAddr string) error {
	ua, err := net.ResolveUDPAddr("udp", listenAddr)
	if err != nil {
		return err
	}
	c, err := net.ListenUDP("udp", ua)
	if err != nil {
		return err
	}
	r.conn = c
	r.wg.Add(2)
	go r.readLoop()
	go r.tickLoop()
	return nil
}

// LocalAddr is the address actually bound (useful when listening on :0).
func (r *Relay) LocalAddr() net.Addr {
	if r.conn == nil {
		return nil
	}
	return r.conn.LocalAddr()
}

// Close stops the loops and the socket.
func (r *Relay) Close() {
	select {
	case <-r.stop:
	default:
		close(r.stop)
	}
	if r.conn != nil {
		_ = r.conn.Close()
	}
	r.wg.Wait()
	r.finishing.Wait() // batch 78: records already being written
	// Write out any match still in progress (a restart happens only on an empty server, so this is rare).
	r.mu.Lock()
	var left []*recorder
	for p := range r.active {
		if p.bot != nil {
			p.bot.finish("shutdown") // batch 83: frees the bot seat
		}
		if p.rec != nil && p.rec.connected && !p.rec.done {
			p.rec.done = true
			if p.rec.endWhy == "" {
				p.rec.endWhy, p.rec.endLeg, p.rec.endAt = "shutdown", -1, time.Now()
			}
			left = append(left, p.rec)
		}
		p.rec = nil
		delete(r.active, p)
	}
	r.mu.Unlock()
	now := time.Now()
	for _, rc := range left {
		rc.finish(now)
	}
}

func (r *Relay) readLoop() {
	defer r.wg.Done()
	buf := make([]byte, 2048)
	var lastErr time.Time
	for {
		n, addr, err := r.conn.ReadFromUDP(buf)
		got := time.Now()
		if err != nil {
			select {
			case <-r.stop:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				logging.Error("RELAY", "the relay socket closed:", err)
				return
			}
			// Any other read error: keep serving. At most one line a minute.
			if got.Sub(lastErr) > time.Minute {
				lastErr = got
				logging.Error("RELAY", "read error, still listening:", err)
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		dgram := append([]byte(nil), buf[:n]...)
		r.mu.Lock()
		r.outq = append(r.outq, r.dispatchLocked(dgram, addr, got)...)
		r.mu.Unlock()
		r.flush()
	}
}

// dispatch handles one datagram under the relay lock, recovering from any panic so a malformed packet to
// the public port can never take down the backend. Returns the datagrams to send after the lock is dropped.
func (r *Relay) dispatch(dgram []byte, addr netAddr) (out []outPacket) {
	return r.dispatchAt(dgram, addr, time.Time{})
}

// dispatchAt is dispatch with the time the datagram was read, so the relay's own processing time is measured.
func (r *Relay) dispatchAt(dgram []byte, addr netAddr, got time.Time) (out []outPacket) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dispatchLocked(dgram, addr, got)
}

func (r *Relay) dispatchLocked(dgram []byte, addr netAddr, got time.Time) (out []outPacket) {
	defer func() {
		if e := recover(); e != nil {
			logging.Error("RELAY", "recovered from a panic handling a datagram:", e)
			out = nil
		}
	}()
	r.arrival = got
	defer func() { r.arrival = time.Time{} }()
	// Batch 78: natneg's connect ping arrives here before GT2 starts; answer it as the peer would (natping.go).
	// Natneg packets never create a link.
	if isNatneg(dgram) {
		if isNatPing(dgram) {
			r.notePingAddr(binary.BigEndian.Uint32(dgram[8:12]), addr)
		}
		if reply := natPingReply(dgram, addr); reply != nil && r.registered(binary.BigEndian.Uint32(dgram[8:12])) && r.pingReplyAllowed(addr, time.Now()) {
			r.natPings++
			out = append(out, outPacket{data: reply, addr: addr})
		}
		return out
	}
	key := addr.String()
	l := r.links[key]
	// Batch 78: a ClientChallenge on a link that already has a connection is a new connection from the same
	// socket (DWC keeps one GT2 socket per login: a rematch or retry). Start it on a fresh link; the old sequence
	// state would make it look like a duplicate and the handshake would never complete.
	// Batch 81: only a DIFFERENT challenge is a new connection; a resend of the same one (its answer was late or
	// lost) is handled on this link as a duplicate, or the handshake would deadlock.
	if l != nil && l.recvInit && isNewChallenge(dgram, l) {
		r.dropLink(l)
		l = nil
	}
	if l == nil && !looksGT2(dgram) {
		r.noteUnknown(dgram) // batch 78: garbage never creates a link (the port is public)
		return nil
	}
	// Batch 81: as GT2 does, only a ClientChallenge starts a connection. Anything else from an address with no
	// link (a console whose match ended, or junk) is told Closed (rate-limited, never in reply to Closed), so it
	// takes the clean "connection closed" path instead of talking to a link nobody forwards.
	if l == nil && !isClientChallenge(dgram, 0) {
		if !isGT2Type(dgram, gt2.TypeClosed) && r.closedReplyAllowed(addr, time.Now()) {
			out = append(out, outPacket{data: gt2.BuildUnreliableControl(0, gt2.TypeClosed, nil), addr: addr})
		}
		return out
	}
	if l == nil {
		// Batch 95: only a console of a registered match gets a connection, or any answer to its challenge.
		if !r.mayConnect(addr) || len(r.links) >= maxLinks || r.linksFrom(addr.IP) >= maxLinksPerIP {
			return out
		}
		l = newLink(r, addr, key)
		r.links[key] = l
	}
	l.handle(dgram, &out)
	return out
}

func (r *Relay) tickLoop() {
	defer r.wg.Done()
	t := time.NewTicker(r.tickEvy)
	defer t.Stop()
	for {
		select {
		case <-r.stop:
			return
		case now := <-t.C:
			r.mu.Lock()
			r.outq = append(r.outq, r.tickLocked(now)...)
			r.mu.Unlock()
			r.flush()
		}
	}
}

// tick retransmits unacked reliable messages and evicts idle links and expired, never-connected pairs,
// under the lock and recovering from any panic. Returns datagrams to send after the lock is dropped.
func (r *Relay) tick(now time.Time) (out []outPacket) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tickLocked(now)
}

func (r *Relay) tickLocked(now time.Time) (out []outPacket) {
	defer func() {
		if e := recover(); e != nil {
			logging.Error("RELAY", "recovered from a panic in the tick loop:", e)
			out = nil
		}
	}()
	for key, l := range r.links {
		if !l.dead && now.Sub(l.lastSeen) > idleTimeout {
			l.closedWhy(&out, "idle") // batch 78: went silent; tell the other console the connection is gone
		}
		if !l.accepted && now.Sub(l.created) > handshakeLimit {
			l.dead = true // batch 95: never finished its handshake; batch 145: nor answered the relay's own call
		}
		if l.dead {
			_ = key
			r.dropLink(l)
			continue
		}
		l.retransmit(&out, now, r.timeout)
		l.maybePing(&out, now)
	}
	for pid, p := range r.pairs {
		if now.Sub(p.created) > pairTTL && p.links[0] == nil && p.links[1] == nil {
			delete(r.pairs, pid)
		}
	}
	// A match is over once both its consoles have gone (idle-evicted above), or it never connected at all.
	for p := range r.active {
		if p.bot != nil {
			p.bot.tick(&out, now) // batch 83: the bot's own messages and timers
		}
		r.maybeDial(p, now, &out)
		r.checkGTUp(p, now)
		r.endLeft(p, now, &out)
		r.judge(p, now)
		if p.links[0] != nil || p.links[1] != nil {
			continue
		}
		botDone := p.bot != nil && p.bot.finished && !p.bot.connected // batch 83: the host never came
		if (p.rec != nil && p.rec.connected) || now.Sub(p.created) > pairTTL || botDone {
			if p.bot != nil {
				p.bot.finish(p.bot.endWhy("the host left"))
			}
			// A finished match takes no new connections: a new one needs a new registration.
			for _, pid := range []uint32{p.pidA, p.pidB} {
				if r.pairs[pid] == p {
					delete(r.pairs, pid)
				}
			}
			delete(r.active, p)
			r.noteHeard(p, now)
			r.forgetPings(p)
			rc := p.rec
			p.rec = nil // no link can reach it now; write it off the lock
			if rc != nil && rc.connected && !rc.done {
				rc.done = true
				r.finishing.Add(1)
				go func() { defer r.finishing.Done(); rc.finish(now) }()
			}
		}
	}
	return out
}

// flush sends what is queued. The read loop and the tick loop both queue under mu and send without it, so one sender at
// a time takes the whole queue: packets leave in the order they were made (batch 107; they could swap before).
func (r *Relay) flush() {
	r.send.Lock()
	defer r.send.Unlock()
	r.mu.Lock()
	out := r.outq
	r.outq = nil
	r.mu.Unlock()
	for _, p := range out {
		_, _ = r.conn.WriteToUDP(p.data, p.addr)
	}
}
