package gpcm

import "testing"

// Batch 37 (playtime fix): a packet holding only "ka" (what a console in a battle sends, every ~2 min) must reach
// ffcplay as a keep-alive. The "ka" commands were stripped before the ffcplay hook ran, so such a packet never got
// there and a whole battle looked like silence (15-minute gap rule: the match time was lost).
func TestKeepAliveOnlyPacketReachesPlaytime(t *testing.T) {
	startFakeFrontend(t)
	type call struct {
		pid uint32
		ka  bool
	}
	var calls []call
	saved := ffcCommandSeen
	ffcCommandSeen = func(pid uint32, keepAliveOnly bool) { calls = append(calls, call{pid, keepAliveOnly}) }
	defer func() { ffcCommandSeen = saved }()

	const idx = 800370
	NewConnection(idx, "203.0.113.91:1")
	defer CloseConnection(idx)
	takeSent(idx)
	mutex.Lock()
	g := sessionsByConnIndex[idx]
	g.LoggedIn = true
	g.User.ProfileId = 1900000370
	mutex.Unlock()
	defer func() { mutex.Lock(); g.LoggedIn = false; mutex.Unlock() }()

	HandlePacket(idx, []byte(`\ka\\final\`))
	if len(calls) != 1 || calls[0] != (call{1900000370, true}) {
		t.Fatalf("keep-alive-only packet: ffcplay calls %+v, want one keep-alive for the profile", calls)
	}
	if sent := takeSent(idx); len(sent) != 1 || sent[0] != `\ka\\final\` {
		t.Fatalf("ka answer: %q", sent)
	}

	// A packet with a real command is still a non-keep-alive event (once per packet).
	calls = nil
	HandlePacket(idx, []byte(`\ka\\final\\status\1\sesskey\0\statstring\\locstring\\final\`))
	if len(calls) != 1 || calls[0].ka {
		t.Fatalf("packet with a status: ffcplay calls %+v, want one non-keep-alive event", calls)
	}
}
