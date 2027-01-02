package gpcm

import (
	"strconv"
	"wwfc/battlebot"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

func (g *GameSpySession) getProfile(command common.GameSpyCommand) {
	g.lookedUp = true
	strProfileId := command.OtherValues["profileid"]
	profileId, err := strconv.ParseUint(strProfileId, 10, 32)
	if err != nil {
		// There was an error getting profile info.
		g.replyError(ErrGetProfile)
		return
	}

	logging.Info(g.ModuleName, "Looking up the profile of", aurora.Cyan(profileId).String())

	user := database.User{}
	locstring := ""

	mutex.Lock()
	if g.isActiveBotFor(uint32(profileId)) && len(g.User.GsbrCode) >= 4 {
		// Batch 83: a battle bot has no users row; it is shown with the asker's own game code, like any friend.
		mutex.Unlock()
		user = database.User{ProfileId: uint32(profileId), GsbrCode: g.User.GsbrCode}
		locstring = "MO=1:NAME=" + battlebot.SeatNameFor(g.User.ProfileId, uint32(profileId), g.GameCode == ffcmatch.GameCodeJP)
	} else if g.GameName == ffcGameName && uint32(profileId) != g.User.ProfileId && !hasFriend(uint32(profileId), g.User.ProfileId) {
		// Batch 176: the game looks up its own profile and friends who are online and have it on their list.
		mutex.Unlock()
		logging.Info(g.ModuleName, "Not a friend:", aurora.Cyan(profileId), "- lookup cancelled (0x0901)")
		g.cancelLookup(command)
		return
	} else if session, ok := sessions[uint32(profileId)]; ok && session.LoggedIn {
		locstring = ffcNameFor(g.GameCode, session.LocString)
		user = session.User
		mutex.Unlock()
	} else {
		mutex.Unlock()
		user, ok = getProfileFromDB(uint32(profileId))
		if !ok || len(user.GsbrCode) < 4 {
			// Batch 37 (decomp of the game's GP error handling): any GP error but 0x0603, 0x0901 and 0x0B01 makes the
			// DS drop its connection (91010), and ErrGetProfileBadProfile (0x0A01) did that for a friend code in the
			// roster that has no profile here. 0x0901 carrying the request's \id\ makes the game cancel the lookup
			// quietly; without the id it is never cancelled, and an empty \pi\ would read as a blank-named success.
			logging.Info(g.ModuleName, "No profile", aurora.Cyan(profileId), "- lookup cancelled (0x0901)")
			g.cancelLookup(command)
			return
		}
	}

	if user.ProfileId == g.User.ProfileId {
		g.WriteBuffer += common.CreateGameSpyMessage(common.GameSpyCommand{
			Command:      "pi",
			CommandValue: "",
			OtherValues: map[string]string{
				"profileid":  command.OtherValues["profileid"],
				"nick":       user.UniqueNick,
				"userid":     strconv.FormatUint(uint64(user.UserId), 10),
				"email":      user.Email,
				"sig":        common.RandomHexString(32),
				"uniquenick": user.UniqueNick,
				"firstname":  user.FirstName,
				"lastname":   user.LastName,
				"pid":        "11",
				"lon":        "0.000000",
				"lat":        "0.000000",
				"loc":        locstring,
				"id":         command.OtherValues["id"],
			},
		})
	} else {
		g.WriteBuffer += common.CreateGameSpyMessage(common.GameSpyCommand{
			Command:      "pi",
			CommandValue: "",
			OtherValues: map[string]string{
				"profileid":  command.OtherValues["profileid"],
				"nick":       "000000000" + user.GsbrCode[:4] + "0000000",
				"userid":     "0",
				"email":      "000000000" + user.GsbrCode[:4] + "0000000" + "@nds",
				"sig":        common.RandomHexString(32),
				"uniquenick": "000000000" + user.GsbrCode[:4] + "0000000",
				"firstname":  user.FirstName,
				"lastname":   "000000000" + user.GsbrCode[:4] + "0000000",
				"pid":        "11",
				"lon":        "0.000000",
				"lat":        "0.000000",
				"loc":        locstring,
				"id":         command.OtherValues["id"],
			},
		})
	}
}

func (g *GameSpySession) cancelLookup(command common.GameSpyCommand) {
	g.replyError(GPError{ErrorCode: ErrMessageNotFriends.ErrorCode, ErrorString: "The profile info was requested on is invalid.",
		Fatal: false, ID: command.OtherValues["id"]})
}

// hasFriend: profile is online and has friend on its list. Expects the mutex to be locked.
func hasFriend(profile, friend uint32) bool {
	s, ok := sessions[profile]
	return ok && s.LoggedIn && s.isFriendAdded(friend)
}

// getProfileFromDB is db.GetProfile (a test replaces it).
var getProfileFromDB = func(pid uint32) (database.User, bool) { return db.GetProfile(pid) }

func (g *GameSpySession) updateProfile(command common.GameSpyCommand) {
	if openHost, ok := command.OtherValues["wl:oh"]; ok {
		enabled := openHost != "0"
		if !g.User.OpenHost && enabled {
			g.openHostEnabled(true, true)
		} else if g.User.OpenHost && !enabled {
			g.openHostDisabled()
		}
	}

	// GameSpy's own limit for these names is 30 characters.
	for _, k := range []string{"firstname", "lastname"} {
		if v, ok := command.OtherValues[k]; ok && len(v) > maxProfileName {
			logging.Warn(g.ModuleName, "Ignored a", k, "of", aurora.Cyan(len(v)), "bytes")
			delete(command.OtherValues, k)
		}
	}

	// Batch 138: the change is stored from a copy and taken over under the lock, like every other use of a session's User.
	user := g.User
	if err := saveProfile(&user, command.OtherValues); err != nil {
		logging.Error(g.ModuleName, "Saving the profile change failed:", err)
		g.replyError(ErrDatabase)
		return
	}
	mutex.Lock()
	g.User.FirstName, g.User.LastName, g.User.OpenHost = user.FirstName, user.LastName, user.OpenHost
	mutex.Unlock()
}

// maxProfileName is the longest first or last name stored, in bytes.
const maxProfileName = 64

// saveProfile is db.UpdateProfile (a test replaces it).
var saveProfile = func(user *database.User, data map[string]string) error { return db.UpdateProfile(user, data) }

func VerifyPlayerSearch(profileId uint32, sessionKey int32, gameName string) (string, bool) {
	mutex.Lock()
	defer mutex.Unlock()

	if session, ok := sessions[profileId]; ok && session.LoggedIn && session.SessionKey == sessionKey && session.GameName == gameName {
		return "000000000" + session.User.GsbrCode[:4] + "0000000", true
	}

	return "", false
}
