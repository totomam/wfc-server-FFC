package ffcplay

import (
	"sync"
	"testing"
	"time"
	"wwfc/database"
)

// recordFileStore is fakeStore plus the batch 89 record-file update.
type recordFileStore struct {
	fakeStore
	rmu     sync.Mutex
	updates []string
}

func (f *recordFileStore) SetBattleRecordFile(cookie, a, b uint32, file string, vanished uint32) (int64, error) {
	f.rmu.Lock()
	defer f.rmu.Unlock()
	f.updates = append(f.updates, file)
	return 1, nil
}

func newRecordTracker() (*tracker, *recordFileStore, *time.Time) {
	st := &recordFileStore{}
	tr, now := newTestTracker(&st.fakeStore)
	tr.store = st
	return tr, st, now
}

// Batch 89: natneg's relay decision, cookie and the relay record reach the battle row; a record written after the row
// is queued updates it through the write queue; a record of another session (other cookie) does not land on the open one.
func TestBattleRelayColumns(t *testing.T) {
	tr, st, now := newRecordTracker()
	const host, guest = 600000206, 600000203
	tr.reservedWith(host, guest, 3, database.BattleOrigin{})
	tr.natnegRelay(guest, host, 0xabc, database.RelayStateFallback, "relay connection not up in time")
	tr.natnegResult(0, host, guest, 1)
	tr.recordWritten(0xdef, host, guest, "other.jsonl.gz", 0) // not this session's cookie: queued as an update
	tr.recordWritten(0xabc, guest, host, "20261220-040123_600000206_600000203.jsonl.gz", 0)
	*now = now.Add(20 * time.Second)
	tr.status(host, "1")
	drain(tr)
	if len(st.battles) != 1 {
		t.Fatal(st.battles)
	}
	b := st.battles[0]
	if b.NatnegCookie != 0xabc || b.RelayState != database.RelayStateFallback || b.FallbackWhy != "relay connection not up in time" ||
		b.RecordFile != "20261220-040123_600000206_600000203.jsonl.gz" {
		t.Fatalf("%+v", b)
	}
	if len(st.updates) != 1 || st.updates[0] != "other.jsonl.gz" {
		t.Fatal(st.updates)
	}

	// Ended before the relay wrote its record: the file comes as an update, after the INSERT.
	tr.reservedWith(5, 6, 3, database.BattleOrigin{})
	tr.natnegRelay(5, 6, 77, database.RelayStateRelayed, "ignored for relayed")
	tr.closed(6)
	tr.recordWritten(77, 5, 6, "late.jsonl.gz", 0)
	drain(tr)
	if b := st.battles[1]; b.RelayState != database.RelayStateRelayed || b.FallbackWhy != "" || b.RecordFile != "" || b.NatnegCookie != 77 {
		t.Fatalf("%+v", b)
	}
	if len(st.updates) != 2 || st.updates[1] != "late.jsonl.gz" {
		t.Fatal(st.updates)
	}

	// A new NATNEG attempt for the same reservation replaces the decision (and drops a file of the old cookie).
	tr.reservedWith(7, 8, 3, database.BattleOrigin{})
	tr.natnegRelay(7, 8, 1, database.RelayStateRelayed, "")
	tr.recordWritten(1, 7, 8, "first.jsonl.gz", 0)
	tr.natnegRelay(7, 8, 2, database.RelayStateNotSelected, "")
	tr.closed(7)
	// No battle open: nothing (bot matches, recording off).
	tr.natnegRelay(9, 10, 3, database.RelayStateNone, "")
	drain(tr)
	if b := st.battles[2]; b.RelayState != database.RelayStateNotSelected || b.NatnegCookie != 2 || b.RecordFile != "" {
		t.Fatalf("%+v", b)
	}
	if len(st.battles) != 3 {
		t.Fatal(len(st.battles))
	}
}

// Batch 89: Battle with Anyone over QR2: the origin flags come from the installed lookup, a repeated RESV_OK before
// NATNEG does not restart the battle, the match type is kept.
func TestReservedAnyone(t *testing.T) {
	tr, st, now := newRecordTracker()
	calls := 0
	SetOriginLookup(func(a, b uint32) database.BattleOrigin {
		calls++
		return database.BattleOrigin{SameNetwork: a == 11 && b == 12}
	})
	t.Cleanup(func() { SetOriginLookup(nil) })
	tr.reservedAnyone(11, 12, database.MTypeAnyone)
	*now = now.Add(2 * time.Second)
	tr.reservedAnyone(11, 12, database.MTypeAnyone) // a repeat: kept, not superseded
	if b := tr.battles[[2]uint32{11, 12}]; b == nil || !b.b.ReservedAt.Equal(t0) {
		t.Fatal("repeat restarted the battle")
	}
	tr.natnegResult(0, 12, 11, 1)
	*now = now.Add(5 * time.Minute)
	tr.closed(12)
	drain(tr)
	if len(st.battles) != 1 || calls != 2 {
		t.Fatal(st.battles, calls)
	}
	if b := st.battles[0]; b.MType != database.MTypeAnyone || !b.SameNetwork || b.SameConsole || b.HostPID != 11 || b.GuestPID != 12 ||
		!b.Connected || b.EndReason != "disconnect" {
		t.Fatalf("%+v", b)
	}

	// Off: no lookup, no battle.
	tr.enabled = false
	tr.reservedAnyone(13, 14, database.MTypeAnyone)
	if calls != 2 || len(tr.battles) != 0 {
		t.Fatal("recorded while off", calls)
	}
}
