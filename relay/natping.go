package relay

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net"
	"time"

	"wwfc/logging"
	"wwfc/relay/gt2"
)

// Batch 78: answer natneg's connect ping as the peer would.
//
// After the natneg server sends NN_CONNECT (natneg/connect.go: header + peer ip + peer port + 2 bytes), each console
// checks the peer address it was given by sending NN_CONNECT_PING (type 0x07) from its game socket to that address,
// and reports natneg success only once it has both received a ping from that address and seen the peer say it got
// its ping (the "gotyourdata" byte). For a relayed match that address is this relay, and the relay used to speak
// only GT2, so the pings were dropped and both consoles reported failure (first live relayed match, 2026-12-19
// 19:25Z: NN_REPORT result 0 from both after ~6 s). The relay now replies to every ping from the address it came
// from, with the same version and cookie, as a peer that has received the console's data. GT2 then starts on the
// same socket as before.
//
// Wire layout (same body as NN_CONNECT, the natneg ConnectPacket):
//
//	0  fd fc 1e 66 6a b2  magic
//	6  version
//	7  type (0x07 = NN_CONNECT_PING)
//	8  cookie (4 bytes, echoed)
//	12 remote ip (4) + remote port (2, big-endian): the address the sender sees for its peer
//	18 gotyourdata (1 = I have received your ping)
//	19 finished (1; not read by the DS)

var natnegMagic = []byte{0xfd, 0xfc, 0x1e, 0x66, 0x6a, 0xb2}

const (
	nnConnectPing  = 0x07
	natPingLen     = 20
	natGotYourData = 1
	natFinished    = 1 // the DS never reads it (decomp); 1 says this side is done, as a finished SDK peer would
)

// isNatneg reports whether a datagram is a natneg packet (by its magic). GT2 datagrams start fe fe (or a 2-byte
// prefix then fe fe) and raw game data never starts with this magic in practice; it is checked before any GT2
// handling either way.
func isNatneg(dgram []byte) bool {
	return len(dgram) >= 12 && bytes.Equal(dgram[:6], natnegMagic)
}

// natPingReply builds the relay's answer to a console's NN_CONNECT_PING, or nil for any other natneg packet (or a
// malformed ping). from is where the ping came from: the reply tells the console that is the address its "peer"
// sees for it, which is what a real peer would put there.
func natPingReply(dgram []byte, from *net.UDPAddr) []byte {
	if !isNatneg(dgram) || len(dgram) < natPingLen || dgram[7] != nnConnectPing {
		return nil
	}
	out := make([]byte, 0, natPingLen)
	out = append(out, natnegMagic...)
	out = append(out, dgram[6], nnConnectPing) // version echoed
	out = append(out, dgram[8:12]...)          // cookie echoed
	ip4 := net.IPv4zero.To4()
	port := uint16(0)
	if from != nil {
		if v4 := from.IP.To4(); v4 != nil {
			ip4 = v4
		}
		port = uint16(from.Port)
	}
	out = append(out, ip4...)
	out = binary.BigEndian.AppendUint16(out, port)
	out = append(out, natGotYourData, natFinished)
	return out
}

// noteUnknown logs a datagram the relay could not recognise (not natneg, not GT2) from an address with no
// handshake yet: its length and first 16 bytes, no address. The first live relayed match failed on exactly such
// packets (natneg pings) being dropped in silence. At most unknownPerMin lines a minute. Called under the lock.
const unknownPerMin = 20

func (r *Relay) noteUnknown(dgram []byte) {
	now := time.Now()
	if now.Sub(r.unknownWindow) > time.Minute {
		r.unknownWindow, r.unknownLogged = now, 0
	}
	if r.unknownLogged >= unknownPerMin {
		return
	}
	r.unknownLogged++
	n := len(dgram)
	if n > 16 {
		n = 16
	}
	logging.Warn("RELAY", "unrecognised datagram before handshake, len", len(dgram), "starts", hex.EncodeToString(dgram[:n]))
}

// isNatPing reports whether a natneg packet is a connect ping with a cookie (the dial fallback uses its source).
func isNatPing(dgram []byte) bool {
	return isNatneg(dgram) && len(dgram) >= natPingLen && dgram[7] == nnConnectPing
}

// Dialling the waiting console (batch 78) is the NORMAL path for every relayed match. In a 2-player DWC match
// exactly one console calls gt2Connect and the other only waits for an incoming connection
// (DWCi_NNCompletedCallback, confirmed from the decomp 2026-12-19; the earlier spec note that both connect was
// wrong). The relay accepts the connecting console, then connects to the waiting one itself, at the game socket
// its natneg pings came from, sending the connecting console's profile id as the connect string
// (DWCi_MakeGT2ConnectString "%u"). If a console ever connects by itself first, no dial is made.
var dialDelay = time.Duration(0) // batch 81: dial at the first tick after the connecting console is accepted

// Decomp (2026-12-19): the DS answers every NN_CONNECT_PING once it is past the ping stage and never reads the
// finished byte; success needs only gotyourdata != 0. The relay's reply is itself a ping, so answering every ping
// would make the console and the relay ping each other without end. The relay answers each socket at most once
// per pingReplyGap: the console's own pings (every 700 ms, 9 tries) are all answered, and its echo of the relay's
// reply, which comes back within a round trip, is not.
var pingReplyGap = 400 * time.Millisecond

const maxPingReplyAddrs = 4096

// pingReplyAllowed applies pingReplyGap per socket. Under the lock.
func (r *Relay) pingReplyAllowed(addr *net.UDPAddr, now time.Time) bool {
	key := addr.String()
	if last, ok := r.lastPingReply[key]; ok && now.Sub(last) < pingReplyGap {
		return false
	}
	if len(r.lastPingReply) >= maxPingReplyAddrs {
		for k, t := range r.lastPingReply {
			if now.Sub(t) > time.Minute {
				delete(r.lastPingReply, k)
			}
		}
		if len(r.lastPingReply) >= maxPingReplyAddrs {
			return false
		}
	}
	r.lastPingReply[key] = now
	return true
}

const maxPingCookies = 4096

// forgetPings drops the ping sockets of a match that was just removed, unless a newer registration of the same natneg
// session still needs them. Under the relay lock.
func (r *Relay) forgetPings(p *pair) {
	if p.hasCookie && !r.registered(p.cookie) {
		delete(r.pingAddrs, p.cookie)
	}
}

// registered reports whether a match of this natneg session is registered. Under the relay lock.
func (r *Relay) registered(cookie uint32) bool {
	for p := range r.active {
		if p.hasCookie && p.cookie == cookie {
			return true
		}
	}
	return false
}

// notePingAddr remembers a console's game socket for a natneg session (at most two per cookie).
// Batch 92: only for the session of a registered match, which is what forgets it again; natneg registers the match
// before it tells the consoles where to ping.
func (r *Relay) notePingAddr(cookie uint32, addr *net.UDPAddr) {
	if !r.registered(cookie) {
		return
	}
	as := r.pingAddrs[cookie]
	for _, a := range as {
		if a.String() == addr.String() {
			return
		}
	}
	if len(as) >= 2 || (as == nil && len(r.pingAddrs) >= maxPingCookies) {
		return
	}
	r.pingAddrs[cookie] = append(as, &net.UDPAddr{IP: append(net.IP(nil), addr.IP...), Port: addr.Port})
}

// maybeDial connects out to the console of p that has not connected, when the fallback applies. Under the lock.
func (r *Relay) maybeDial(p *pair, now time.Time, out *[]outPacket) {
	if p.dialed || p.over || !p.hasCookie || p.bot != nil || p.firstAccept.IsZero() || now.Sub(p.firstAccept) < dialDelay {
		return
	}
	var have *link
	missing := -1
	for i, l := range p.links {
		switch {
		case l != nil && l.accepted:
			have = l
		case l == nil:
			missing = i
		}
	}
	if have == nil || missing < 0 {
		return
	}
	for _, a := range knownFirst(r.pingAddrs[p.cookie], p, missing) {
		key := a.String()
		if old := r.links[key]; old != nil && old.outbound && old.pr != p && (!old.accepted || old.dead || now.Sub(old.lastSeen) >= liveTakeover) {
			r.dropLink(old) // batch 96: left over from an earlier attempt
		}
		if key == have.addrKey || r.links[key] != nil {
			continue // the connected console itself, or the other one has started connecting
		}
		p.dialed = true
		l := newLink(r, a, key)
		l.prefixKnown, l.outbound = true, true
		r.links[key] = l
		pid := p.pidA
		if missing == 1 {
			pid = p.pidB
		}
		l.bindToPair(pid)
		if p.rec != nil {
			p.rec.dialLeg, p.rec.dialAt = missing, now // batch 81: which console the relay dialled, and when
		}
		l.clientChallenge = gt2.GenChallenge(r.rng)
		l.enqueueReliable(out, gt2.TypeClientChallenge, l.clientChallenge)
		logging.Notice("RELAY", "connecting to the waiting console")
		return
	}
}

// knownFirst puts the sockets at the address the server knows for player idx of p first (batch 162).
func knownFirst(as []*net.UDPAddr, p *pair, idx int) []*net.UDPAddr {
	want := p.ipA
	if idx == 1 {
		want = p.ipB
	}
	if want == nil {
		return as
	}
	var first, rest []*net.UDPAddr
	for _, a := range as {
		if want.Equal(a.IP) {
			first = append(first, a)
		} else {
			rest = append(rest, a)
		}
	}
	return append(first, rest...)
}

// liveTakeover is how long a connected console must have been silent before another socket of the same player may
// replace it (batch 82).
var liveTakeover = 5 * time.Second

// mayClaim reports whether a console at addr may claim profile pid in match p (batch 82). Under the lock.
func (r *Relay) mayClaim(p *pair, pid uint32, addr *net.UDPAddr) bool {
	want, other := p.ipA, p.ipB
	if pid == p.pidB {
		want, other = p.ipB, p.ipA
	}
	if want == nil && !p.hasCookie {
		return true // registered without addresses (tests, old callers): no basis to refuse
	}
	if addr == nil {
		return false
	}
	if want != nil && want.Equal(addr.IP) {
		return true
	}
	if want != nil && other != nil && other.Equal(addr.IP) {
		return false // batch 96: the other player's address
	}
	if p.hasCookie {
		for _, a := range r.pingAddrs[p.cookie] {
			if a.IP.Equal(addr.IP) && a.Port == addr.Port {
				return true
			}
		}
	}
	return false
}
