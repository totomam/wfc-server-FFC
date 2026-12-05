package nas

import (
	"errors"
	"wwfc/database"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// lockdownDB is the NAS pool (set in StartServer).
var lockdownDB *database.Connection

// nasConsoleHasProfile is lockdownDB.ConsoleHasProfile; tests replace it.
var nasConsoleHasProfile = func(userID uint64) (bool, error) {
	if lockdownDB == nil {
		return false, errors.New("no database")
	}
	return lockdownDB.ConsoleHasProfile(userID)
}

// lockdownAdmits: while the lockdown is on (ffclockdown), only consoles that already have a profile get in. A
// database error refuses too: the switch exists for an abuse wave, so it fails closed.
func lockdownAdmits(moduleName string, userID uint64) bool {
	known, err := nasConsoleHasProfile(userID)
	if err != nil {
		logging.Error(moduleName, "Lockdown: could not check console", aurora.Cyan(userID), "- refusing:", err)
		return false
	}
	if !known {
		logging.Warn(moduleName, "Lockdown: refused login from a new console", aurora.Cyan(userID), "(lockdownNewConsoles is on)")
		return false
	}
	return true
}
