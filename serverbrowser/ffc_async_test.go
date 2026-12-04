package serverbrowser

import (
	"sync/atomic"
	"testing"
	"time"
	"wwfc/common"
	"wwfc/qr2"
)

// startTestHold starts an 8 s held query for pid on connection conn and returns when it was answered.
func startTestHold(t *testing.T, conn uint64, pid string) (sent chan int, h *heldQuery) {
	t.Helper()
	servers, h := ffcPrepare("test", anyFilter(pid))
	if h == nil || len(servers) != 0 {
		t.Fatalf("query for %s not held", pid)
	}
	sent = make(chan int, 1)
	startHeld(conn, h, func(s []map[string]string) { sent <- len(s) })
	return sent, h
}

// Bug B: a held query no longer blocks its connection; the next packet releases it, and its answer is written
// before the next packet is handled.
func TestHeldQueryDoesNotBlockConnection(t *testing.T) {
	setupHold(t, 8000, func() []map[string]string { return nil })
	sent, h := startTestHold(t, 9101, "401")

	start := time.Now()
	HandlePacket(9101, []byte{0x00, 0x03, KeepaliveReply}, "127.0.0.1:5000") // any later request
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("next packet handled after %v, want at once", el)
	}
	select {
	case <-h.done:
	default:
		t.Fatal("next packet handled before the held answer was sent")
	}
	if n := <-sent; n != 0 {
		t.Fatalf("released answer has %d hosts", n)
	}
	if heldNow.Load() != 0 {
		t.Fatalf("heldNow = %d", heldNow.Load())
	}
	CloseConnection(9101)
}

// Bug C: a searcher that is reserved (or reserves) is released at once via the qr2 match-command hook.
func TestHeldQueryReleasedOnReservation(t *testing.T) {
	setupHold(t, 8000, func() []map[string]string { return nil })
	sent, _ := startTestHold(t, 9102, "402")
	start := time.Now()
	qr2.CallMatchCommandHookForTest("402", common.MatchReservation)
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("not released by the reservation hook")
	}
	if el := time.Since(start); el > 300*time.Millisecond {
		t.Fatalf("released after %v", el)
	}
	// another player's reservation does not release it
	sent, h := startTestHold(t, 9103, "403")
	qr2.CallMatchCommandHookForTest("999", common.MatchReservation)
	time.Sleep(50 * time.Millisecond)
	select {
	case <-sent:
		t.Fatal("released by someone else's reservation")
	default:
	}
	releaseConn(9103, true, "test")
	<-h.done
}

// Bug C: a searcher whose own QR2 session shows it is hosting is released at the next poll.
func TestHeldQueryReleasedWhenHosting(t *testing.T) {
	setupHold(t, 8000, func() []map[string]string { return nil })
	var hosting atomic.Bool
	old := sessionDataByPID
	sessionDataByPID = func(pid uint32) (map[string]string, bool) {
		st := "0"
		if hosting.Load() {
			st = "1"
		}
		return map[string]string{"dwc_pid": "404", "dwc_hoststate": st, "numplayers": "1", "maxplayers": "2"}, true
	}
	t.Cleanup(func() { sessionDataByPID = old })

	sent, _ := startTestHold(t, 9104, "404")
	time.Sleep(50 * time.Millisecond)
	select {
	case <-sent:
		t.Fatal("released while still searching")
	default:
	}
	hosting.Store(true)
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("not released after the searcher started hosting")
	}

	// full session also counts
	h := &heldQuery{pid: "405"}
	sessionDataByPID = func(uint32) (map[string]string, bool) {
		return map[string]string{"dwc_hoststate": "2", "numplayers": "2", "maxplayers": "2"}, true
	}
	if !h.hosting() {
		t.Fatal("full session not seen as hosting")
	}
}
