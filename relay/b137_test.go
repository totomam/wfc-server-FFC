package relay

import (
	"testing"
	"time"
)

// A Nack is answered at once; the same request again is not until nackAgain is over, and one request gets nackMax messages.
func TestNackResendLimit(t *testing.T) {
	old := time.Now().Add(-time.Minute)
	l := &link{r: &Relay{}}
	for i := 0; i < 200; i++ {
		l.pending = append(l.pending, &outMsg{seq: uint16(i), data: make([]byte, 20), firstSent: old, lastSent: time.Now()})
	}
	ask := func(lo, hi uint16) int {
		var out []outPacket
		l.resendRange(&out, lo, hi)
		return len(out)
	}
	if n := ask(7, 7); n != 1 {
		t.Errorf("a lost message just sent: %d resent, want 1", n)
	}
	if n := ask(7, 7); n != 0 {
		t.Errorf("the same one again: %d resent", n)
	}
	if n := ask(8, 9); n != 2 {
		t.Errorf("two others: %d resent, want 2", n)
	}
	if n := ask(0, 199); n != nackMax-3 {
		t.Errorf("everything: %d resent, want %d", n, nackMax-3)
	}
	if n := ask(0, 199); n != 0 {
		t.Errorf("everything again: %d resent", n)
	}
	l.nackFrom = l.nackFrom.Add(-nackAgain) // later
	for _, m := range l.pending {
		m.nackSent = m.nackSent.Add(-nackAgain)
	}
	if n := ask(7, 7); n != 1 {
		t.Errorf("asked again later: %d resent, want 1", n)
	}
}
