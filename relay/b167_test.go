package relay

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

// A host may move as often as its FP allow, far below maxHostActions; past it the session ends. A new turn counts from 0.
func TestB167MovesPerTurn(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 5)
	r, _, ds := startBotMatch(t, 600000903)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	ds.hostCommand("attack")
	time.Sleep(200 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	b := onlyBot(r)
	if b.phase != bpBattle || b.hostActions < 1 {
		t.Fatalf("phase %d, %d moves", b.phase, b.hostActions)
	}
	var out []outPacket
	act := dsf("attack")[4:]
	move := func() { b.game(&out, binary.LittleEndian.Uint32(act), act, time.Now()) }
	for b.hostActions < maxHostActions {
		b.actorKnown, b.botActs = true, false
		move()
	}
	if b.phase != bpBattle || b.gaveUp {
		t.Fatal("ended before the limit")
	}
	b.hostActions = 0 // as a host's end turn does
	move()
	b.hostActions = maxHostActions
	move()
	if b.phase == bpBattle || !b.gaveUp || b.why != "too many moves in one turn" {
		t.Fatalf("past the limit: phase %d, %q", b.phase, b.why)
	}
}

// A connection that belongs to one match does not move to another one, so the first match still ends.
func TestB167ConnectionKeepsItsMatch(t *testing.T) {
	r := NewRelay("")
	ipA, ipB, ipC := udp("198.51.100.1", 1), udp("198.51.100.2", 2), udp("198.51.100.3", 3)
	r.ExpectPairFrom(1, 100, ipA.IP, xplay.US, 200, ipB.IP, xplay.US)
	p1 := r.pairs[100]
	p1.rec = nil // no record file from this test
	r.dispatch(natPing(3, 1, 0), ipA)
	r.dispatch(natPing(3, 1, 0), ipB)
	hs := func(a *netAddr, pid string) {
		cc := gt2.GenChallenge(r.rng)
		var sc []byte
		for _, o := range r.dispatch(gt2.BuildReliable(0, gt2.TypeClientChallenge, 0, 0, cc), *a) {
			if f, ok := gt2.ParseControl(o.data, 0); ok && f.Type == gt2.TypeServerChallenge {
				sc = append([]byte(nil), f.Payload[32:64]...)
			}
		}
		if sc != nil {
			r.dispatch(gt2.BuildReliable(0, gt2.TypeClientResponse, 1, 0, append(gt2.GetResponse(sc, r.rng), []byte(pid+"\x00")...)), *a)
		}
	}
	hs(&ipA, "100")
	now := time.Now()
	r.tick(now) // calls B
	if l := r.links[ipB.String()]; l == nil || !l.outbound || p1.links[1] != l {
		t.Fatal("not called")
	}
	r.ExpectPairFrom(2, 200, ipB.IP, xplay.US, 300, ipC.IP, xplay.US)
	p2 := r.pairs[200]
	p2.rec = nil
	hs(&ipB, "200")
	if l := r.links[ipB.String()]; l != nil && l.pr == p2 {
		t.Error("the connection moved to the other match")
	}
	for d := time.Duration(0); d < 3*time.Hour; d += time.Minute {
		r.tick(now.Add(d))
	}
	if r.active[p1] || len(r.links) != 0 {
		t.Errorf("the first match is still there: active %v, %d links", r.active[p1], len(r.links))
	}
}

// The game's keepalive has no body.
func TestB167KeepaliveHasNoBody(t *testing.T) {
	fr := bytes.Clone(vivoBody(xplay.US, 0, 9, 0, 0))
	fr[1] = 1
	if _, bad := transcodeAppPayload(fr, true, xplay.US, xplay.US); !bad {
		t.Error("forwarded")
	}
	if out, bad := transcodeAppPayload(keepaliveMsg, true, xplay.US, xplay.US); bad || !bytes.Equal(out, keepaliveMsg) {
		t.Error("the real keepalive is refused")
	}
}

// The match record holds the consoles' messages without their addresses.
func TestB167RecordHasNoAddress(t *testing.T) {
	r := registeredRelay()
	p := r.pairs[100]
	a := udp("198.51.100.1", 1)
	l := newLink(r, a, a.String())
	r.links[a.String()] = l
	l.bindToPair(100)
	l.accepted, l.prefixKnown = true, true
	poll := append(bytes.Clone(matchCommandMagic), 0x83, 12, 0xab, 0xcd, 203, 0, 113, 9, 100, 0, 0, 0)
	poll = append(poll, make([]byte, pollSize-len(poll))...)
	sent := bytes.Clone(poll)
	r.dispatch(poll, a)
	if n := len(p.rec.events); n != 1 {
		t.Fatalf("%d events", n)
	}
	want := bytes.Clone(sent)
	clear(want[10:16])
	if got := p.rec.events[0].raw; !bytes.Equal(got, want) {
		t.Errorf("record % x", got)
	}
	if !bytes.Equal(poll, sent) || len(p.pendingFor[1]) != 1 || !bytes.Equal(p.pendingFor[1][0].data, sent) {
		t.Error("the other console does not get the message as it was")
	}
	// Any other unreliable command is not passed on.
	other := bytes.Clone(sent)
	other[8] = 0x01
	r.dispatch(other, a)
	if len(p.pendingFor[1]) != 1 {
		t.Error("another command was passed on")
	}
}

func TestB167NameForJapaneseConsole(t *testing.T) {
	b := setupBody(0, func(b []byte) { copy(b[0x0c:0x24], bytes.Repeat([]byte{'A'}, 24)) })[4:]
	for _, from := range []xplay.Region{xplay.JP, xplay.US} {
		if out, ok := xplay.TranscodeMessage(b, from, xplay.JP); !ok || bytes.IndexByte(out[0x0c:0x24], 0) != 4 {
			t.Errorf("from %v: ok %v", from, ok)
		}
	}
}

// A host that connects and never sends a game message gives its seat back like any idle one.
func TestB167IdleBeforeTheFirstMessage(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 5)
	r, _, ds := startBotMatch(t, 600000904)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	time.Sleep(100 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := driveIdle(onlyBot(r), 3*time.Hour); d == 0 || d > botHostIdle+time.Minute {
		t.Errorf("ends after %v", d)
	}
}

func TestB167PruneLeftovers(t *testing.T) {
	d := t.TempDir()
	for n, age := range map[string]time.Duration{".a.jsonl.gz.tmp": 25 * time.Hour, ".b.jsonl.gz.tmp": time.Hour, "c.jsonl.gz": 100 * 24 * time.Hour, "d.jsonl.gz": time.Hour} {
		f := filepath.Join(d, n)
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(f, time.Now().Add(-age), time.Now().Add(-age))
	}
	pruneRecords(d, recDirMax, recMaxAge, time.Now())
	es, _ := os.ReadDir(d)
	if len(es) != 2 || es[0].Name() != ".b.jsonl.gz.tmp" || es[1].Name() != "d.jsonl.gz" {
		t.Error(es)
	}
}
