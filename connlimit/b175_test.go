package connlimit

import (
	"strconv"
	"testing"
)

// All addresses together have a cap for each server; a released connection makes room again.
func TestMaxPerServer(t *testing.T) {
	reset := func() { counts, totals = map[string]map[string]int{}, map[string]int{} }
	reset()
	t.Cleanup(reset)
	for i := 0; i < MaxPerServer; i++ {
		if !Acquire("gpcm", strconv.Itoa(i)) {
			t.Fatal("refused connection", i+1)
		}
	}
	if Acquire("gpcm", "new") || !Full("gpcm") || Full("gpsp") {
		t.Fatal("over the cap")
	}
	if !Acquire("gpsp", "new") {
		t.Fatal("another server has its own cap")
	}
	Release("gpcm", "unknown") // gives nothing back
	if Acquire("gpcm", "new") {
		t.Fatal("a release without a connection made room")
	}
	Release("gpcm", "0")
	if !Acquire("gpcm", "new") {
		t.Fatal("no room after a release")
	}
}
