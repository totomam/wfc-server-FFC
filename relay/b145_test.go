package relay

import (
	"net"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

func onlyBot(r *Relay) *botSession {
	for p := range r.active {
		if p.bot != nil {
			return p.bot
		}
	}
	return nil
}

func onlyPair(r *Relay) *pair {
	for p := range r.active {
		return p
	}
	return nil
}

// A message with a wrong size ends the match, and the record names the console that sent it.
func TestRecordNamesTheSender(t *testing.T) {
	for sender := 0; sender < 2; sender++ {
		r := liveRelay(t)
		r.ExpectPair(100, xplay.US, 200, xplay.JP)
		cs := []*simConsole{dialConsole(t, r.LocalAddr(), 100, 1), dialConsole(t, r.LocalAddr(), 200, 2)}
		cs[0].handshake()
		cs[1].handshake()
		r.mu.Lock()
		p := onlyPair(r)
		rec := p.rec
		r.mu.Unlock()
		cs[sender].sendApp(gm(0x100b4, 1, 2, 3))
		cs[1-sender].waitFor(t, "Closed (match ended)", isType(gt2.TypeClosed))
		r.mu.Lock()
		s := rec.summary(p.created)
		r.mu.Unlock()
		if s.EndReason != "invalid_message" || s.EndLeg != sender || len(s.CheckHits) == 0 {
			t.Errorf("console %d sent it: %s by leg %d, hits %v", sender, s.EndReason, s.EndLeg, s.CheckHits)
		}
		_ = cs[0].conn.Close()
		_ = cs[1].conn.Close()
	}
}

// When a console stops acking, the other one is told that the match is over.
func TestStoppedAckingTellsTheOther(t *testing.T) {
	r := liveRelay(t)
	r.ExpectPair(100, xplay.US, 200, xplay.US)
	a, b := dialConsole(t, r.LocalAddr(), 100, 1), dialConsole(t, r.LocalAddr(), 200, 2)
	defer a.conn.Close()
	defer b.conn.Close()
	a.handshake()
	b.handshake()
	r.mu.Lock()
	p := onlyPair(r)
	rec, silent := p.rec, p.links[1]
	var out []outPacket
	for i := 0; i <= maxPending; i++ {
		silent.enqueueReliable(&out, gt2.TypeAppReliable, []byte{1})
	}
	other := p.links[0]
	told := 0
	for _, o := range out {
		if o.addr.String() == other.addr.String() {
			told++
		}
	}
	s := rec.summary(p.created)
	r.mu.Unlock()
	if !silent.dead || !other.dead || told != 1 || s.EndReason != "stopped_acking" || s.EndLeg != 1 {
		t.Errorf("dead %v and %v, %d packets to the other, %s by leg %d", silent.dead, other.dead, told, s.EndReason, s.EndLeg)
	}
}

// The relay's own call to a console ends after the handshake limit too.
func TestUnansweredCallEnds(t *testing.T) {
	r := NewRelay("")
	a := &net.UDPAddr{IP: net.IPv4(198, 51, 100, 9), Port: 9}
	l := newLink(r, a, a.String())
	l.prefixKnown, l.outbound = true, true
	r.links[a.String()] = l
	var out []outPacket
	l.enqueueReliable(&out, gt2.TypeClientChallenge, make([]byte, 32))
	sent := 0
	for now, end := time.Now(), time.Now().Add(80*time.Second); now.Before(end); now = now.Add(100 * time.Millisecond) {
		sent += len(r.tick(now))
	}
	if len(r.links) != 0 || sent > int(handshakeLimit/handshakeResend)+2 {
		t.Errorf("%d links left, %d resends", len(r.links), sent)
	}
}

// At the session limit the bot gives up and leaves the player the time to see the result.
func TestBotSessionLimitKeepsItsClose(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 3)
	r, _, ds := startBotMatch(t, 600000201)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	ds.hostCommand("attack")
	r.mu.Lock()
	defer r.mu.Unlock()
	b := onlyBot(r)
	now := time.Now()
	b.started = now.Add(-botMaxSession - time.Second)
	var out []outPacket
	for i := 0; i < 5; i++ {
		b.tick(&out, now.Add(time.Duration(i)*20*time.Millisecond))
	}
	if !b.gaveUp || b.phase != bpPost || len(b.queue) != 1 || b.queue[0].at.Before(now.Add(botGiveUpClose-time.Second)) {
		t.Errorf("gave up %v, phase %d, queue %+v", b.gaveUp, b.phase, b.queue)
	}
}

// A player who does nothing in their own turn frees the bot after a while; keepalives don't count, moves do.
func TestIdleHostFreesTheBot(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 3)
	r, _, ds := startBotMatch(t, 600000202)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	ds.hostCommand("attack")
	ds.sendApp(dsf("turnReady"))
	ds.expect(idTurnReady)
	waitFor(t, func() bool { // the host's turn, with no answer of the AI on its way: the clock jumps below
		r.mu.Lock()
		defer r.mu.Unlock()
		b := onlyBot(r)
		asked, _ := b.ai.pending()
		return !asked && b.actorKnown && !b.botActs && !b.lastGame.IsZero()
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	b := onlyBot(r)
	base := b.lastGame
	if b.botActs || !b.actorKnown || base.IsZero() {
		t.Fatalf("not the host's turn: %v %v %v", b.actorKnown, b.botActs, base)
	}
	at := func(d time.Duration) int {
		now := base.Add(d)
		b.lastFromDS, b.nextKA = now, now.Add(time.Hour)
		var out []outPacket
		b.tick(&out, now)
		return int(b.phase)
	}
	if got := at(botHostIdle - time.Second); got != int(bpBattle) {
		t.Fatalf("ended early: phase %d, %s", got, b.why)
	}
	if got := at(botHostIdle + time.Second); got != int(bpClosing) {
		t.Errorf("still there: phase %d", got)
	}
}

// A match that ends before the host connected frees the AI process at once.
func TestEndedMatchFreesTheAI(t *testing.T) {
	botConfigForTest(t, 3)
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m, err := battlebot.Begin(600000210, testBot)
	if err != nil {
		t.Fatal(err)
	}
	m.Negotiate(0xbe00, net.IPv4(127, 0, 0, 1))
	if err := r.ExpectBot(0xbe00, 600000210, net.IPv4(127, 0, 0, 1), xplay.US, testBot, m); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return battlebot.SimsRunning() == 1 })
	m.End("NATNEG failed, result 0")
	waitFor(t, func() bool { return battlebot.SimsRunning() == 0 })
}
