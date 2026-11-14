package nas

import (
	"time"
	"wwfc/database"
	"wwfc/logging"
	"wwfc/qr2"

	"github.com/logrusorgru/aurora/v3"
)

// Abandoned FFC matches (ffc-decomp s137-online, NET-35 follow-up): see qr2/leave.go and database/abandon.go.
// AbandonGrace: how long after the first leave the reports of a normally ended battle may still arrive (both consoles
// report at the battle end, before they leave the group; the Nd request can lag a little).
const AbandonGrace = 60 * time.Second

type abandonStore interface {
	StoreAbandon(leaver, stayer uint32, since time.Time) (int64, error)
}

var (
	abandonDB    abandonStore
	abandonAfter = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
)

// setupAbandon wires qr2's first-leave notice to the database (nas and qr2 share the backend process).
func setupAbandon(db abandonStore) {
	abandonDB = db
	qr2.OnFirstLeave = onFirstLeave
}

func onFirstLeave(leaver, stayer uint32, since time.Time) {
	abandonAfter(AbandonGrace, func() { storeAbandon(leaver, stayer, since) })
}

func storeAbandon(leaver, stayer uint32, since time.Time) {
	if abandonDB == nil {
		return
	}
	id, err := abandonDB.StoreAbandon(leaver, stayer, since)
	if err != nil {
		logging.Error("NAS", "abandon: store:", err)
		return
	}
	if id == 0 {
		return // the pair reported (normal end) or nothing to store
	}
	logging.Notice("NAS", "Match result", aurora.Cyan(id), aurora.Cyan("single").String()+":", aurora.Cyan(leaver),
		"left the match group first, no report ->", aurora.BrightGreen("winner "), aurora.Cyan(stayer), "(abandon; loss for",
		aurora.Cyan(leaver), "after the forfeit timeout)")
	logging.Event("match_abandon", map[string]any{"leaver": leaver, "stayer": stayer, "id": id})
}

var _ abandonStore = (*database.Connection)(nil)
