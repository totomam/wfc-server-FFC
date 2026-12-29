package relay

import (
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

func b188Link(r *Relay, now time.Time) *link {
	l := &link{r: r, idx: 0, accepted: true, lastSeen: now, region: xplay.US}
	l.pr = &pair{pidA: 100, pidB: 200, rec: &recorder{pids: [2]uint32{100, 200}, endLeg: -1}}
	l.pr.links[0] = l
	return l
}

// A game message goes out a second time 60 ms later, once, and only when the setting and the connection call for it.
func TestB188SentTwice(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	game, keepalive := gm(0x100b9, 1), []byte{1, 1, 4, 0}
	for name, c := range map[string]struct {
		setting string
		loss    time.Duration // how long ago something was lost, 0 = never
		silent  time.Duration
		data    []byte
		want    int
	}{
		"off":                {"", time.Second, 0, game, 0},
		"a typing error":     {"week", time.Second, 0, game, 0},
		"weak, good line":    {"weak", 0, 0, game, 0},
		"weak, lossy line":   {"weak", time.Second, 0, game, 2},
		"weak, long ago":     {"weak", 3 * time.Minute, 0, game, 0},
		"all, good line":     {"all", 0, 0, game, 2},
		"keepalive":          {"all", time.Second, 0, keepalive, 0},
		"the console's gone": {"all", time.Second, 6 * time.Second, game, 0},
	} {
		t.Run(name, func(t *testing.T) {
			ffcmatch.SetConfigForTest(ffcmatch.Config{RelaySendTwice: c.setting})
			now := time.Now()
			l := b188Link(NewRelay(""), now.Add(-c.silent))
			if c.loss > 0 {
				l.lossAt = now.Add(-c.loss)
			}
			var out []outPacket
			l.sendDWC(&out, 1, c.data)
			if len(out) != 2 { // the DWC header and the data
				t.Fatal(len(out), "packets")
			}
			first := out
			out = nil
			l.retransmit(&out, now.Add(twiceAfter/2), time.Second)
			if len(out) != 0 {
				t.Fatal("too soon")
			}
			l.retransmit(&out, now.Add(twiceAfter+20*time.Millisecond), time.Second)
			if len(out) != c.want || l.pr.rec.legs[0].twice != c.want || l.pr.rec.legs[0].retransmits != 0 {
				t.Fatalf("%d copies, want %d; counted %d, resends %d", len(out), c.want, l.pr.rec.legs[0].twice, l.pr.rec.legs[0].retransmits)
			}
			for i := range out {
				if a, b := out[i].data, first[i].data; string(a) != string(b) {
					t.Errorf("another packet the second time: %x, %x", a, b)
				}
			}
			out = nil
			l.retransmit(&out, now.Add(200*time.Millisecond), time.Second)
			if len(out) != 0 {
				t.Error("a third time")
			}
		})
	}
}

// An acknowledged message is not repeated; one asked for again goes out once, not twice; a loss makes the line "weak".
func TestB188AckAndNack(t *testing.T) {
	ffcmatch.SetConfigForTest(ffcmatch.Config{RelaySendTwice: "weak"})
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	now := time.Now()
	l := b188Link(NewRelay(""), now)
	var out []outPacket
	l.sendDWC(&out, 1, gm(0x100b9, 1))
	out = nil
	l.resendRange(&out, 0, 0) // the console misses the first
	if len(out) != 1 || l.lossAt.IsZero() {
		t.Fatal(len(out), l.lossAt)
	}
	l.sendDWC(&out, 1, gm(0x100b9, 1)) // messages 2 and 3, on a weak line now
	l.resendRange(&out, 2, 2)
	l.ack(3) // 0 to 2 have arrived
	out = nil
	l.retransmit(&out, time.Now().Add(twiceAfter+20*time.Millisecond), time.Second)
	if len(out) != 1 || !isGT2Type(out[0].data, gt2.TypeAppReliable) || len(l.pending) != 1 {
		t.Errorf("%d copies, %d waiting", len(out), len(l.pending))
	}
}

// Past the number of battles, time and a free seat decide.
func TestB188GoesOnByTime(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	now := time.Now()
	for name, c := range map[string]struct {
		minutes, battles int
		age              time.Duration
		person, want     bool
	}{
		"under the number":        {0, 4, time.Hour, false, true},
		"no time rule":            {0, 5, time.Minute, false, false},
		"still young":             {45, 5, 44 * time.Minute, false, true},
		"many battles, young":     {45, 12, 30 * time.Minute, false, true},
		"over the time":           {45, 5, 46 * time.Minute, false, false},
		"never more than an hour": {500, 5, 61 * time.Minute, false, false},
		"a person plays":          {45, 5, time.Minute, true, false},
	} {
		ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotMinutes: c.minutes, BattleBotMax: battlebot.SimsRunning() + 1})
		b := &botSession{battles: c.battles, maxBattles: 5, started: now.Add(-c.age)}
		if c.person {
			b.person = &battlebot.Person{}
		}
		if got := b.mayGoOn(now); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestB188Pause(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	ms := time.Millisecond
	for set, want := range map[int][2]time.Duration{0: {700 * ms, 1800 * ms}, 1000: {400 * ms, 1000 * ms}, 10: {200 * ms, 500 * ms}, 3000: {700 * ms, 3000 * ms}, 99999: {700 * ms, 5000 * ms}} {
		ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotPauseMs: set})
		if menu, act := botPauses(); menu != want[0] || act != want[1] {
			t.Errorf("%d: %v, %v", set, menu, act)
		}
	}
}

// A whole session with the simulated console: with the time rule the bot takes a rematch past its number of battles; with all seats
// taken it does not.
func TestB188RematchPastTheNumber(t *testing.T) {
	for name, c := range map[string]struct {
		max  int
		want byte
	}{"a seat is free": {2, 1}, "all seats taken": {1, 0}} {
		t.Run(name, func(t *testing.T) {
			setBotTimingForTest(t)
			botConfigForTest(t, 1)
			conf := ffcmatch.GetConfig()
			conf.BattleBotMinutes, conf.BattleBotMax = 45, c.max
			ffcmatch.SetConfigForTest(conf)
			r, _, ds := startBotMatch(t, 600000188)
			defer r.Close()
			defer ds.conn.Close()
			ds.dwcHandshake()
			ds.lobby(true)
			ds.hostCommand("attack")
			ds.sendApp(dsf("giveUp"))
			ds.sendApp(dsf("rematch"))
			if f := ds.expect(idPost)[0]; f.body[8] != c.want {
				t.Errorf("the bot answers %d, want %d", f.body[8], c.want)
			}
		})
	}
}
