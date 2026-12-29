package relay

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strconv"
	"sync"
	"time"

	"wwfc/ffclimit"
	"wwfc/ffcmatch"
	"wwfc/logging"
	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

// A link is one console's GT2 connection to the relay. Normally one console connects (it issues gt2Connect and
// sends a ClientChallenge) and the relay accepts: recv-challenge -> server-challenge -> recv-response -> accept
// (GT2_WIRE_SPEC.md §6). The other console waits for a connection, so the relay connects out to it. No
// connect-string / profile-id check runs on the consoles in a relayed match, so the relay accepts on
// correct challenge/response alone and owns pairing the two links itself (by the profile id the
// console puts in its own connect string).

type outPacket struct {
	data []byte
	addr netAddr
}

type outMsg struct {
	seq       uint16
	data      []byte
	lastSent  time.Time
	firstSent time.Time // for round-trip samples (batch 75)
	nackSent  time.Time // when a Nack last had it resent (batch 137)
	resent    bool      // a resent message's ack is ambiguous, so it gives no sample (Karn)
	again     time.Time // batch 188: when it goes out a second time unasked (zero = not)
	typ       byte      // GT2 type: handshake messages resend sooner (batch 81)
}

type link struct {
	r        *Relay
	addr     netAddr
	addrKey  string
	region   xplay.Region
	pr       *pair
	idx      int // index of this link within pr.links (0 or 1)
	pid      uint32
	bound    bool // paired to a match
	accepted bool // handshake complete (Accept sent)
	created  time.Time

	prefixLen   int
	prefixKnown bool

	// reliable transport (GT2_WIRE_SPEC.md §3): our outgoing seq, the next incoming seq we expect,
	// and the unacked messages we keep resending until the peer acks them.
	sendSeq      uint16
	recvExpected uint16
	recvInit     bool
	pending      []*outMsg

	serverChallenge []byte // the challenge we sent as host, to verify the console's response

	dwc    dwcReasm    // reassembles DWC reliable messages arriving from this link's console
	queued []queuedMsg // messages held for this link's console before it finished its handshake

	lossAt time.Time // batch 188: when something last had to be sent to this console again

	nackFrom  time.Time // batch 137: messages resent for Nacks since then (resendRange)
	nackCount int

	lastSeen time.Time // for idle eviction (the relay port is public)
	dead     bool      // batch 78: closed by the console or stopped acking; removed at the next tick

	// Batch 78 dial fallback: the relay connected out to this console (it waits for an incoming connection);
	// clientChallenge is the challenge the relay sent, to check the console's answer.
	outbound        bool
	clientChallenge []byte

	// Batch 80: reliable messages that arrived ahead of a gap, held until it is filled; and the last Nack sent.
	ooo      map[uint16]gt2.Frame
	oooAt    map[uint16]time.Time // when each held message arrived (batch 81)
	curHold  time.Duration        // set while a held message is delivered, for the record
	nackFor  uint16
	lastNack time.Time
	lastPing time.Time // the relay's own GT2 Ping (batch 81)

	firstChallenge []byte // the console's ClientChallenge on this link (batch 81)
}

// endReason records why the match ended, the first time a link of it ends (batch 81).
func (l *link) endReason(why string) {
	if rc := l.rec(); rc != nil && rc.endWhy == "" {
		rc.endWhy, rc.endLeg, rc.endAt = why, l.idx, time.Now()
	}
}

// Batch 81: the relay pings each connected console itself every pingEvery, so the record has a true round trip
// (a Pong comes straight back; acks wait 100 ms on the DS). The payload is "time" and the relay's clock in ms,
// which the console echoes (gti2HandlePing).
var pingEvery = 3 * time.Second

func (l *link) maybePing(out *[]outPacket, now time.Time) {
	if !l.accepted || l.dead || now.Sub(l.lastPing) < pingEvery {
		return
	}
	l.lastPing = now
	p := append([]byte("time"), 0, 0, 0, 0)
	binary.BigEndian.PutUint32(p[4:], uint32(now.Sub(l.r.epoch).Milliseconds()))
	l.sendUnreliable(out, gt2.TypePing, p)
}

func (l *link) pong(p []byte) {
	if len(p) < 8 || string(p[:4]) != "time" {
		return // the console's own ping round trip, not ours
	}
	sent := l.r.epoch.Add(time.Duration(binary.BigEndian.Uint32(p[4:8])) * time.Millisecond)
	if rtt := time.Since(sent); rtt >= 0 && rtt < time.Minute {
		l.rec().ping(l.idx, float64(rtt.Microseconds())/1000, time.Now())
	}
}

// maxOutOfOrder caps the messages held per link while waiting for a lost one; nackEvery spaces repeat Nacks for
// the same gap. vars so tests can change them.
var (
	maxOutOfOrder = 64
	nackEvery     = 200 * time.Millisecond
)

// nackBytes is a Nack payload: the first and last missing seq, in GT2 byte order.
func nackBytes(lo, hi uint16) []byte {
	b := gt2.Order.(binary.AppendByteOrder).AppendUint16(nil, lo)
	return gt2.Order.(binary.AppendByteOrder).AppendUint16(b, hi)
}

// dwcChunk is the max DWC data chunk (DWCi_InitTransport = 0x5b9). Each reliable DWC message is sent as an
// 8-byte header GT2 message then the data in chunks of at most this many bytes.
const dwcChunk = 1465

// maxDWCMessage is the longest game message (kind 1), the size of the DS's receive buffer; the longest seen is 732
// bytes. maxQueued caps messages held for a peer still handshaking. Both are vars so tests can shrink them.
var (
	maxDWCMessage = 0x1000
	maxQueued     = 64
)

// dwcReasm reassembles one DWC reliable message from its GT2 pieces: an 8-byte header
// [u32 total data length LE][u16 kind LE]["DT"], then `total` bytes of data across following GT2 messages.
type dwcReasm struct {
	have  bool
	total int
	kind  uint16
	buf   []byte
}

// queuedMsg is a fully reassembled message (game buffer not yet transcoded) held for a peer link that has
// not finished its GT2 handshake yet.
type queuedMsg struct {
	reliable bool
	kind     uint16
	src      xplay.Region
	data     []byte
}

// maxPending caps the unacked reliable queue per link, so a peer that never acks cannot grow memory
// without bound. FFC is turn-based and low-rate, so this is far above any real backlog.
const maxPending = 256

func newLink(r *Relay, addr netAddr, key string) *link {
	return &link{r: r, addr: addr, addrKey: key, sendSeq: 0, lastSeen: time.Now(), created: time.Now()} // batch 78: GT2 starts at seq 0
}

// ackField is the ack GT2 piggybacks and sends: the NEXT seq expected (batch 78, gt2Message.c; it was "last
// received", which left the console resending its newest message forever).
func (l *link) ackField() uint16 {
	if l.recvInit {
		return l.recvExpected
	}
	return 0
}

// enqueueReliable assigns a sequence number, frames the message, keeps it for retransmit, and queues it
// for immediate send.
func (l *link) enqueueReliable(out *[]outPacket, t byte, payload []byte) {
	seq := l.sendSeq
	l.sendSeq++
	data := gt2.BuildReliable(l.prefixLen, t, seq, l.ackField(), payload)
	if len(l.pending) >= maxPending {
		// The console has stopped acking. Dropping a message would leave a permanent gap it can never get past,
		// so the match ends instead (batch 145: the other console is told too) and the oldest is dropped meanwhile.
		l.pending = l.pending[1:]
		if !l.dead {
			l.closedWhy(out, "stopped_acking")
			logging.Warn("RELAY", "a console stopped acking; dropping its link")
		}
	}
	now := time.Now()
	l.pending = append(l.pending, &outMsg{seq: seq, data: data, lastSent: now, firstSent: now, typ: t})
	*out = append(*out, outPacket{data: data, addr: l.addr})
}

func (l *link) sendUnreliable(out *[]outPacket, t byte, payload []byte) {
	*out = append(*out, outPacket{data: gt2.BuildUnreliableControl(l.prefixLen, t, payload), addr: l.addr})
}

// ack removes every pending message up to and including ackSeq (wrap-aware).
// The newest message it acks, if it was sent only once, gives one round-trip sample for this leg.
func (l *link) ack(ackSeq uint16) {
	kept := l.pending[:0]
	var newest *outMsg
	for _, m := range l.pending {
		if gt2.SNDiff(m.seq, ackSeq) >= 0 {
			kept = append(kept, m) // ack is the next seq the console expects: this one and later are still unacked
		} else if newest == nil || m.firstSent.After(newest.firstSent) {
			newest = m
		}
	}
	l.pending = kept
	if rc := l.rec(); rc != nil && newest != nil && !newest.resent {
		now := time.Now()
		rc.rtt(l.idx, float64(now.Sub(newest.firstSent).Microseconds())/1000, now)
	}
}

// rec is this link's match recorder, or nil (unbound link, or tests without one).
func (l *link) rec() *recorder {
	if l.pr == nil || l.idx < 0 || l.idx > 1 {
		return nil
	}
	return l.pr.rec
}

// detectPrefix sets the per-connection prefix length from the first datagram (GT2_WIRE_SPEC.md §2:
// 0 in the default configuration, 2 in ESN mode). Returns false if no GT2 magic is found.
func (l *link) detectPrefix(dgram []byte) bool {
	if len(dgram) >= 2 && dgram[0] == 0xfe && dgram[1] == 0xfe {
		l.prefixLen, l.prefixKnown = 0, true
		return true
	}
	return false // batch 78: the 2-byte prefix is Xbox VDP only (gt2Message.c); never guess it from a stray datagram
}

// handle processes one datagram from this console. The relay mutex is held; network sends are collected
// into out and flushed by the caller after unlocking.
func (l *link) handle(dgram []byte, out *[]outPacket) {
	if l.dead {
		return // batch 96: over; it is dropped at the next tick
	}
	l.lastSeen = time.Now()
	l.rec().heard(l.idx, l.lastSeen)
	if !l.prefixKnown && !l.detectPrefix(dgram) {
		l.r.noteUnknown(dgram) // batch 78: logged (rate-limited) so a missed protocol step shows up
		return                 // not a GT2 control datagram and no handshake yet: ignore
	}

	// Batch 78: unreliable app data that itself begins fe fe arrives escaped as fe fe fe fe ... (GT2_WIRE_SPEC
	// §5, gti2SendAppUnreliable). Unescape it; sendRawUnreliable escapes it again for the peer.
	if p := l.prefixLen; len(dgram) >= p+4 && dgram[p] == 0xfe && dgram[p+1] == 0xfe && dgram[p+2] == 0xfe && dgram[p+3] == 0xfe {
		l.recvUnreliable(dgram[p+2:], out)
		return
	}
	frame, ok := gt2.ParseControl(dgram, l.prefixLen)
	if !ok {
		// Raw unreliable app data (§5: no DWC header): transcode and forward.
		l.recvUnreliable(dgram, out)
		return
	}

	if !frame.Reliable {
		switch frame.Type {
		case gt2.TypeAck:
			if len(frame.Payload) >= 2 {
				l.ack(gt2.Order.Uint16(frame.Payload))
			}
		case gt2.TypeNack:
			l.rec().nackIn(l.idx, time.Now())
			// Batch 78: the console is missing [min, max] (max optional): resend those now.
			if len(frame.Payload) >= 2 {
				lo := gt2.Order.Uint16(frame.Payload)
				hi := lo
				if len(frame.Payload) >= 4 {
					hi = gt2.Order.Uint16(frame.Payload[2:])
				}
				l.resendRange(out, lo, hi)
			}
		case gt2.TypePing:
			l.sendUnreliable(out, gt2.TypePong, frame.Payload) // batch 78: a Pong echoes the Ping's payload
		case gt2.TypeClosed:
			l.closedWhy(out, "closed") // batch 78: the console has closed this connection
		case gt2.TypePong:
			l.pong(frame.Payload) // batch 81: the answer to the relay's own Ping
		}
		return
	}

	// Reliable message: piggybacked ack first, then ordered delivery.
	l.ack(frame.Ack)
	if !l.recvInit {
		l.recvExpected, l.recvInit = frame.Seq, true
	}
	// Always ack the highest in-order seq so the sender can advance.
	switch {
	case frame.Seq == l.recvExpected:
		l.recvExpected++
		l.deliver(frame, out)
		// Batch 80: messages that arrived early are delivered now, in order, as GT2 itself does.
		for {
			f, ok := l.ooo[l.recvExpected]
			if !ok || l.dead {
				break
			}
			l.curHold = time.Since(l.oooAt[l.recvExpected])
			delete(l.ooo, l.recvExpected)
			delete(l.oooAt, l.recvExpected)
			l.recvExpected++
			l.deliver(f, out)
			l.curHold = 0
		}
		l.sendUnreliable(out, gt2.TypeAck, ackBytes(l.recvExpected))
	case gt2.SNDiff(frame.Seq, l.recvExpected) < 0:
		// Already delivered; re-ack so a stuck sender moves on.
		l.sendUnreliable(out, gt2.TypeAck, ackBytes(l.recvExpected))
		if rc := l.rec(); rc != nil {
			rc.legs[l.idx].dupIn++
		}
	default:
		// Batch 80: a message ahead of a gap (one before it was lost) is held, not dropped, and the missing range is
		// asked for at once with a Nack, so one loss no longer stalls everything behind it until the console's 1 s
		// resend (first live matches: one leg had 71,633 such arrivals in 54 min).
		now := time.Now()
		if d := gt2.SNDiff(frame.Seq, l.recvExpected); (l.accepted || l.outbound) && d > 0 && d <= maxOutOfOrder { // batch 95: nothing is held for a console still connecting
			if _, held := l.ooo[frame.Seq]; !held && len(l.ooo) < maxOutOfOrder {
				if l.ooo == nil {
					l.ooo, l.oooAt = map[uint16]gt2.Frame{}, map[uint16]time.Time{}
				}
				f := frame
				f.Payload = append([]byte(nil), frame.Payload...) // the datagram buffer is not ours to keep
				l.ooo[frame.Seq], l.oooAt[frame.Seq] = f, now
				if rc := l.rec(); rc != nil {
					rc.legs[l.idx].futureIn++ // batch 81: each held message once, not every resend of it
				}
			}
		}
		if l.nackFor != l.recvExpected || now.Sub(l.lastNack) >= nackEvery {
			if rc := l.rec(); rc != nil {
				if l.nackFor != l.recvExpected || l.lastNack.IsZero() {
					rc.legs[l.idx].gaps++
				}
				rc.nackOut(l.idx, now)
			}
			l.nackFor, l.lastNack = l.recvExpected, now
			l.sendUnreliable(out, gt2.TypeNack, nackBytes(l.recvExpected, frame.Seq-1))
		}
	}
}

// deliver acts on an in-order reliable message.
func (l *link) deliver(frame gt2.Frame, out *[]outPacket) {
	switch frame.Type {
	case gt2.TypeClientChallenge:
		if len(frame.Payload) < gt2.ChallengeLen {
			return
		}
		cc := frame.Payload[:gt2.ChallengeLen]
		l.firstChallenge = append([]byte(nil), cc...) // batch 81: a resend of this one is not a new connection
		resp := gt2.GetResponse(cc, l.r.rng)
		cs := gt2.GenChallenge(l.r.rng)
		l.serverChallenge = cs
		l.enqueueReliable(out, gt2.TypeServerChallenge, append(append([]byte{}, resp...), cs...))

	case gt2.TypeClientResponse:
		if l.serverChallenge == nil || len(frame.Payload) < gt2.ChallengeLen || l.accepted || l.dead {
			return // batch 96: one answer per connection
		}
		if !gt2.CheckResponse(l.serverChallenge, frame.Payload[:gt2.ChallengeLen]) {
			return // bad response: do not accept
		}
		if pid, ok := parsePID(frame.Payload[gt2.ChallengeLen:]); ok {
			l.bindToPair(pid)
		}
		if !l.bound {
			l.warn("a console connected with no registered match for its profile; nothing will be forwarded")
		}
		l.enqueueReliable(out, gt2.TypeAccept, nil)
		l.accepted = true
		if l.pr != nil && l.pr.firstAccept.IsZero() {
			l.pr.firstAccept = time.Now()
		}
		if l.pr != nil && l.pr.bot != nil {
			l.pr.bot.accepted() // batch 83
		}
		l.flushQueued(out)

	case gt2.TypeServerChallenge:
		// Batch 78 dial fallback: the console (as host) answered the relay's challenge and sent its own.
		if !l.outbound || l.accepted || len(frame.Payload) < 2*gt2.ChallengeLen {
			return
		}
		if !gt2.CheckResponse(l.clientChallenge, frame.Payload[:gt2.ChallengeLen]) {
			logging.Warn("RELAY", "a console answered the relay's challenge wrongly; not connecting")
			l.dead = true
			return
		}
		resp := gt2.GetResponse(frame.Payload[gt2.ChallengeLen:2*gt2.ChallengeLen], l.r.rng)
		l.enqueueReliable(out, gt2.TypeClientResponse, append(resp, l.connectString()...))

	case gt2.TypeAccept:
		if l.outbound && !l.accepted {
			l.accepted = true
			logging.Notice("RELAY", "connected out to a console that was waiting for its opponent")
			l.flushQueued(out)
		}

	case gt2.TypeAppReliable:
		if l.accepted {
			l.dwcReceive(frame.Payload, out)
		}

	case gt2.TypeReject:
		if l.outbound && !l.accepted {
			l.closedWhy(out, "rejected") // batch 96: the waiting console refused the connection
		}

	case gt2.TypeClose:
		// Batch 78: the console is closing. Confirm with Closed, as a direct peer would, then end the match.
		l.sendUnreliable(out, gt2.TypeClosed, nil)
		l.closed(out)
	}
}

// connectString is what the relay sends a console it connects out to: the OTHER console's profile id as text
// (DWCi_MakeGT2ConnectString; the host's accept callback checks it against its expected opponent).
func (l *link) connectString() []byte {
	if l.pr == nil {
		return []byte{0}
	}
	other := l.pr.pidA
	if l.idx == 0 {
		other = l.pr.pidB
	}
	return append([]byte(strconv.FormatUint(uint64(other), 10)), 0)
}

// closed ends this link after its console closed the connection (or went silent), and tells the other console
// the connection is gone so it takes DWC's normal "opponent left" path instead of hanging (GT2 has no receive
// timeout once connected). The link is retired at the next tick, so a new connection from the same socket
// starts fresh. Called under the lock.
func (l *link) closed(out *[]outPacket) {
	l.closedWhy(out, "close")
}

// closedWhy is closed with the reason recorded as the match's end (batch 81): close, closed, idle.
func (l *link) closedWhy(out *[]outPacket, why string) {
	if l.dead {
		return
	}
	l.endReason(why)
	if p := l.pr; p != nil && p.bot == nil && p.rec != nil && p.rec.legs[0].msgsIn > 0 && p.rec.legs[1].msgsIn > 0 {
		p.over = true // batch 162: it was up
	}
	l.dead = true
	if pe := l.peer(); pe != nil && pe != l && !pe.dead {
		if pe.accepted {
			pe.sendUnreliable(out, gt2.TypeClosed, nil)
		}
		pe.dead = true // batch 96: also one still connecting, or a quick retry would find it in its way
	}
}

const (
	nackAgain = 100 * time.Millisecond
	nackMax   = 64
)

// resendRange resends the pending messages with seq in [lo, hi] (a Nack).
// Batch 137: the first request for a message is always answered; the same one again only after nackAgain, and at most
// nackMax messages go out per nackAgain. Whatever is left out is covered by the resend timer.
func (l *link) resendRange(out *[]outPacket, lo, hi uint16) {
	now := time.Now()
	if now.Sub(l.nackFrom) >= nackAgain {
		l.nackFrom, l.nackCount = now, 0
	}
	for _, m := range l.pending {
		if l.nackCount >= nackMax {
			return
		}
		if gt2.SNDiff(m.seq, lo) >= 0 && gt2.SNDiff(hi, m.seq) >= 0 && now.Sub(m.nackSent) >= nackAgain {
			l.nackCount++
			m.nackSent, m.lastSent, m.resent, m.again, l.lossAt = now, now, true, time.Time{}, now
			l.rec().resent(l.idx, m.lastSent) // batch 81: Nack-triggered resends count too
			l.refreshAck(m)
			*out = append(*out, outPacket{data: m.data, addr: l.addr})
		}
	}
}

// bindToPair attaches this link to its match by the profile id from the console's connect string, and
// takes this link's region from the registration.
// warn logs a handshake warning, a few per address and minute.
func (l *link) warn(text string) {
	if ffclimit.Allow(ffclimit.RelayWarnLog, ffclimit.IPOf(l.addr.String())) {
		logging.Warn("RELAY", text)
	}
}

func (l *link) bindToPair(pid uint32) {
	p := l.r.pairs[pid]
	if p == nil {
		p = l.r.botPairFor(l.addr) // batch 83: a bot match's host (whatever id its connect string names)
		if p == nil {
			return // no cross-region match registered for this profile: left unbound, nothing forwards
		}
	}
	if p.bot != nil {
		pid = p.pidA // batch 83: the host is the only console of a bot match, always slot 0
	}
	if l.pr != nil && l.pr != p {
		return // batch 167: this connection already belongs to another match
	}
	// Batch 82: the profile id in a connect string is public, so it is only accepted from where that player
	// really is: the IP natneg saw for the profile, or a game socket that sent this session's natneg pings.
	if !l.r.mayClaim(p, pid, l.addr) {
		l.warn("a console claimed a profile in a relayed match from another address; refused")
		return
	}
	idx := 0
	if pid == p.pidB {
		idx = 1
	}
	// Batch 162: a match that was up and has ended takes no new connection; another one is registered anew.
	if p.over {
		logging.Info("RELAY", "a connection for a match that has already ended; refused")
		return
	}
	// Batch 82: a live connection is never taken over by another socket. A real reconnect (the old socket
	// went silent) may replace it after liveTakeover.
	if old := p.links[idx]; old != nil && old != l && old.accepted && !old.dead && time.Since(old.lastSeen) < liveTakeover {
		l.warn("a second connection tried to take over a live relayed connection; refused")
		return
	}
	l.pid = pid
	l.pr = p
	if pid == p.pidB {
		l.idx, l.region = 1, p.regB
	} else {
		l.idx, l.region = 0, p.regA
	}
	l.bound = true
	if old := p.links[l.idx]; old != nil && old != l {
		old.pr, old.bound = nil, false // batch 78: replaced (reconnect from a new address); it must not touch this slot again
	}
	p.links[l.idx] = l
	p.rec.linkUp(l.idx, time.Now())
	if p.bot != nil {
		p.bot.linkUp(l)
	}
}

// peer returns the other link of this match, or nil if it is not up yet.
func (l *link) peer() *link {
	if l.pr == nil {
		return nil
	}
	return l.pr.links[1-l.idx]
}

// dwcHeaderOK reports whether a DWC header is one the DS sends (batch 93): kind 1 is a game message of 1 to
// maxDWCMessage bytes, and DWC's own kinds have fixed sizes (batch 94): the host sends 2 and 4, the guest 3.
func dwcHeaderOK(kind uint16, total int64) bool {
	switch kind {
	case 1:
		return total > 0 && total <= int64(maxDWCMessage)
	case 2:
		return total == 4 || total == 28
	case 3:
		return total == 4
	case 4:
		return total == 8
	}
	return false
}

// dwcBodyOK checks the first word of a complete DWC message: kind 4 has 0 in a two-player match (batch 94), kind 2 has
// 1 in its 4-byte form and 0 in its 28-byte form (batch 96).
func dwcBodyOK(kind uint16, body []byte) bool {
	if kind != 2 && kind != 4 {
		return true
	}
	if len(body) < 4 {
		return false
	}
	want := uint32(0)
	if kind == 2 && len(body) == 4 {
		want = 1
	}
	return binary.LittleEndian.Uint32(body) == want
}

// refuseTransport ends the match for both consoles (batch 93), like a malformed game message.
func (l *link) refuseTransport(out *[]outPacket, kind uint16, total int64) {
	logging.Warn("RELAY", "malformed DWC message from a console; ending the match: kind", kind, "length", total)
	if l.pr != nil && l.idx >= 0 && l.idx <= 1 {
		l.pr.checkHit(l.idx, ruleTransport, uint32(kind))
	}
	l.sendUnreliable(out, gt2.TypeClosed, nil)
	l.closedWhy(out, "invalid_message")
}

// dwcReceive feeds one GT2 reliable app payload into the DWC reassembler. The stream alternates an 8-byte
// header (kind + total length) and `total` bytes of data across following GT2 messages; a complete message
// is forwarded to the peer. (GT2 delivers reliable messages in order, so the alternation is reliable.)
func (l *link) dwcReceive(p []byte, out *[]outPacket) {
	if l.dead {
		return // the match is over
	}
	d := &l.dwc
	if !d.have {
		if len(p) < 8 || p[6] != 'D' || p[7] != 'T' {
			return // a DT header is expected here; ignore anything else (never happens in a healthy stream)
		}
		total := int64(binary.LittleEndian.Uint32(p[0:4]))
		d.kind = binary.LittleEndian.Uint16(p[4:6])
		if !dwcHeaderOK(d.kind, total) {
			l.refuseTransport(out, d.kind, total)
			return
		}
		d.total, d.buf, d.have = int(total), d.buf[:0], true
		return
	}
	if n := d.total - len(d.buf); len(p) > n {
		p = p[:n] // chunks align to the total, but never overrun
	}
	d.buf = append(d.buf, p...)
	if len(d.buf) >= d.total {
		msg := append([]byte(nil), d.buf...)
		kind := d.kind
		d.have, d.buf = false, d.buf[:0]
		if !dwcBodyOK(kind, msg) {
			l.refuseTransport(out, kind, int64(len(msg)))
			return
		}
		if l.pr != nil && l.idx >= 0 && l.idx <= 1 {
			l.pr.checkDWCRole(l.idx, kind)
		}
		l.forwardMessage(true, kind, msg, out)
	}
}

// recvUnreliable forwards a raw unreliable app datagram (no DWC header), transcoded, to the peer.
func (l *link) recvUnreliable(p []byte, out *[]outPacket) {
	if !l.accepted {
		return
	}
	l.forwardMessage(false, 1, append([]byte(nil), p...), out)
}

// forwardMessage hands a complete message to the peer link, or holds it if the peer is not up yet. kind 1 is
// game data (transcoded); DWC kinds 2-4 are the console's own matchmaking traffic (passed through). For an
// unreliable message kind is 1; only DWC's match commands are passed on (batch 92).
func (l *link) forwardMessage(reliable bool, kind uint16, msg []byte, out *[]outPacket) {
	m := queuedMsg{reliable: reliable, kind: kind, src: l.region, data: msg}
	now := time.Now()
	l.rec().messageHeld(l.idx, reliable, kind, recordable(reliable, msg), now, l.curHold)
	if kind == 1 && l.pr != nil && l.idx >= 0 && l.idx <= 1 {
		if l.pr.checkGameMessage(l.idx, l.region, reliable, msg) && !l.dead { // batch 92, 121
			l.sendUnreliable(out, gt2.TypeClosed, nil)
			l.closedWhy(out, "invalid_message")
			return
		}
	}
	if !reliable && (!isMatchCommand(msg) || msg[8] != matchCommandPoll || len(msg) != pollSize) {
		return // batch 92, 167: not from the game. A lost unreliable packet is normal, so the match goes on
	}
	if l.pr != nil && l.pr.bot != nil && l.idx == 0 {
		l.pr.bot.receive(reliable, kind, msg, out) // batch 83: the bot is the other side
		return
	}
	pe := l.peer()
	if pe == nil {
		if l.pr != nil && len(l.pr.pendingFor[1-l.idx]) < maxQueued {
			l.pr.pendingFor[1-l.idx] = append(l.pr.pendingFor[1-l.idx], m)
		}
		return
	}
	if !pe.accepted {
		if len(pe.queued) < maxQueued {
			pe.queued = append(pe.queued, m)
		}
		return
	}
	pe.sendMessage(out, m)
	if rc := l.rec(); rc != nil && !l.r.arrival.IsZero() {
		addSample(&rc.procUs, float64(time.Since(l.r.arrival).Nanoseconds())/1000)
	}
}

// sendMessage delivers one message to this link's console, transcoding game data from the source region to
// this link's region, and framing it the way the console expects (DWC reliable, or raw unreliable).
func (l *link) sendMessage(out *[]outPacket, m queuedMsg) {
	data := m.data
	if m.kind == 1 { // game data; DWC kinds 2-4 pass through untouched
		var bad bool
		data, bad = transcodeAppPayload(m.data, m.reliable, m.src, l.region)
		if bad || len(data) > maxDWCMessage { // the length after converting it for this region, too
			// Batch 82: a malformed known message (wrong size, out-of-range index) is never passed on. Dropping it
			// alone would leave the two consoles out of step, so the match is ended cleanly for both.
			logging.Warn("RELAY", "malformed game message from a console; ending the match")
			from := l
			if pe := l.peer(); pe != nil && !pe.dead {
				from = pe // batch 145: the record names the console that sent it, not this one
			}
			if from.pr != nil && from.idx >= 0 && from.idx <= 1 && from != l {
				from.pr.checkHit(from.idx, ruleTransport, uint32(m.kind))
			}
			if !from.dead {
				from.sendUnreliable(out, gt2.TypeClosed, nil)
			}
			from.closedWhy(out, "invalid_message") // tells the other console
			return
		}
	}
	if m.reliable {
		l.sendDWC(out, m.kind, data)
	} else {
		l.sendRawUnreliable(out, data)
	}
}

// sendDWC frames a reliable message the DWC way: an 8-byte header with the NEW total length, then the data in
// chunks of at most dwcChunk, each its own GT2 reliable message.
func (l *link) sendDWC(out *[]outPacket, kind uint16, data []byte) {
	hdr := make([]byte, 8)
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(len(data)))
	binary.LittleEndian.PutUint16(hdr[4:6], kind)
	hdr[6], hdr[7] = 'D', 'T'
	defer l.sendAgain(len(l.pending), kind, data)
	l.enqueueReliable(out, gt2.TypeAppReliable, hdr)
	for i := 0; i < len(data); i += dwcChunk {
		end := i + dwcChunk
		if end > len(data) {
			end = len(data)
		}
		l.enqueueReliable(out, gt2.TypeAppReliable, append([]byte(nil), data[i:end]...))
	}
}

// Batch 188: a lost game message stops the battle for the player until it is noticed and sent again, up to a second or two on a weak
// connection. A copy sent twiceAfter the first one makes up for most single losses at once. The console drops a message it already
// has, as it does with every resend.
const (
	twiceAfter  = 60 * time.Millisecond // a disturbance often takes neighbouring packets, so not right behind the first one
	twiceWindow = 2 * time.Minute       // "weak": this long after the last loss
)

// sendAgain has the messages queued since from, the parts of one DWC message, sent once more if relay_send_twice says so.
func (l *link) sendAgain(from int, kind uint16, data []byte) {
	if kind == 1 && len(data) == 4 && data[0] == frameKindApp && data[1] == 1 {
		return // the game's keepalive: the next one comes anyway
	}
	now := time.Now()
	switch ffcmatch.GetConfig().RelaySendTwice {
	case "all":
	case "weak":
		if l.lossAt.IsZero() || now.Sub(l.lossAt) > twiceWindow {
			return
		}
	default:
		return
	}
	if l.dead || now.Sub(l.lastSeen) > silentAfter || from > len(l.pending) {
		return // nobody is listening
	}
	for _, m := range l.pending[from:] {
		m.again = now.Add(twiceAfter)
	}
}

// sendRawUnreliable sends a raw unreliable datagram (§5: no GT2 header; a leading fe fe is escaped).
func (l *link) sendRawUnreliable(out *[]outPacket, data []byte) {
	if len(data) >= 2 && data[0] == 0xfe && data[1] == 0xfe {
		data = append([]byte{0xfe, 0xfe}, data...)
	}
	*out = append(*out, outPacket{data: append([]byte(nil), data...), addr: l.addr})
}

// flushQueued sends everything held for this link's console once it finishes its handshake.
func (l *link) flushQueued(out *[]outPacket) {
	if l.pr != nil {
		l.queued = append(l.pr.pendingFor[l.idx], l.queued...)
		l.pr.pendingFor[l.idx] = nil
	}
	q := l.queued
	l.queued = nil
	for _, m := range q {
		if l.dead {
			return // batch 92: an earlier one was refused and ended the match
		}
		l.sendMessage(out, m)
	}
}

// retransmit resends unacked reliable messages older than the timeout.
func (l *link) retransmit(out *[]outPacket, now time.Time, timeout time.Duration) {
	for _, m := range l.pending {
		if !m.again.IsZero() && !now.Before(m.again) {
			m.again, m.resent = time.Time{}, true
			l.rec().sentTwice(l.idx)
			l.refreshAck(m)
			*out = append(*out, outPacket{data: m.data, addr: l.addr})
			continue
		}
		wait := timeout
		if m.typ != gt2.TypeAppReliable && m.typ != gt2.TypeClose {
			wait = handshakeResend // batch 81: the DS answers handshake messages at once
		}
		if now.Sub(m.lastSent) >= wait {
			m.lastSent, m.again = now, time.Time{}
			m.resent = true
			if m.typ == gt2.TypeAppReliable {
				l.lossAt = now
			}
			l.rec().resent(l.idx, now)
			l.refreshAck(m)
			*out = append(*out, outPacket{data: m.data, addr: l.addr})
		}
	}
}

// handshakeResend is the resend wait for GT2 handshake messages (batch 81). App data keeps the relay's 1 s timer.
var handshakeResend = 300 * time.Millisecond

// refreshAck rewrites a pending message's piggybacked ack to the current one before it is resent, as
// gti2ResendMessage does, so a resend never carries a stale ack (batch 81).
func (l *link) refreshAck(m *outMsg) {
	p := l.prefixLen
	if len(m.data) >= p+7 {
		gt2.Order.PutUint16(m.data[p+5:], l.ackField())
	}
}

// frameKindApp marks a MMultiplayerMessageHub app message. The retired JP patch's receive loop
// (xplay_core.c xp_recv) read each message as [u8 kind=1][u8 type][u16 len incl. the 4-byte header][u32 id]
// [...]. CAPTURE-CONFIRM: the patch hooked the game's receive callback; a melonDS capture confirms whether
// the GameSpy library prepends anything before this header at the point the relay sees it (and the u16's
// endianness). Until then this is the best-known framing (the one that worked live).
const frameKindApp = 1

// appFrame is one app message of a payload: [u8 1][u8 type][u16 len incl. the 4-byte header][body].
type appFrame struct {
	typ  byte   // 0 = game message, 1 = the game's keepalive (no body)
	body []byte // from the id on
}

// matchCommandMagic starts DWC's own unreliable match commands, which the DS handles below the game: [8 bytes magic]
// [u8 command][u8 data length]..., matchCommandMin bytes and then the data, at most matchCommandData.
// 0x83, the host's connection polling, is the one seen in battles.
var matchCommandMagic = []byte{0xbb, 0x49, 0xcc, 0x4d, 0x5a, 0, 0, 0}

const (
	matchCommandMin  = 20
	matchCommandData = 128
	matchCommandPoll = 0x83
	pollSize         = 32 // in both regions
)

// recordable is msg as the match record keeps it: without the sender's own port and address, which a match command names
// (bytes 10 to 15).
func recordable(reliable bool, msg []byte) []byte {
	if reliable || len(msg) < 16 || !bytes.HasPrefix(msg, matchCommandMagic) {
		return msg
	}
	msg = bytes.Clone(msg)
	clear(msg[10:16])
	return msg
}

func isMatchCommand(p []byte) bool {
	return len(p) >= matchCommandMin && bytes.HasPrefix(p, matchCommandMagic) &&
		p[9] <= matchCommandData && len(p) == matchCommandMin+int(p[9])
}

// splitFrames parses a payload of kind 1 strictly (batch 92). Reliable: one or more frames, each of kind 1 and type 0
// or 1 (the keepalive, which has no body) with a length that fits, up to exactly the end of the payload; a game message always has an id. Unreliable:
// only a match command (verbatim: not app traffic). That is all a stock console sends (41,651 payloads in the first
// relay records). ok=false: refuse the whole payload.
func splitFrames(payload []byte, reliable bool) (frames []appFrame, verbatim, ok bool) {
	if !reliable {
		ok = isMatchCommand(payload)
		return nil, ok, ok
	}
	if len(payload) == 0 {
		return nil, false, false
	}
	for i := 0; i < len(payload); {
		if len(payload)-i < 4 || payload[i] != frameKindApp || payload[i+1] > 1 {
			return nil, false, false
		}
		flen := int(binary.LittleEndian.Uint16(payload[i+2:]))
		if flen < 4 || i+flen > len(payload) || payload[i+1] == 0 && flen < 8 || payload[i+1] == 1 && flen != 4 {
			return nil, false, false
		}
		frames = append(frames, appFrame{payload[i+1], payload[i+4 : i+flen]})
		i += flen
	}
	return frames, false, true
}

// transcodeAppPayload converts each app message of a payload for the peer's region via xplay.TranscodeMessage: a
// message whose layout differs US<->JP is re-laid, a same-layout message is forwarded unchanged. It runs for every
// match, same-region too (batch 82). bad=true: the payload is malformed or a message was refused; nothing of it may
// be forwarded.
func transcodeAppPayload(payload []byte, reliable bool, from, to xplay.Region) (out []byte, bad bool) {
	frames, verbatim, ok := splitFrames(payload, reliable)
	if !ok {
		return nil, true
	}
	if verbatim {
		return payload, false
	}
	out = make([]byte, 0, len(payload))
	for _, f := range frames {
		if len(f.body) >= 4 {
			noteGameID(binary.LittleEndian.Uint32(f.body))
		}
		nb, ok := xplay.TranscodeMessage(f.body, from, to)
		if !ok {
			return nil, true
		}
		nlen := len(nb) + 4 // the length field includes the header
		out = append(out, frameKindApp, f.typ, byte(nlen), byte(nlen>>8))
		out = append(out, nb...)
	}
	return out, false
}

// Batch 82 logs the first sighting of a message type outside the known list; since batch 92 that list is
// liveGameIDs (msgcheck.go), what stock consoles really send.
var (
	unknownIDMu   sync.Mutex
	unknownIDSeen = map[uint32]bool{}
)

func noteGameID(id uint32) {
	if liveGameIDs[id] {
		return
	}
	unknownIDMu.Lock()
	first := !unknownIDSeen[id] && len(unknownIDSeen) < 256
	if first {
		unknownIDSeen[id] = true
	}
	unknownIDMu.Unlock()
	if first {
		logging.Notice("RELAY", "game message id not in the known list:", fmt.Sprintf("%#x", id))
	}
}

// ackBytes is an Ack payload: the next seq expected, in GT2 byte order.
func ackBytes(v uint16) []byte { return gt2.Order.(binary.AppendByteOrder).AppendUint16(nil, v) }

// parsePID reads the decimal profile id a console puts in its connect string (NUL-terminated text).
func parsePID(b []byte) (uint32, bool) {
	if end := bytes.IndexByte(b, 0); end >= 0 {
		b = b[:end]
	}
	n, err := strconv.ParseUint(string(bytes.TrimSpace(b)), 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(n), true
}
