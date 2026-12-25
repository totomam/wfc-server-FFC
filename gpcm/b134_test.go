package gpcm

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/logging"
)

var b134Events atomic.Int32
var b134Register = func() bool {
	logging.RegisterEventCallback([]string{"gpcm_returned_error"}, func(string, map[string]any) { b134Events.Add(1) })
	return true
}()

// The limits are on commands, not only on packets: what a console sends at login passes, a packet full of commands closes
// the connection before any of them is handled, and only the first errors of an address are stored.
func TestCommandLimits(t *testing.T) {
	_ = b134Register
	startFakeFrontend(t)
	ffclimit.Reset()
	defer ffclimit.Reset()
	open := func(index uint64) *GameSpySession {
		g := &GameSpySession{ModuleName: "test", ConnIndex: index, LoggedIn: true, GameName: ffcGameName, RemoteAddr: "192.0.2.134:4000",
			User: database.User{ProfileId: 1900000934, UserId: 4242, GsbrCode: "VDEEJ"}}
		mutex.Lock()
		sessionsByConnIndex[index] = g
		mutex.Unlock()
		t.Cleanup(func() { mutex.Lock(); delete(sessionsByConnIndex, index); mutex.Unlock() })
		return g
	}
	const one = `\ka\\final\`
	open(801341)
	HandlePacket(801341, []byte(strings.Repeat(one, maxCommandsPerPacket)))
	if wasClosed(801341) || len(takeSent(801341)) == 0 {
		t.Fatal("a packet with the most commands allowed was refused")
	}
	open(801342)
	HandlePacket(801342, []byte(strings.Repeat(one, maxCommandsPerPacket+1)))
	if !wasClosed(801342) || len(takeSent(801342)) != 0 {
		t.Fatal("one command more was handled")
	}
	// Many packets below that limit: the address runs out of commands.
	open(801343)
	for i := 0; i < 10 && !wasClosed(801343); i++ {
		HandlePacket(801343, []byte(strings.Repeat(one, maxCommandsPerPacket)))
	}
	if !wasClosed(801343) {
		t.Error("2000 commands at once from one address")
	}

	ffclimit.Reset()
	g := open(801344)
	before := b134Events.Load()
	for i := 0; i < 100; i++ {
		g.errorEvent(map[string]any{})
	}
	for i := 0; i < 100 && b134Events.Load() < before+20; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if n := b134Events.Load() - before; n != 20 {
		t.Errorf("%d of 100 errors stored, want 20", n)
	}
}
