package qr2

import (
	"testing"
	"time"
)

// s137 NET-35 follow-up: the first player to leave a 2-player dental2ds group is reported (leaver, stayer, group
// creation time); the second leave, other games and bigger groups are not.
func TestFirstLeave(t *testing.T) {
	type ev struct{ leaver, stayer uint32 }
	got := make(chan ev, 4)
	OnFirstLeave = func(l, s uint32, since time.Time) { got <- ev{l, s} }
	defer func() { OnFirstLeave = nil }()
	mk := func(game string, pids ...string) (*Group, []*Session) {
		g := &Group{GroupName: "LEAVE" + game, GameName: game, CreateTime: time.Now(), players: map[*Session]bool{}}
		var ss []*Session
		for _, p := range pids {
			s := &Session{Data: map[string]string{"dwc_pid": p}, groupPointer: g}
			g.players[s] = true
			ss = append(ss, s)
		}
		g.server = ss[0]
		mutex.Lock()
		groups[g.GroupName] = g
		mutex.Unlock()
		return g, ss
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
	mutex.Lock()
	ss[1].removeFromGroup() // the guest drops mid-battle
	mutex.Unlock()
	if e, ok := wait(); !ok || e != (ev{6002, 6001}) {
		t.Fatal("first leave", e, ok)
	}
	mutex.Lock()
	ss[0].removeFromGroup() // the stayer leaves after: not a first leave
	mutex.Unlock()
	if e, ok := wait(); ok {
		t.Fatal("second leave reported", e)
	}
	_, ss = mk("mariokartwii", "6003", "6004")
	mutex.Lock()
	ss[0].removeFromGroup()
	mutex.Unlock()
	if e, ok := wait(); ok {
		t.Fatal("other game reported", e)
	}
	_, ss = mk("dental2ds", "6005", "6006", "6007")
	mutex.Lock()
	ss[2].removeFromGroup()
	mutex.Unlock()
	if e, ok := wait(); ok {
		t.Fatal("3-player group reported", e)
	}
}
