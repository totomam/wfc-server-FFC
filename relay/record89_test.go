package relay

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"wwfc/relay/xplay"
)

// Batch 89: a written record is handed to the battle record (ffcplay) with its session cookie, both profile ids and the
// file name it was written under; a battle bot match and a record that was not written are not.
func TestRecordWrittenHook(t *testing.T) {
	dir := t.TempDir()
	oldDir, oldHook := RecordDir, recordWritten
	type call struct {
		cookie, a, b uint32
		file         string
	}
	var calls []call
	RecordDir = dir
	recordWritten = func(cookie, a, b uint32, file string, _ uint32) { calls = append(calls, call{cookie, a, b, file}) }
	t.Cleanup(func() { RecordDir, recordWritten = oldDir, oldHook })

	start := time.Date(2026, 12, 20, 4, 1, 23, 0, time.UTC)
	rc := &recorder{start: start, pids: [2]uint32{600000206, 600000203}, regs: [2]xplay.Region{xplay.US, xplay.US}, endLeg: -1, dialLeg: -1,
		connected: true, cookie: 0xabcdef}
	rc.finish(start.Add(time.Minute))
	want := "20261220-040123_600000206_600000203.jsonl.gz"
	if len(calls) != 1 || calls[0] != (call{0xabcdef, 600000206, 600000203, want}) {
		t.Fatal(calls)
	}
	if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
		t.Fatal("the hook's name is not the written file:", err)
	}

	bot := &recorder{start: start.Add(time.Hour), pids: [2]uint32{600000206, 999000001}, endLeg: -1, dialLeg: -1, connected: true, cookie: 5, bot: 999000001}
	bot.finish(start.Add(2 * time.Hour))
	never := &recorder{start: start, pids: [2]uint32{1, 2}, endLeg: -1, dialLeg: -1, cookie: 6} // never connected: no file
	never.finish(start.Add(time.Minute))
	RecordDir = filepath.Join(dir, "missing", "\x00bad") // write fails
	failed := &recorder{start: start, pids: [2]uint32{3, 4}, endLeg: -1, dialLeg: -1, connected: true, cookie: 7}
	failed.finish(start.Add(time.Minute))
	if len(calls) != 1 {
		t.Fatal("hook called for a bot match, an unwritten or a failed record:", calls)
	}
}

// Batch 89: the why of a pair's fallback mark is kept for its next battle record while the mark lasts.
func TestFallbackWhy(t *testing.T) {
	resetFallback()
	t.Cleanup(resetFallback)
	if FallbackWhy(1, 2) != "" {
		t.Fatal("unmarked pair has a why")
	}
	MarkDirect(1, 2, "natneg reported a failed relayed connection")
	if FallbackWhy(2, 1) != "natneg reported a failed relayed connection" {
		t.Fatal(FallbackWhy(2, 1))
	}
	fallbackMu.Lock()
	fallbackUntil[pairKey(1, 2)] = time.Now().Add(-time.Second)
	fallbackMu.Unlock()
	if DirectFallback(1, 2) || FallbackWhy(1, 2) != "" {
		t.Fatal("expired mark keeps its why")
	}
}
