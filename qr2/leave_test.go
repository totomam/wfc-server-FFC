package qr2

import (
	"strconv"
	"testing"
	"time"
)

// s137 NET-35 follow-up: the first player to leave a 2-player dental2ds group is reported (leaver, stayer, group
// creation time), but only once NATNEG actually succeeded between the pair - otherwise they were grouped but never
// really connected, so there's no battle to have abandoned. The second leave, other games and bigger groups are
// not reported, and neither is a removal that isn't really the player leaving (abandonEligible = false).
func TestFirstLeave(t *testing.T) {
	type ev struct{ leaver, stayer uint32 }
	got := make(chan ev, 4)
	OnFirstLeave = func(l, s uint32, since time.Time) { got <- ev{l, s} }
	defer func() { OnFirstLeave = nil }()
	mk := func(game string, pids ...string) (*Group, []*Session) {
		g := &Group{GroupName: "LEAVE" + game, GameName: game, CreateTime: time.Now(), players: map[*Session]bool{}}
		var ss []*Session
		for i, p := range pids {
			s := &Session{Data: map[string]string{"dwc_pid": p, "+joinindex": strconv.Itoa(i)}, groupPointer: g}
			g.players[s] = true
			ss = append(ss, s)
		}
		g.server = ss[0]
		mutex.Lock()
		groups[g.GroupName] = g
		mutex.Unlock()
		return g, ss
	}
	// markConnected records a's own view that NATNEG succeeded connecting to b (ProcessNATNEGReport/TellAddr do
	// this on both sides, but noteFirstLeave only ever checks the stayer's side).
	markConnected := func(a, b *Session) {
		a.Data["+conn_"+b.Data["+joinindex"]] = "2"
	}
	wait := func() (ev, bool) {
		select {
		case e := <-got:
			return e, true
		case <-time.After(300 * time.Millisecond):
			return ev{}, false
		}
	}

	_, ss := mk("dental2ds", "6001", "6002")
	markConnected(ss[0], ss[1]) // the stayer's record of having connected to the leaver
	mutex.Lock()
	ss[1].removeFromGroup(true) // the guest drops mid-battle
	mutex.Unlock()
	if e, ok := wait(); !ok || e != (ev{6002, 6001}) {
		t.Fatal("first leave", e, ok)
	}

	mutex.Lock()
	ss[0].removeFromGroup(true) // the stayer leaves after: not a first leave
	mutex.Unlock()
	if e, ok := wait(); ok {
		t.Fatal("second leave reported", e)
	}

	_, ss = mk("mariokartwii", "6003", "6004")
	markConnected(ss[0], ss[1])
	mutex.Lock()
	ss[0].removeFromGroup(true)
	mutex.Unlock()
	if e, ok := wait(); ok {
		t.Fatal("other game reported", e)
	}

	_, ss = mk("dental2ds", "6005", "6006", "6007")
	markConnected(ss[0], ss[2])
	markConnected(ss[1], ss[2])
	mutex.Lock()
	ss[2].removeFromGroup(true)
	mutex.Unlock()
	if e, ok := wait(); ok {
		t.Fatal("3-player group reported", e)
	}

	// NET-35 fix: grouped but NATNEG never succeeded - e.g. the cookie push that starts the host's NATNEG never
	// arrived - so this was never a real battle to abandon.
	_, ss = mk("dental2ds", "6008", "6009")
	mutex.Lock()
	ss[1].removeFromGroup(true)
	mutex.Unlock()
	if e, ok := wait(); ok {
		t.Fatal("reported despite NATNEG never succeeding", e)
	}

	// NET-35 fix: a challenge timeout or session replacement isn't the player leaving a match.
	_, ss = mk("dental2ds", "6010", "6011")
	markConnected(ss[0], ss[1])
	mutex.Lock()
	ss[1].removeFromGroup(false) // e.g. qr2/challenge.go or a session replacement in setProfileID
	mutex.Unlock()
	if e, ok := wait(); ok {
		t.Fatal("reported for an abandon-ineligible removal", e)
	}
}
