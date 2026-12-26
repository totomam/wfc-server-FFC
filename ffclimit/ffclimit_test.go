package ffclimit

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"wwfc/logging"
)

func TestBucket(t *testing.T) {
	Reset()
	now := time.Unix(100, 0)
	Now = func() time.Time { return now }
	r := Rule{Name: "t", Burst: 3, PerSec: 1}
	for i := 0; i < 3; i++ {
		if !Allow(r, "1.2.3.4") {
			t.Fatal("burst", i)
		}
	}
	if Allow(r, "1.2.3.4") {
		t.Fatal("over burst allowed")
	}
	if !Allow(r, "5.6.7.8") {
		t.Fatal("other ip must have its own bucket")
	}
	now = now.Add(1500 * time.Millisecond)
	if !Allow(r, "1.2.3.4") || Allow(r, "1.2.3.4") {
		t.Fatal("refill 1/s")
	}
	if Counts()["t"] != 2 {
		t.Fatal(Counts())
	}
	Disabled.Store(true)
	if !Allow(r, "1.2.3.4") {
		t.Fatal("disabled")
	}
	Disabled.Store(false)
}

// Second review of 88fdb96: "no player IPs in logs" (the same rule this feature's other rounds followed) must
// also hold for the one log line Allow itself produces when a restore rule's bucket is exhausted - the rest of
// api/ffc_restore_fc.go was already careful never to log the player's IP, but this line, from the shared
// ffclimit package, would otherwise still have put it there.
var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string { return ansiEscape.ReplaceAllString(s, "") }

func TestHideIPInLogOmitsIP(t *testing.T) {
	Reset()
	now := time.Unix(200, 0)
	Now = func() time.Time { return now }
	defer func() { Now = time.Now }()

	logging.SetLevel(3)
	defer logging.SetLevel(0)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	const ip = "203.0.113.77"
	hidden := Rule{Name: "t_hidden", Burst: 0, PerSec: 1, HideIPInLog: true}
	if Allow(hidden, ip) {
		t.Fatal("expected the zero-burst rule to refuse immediately")
	}
	if strings.Contains(buf.String(), ip) {
		t.Fatalf("HideIPInLog rule logged the player's IP: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "t_hidden") {
		t.Fatalf("expected the rule name still logged: %s", buf.String())
	}
	// Second independent review: "log only the rule name and a count, or a hashed key" - not bare. aurora's color
	// codes contain digits of their own (e.g. "\x1b[96m"), so strip them before checking for the literal count.
	if plain := stripANSI(buf.String()); !strings.Contains(plain, "total refused: 1") {
		t.Fatalf("expected a refusal count of 1 in place of the IP: %s", plain)
	}

	buf.Reset()
	visible := Rule{Name: "t_visible", Burst: 0, PerSec: 1}
	if Allow(visible, ip) {
		t.Fatal("expected the zero-burst rule to refuse immediately")
	}
	if !strings.Contains(buf.String(), ip) {
		t.Fatalf("expected a rule without HideIPInLog to still log the IP as before: %s", buf.String())
	}
}

func TestIPOf(t *testing.T) {
	for in, want := range map[string]string{"1.2.3.4:5": "1.2.3.4", "[::1]:80": "::1", "1.2.3.4": "1.2.3.4"} {
		if got := IPOf(in); got != want {
			t.Fatal(in, got)
		}
	}
}

// Two addresses within the same residential /64 must key the same; different /64s, or any IPv4 address, must not.
func TestIPv6KeyBy64(t *testing.T) {
	a := IPv6KeyBy64("2001:db8:1234:5678::1")
	b := IPv6KeyBy64("2001:db8:1234:5678:ffff:ffff:ffff:ffff")
	if a != b {
		t.Fatalf("same /64 keyed differently: %s vs %s", a, b)
	}
	c := IPv6KeyBy64("2001:db8:1234:5679::1")
	if a == c {
		t.Fatalf("different /64s keyed the same: %s", a)
	}
	if got := IPv6KeyBy64("203.0.113.9"); got != "203.0.113.9" {
		t.Fatalf("IPv4 address changed: %s", got)
	}
	if got := IPv6KeyBy64("not an ip"); got != "not an ip" {
		t.Fatalf("garbage input changed: %s", got)
	}
}

// A rule with a longer IdleExpiry must not have its bucket reset by the package-default 5-minute idle eviction -
// that's the whole point of setting it (a slow cadence like "1 per 20 minutes" would otherwise reset for free
// every time an abuser goes quiet for 5 minutes). It must still expire eventually, after its own IdleExpiry.
func TestCustomIdleExpiry(t *testing.T) {
	Reset()
	defer Reset()
	now := time.Unix(20000, 0)
	Now = func() time.Time { return now }
	defer func() { Now = time.Now }()

	r := Rule{Name: "custom_expiry_test", Burst: 1, PerSec: 1.0 / 1200, IdleExpiry: 2 * time.Hour}
	if !Allow(r, "203.0.113.1") {
		t.Fatal("first call should be allowed")
	}
	if Allow(r, "203.0.113.1") {
		t.Fatal("burst of 1 should be exhausted")
	}

	// Past the package default (5 min) but well under this rule's own 2h IdleExpiry: must still remember the
	// exhausted bucket rather than evicting and recreating it full.
	now = now.Add(10 * time.Minute)
	if Allow(r, "203.0.113.1") {
		t.Fatal("bucket was reset after only 10 minutes - default 5-minute idle eviction was used instead of IdleExpiry")
	}

	// Past this rule's own IdleExpiry: now it's fine for the bucket to have been forgotten and recreated full.
	now = now.Add(3 * time.Hour)
	if !Allow(r, "203.0.113.1") {
		t.Fatal("bucket should have been evicted and recreated full after its own IdleExpiry")
	}
}

// A steady QR2 stream of two consoles behind one IP (each ~1 heartbeat/keepalive per s plus match-command bursts of
// ~40 packets) must never be refused.
func TestPairNeverLimited(t *testing.T) {
	Reset()
	now := time.Unix(1000, 0)
	Now = func() time.Time { return now }
	for sec := 0; sec < 600; sec++ {
		n := 4
		if sec%30 == 0 {
			n = 80
		}
		for i := 0; i < n; i++ {
			if !Allow(QR2Packet, "10.0.0.1") || !Allow(NATNEG, "10.0.0.1") {
				t.Fatal("pair limited at", sec)
			}
		}
		if sec%3 == 0 && !Allow(SBPacket, "10.0.0.1") {
			t.Fatal("sb", sec)
		}
		now = now.Add(time.Second)
	}
}

// NET-09: once the map is full, a new IP must not cost a full-map scan. 100,000 distinct sources (twice maxKeys)
// must average under 100 us per Allow call. A scan of maxKeys buckets per call costs milliseconds; the old 10 us
// bound was close to the real cost (about 11 us measured on a 1-vCPU host while other packages' tests ran), so the
// test failed on load alone.
func TestAllowManyDistinctIPsFast(t *testing.T) {
	Reset()
	defer Reset()
	now := time.Unix(5000, 0)
	Now = func() time.Time { return now }
	defer func() { Now = time.Now }()
	const n = 100000
	ips := make([]string, n)
	for i := range ips {
		ips[i] = fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
	}
	start := time.Now()
	for i, ip := range ips {
		if i%1000 == 0 {
			now = now.Add(time.Millisecond) // all buckets stay younger than the idle expiry
		}
		Allow(QR2Packet, ip)
	}
	if per := time.Since(start) / n; per > 100*time.Microsecond {
		t.Fatalf("%v per Allow with %d distinct IPs (want < 100us)", per, n)
	}
	if k := Keys(); k > maxKeys {
		t.Fatalf("%d buckets kept, maxKeys %d", k, maxKeys)
	}
}

func BenchmarkAllowDistinctIPs(b *testing.B) {
	Reset()
	defer Reset()
	Now = time.Now
	ips := make([]string, 100000)
	for i := range ips {
		ips[i] = fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Allow(QR2Packet, ips[i%len(ips)])
	}
}

// Idle buckets are expired so the map does not fill up with old sources.
func TestIdleBucketsExpire(t *testing.T) {
	Reset()
	defer Reset()
	now := time.Unix(9000, 0)
	Now = func() time.Time { return now }
	defer func() { Now = time.Now }()
	for i := 0; i < 1000; i++ {
		Allow(NATNEG, fmt.Sprintf("10.0.%d.%d", i>>8, i&255))
	}
	now = now.Add(10 * time.Minute)
	for i := 0; i < 1000; i++ {
		Allow(NATNEG, fmt.Sprintf("10.1.%d.%d", i>>8, i&255))
	}
	if k := Keys(); k > 1000 {
		t.Fatalf("%d buckets kept after the first 1000 went idle", k)
	}
}

// Traffic of the game protocols does not reset the slow limits.
func TestB167SlowLimitsStay(t *testing.T) {
	Reset()
	defer Reset()
	for Allow(FFCRestoreFCGlobal, "global") {
	}
	for i := range 2 * maxKeys {
		Allow(QR2Packet, strconv.Itoa(i))
	}
	if Allow(FFCRestoreFCGlobal, "global") {
		t.Error("the limit was reset")
	}
}
