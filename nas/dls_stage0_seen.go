package nas

import (
	"sync"
	"time"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Stage-0 patch status (batch 12 audit item E, database/stage0_seen.go): every "boot" request comes from the patched
// ROM, so dlsBoot notes its console here, like ffcplay.NoteDevice notes the device kind at NAS login. Only a userid
// whose SVCLOC token checks out (dlsUser, NET-10) is noted, so a forged request can't mark someone else's console.
//
// The write never delays the boot answer: it runs in the background on the bounded Nd pool, at most once an hour per
// console and game (the in-memory map below; the database repeats the same rule). The lines logged here use the plain
// "NAS" module, not the request's module name, which carries the client address: nothing about this is ever logged or
// stored with an IP.

type stage0Store interface {
	NoteStage0Seen(userID uint64, gamecd string) error
}

var stage0DB stage0Store // set by StartServer (nil = off, e.g. in tests that don't set it)

const (
	stage0NoteEvery = time.Hour
	stage0NotedMax  = 50000 // consoles remembered at once; beyond it (after pruning) new ones wait for the next hour
)

type stage0Key struct {
	userID uint64
	gamecd string
}

var (
	stage0Mu    sync.Mutex
	stage0Noted = map[stage0Key]time.Time{}
	stage0Now   = time.Now
	// stage0Async runs the database write; tests replace it to run inline.
	stage0Async = func(f func()) { go f() }
)

func noteStage0(fields map[string][]byte) {
	db := stage0DB
	if db == nil {
		return
	}
	userID, ok := dlsUser(fields)
	if !ok {
		return
	}
	key := stage0Key{userID: userID, gamecd: string(fields["rhgamecd"])} // validated by handleDownloadEndpoint
	now := stage0Now()

	stage0Mu.Lock()
	if t, seen := stage0Noted[key]; seen && now.Sub(t) < stage0NoteEvery {
		stage0Mu.Unlock()
		return
	}
	if len(stage0Noted) >= stage0NotedMax {
		for k, t := range stage0Noted {
			if now.Sub(t) >= stage0NoteEvery {
				delete(stage0Noted, k)
			}
		}
		if len(stage0Noted) >= stage0NotedMax {
			stage0Mu.Unlock()
			return
		}
	}
	stage0Noted[key] = now
	stage0Mu.Unlock()

	stage0Async(func() {
		if err := db.NoteStage0Seen(key.userID, key.gamecd); err != nil {
			logging.Error("NAS", "Stage-0 patch status not saved for player", aurora.Cyan(bootPlayerTag(fields)).String()+":", err)
			stage0Mu.Lock()
			if stage0Noted[key].Equal(now) {
				delete(stage0Noted, key) // the next boot request tries again
			}
			stage0Mu.Unlock()
		}
	})
}
