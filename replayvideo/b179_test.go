package replayvideo

import (
	"testing"
	"time"
)

// "done" can be said again for a while, with the same code only and without a new end.
func TestDoneAgain(t *testing.T) {
	s, _, c := testStore(t)
	_, _, _ = s.Request("p1", entry(1))
	j := take(t, s, 1)
	good := movie(100)
	if _, err := putPiece(s, j, "gaps", 0, len(good), good); err != nil {
		t.Fatal(err)
	}
	if st, ok := s.Making(j.Key); !ok || st.Sums["gaps"] != sum(good) {
		t.Errorf("no SHA-256 of the finished file: %+v", st)
	}
	end, err := s.Done(j.Key, j.Code)
	if err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(doneAgain - time.Second)
	if again, err := s.Done(j.Key, j.Code); err != nil || !again.Equal(end) {
		t.Error(again, end, err)
	}
	for _, code := range []string{"", "x"} {
		if _, err := s.Done(j.Key, code); err != ErrLease {
			t.Errorf("with the code %q: %v", code, err)
		}
	}
	if m, ok := s.Making(j.Key); !ok || m.State != Ready || m.Code != j.Code {
		t.Error(m.State, ok)
	}
	c.t = c.t.Add(2 * time.Second)
	if _, err := s.Done(j.Key, j.Code); err != ErrLease {
		t.Error("too late:", err)
	}
	if _, ok := s.Making(j.Key); ok {
		t.Error("the code still works")
	}
}
