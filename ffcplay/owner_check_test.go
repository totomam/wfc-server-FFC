package ffcplay

import (
	"sync"
	"testing"
	"time"
	"wwfc/database"
)

// Batch 14 ownership checks: the friend-bot add and the login reach the store's owner-check calls (when it has them),
// ordinary friends don't, and nothing happens while the tracker is off.

type ownerStore struct {
	fakeStore
	mu      sync.Mutex
	friends [][2]uint32 // (pid, challenge)
	logins  [][2]uint32 // (pid, presented)
}

func (o *ownerStore) CompleteOwnerCheckFriend(pid, challenge uint32, now time.Time) (int64, string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.friends = append(o.friends, [2]uint32{pid, challenge})
	return 1, "restore", nil
}

func (o *ownerStore) NoteOwnerCheckLogin(pid, presented uint32, now time.Time) (int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.logins = append(o.logins, [2]uint32{pid, presented})
	return 1, nil
}

func TestOwnerCheckHooks(t *testing.T) {
	st := &ownerStore{}
	tr := newTracker()
	tr.now = func() time.Time { return t0 }
	tr.enabled = true
	tr.store = st
	tr.queue = make(chan func(Store), queueSize)

	tr.friend(1000000001, 77, 603000000) // ordinary friend: no check, no link
	tr.friend(1000000001, 77, database.ChallengePIDMin+9)
	tr.login(1000000002, 601783258)
	drain(tr)
	if len(st.friends) != 1 || st.friends[0] != [2]uint32{1000000001, database.ChallengePIDMin + 9} {
		t.Fatal("friend-bot add:", st.friends)
	}
	if len(st.links) != 1 {
		t.Fatal("the link challenge must still be tried:", st.links)
	}
	if len(st.logins) != 1 || st.logins[0] != [2]uint32{1000000002, 601783258} {
		t.Fatal("login:", st.logins)
	}

	// A store without the owner-check calls: the link path still works, the login is a no-op.
	plain := &fakeStore{}
	tr.store = plain
	tr.friend(1000000001, 77, database.ChallengePIDMax)
	tr.login(1000000001, 0)
	drain(tr)
	if len(plain.links) != 1 {
		t.Fatal(plain.links)
	}

	// Off: nothing queued.
	tr.store = st
	tr.enabled = false
	tr.login(1000000003, 0)
	tr.friend(1000000003, 1, database.ChallengePIDMin)
	if len(tr.queue) != 0 {
		t.Fatal("queued while off")
	}
}
