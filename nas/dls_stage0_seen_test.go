package nas

import (
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"
)

type fakeStage0Store struct {
	mu    sync.Mutex
	calls []stage0Key
	err   error
}

func (f *fakeStage0Store) NoteStage0Seen(userID uint64, gamecd string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, stage0Key{userID, gamecd})
	return f.err
}

func (f *fakeStage0Store) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// Batch 12 audit item E: a boot request with a valid SVCLOC token notes its console once an hour (whatever the boot
// answer is); a request without a valid token notes nothing; a failed write is retried on the next request.
func TestBootNotesStage0Seen(t *testing.T) {
	store := &fakeStage0Store{}
	oldDB, oldNow, oldAsync, oldDir := stage0DB, stage0Now, stage0Async, bootDir
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	stage0DB, stage0Now, stage0Async, bootDir = store, func() time.Time { return now }, func(f func()) { f() }, t.TempDir()
	stage0Mu.Lock()
	stage0Noted = map[stage0Key]time.Time{}
	stage0Mu.Unlock()
	defer func() { stage0DB, stage0Now, stage0Async, bootDir = oldDB, oldNow, oldAsync, oldDir }()

	const uid = 4242
	boot := func(token string) []byte {
		return dlsBoot("NAS:test", map[string][]byte{"action": []byte("boot"), "rhgamecd": []byte("VDEE"),
			"userid": []byte(strconv.Itoa(uid)), "token": []byte(token)})
	}

	if got := boot(dlsIssueToken(uid)); string(got) != "NONE" {
		t.Fatalf("boot with no manifest: %q", got)
	}
	if store.count() != 1 || store.calls[0] != (stage0Key{uid, "VDEE"}) {
		t.Fatalf("first boot: calls %v", store.calls)
	}
	boot(dlsIssueToken(uid))
	now = now.Add(59 * time.Minute)
	boot(dlsIssueToken(uid))
	if store.count() != 1 {
		t.Fatalf("repeat within the hour wrote again: %v", store.calls)
	}
	now = now.Add(2 * time.Minute)
	boot(dlsIssueToken(uid))
	if store.count() != 2 {
		t.Fatalf("after an hour: %v", store.calls)
	}

	boot("not-a-token")
	boot(dlsIssueToken(uid + 1)) // token of another console
	if store.count() != 2 {
		t.Fatalf("unauthenticated boot was noted: %v", store.calls)
	}

	store.err = errors.New("db down")
	now = now.Add(2 * time.Hour)
	boot(dlsIssueToken(uid))
	store.err = nil
	boot(dlsIssueToken(uid))
	if store.count() != 4 {
		t.Fatalf("failed write not retried: %v", store.calls)
	}
}
