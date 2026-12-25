package ffccollect

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

type checkStore struct {
	fakeStore
	cm   sync.Mutex
	rows []formNote
	odd  bool
}

func (s *checkStore) NoteConsoleLogin(userID uint64, check []byte, kind string, at time.Time) (bool, error) {
	s.cm.Lock()
	defer s.cm.Unlock()
	s.rows = append(s.rows, formNote{userID, check, kind, at})
	return !s.odd, nil
}

func TestConsoleCheck(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	cl := newCollector()
	st := &checkStore{}
	cl.now = func() time.Time { return now }
	cl.enabled, cl.store, cl.queue = true, st, make(chan func(Store), 100)
	drain := func() {
		for len(cl.queue) > 0 {
			(<-cl.queue)(st)
		}
	}
	login := func(challenge string, user uint64, field, dev string) {
		cl.noteForm(challenge, user, []byte(field), dev, "key")
		cl.loginDone(challenge, user, 1900000001)
		drain()
	}
	login("a", 11, "one", "melonDS")
	login("b", 11, "one", "Sam's DS")
	login("c", 11, "two", "Delta")
	login("d", 12, "one", "x")
	if len(st.rows) != 4 {
		t.Fatalf("%d rows", len(st.rows))
	}
	r := st.rows
	if !bytes.Equal(r[0].check, r[1].check) || bytes.Equal(r[0].check, r[2].check) || bytes.Equal(r[0].check, r[3].check) || len(r[0].check) != 16 {
		t.Fatalf("check values %v", r)
	}
	if r[0].kind != "melonDS" || r[1].kind != "other" || r[2].kind != "Delta" {
		t.Fatalf("kinds %q %q %q: a console's nickname is never kept", r[0].kind, r[1].kind, r[2].kind)
	}
	// Not counted: a login that never completes, another console's challenge, one used twice, one that took too long, no key,
	// no field.
	cl.noteForm("e", 13, []byte("one"), "", "key")
	cl.loginDone("nothing", 13, 1)
	cl.loginDone("e", 14, 1)
	cl.loginDone("e", 13, 1)
	cl.noteForm("f", 13, []byte("one"), "", "key")
	now = now.Add(formWait + time.Second)
	cl.loginDone("f", 13, 1)
	login("g", 13, "", "")
	cl.noteForm("h", 13, []byte("one"), "", "")
	cl.loginDone("h", 13, 1)
	drain()
	if len(st.rows) != 4 || len(cl.forms) != 0 {
		t.Fatalf("%d rows, %d waiting", len(st.rows), len(cl.forms))
	}
	// Forms without a login can't pile up, and old ones make room.
	for i := 0; i < maxForms+50; i++ {
		cl.noteForm(string(rune(i))+"x", uint64(i), []byte("one"), "", "key")
	}
	if len(cl.forms) != maxForms {
		t.Fatalf("%d forms", len(cl.forms))
	}
	now = now.Add(formWait + time.Second)
	cl.noteForm("new", 1, []byte("one"), "", "key")
	if len(cl.forms) != 1 {
		t.Fatalf("%d forms after the old ones ran out", len(cl.forms))
	}
	cl.enabled = false
	cl.noteForm("off", 1, []byte("one"), "", "key")
	if len(cl.forms) != 1 {
		t.Fatal("kept while switched off")
	}
}
