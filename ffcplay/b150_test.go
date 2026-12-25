package ffcplay

import (
	"testing"
	"wwfc/database"
)

// Batch 150: the console that vanished left, even when the other player's connection ended first.
func TestVanishedConsoleLeft(t *testing.T) {
	for name, c := range map[string]struct {
		vanished uint32
		stats    bool
		want     string
	}{"guest vanished": {6, true, "guest"}, "host vanished": {5, true, "host"}, "nobody": {0, true, "host"}, "stats off": {6, false, ""}} {
		tr, st, _ := newRecordTracker()
		tr.stats = c.stats
		tr.reservedWith(5, 6, 3, database.BattleOrigin{})
		tr.natnegRelay(5, 6, 77, database.RelayStateRelayed, "")
		tr.natnegResult(0, 5, 6, 1)
		tr.recordWritten(77, 5, 6, "x.jsonl.gz", c.vanished)
		tr.closed(5) // the host waited, gave up and left first
		drain(tr)
		if len(st.battles) != 1 || st.battles[0].WhoLeft != c.want {
			t.Errorf("%s: %+v", name, st.battles)
		}
	}
	// The mark belongs to one session: a new attempt for the same reservation starts clean.
	tr, st, _ := newRecordTracker()
	tr.stats = true
	tr.reservedWith(5, 6, 3, database.BattleOrigin{})
	tr.natnegRelay(5, 6, 1, database.RelayStateRelayed, "")
	tr.recordWritten(1, 5, 6, "first.jsonl.gz", 6)
	tr.natnegRelay(5, 6, 2, database.RelayStateRelayed, "")
	tr.closed(5)
	drain(tr)
	if len(st.battles) != 1 || st.battles[0].WhoLeft != "host" {
		t.Errorf("mark of an older session: %+v", st.battles)
	}
}
