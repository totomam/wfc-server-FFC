package relay

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wwfc/ffcmatch"
	"wwfc/relay/xplay"
)

// gm is one framed game message: id, then 32-bit words.
func gm(id uint32, words ...uint32) []byte {
	b := binary.LittleEndian.AppendUint32(nil, id)
	for _, w := range words {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return frameBody(b)
}

func setupBody(side uint32, edit func([]byte)) []byte {
	b := make([]byte, 52)
	binary.LittleEndian.PutUint32(b, 0x100ba)
	binary.LittleEndian.PutUint32(b[4:], side)
	copy(b[0x0c:], "Toto")
	b[0x24], b[0x2c], b[0x2d] = 20, 1, 1
	if edit != nil {
		edit(b)
	}
	return frameBody(b)
}

func vivoBody(reg xplay.Region, side, zone uint32, species byte, last uint32) []byte {
	n, _ := xplay.MessageSize(0x100d1, reg)
	b := make([]byte, n)
	binary.LittleEndian.PutUint32(b, 0x100d1)
	binary.LittleEndian.PutUint32(b[8:], side)
	binary.LittleEndian.PutUint32(b[0x0c:], zone)
	b[n-8-0x0c+4] = species // record +0x58 US / +0x48 JP: 8 bytes before the record's end
	binary.LittleEndian.PutUint32(b[n-4:], last)
	return frameBody(b)
}

func rulesOf(p *pair) (out []string) {
	for k := range p.checks.hits {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Batch 92: a stock battle breaks no rule in either region; each bad field breaks its own.
func TestMessageChecks(t *testing.T) {
	const actor0, actor1 = 1, 0x10001
	for _, reg := range []xplay.Region{xplay.US, xplay.JP} {
		battle := func(p *pair) {
			for leg := 0; leg < 2; leg++ { // leg 0 plays side 1, as in about half the real matches
				side := uint32(1 - leg)
				p.checkGameMessage(leg, reg, true, setupBody(side, nil))
				for z := uint32(0); z < 3; z++ {
					p.checkGameMessage(leg, reg, true, vivoBody(reg, side, z, 53, 0))
				}
				p.checkGameMessage(leg, reg, true, gm(0x100b6, side))
			}
			p.checkGameMessage(1, reg, true, gm(0x100c9, 0, 0, 1, 0xfffffffb, 2, 1)) // side 0 rotates, attacks, ends its turn
			p.checkGameMessage(1, reg, true, gm(0x100d7, 0, 0, actor0, actor1, 4))
			p.checkGameMessage(1, reg, true, append(gm(0x100e4), gm(0x100e3, 0)...))
			p.checkGameMessage(0, reg, true, gm(0x100d7, 0, 1, actor1, actor0, 0))
		}
		clean := &pair{}
		battle(clean)
		clean.checkGameMessage(0, reg, true, keepaliveMsg)
		clean.checkGameMessage(0, reg, true, gm(0x100e4))
		clean.checkGameMessage(1, reg, true, gm(0x100e5, 1, 1))
		battle(clean) // a rematch: counts and the turn start over
		if got := rulesOf(clean); len(got) != 0 {
			t.Fatalf("region %v: a stock battle broke %v", reg, got)
		}
		for _, tc := range []struct {
			want string
			leg  int
			msg  []byte
		}{
			{"unknown_type 0x100d5", 0, gm(0x100d5, 1, 2, 3)},
			{"size 0x100e4", 0, gm(0x100e4, 1)},
			{"fixed_word 0x100d1", 0, vivoBody(reg, 1, 0, 53, 7)},
			{"too_many_vivosaurs 0x100d1", 0, vivoBody(reg, 1, 0, 53, 0)},
			{"zone 0x100d1", 0, vivoBody(reg, 1, 6, 53, 0)},
			{"species 0x100d1", 0, vivoBody(reg, 1, 0, 0, 0)},
			{"species 0x100d1", 0, vivoBody(reg, 1, 0, 240, 0)},
			{"side_range 0x100b9", 0, gm(0x100b9, 77)},
			{"not_own_side 0x100b9", 0, gm(0x100b9, 0)},
			{"name_dollar 0x100ba", 0, setupBody(1, func(b []byte) { b[0x0d] = '$' })},
			{"rank_zero 0x100ba", 0, setupBody(1, func(b []byte) { b[0x24] = 0 })},
			{"rank 0x100ba", 0, setupBody(1, func(b []byte) { b[0x24] = 21 })},
			{"flag_range 0x100ba", 0, setupBody(1, func(b []byte) { b[0x2e] = 9 })},
			{"not_own_turn 0x100e4", 1, gm(0x100e4)}, // after battle() it is leg 0's turn
			{"rotation 0x100c9", 0, gm(0x100c9, 0, 1, 2, 0, 1, 1)},
			{"actor 0x100d7", 0, gm(0x100d7, 0, 1, actor0, actor0, 0)}, // the opponent's vivosaur
			{"target 0x100d7", 0, gm(0x100d7, 0, 1, actor1, 0x10004, 0)},
			{"skill_slot 0x100d7", 0, gm(0x100d7, 0, 1, actor1, actor0, 5)},
			{"side_range 0x100e5", 0, gm(0x100e5, 5, 1)},
			{"scene_from_guest 0x100e6", 0, gm(0x100e6)},
		} {
			p := &pair{pidA: 1, pidB: 2}
			battle(p)
			p.checkGameMessage(tc.leg, reg, true, tc.msg)
			if got, want := rulesOf(p), "leg"+string(rune('0'+tc.leg))+" "+tc.want; !slices.Contains(got, want) {
				t.Errorf("region %v: broke %v, want %q", reg, got, want)
			}
		}
		// Team skills not unlocked: slots 3-4 are flagged.
		p := &pair{}
		p.checkGameMessage(0, reg, true, setupBody(1, func(b []byte) { b[0x2c] = 0 }))
		p.checkGameMessage(0, reg, true, gm(0x100d7, 0, 1, actor1, actor0, 3))
		p.checkGameMessage(0, reg, true, gm(0x100d7, 0, 1, actor1, actor0, 3))
		if p.checks.hits["leg0 team_skill_locked 0x100d7"] != 2 {
			t.Errorf("team skill: %v", p.checks.hits)
		}
	}
	// Framing that cannot be parsed never panics.
	for _, b := range [][]byte{nil, {1}, {1, 0, 3, 0}, {1, 0, 0xff, 0xff, 1}, {1, 0, 4, 0}, {1, 0, 6, 0, 1, 2}} {
		(&pair{}).checkGameMessage(0, xplay.US, true, b)
	}
}

// Batch 92: through the relay, a log-only rule leaves the message alone; an enforced one ends the match for both consoles and
// the bad message never arrives.
func TestRefusedMessageEndsMatch(t *testing.T) {
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	const pa, pb = 600000401, 600000402
	r.ExpectPair(pa, xplay.US, pb, xplay.US)
	a, b := dialConsole(t, r.LocalAddr(), pa, 1), dialConsole(t, r.LocalAddr(), pb, 2)
	a.handshake()
	b.handshake()
	odd := setupBody(0, func(b []byte) { b[0x24] = 22 })
	a.sendApp(odd)
	if _, got := b.recvApp(); !slices.Equal(got, odd) {
		t.Fatalf("a log-only message was changed: %x", got)
	}
	var p *pair
	r.mu.Lock()
	for q := range r.active {
		p = q
	}
	links, rec := p.links, p.rec // the relay clears both soon after the end
	r.mu.Unlock()
	a.sendApp(vivoBody(xplay.US, 0, 0, 53, 7))
	waitFor(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return links[0].dead && links[1].dead
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	s := rec.summary(time.Now())
	if s.EndReason != "invalid_message" {
		t.Fatalf("end reason %q", s.EndReason)
	}
	n := 0
	for k := range s.CheckHits {
		if k[5:] == "fixed_word 0x100d1" || k[5:] == "rank 0x100ba" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("record check hits %v", s.CheckHits)
	}
}

// Batch 92 v2 (builder review): only payloads that parse exactly are forwarded, in any region pair.
func TestFramingStrict(t *testing.T) {
	refused := vivoBody(xplay.US, 0, 0, 53, 7)
	good := gm(0x100b9, 0)
	longer := func(b []byte) []byte {
		b = append([]byte(nil), b...)
		binary.LittleEndian.PutUint16(b[2:], uint16(len(b)+1))
		return b
	}
	short := func(id uint32) []byte { return gm(id) } // the id alone
	magic := append(append([]byte(nil), matchCommandMagic...), make([]byte, pollSize-8)...)
	magic[8], magic[9] = matchCommandPoll, 0x0c
	command := func(data byte, size int) []byte {
		b := append(append([]byte(nil), matchCommandMagic...), make([]byte, size-8)...)
		b[8], b[9] = 0x40, data
		return b
	}
	for name, tc := range map[string]struct {
		msg      []byte
		reliable bool
		ok       bool
	}{
		"stock message":             {good, true, true},
		"keepalive":                 {keepaliveMsg, true, true},
		"two messages":              {append(append([]byte(nil), good...), good...), true, true},
		"message and keepalive":     {append(append([]byte(nil), good...), keepaliveMsg...), true, true},
		"periodic packet":           {magic, false, true},
		"periodic packet, reliable": {magic, true, false},
		"match command, no data":    {command(0, 20), false, true},
		"match command, 128 data":   {command(128, 148), false, true},
		"match command, 129 data":   {command(129, 149), false, false},
		"match command, 255 data":   {command(255, 275), false, false},
		"match command, long":       {command(12, 33), false, false},
		"match command, cut":        {command(12, 31), false, false},
		"match command, short":      {magic[:19], false, false},
		"match command, 4 bytes":    {append(append([]byte(nil), magic[:4]...), make([]byte, 28)...), false, false},
		"game message, unreliable":  {good, false, false},
		"type 2":                    {append([]byte{1, 2}, good[2:]...), true, false},
		"nothing":                   {nil, true, false},
		"refused message":           {refused, true, false},
		"refused, unreliable":       {refused, false, false},
		"length past the end":       {longer(refused), true, false},
		"length past the end, good": {longer(good), true, false},
		"other bytes first":         {append([]byte{2, 0, 1}, refused...), true, false},
		"other kind first":          {append([]byte{2, 0, 4, 0}, refused...), true, false},
		"trailing bytes":            {append(append([]byte(nil), good...), 1, 0), true, false},
		"length 0":                  {[]byte{1, 0, 0, 0, 0, 0, 0, 0}, true, false},
		"no id":                     {[]byte{1, 0, 4, 0}, true, false},
		"half an id":                {[]byte{1, 0, 6, 0, 0xd1, 0}, true, false},
		"0x100d1 id only":           {short(0x100d1), true, false},
		"0x100b4 id only":           {short(0x100b4), true, false},
		"0x100ba id only":           {short(0x100ba), true, false},
		"not framed":                {[]byte("hello there"), false, false},
	} {
		for _, to := range []xplay.Region{xplay.US, xplay.JP} {
			out, bad := transcodeAppPayload(tc.msg, tc.reliable, xplay.US, to)
			if bad == tc.ok || bad && out != nil {
				t.Errorf("%s (to %v): refused %v, forwarded %x", name, to, bad, out)
			}
			if tc.ok && !slices.Equal(out, tc.msg) {
				t.Errorf("%s (to %v): changed to %x", name, to, out)
			}
		}
	}
	p := &pair{}
	p.checkGameMessage(0, xplay.US, true, longer(refused))
	if p.checks.hits["leg0 framing 0x0"] != 1 {
		t.Fatalf("a payload that does not parse left no trace: %v", p.checks.hits)
	}
}

// Batch 92 v2: pings are remembered for registered sessions only, and forgotten with the match.
func TestPingsOnlyForRegisteredMatches(t *testing.T) {
	r := NewRelay("")
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5000}
	for c := uint32(1); c <= maxPingCookies+10; c++ {
		r.notePingAddr(c, addr)
	}
	if len(r.pingAddrs) != 0 {
		t.Fatalf("%d unknown sessions remembered", len(r.pingAddrs))
	}
	r.ExpectPairFrom(77, 1, nil, xplay.US, 2, nil, xplay.US)
	r.notePingAddr(77, addr)
	if !r.Heard(77) {
		t.Fatal("a registered session's ping was not remembered")
	}
	r.ExpectPairFrom(77, 1, nil, xplay.US, 2, nil, xplay.US) // natneg registers a retry of the session again
	if !r.Heard(77) {
		t.Fatal("the retry lost the ping")
	}
	r.tick(time.Now().Add(pairTTL + time.Second))
	if len(r.active) != 0 || len(r.pingAddrs) != 0 {
		t.Fatalf("left behind: %d matches, %d sessions", len(r.active), len(r.pingAddrs))
	}
}

// Batch 92, relay_fallback: which failures send a pair direct or pause the relay.
func TestRelayFallbackModes(t *testing.T) {
	t.Cleanup(func() { resetFallback(); ffcmatch.SetConfigForTest(ffcmatch.Default) })
	for _, tc := range []struct {
		mode               string
		direct, heardMarks bool // a silent failure / one where a console was heard counts
	}{{"", true, true}, {"nonsense", true, true}, {"any", true, true}, {"server", true, false}, {"off", false, false}} {
		c := ffcmatch.Default
		c.RelayFallback = tc.mode
		ffcmatch.SetConfigForTest(c)
		for _, heard := range []bool{false, true} {
			resetFallback()
			want := tc.direct
			if heard {
				want = tc.heardMarks
			}
			if failureCounts(heard) != want {
				t.Fatalf("mode %q heard %v: counts %v", tc.mode, heard, !want)
			}
			// Three matches in a row that never connect.
			r := NewRelay("")
			for i := uint32(0); i < 3; i++ {
				r.ExpectPair(100+2*i, xplay.US, 101+2*i, xplay.US)
			}
			if heard {
				for p := range r.active {
					p.firstAccept = time.Now() // one console did reach the relay
				}
			}
			r.tick(time.Now().Add(connectGrace + time.Second))
			if r.SameRegionAllowed() == want {
				t.Fatalf("mode %q heard %v: relaying allowed %v", tc.mode, heard, !want)
			}
		}
		resetFallback()
		MarkDirect(1, 2, "test") // made before the mode was switched
		if DirectFallback(1, 2) != (tc.mode != "off") {
			t.Fatalf("mode %q: an existing mark", tc.mode)
		}
	}
	r := NewRelay("")
	if r.Heard(9) {
		t.Fatal("heard a session nobody contacted")
	}
}

// With real relay records (FFC_RELAY_RECORDS=dir of *.jsonl.gz; skipped without): stock consoles must break no rule.
// Run it on fresh records before any rule is enforced. Legs played by the battle bot are left out.
func TestMessageChecksOnRecords(t *testing.T) {
	dir := os.Getenv("FFC_RELAY_RECORDS")
	if dir == "" {
		t.Skip("FFC_RELAY_RECORDS not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl.gz"))
	msgs, total := 0, map[string]int{}
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(fh)
		if err != nil {
			t.Fatal(err)
		}
		p, regs := &pair{}, [2]xplay.Region{}
		sc := bufio.NewScanner(zr)
		sc.Buffer(nil, 16<<20)
		for sc.Scan() {
			var l struct {
				Summary *Summary `json:"summary"`
				From    int      `json:"from"`
				Kind    int      `json:"kind"`
				Rel     bool     `json:"rel"`
				Hex     string   `json:"hex"`
			}
			if json.Unmarshal(sc.Bytes(), &l) != nil {
				continue
			}
			if l.Summary != nil {
				for i := range regs {
					if l.Summary.Legs[i].Region == "JP" {
						regs[i] = xplay.JP
					}
				}
				if l.Summary.BattleBot != 0 {
					p.bot = &botSession{}
				}
				continue
			}
			if l.Kind != 1 || p.bot != nil && l.From == 1 {
				continue
			}
			b, _ := hex.DecodeString(l.Hex)
			p.checkGameMessage(l.From, regs[l.From], l.Rel, b)
			msgs++
		}
		fh.Close()
		for k, n := range p.checks.hits {
			total[k[5:]] += n
		}
	}
	t.Logf("%d records, %d messages, hits %v", len(files), msgs, total)
	if len(total) != 0 || msgs == 0 {
		t.Fatal("stock consoles broke a rule (or there was nothing to check)")
	}
}
