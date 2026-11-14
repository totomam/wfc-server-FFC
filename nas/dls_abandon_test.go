package nas

import (
	"testing"
	"time"
	"wwfc/qr2"
)

type fakeAbandon struct {
	calls [][2]uint32
	id    int64
}

func (f *fakeAbandon) StoreAbandon(leaver, stayer uint32, since time.Time) (int64, error) {
	f.calls = append(f.calls, [2]uint32{leaver, stayer})
	return f.id, nil
}

// s137: qr2's first-leave notice reaches the store after AbandonGrace (normal-end reports land first).
func TestAbandonWiring(t *testing.T) {
	f := &fakeAbandon{id: 7}
	var delay time.Duration
	abandonAfter = func(d time.Duration, fn func()) { delay = d; fn() }
	defer func() {
		abandonAfter = func(d time.Duration, fn func()) { time.AfterFunc(d, fn) }
		qr2.OnFirstLeave = nil
		abandonDB = nil
	}()
	setupAbandon(f)
	qr2.OnFirstLeave(6002, 6001, time.Now())
	if delay != AbandonGrace || len(f.calls) != 1 || f.calls[0] != [2]uint32{6002, 6001} {
		t.Fatal(delay, f.calls)
	}
}
