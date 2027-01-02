package relay

import (
	"testing"
	"time"

	"wwfc/ffcmatch"
	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

// Batch 187: a match ends for the other player when one has left: login closed and silent since then. Nothing else ends it.
func TestB187PlayerLeft(t *testing.T) {
	type state struct {
		closed, heard time.Duration // how long ago the login closed (0 = open) and the console was last heard
	}
	const s = time.Second
	for name, c := range map[string]struct {
		legs [2]state
		off  bool
		want int // who left, -1 = the match goes on
	}{
		"a left":                          {[2]state{{4 * s, 4 * s}, {0, 0}}, false, 0},
		"b left":                          {[2]state{{0, 0}, {4 * s, 4 * s}}, false, 1},
		"silent first, login closed late": {[2]state{{0, 0}, {s, 9 * s}}, false, 1},
		"not long enough":                 {[2]state{{2 * s, 2 * s}, {0, 0}}, false, -1},
		"silent, login open":              {[2]state{{0, 15 * s}, {0, 0}}, false, -1},
		"login closed, plays on":          {[2]state{{60 * s, 0}, {0, 0}}, false, -1},
		"played on, then a hiccup":        {[2]state{{60 * s, 4 * s}, {0, 0}}, false, -1},
		"both left":                       {[2]state{{4 * s, 4 * s}, {4 * s, 4 * s}}, false, -1},
		"switched off":                    {[2]state{{4 * s, 4 * s}, {0, 0}}, true, -1},
	} {
		t.Run(name, func(t *testing.T) {
			ffcmatch.SetConfigForTest(ffcmatch.Config{RelayLeftOff: c.off})
			defer ffcmatch.SetConfigForTest(ffcmatch.Default)
			now := time.Now()
			r := NewRelay("")
			p := &pair{pidA: 100, pidB: 200, rec: &recorder{pids: [2]uint32{100, 200}, endLeg: -1}}
			for i := range p.links {
				p.links[i] = &link{r: r, pr: p, idx: i, accepted: true, lastSeen: now.Add(-c.legs[i].heard)}
				if c.legs[i].closed > 0 {
					p.loginClosed[i] = now.Add(-c.legs[i].closed)
				}
			}
			var out []outPacket
			r.endLeft(p, now, &out)
			if c.want < 0 {
				if len(out) != 0 || p.links[0].dead || p.links[1].dead || p.rec.endWhy != "" {
					t.Fatalf("the match ended: %q", p.rec.endWhy)
				}
				return
			}
			if len(out) != 1 || !isGT2Type(out[0].data, gt2.TypeClosed) || !p.links[0].dead || p.rec.endWhy != "left" || p.rec.endLeg != c.want {
				t.Fatalf("%d packets, reason %q, leg %d", len(out), p.rec.endWhy, p.rec.endLeg)
			}
		})
	}
}

// The record names who left although the two consoles were last heard only 3 s apart.
func TestB187WhoLeft(t *testing.T) {
	s := &Summary{EndReason: "left", EndLeg: 1}
	s.Legs[0].PID, s.Legs[1].PID, s.Legs[0].LastHeardMs, s.Legs[1].LastHeardMs = 7, 8, 13000, 10000
	if got := s.vanished(); got != 8 {
		t.Error(got)
	}
}

// End to end: the other console is told within a few seconds; without the closed login it still plays.
func TestB187OtherPlayerIsTold(t *testing.T) {
	var none *Relay
	none.LoginClosed(100) // no relay: nothing happens
	r := liveRelay(t)
	r.ExpectPairCookie(0x187, 100, xplay.US, 200, xplay.US)
	a, b := dialConsole(t, r.LocalAddr(), 100, 1), dialConsole(t, r.LocalAddr(), 200, 2)
	defer a.conn.Close()
	defer b.conn.Close()
	for _, c := range []*simConsole{a, b} {
		pingFirst(t, c, 0x187)
	}
	a.handshake()
	b.handshake()
	a.sendApp(gm(0x100b9, 1))
	b.recvApp()
	b.sendApp(gm(0x100b6, 0))
	a.recvApp()
	r.LoginClosed(300) // somebody else
	r.LoginClosed(100)
	start := time.Now()
	for time.Since(start) < 2*leftAfter { // b plays on: it keeps sending, a is silent
		b.sendUnreliableRaw([]byte{0xfe, 0xfe, 0x64, 0, 0, 0})
		time.Sleep(200 * time.Millisecond)
		r.mu.Lock()
		over := r.pairs[100] == nil || r.pairs[100].over
		r.mu.Unlock()
		if over {
			break
		}
	}
	if d := time.Since(start); d < leftAfter-200*time.Millisecond || d > leftAfter+time.Second {
		t.Errorf("ended after %v", d)
	}
	b.waitFor(t, "the end", func(d []byte) bool { return isGT2Type(d, gt2.TypeClosed) })
}

// Batch 198: the record itself names the console that vanished, for the results job.
func TestB198RecordNamesVanished(t *testing.T) {
	at := time.Now()
	rc := &recorder{start: at, pids: [2]uint32{7, 8}, endLeg: -1}
	rc.legs[0].lastHeard, rc.legs[1].lastHeard = at.Add(9*time.Second), at.Add(2*time.Second)
	if s := rc.summary(at.Add(10 * time.Second)); s.Vanished != 8 {
		t.Error(s.Vanished)
	}
	rc.legs[1].lastHeard = at.Add(8 * time.Second)
	if s := rc.summary(at.Add(10 * time.Second)); s.Vanished != 0 {
		t.Error(s.Vanished)
	}
}
