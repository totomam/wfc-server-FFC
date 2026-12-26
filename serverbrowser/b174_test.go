package serverbrowser

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// Batch 174: a search names each field once, and at most 255 of them.
func TestB174FieldList(t *testing.T) {
	wd, _ := os.Getwd()
	if err := os.Chdir(".."); err != nil { // game_list.tsv
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	size := 0
	old := sendPacket
	sendPacket = func(_ string, _ uint64, data []byte) error { size = len(data); return nil }
	t.Cleanup(func() { sendPacket = old })
	ask := func(fields string) int {
		size = 0
		handleServerListRequest("TEST", 9301, "127.0.0.1:5000", listRequest("dwc_pid = 603", fields))
		if size == 0 {
			t.Fatal("no answer")
		}
		return size
	}
	many := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, `\%03x`, i)
		}
		return b.String()
	}
	one := ask(`\dwc_mtype\numplayers`)
	if got := ask(strings.Repeat(`\dwc_mtype\numplayers`, 100)); got != one {
		t.Errorf("repeated fields: %d bytes, want %d", got, one)
	}
	if a, b := ask(many(255)), ask(many(900)); a != b || a <= ask(many(254)) {
		t.Errorf("255 fields: %d bytes, 900 fields: %d", a, b)
	}
}
