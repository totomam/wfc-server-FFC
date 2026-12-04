package serverbrowser

import (
	"encoding/binary"
	"os"
	"sync"
	"testing"
	"time"
	"wwfc/common"
)

// listRequest builds a SERVER_LIST_REQUEST packet (length-prefixed) as the DS sends it.
func listRequest(filter, fields string) []byte {
	b := []byte{0, 0, ServerListRequest, 1, 3, 0, 0, 0, 0}
	b = append(b, "dental2ds\x00dental2ds\x00"...)
	b = append(b, "ABCDEFGH"...) // challenge
	b = append(b, filter+"\x00"...)
	b = append(b, fields+"\x00"...)
	b = binary.BigEndian.AppendUint32(b, 0)
	binary.BigEndian.PutUint16(b, uint16(len(b)))
	return b
}

// Ops review (hold_empty_ms): two list requests pipelined in one TCP read. The first is held (empty Battle with
// Anyone answer); the second must not be answered before it: the held answer is released and sent first, so
// answers keep request order. (Before, releaseConn ran once per packet, ahead of both requests, and the second
// answer went out while the first was still held.)
func TestPipelinedRequestsKeepOrder(t *testing.T) {
	wd, _ := os.Getwd()
	if err := os.Chdir(".."); err != nil { // game_list.tsv
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	setupHold(t, 8000, func() []map[string]string { return nil })

	var mu sync.Mutex
	var order []string
	old := sendPacket
	sendPacket = func(_ string, _ uint64, data []byte) error {
		mu.Lock()
		defer mu.Unlock()
		// The two requests ask for different field lists, so their answers differ in length.
		if len(data) > 60 {
			order = append(order, "held")
		} else {
			order = append(order, "second")
		}
		return nil
	}
	t.Cleanup(func() { sendPacket = old })

	held := listRequest(anyFilter("601"), `\hostname\numplayers\maxplayers\dwc_pid\dwc_mtype\dwc_mver\dwc_hoststate\dwc_suspend`)
	second := listRequest("dwc_pid = 602", `\a`)
	start := time.Now()
	HandlePacket(9201, append(held, second...), "127.0.0.1:5000")
	if el := time.Since(start); el > time.Second {
		t.Fatalf("handled after %v", el)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	got := append([]string{}, order...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "held" || got[1] != "second" {
		t.Fatalf("answer order %v, want [held second]", got)
	}
	CloseConnection(9201)
	_ = common.MaybeUnused
}

// Ops review nit: a profile with two server-browser connections holding a query on each: a reservation releases
// both, not only the newest.
func TestReleasePidReleasesEveryConnection(t *testing.T) {
	setupHold(t, 8000, func() []map[string]string { return nil })
	sent1, h1 := startTestHold(t, 9211, "611")
	sent2, h2 := startTestHold(t, 9212, "611")
	releasePid("611", "test")
	for i, s := range []chan int{sent1, sent2} {
		select {
		case <-s:
		case <-time.After(time.Second):
			t.Fatalf("query %d not released", i+1)
		}
	}
	<-h1.done
	<-h2.done
	heldMu.Lock()
	n := len(heldByPid)
	heldMu.Unlock()
	if n != 0 {
		t.Fatalf("heldByPid has %d entries after both answers", n)
	}
}
