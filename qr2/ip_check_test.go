package qr2

import (
	"net"
	"testing"
)

// Red team 2026-12-14 S1 (TestRTImpersonateLoggedInPID, adapted), batch 37: a QR2 session from an arbitrary
// address could bind (and evict the session of) any logged-in profile. With <qr2IPCheck>enforce</qr2IPCheck> a claim
// from outside the /24 of the profile's GP login is refused; inside the /24 (carrier NAT: 8 of 562 real sessions)
// it is allowed; in watch mode (the default) it is allowed but counted; off = the old behaviour.
func TestQR2IPCheckModes(t *testing.T) {
	oldMode, oldStrict := ipCheckMode, strictIP
	t.Cleanup(func() { ipCheckMode, strictIP = oldMode, oldStrict })
	strictIP = false
	const victim = uint32(123456)
	reset := func() {
		mutex.Lock()
		defer mutex.Unlock()
		logins[victim] = &LoginInfo{ProfileID: victim, GPPublicIP: "1.2.3.4:29900", FriendKeyGame: "dental2ds"}
	}
	t.Cleanup(func() { mutex.Lock(); delete(logins, victim); mutex.Unlock() })
	claim := func(from string) bool {
		s := &Session{SessionID: 1, Addr: net.UDPAddr{IP: net.ParseIP(from), Port: 40000}, Data: map[string]string{"gamename": "dental2ds"}}
		mutex.Lock()
		defer mutex.Unlock()
		return s.setProfileID("RT", "123456", from)
	}

	if ipCheckMode != IPCheckWatch {
		t.Fatal("default mode", ipCheckMode)
	}

	ipCheckMode = IPCheckEnforce
	reset()
	before := ipCheckRefused.Load()
	if claim("9.9.9.9") {
		t.Fatal("enforce: a claim from another network bound the victim's profile")
	}
	if ipCheckRefused.Load() != before+1 {
		t.Fatal("enforce: refusal not counted")
	}
	reset()
	if !claim("1.2.3.200") {
		t.Fatal("enforce: a claim from the same /24 (carrier NAT) was refused")
	}

	ipCheckMode = IPCheckWatch
	reset()
	before = ipCheckWouldRefuse.Load()
	if !claim("9.9.9.9") || ipCheckWouldRefuse.Load() != before+1 {
		t.Fatal("watch: must allow and count")
	}
	if IPCheckCounts()["would_refuse"] < 1 {
		t.Fatal("counts not exposed")
	}

	ipCheckMode = IPCheckOff
	reset()
	before = ipCheckWouldRefuse.Load()
	if !claim("9.9.9.9") || ipCheckWouldRefuse.Load() != before {
		t.Fatal("off: must allow and not count")
	}
}

func TestSameNetworkAndParseMode(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.2.3.4", "1.2.3.250", true}, {"1.2.3.4", "1.2.4.4", false}, {"2001:db8:1:2::1", "2001:db8:1:2:ffff::9", true},
		{"2001:db8:1:2::1", "2001:db8:1:3::1", false}, {"1.2.3.4", "::ffff:1.2.3.9", true}, {"1.2.3.4", "2001:db8::1", false}, {"x", "1.2.3.4", false}} {
		if got := sameNetwork(c.a, c.b); got != c.want {
			t.Errorf("sameNetwork(%s, %s) = %v", c.a, c.b, got)
		}
	}
	for in, want := range map[string]string{"": "watch", "Enforce ": "enforce", "off": "off", "bogus": "watch"} {
		if got, _ := ParseIPCheckMode(in); got != want {
			t.Errorf("ParseIPCheckMode(%q) = %q", in, want)
		}
	}
}

// Batch 37 (red team S1): only the correct gsmsalg reply authenticates a QR2 session; a wrong one leaves it
// unauthenticated (so a spoofed source can't finish the handshake). <qr2ChallengeCheck>log</qr2ChallengeCheck> keeps
// the old any-reply behaviour.
func TestQR2ChallengeEnforced(t *testing.T) {
	oldKey, oldEnf := gameSecretKey, challengeEnforced
	t.Cleanup(func() { gameSecretKey, challengeEnforced = oldKey, oldEnf })
	gameSecretKey = func(name string) string { return map[string]string{"dental2ds": "NQP31X"}[name] }
	ds, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	addr := *ds.LocalAddr().(*net.UDPAddr)
	v := gsVectors[0]
	try := func(reply string, game string) bool {
		s := &Session{SessionID: 0x12345678, Addr: addr, Challenge: v.challenge, Data: map[string]string{"gamename": game}}
		lookup := makeLookupAddr(addr.String())
		mutex.Lock()
		sessions[lookup] = s
		mutex.Unlock()
		defer func() { mutex.Lock(); delete(sessions, lookup); forgetAuthenticatedLookup(lookup); mutex.Unlock() }()
		pkt := challengePacket(reply, true)
		waitGroup.Add(1)
		handleConnection(ds, addr, append(pkt, make([]byte, 64)...), len(pkt))
		mutex.Lock()
		defer mutex.Unlock()
		return s.Authenticated
	}
	challengeEnforced = true
	if try("AAAAAAAAAAAAAAAAAAAAAAAAAAAA", "dental2ds") {
		t.Fatal("a wrong challenge reply authenticated the session")
	}
	if !try(v.want, "dental2ds") {
		t.Fatal("the correct reply did not authenticate")
	}
	if try("whatever", "nokeygame") {
		t.Fatal("a game without a key authenticated the session")
	}
	challengeEnforced = false
	if !try("AAAAAAAAAAAAAAAAAAAAAAAAAAAA", "dental2ds") {
		t.Fatal("log-only mode must accept any reply")
	}
}
