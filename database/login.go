package database

import (
	"context"
	"errors"
	"fmt"
	"time"
	"wwfc/common"
	"wwfc/ffclimit"
	"wwfc/logging"

	"github.com/jackc/pgx/v5"
	"github.com/logrusorgru/aurora/v3"
)

const (
	// A ban covers the profile, its device ids and (batch 98, owner 2026-12-22) its console: every save of the same
	// user_id. An address does not ban anybody (families, carriers); see SearchBanByAddress.
	SearchUserBan = `
	WITH known_ng_device_ids AS (
		WITH RECURSIVE device_tree AS (
			SELECT unnest(ng_device_id) AS device_id
			FROM users
			WHERE allow_default_keys = FALSE AND ng_device_id && $1
			UNION
			SELECT unnest(ng_device_id)
			FROM users
			JOIN device_tree dt
			ON allow_default_keys = FALSE AND ng_device_id && array[dt.device_id]
		) SELECT array_agg(DISTINCT device_id) FROM device_tree
	) SELECT has_ban, ban_tos, ng_device_id, ban_reason
	FROM users
	WHERE has_ban = true
	  AND (profile_id = $2
	  	OR (allow_default_keys = FALSE AND ng_device_id && (SELECT * FROM known_ng_device_ids))
	  	OR ($3::bigint <> 0 AND user_id = $3::bigint))
	  AND (ban_expires IS NULL OR ban_expires > $4)
	ORDER BY ban_tos DESC LIMIT 1`

	// SearchBanByAddress: a banned profile last seen at address $1 or $2, other than profile $3 and console $4.
	SearchBanByAddress = `SELECT profile_id FROM users
	WHERE has_ban = true AND (ban_expires IS NULL OR ban_expires > $5) AND profile_id <> $3::bigint AND user_id <> $4::bigint
	  AND last_ip_address <> '' AND last_ip_address IN ($1, $2)
	ORDER BY ban_issued DESC LIMIT 1`

	SearchUserBanInfo = `
	WITH known_ng_device_ids AS (
		WITH RECURSIVE device_tree AS (
			SELECT unnest(ng_device_id) AS device_id
			FROM users
			WHERE allow_default_keys = FALSE AND $1::bigint != 0 AND ng_device_id && array[$1::bigint]
			UNION
			SELECT unnest(ng_device_id)
			FROM users
			JOIN device_tree dt
			ON allow_default_keys = FALSE AND ng_device_id && array[dt.device_id]
		) SELECT array_agg(DISTINCT device_id) FROM device_tree
	) SELECT has_ban, ban_tos, ban_issued, ban_expires, ban_reason, ng_device_id, profile_id, gsbrcd, last_ingamesn
	FROM users
	WHERE has_ban = true
	  AND (profile_id = $2
	  	OR (allow_default_keys = FALSE AND ng_device_id && (SELECT * FROM known_ng_device_ids))
	  	OR ($3 != '' AND last_ip_address = $3)
		OR ($4 != '' AND last_ip_address = $4))
	ORDER BY ban_expires DESC LIMIT 1`
)

var (
	ErrDeviceIDMismatch   = errors.New("NG device ID mismatch")
	ErrProhibitedDeviceID = errors.New("used prohibited NG device ID in request")
	ErrTooManyNewProfiles = errors.New("too many new profiles from one address")
	ErrProfileBannedTOS   = errors.New("profile is banned for violating the Terms of Service")
)

// tryCreateGPCMUser attempts to create the GPCM user row for (user.UserId, user.GsbrCode), and reports whether
// it actually did - false means the row already existed (either it was already there, or another concurrent
// login just won the same race), exactly like the DoesUserExist check this replaces used to distinguish.
//
// Code audit of release 2dcfbc3, tier 2 item 7: when the UNIQUE (user_id, gsbrcd) constraint is confirmed
// present (usersUserIDGsbrcdUnique, schema.go), this inserts with ON CONFLICT (user_id, gsbrcd) DO NOTHING,
// atomically - closing the race where two concurrent first-time logins for the same console+game could
// otherwise both pass a separate "does this exist" check and both insert. If the constraint isn't present -
// this database already had duplicate (user_id, gsbrcd) rows from before this constraint existed, and
// UpdateTables skipped adding it rather than fail the whole migration over it - this falls back to the
// original check-then-insert behaviour, which is no worse than before.
func (c *Connection) tryCreateGPCMUser(user *User, profileId uint32, ngDeviceId uint32, ipAddress string) (bool, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	user.NgDeviceId = []uint32{ngDeviceId}
	if ngDeviceId == 0 {
		user.NgDeviceId = []uint32{}
	}
	user.UniqueNick = common.Base32Encode(user.UserId) + user.GsbrCode
	user.Email = user.UniqueNick + "@nds"

	// Review of 975a919 (critical): look the row up FIRST, as the original code did. An existing player is never
	// subject to the creation-only checks below (reserved range, profile ID in use), which would otherwise reject
	// a client sending its own profile ID (>= 1e9, or its own row found by IsProfileIDInUse) before ON CONFLICT
	// is reached; a profile ID mismatch for an existing row stays a warning in LoginUserToGPCM. It also keeps an
	// existing login from evaluating the INSERT's serial default, which consumes a profile ID from the sequence
	// even when ON CONFLICT then discards the row.
	exists, err := c.gpcmUserExists(user)
	if err != nil || exists {
		return false, err
	}
	if ipAddress != "" && !ffclimit.Allow(ffclimit.NewProfile, ipAddress) {
		return false, ErrTooManyNewProfiles
	}

	if !usersUserIDGsbrcdUnique.Load() {
		user.ProfileId = profileId
		if err := c.CreateUser(user); err != nil {
			return false, err
		}
		return true, nil
	}

	// Creating. ON CONFLICT (user_id, gsbrcd) DO NOTHING stays as the race guard: a concurrent first login for
	// the same (user_id, gsbrcd) that inserted between the lookup above and here makes this insert a no-op.
	if profileId == 0 {
		err := c.pool.QueryRow(ctx, InsertUserOnConflict, user.UserId, user.GsbrCode, "", user.NgDeviceId, user.Email, user.UniqueNick).Scan(&user.ProfileId)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, nil
	}

	// Batch 14: from 999000000 on (was 1000000000): the friend-bot challenge ids too, so no console can log in as one.
	if IsReservedProfileID(profileId) {
		return false, ErrReservedProfileIDRange
	}

	var inUse bool
	if err := c.pool.QueryRow(ctx, IsProfileIDInUse, profileId).Scan(&inUse); err != nil {
		return false, err
	}
	if inUse {
		// The holder may be a concurrent first login for this same (user_id, gsbrcd) that just won the race
		// with this very profile ID: that is "already exists", not a conflict with another player.
		if exists, err := c.gpcmUserExists(user); err != nil || exists {
			return false, err
		}
		return false, ErrProfileIDInUse
	}

	user.ProfileId = profileId
	err = c.pool.QueryRow(ctx, InsertUserWithProfileIDOnConflict, profileId, user.UserId, user.GsbrCode, "", user.NgDeviceId, user.Email, user.UniqueNick).Scan(&user.ProfileId)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (c *Connection) gpcmUserExists(user *User) (bool, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var exists bool
	err := c.pool.QueryRow(ctx, DoesUserExist, user.UserId, user.GsbrCode).Scan(&exists)
	return exists, err
}

func (c *Connection) LoginUserToGPCM(userId uint64, gsbrcd string, profileId uint32, defaultKey bool, ngDeviceId uint32, ipAddress string, ingamesn string, deviceAuth bool) (User, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	c = c.WithContext(ctx) // one 9 s budget for the whole login, sub-calls included (ops review 2026-12-03)
	user := User{
		UserId:   userId,
		GsbrCode: gsbrcd,
	}

	var lastIPAddress *string

	created, err := c.tryCreateGPCMUser(&user, profileId, ngDeviceId, ipAddress)
	if err != nil {
		logging.Error("DATABASE", "Error creating user:", aurora.Cyan(userId), aurora.Cyan(common.LogSaveCode(gsbrcd)), aurora.Cyan(user.ProfileId), "\nerror:", err.Error())
		return User{}, err
	}

	if created {
		logging.Notice("DATABASE", "Created new GPCM user:", aurora.Cyan(userId), aurora.Cyan(common.LogSaveCode(gsbrcd)), aurora.Cyan(user.ProfileId))
		user.Created = true

		// A new profile on a console that already has one: the save presented profile id 0 or a game code the
		// server has not seen for this console (ops review 2026-12-03: the real error 60000 shape).
		var prior uint32
		err := c.pool.QueryRow(ctx, SelectPriorProfileOfConsole, userId, user.ProfileId, int64(ngDeviceId)).Scan(&prior)
		if err == nil {
			user.PriorProfileId = prior
		} else if !errors.Is(err, pgx.ErrNoRows) {
			logging.Error("DATABASE", "Failed to look up an older profile of this console:", err)
		}

		// Code audit of release 2dcfbc3, tier 3 item 8: a brand new throwaway profile sharing its in-game name
		// with an existing, different profile is the same signal the self-service restore's own candidate
		// lookup (restore_requests.go) uses to find "this is probably the same player" - logged here too, as
		// its own event, so an operator can see how many of today's "new profile" lines are likely players who
		// just hit (or are about to hit) error 60000, versus genuinely new players with no prior history at all.
		if ingamesn != "" {
			var existingProfileID uint32
			err := c.pool.QueryRow(ctx, SelectOtherProfileWithSameInGameName, ingamesn, user.ProfileId).Scan(&existingProfileID)
			if err == nil {
				logging.Event("ffc_new_profile_name_collision", map[string]any{
					"new_profile_id": user.ProfileId, "existing_profile_id": existingProfileID, "ingamesn": ingamesn,
				})
			} else if !errors.Is(err, pgx.ErrNoRows) {
				logging.Error("DATABASE", "Failed to check for an existing profile with the same in-game name:", err)
			}
		}
	} else {
		var firstName *string
		var lastName *string
		var allowDefaultKeys bool

		err := c.pool.QueryRow(ctx, GetUserProfileID, userId, gsbrcd).Scan(&user.ProfileId, &user.NgDeviceId, &user.Email, &user.UniqueNick, &firstName, &lastName, &user.OpenHost, &lastIPAddress, &allowDefaultKeys)
		if err != nil {
			return User{}, err
		}

		if defaultKey && !allowDefaultKeys && !common.GetConfig().AllowDefaultDolphinKeys {
			return User{}, ErrProhibitedDeviceID
		}

		if firstName != nil {
			user.FirstName = *firstName
		}

		if lastName != nil {
			user.LastName = *lastName
		}

		validDeviceId := false
		deviceIdList := ""
		for index, id := range user.NgDeviceId {
			if id == ngDeviceId {
				validDeviceId = true
			}

			if !validDeviceId && id == 0 {
				// Replace the 0 with the actual device ID
				user.NgDeviceId[index] = ngDeviceId
				_, err = c.pool.Exec(ctx, UpdateUserNGDeviceID, user.ProfileId, user.NgDeviceId)
				validDeviceId = true
			}

			deviceIdList += aurora.Cyan(fmt.Sprintf("%08x", id)).String() + ", "
		}

		if !validDeviceId && ngDeviceId != 0 {
			if len(user.NgDeviceId) > 0 && common.GetConfig().AllowMultipleDeviceIDs != "always" {
				if common.GetConfig().AllowMultipleDeviceIDs == "SameIPAddress" && (lastIPAddress == nil || ipAddress != *lastIPAddress) {
					logging.Error("DATABASE", "NG device ID mismatch for profile", aurora.Cyan(user.ProfileId), "- expected one of {", deviceIdList[:len(deviceIdList)-2], "} but got", aurora.Cyan(fmt.Sprintf("%08x", ngDeviceId)))
					return User{}, ErrDeviceIDMismatch
				}
			}

			if len(user.NgDeviceId) > 0 {
				logging.Warn("DATABASE", "Adding NG device ID", aurora.Cyan(fmt.Sprintf("%08x", ngDeviceId)), "to profile", aurora.Cyan(user.ProfileId))
			}

			user.NgDeviceId = append(user.NgDeviceId, ngDeviceId)
			_, err = c.pool.Exec(ctx, UpdateUserNGDeviceID, user.ProfileId, user.NgDeviceId)
		} else if deviceAuth && !validDeviceId && ngDeviceId == 0 {
			if len(user.NgDeviceId) > 0 && !common.GetConfig().AllowConnectWithoutDeviceID {
				logging.Error("DATABASE", "NG device ID not provided for profile", aurora.Cyan(user.ProfileId), "- expected one of {", deviceIdList[:len(deviceIdList)-2], "} but got", aurora.Cyan("00000000"))
				return User{}, ErrDeviceIDMismatch
			}
		}

		if err != nil {
			return User{}, err
		}

		if profileId != 0 && user.ProfileId != profileId {
			err := c.UpdateProfileID(&user, profileId)
			if err != nil {
				logging.Warn("DATABASE", "Could not update", aurora.Cyan(userId), aurora.Cyan(common.LogSaveCode(gsbrcd)), "profile ID from", aurora.Cyan(user.ProfileId), "to", aurora.Cyan(profileId))
			} else {
				logging.Notice("DATABASE", "Updated GPCM user profile ID:", aurora.Cyan(userId), aurora.Cyan(common.LogSaveCode(gsbrcd)), aurora.Cyan(user.ProfileId))
			}
		}

		logging.Notice("DATABASE", "Log in GPCM user:", aurora.Cyan(userId), aurora.Cyan(common.LogSaveCode(user.GsbrCode)), "-", aurora.Cyan(user.ProfileId))
	}

	// This should be set if the user already knows its own profile ID
	if profileId != 0 && user.LastName == "" {
		if err := c.UpdateProfile(&user, map[string]string{
			"lastname": "000000000" + gsbrcd,
		}); err != nil {
			return User{}, err
		}
	}

	// Update the user's last IP address and ingamesn
	if deviceAuth {
		_, err = c.pool.Exec(ctx, UpdateUserLastIPAddress, user.ProfileId, ipAddress, ingamesn)
		if err != nil {
			return User{}, err
		}
	}

	emptyString := ""
	if lastIPAddress == nil {
		lastIPAddress = &emptyString
	}

	// Find ban from the profile, its console or a device ID
	timeNow := time.Now().UTC()
	banExists, banTOS, bannedDeviceIdList, banReason, err := c.findUserBan(ctx, &user, timeNow)
	if err != nil {
		return User{}, err
	}

	if banExists {
		// Find first device ID in common
		bannedDeviceId := uint32(0)
		for _, id := range bannedDeviceIdList {
			for _, id2 := range user.NgDeviceId {
				if id == id2 {
					bannedDeviceId = id
					break
				}
			}

			if bannedDeviceId != 0 {
				break
			}
		}

		if bannedDeviceId == 0 && len(bannedDeviceIdList) > 0 {
			bannedDeviceId = bannedDeviceIdList[len(bannedDeviceIdList)-1]
		}

		if banTOS {
			logging.Warn("DATABASE", "Profile", aurora.Cyan(user.ProfileId), "is banned")
			return User{RestrictedDeviceId: bannedDeviceId, BanReason: banReason}, ErrProfileBannedTOS
		}

		logging.Warn("DATABASE", "Profile", aurora.Cyan(user.ProfileId), "is restricted")
		user.Restricted = true
		user.RestrictedDeviceId = bannedDeviceId
		user.BanReason = banReason
	} else {
		var banned uint32
		err = c.pool.QueryRow(ctx, SearchBanByAddress, ipAddress, *lastIPAddress, user.ProfileId, int64(user.UserId), timeNow).Scan(&banned)
		if err == nil {
			logging.Warn("DATABASE", "Profile", aurora.Cyan(user.ProfileId), "logs in from an address of banned profile", aurora.Cyan(banned), "(allowed; mods decide)")
			logging.Event("ban_address_match", map[string]any{"profile_id": user.ProfileId, "banned_profile_id": banned})
		} else if err != pgx.ErrNoRows {
			logging.Error("DATABASE", "Ban address lookup failed:", err)
		}
	}

	return user, nil
}

func (c *Connection) LoginUserToGameStats(userId uint64, gsbrcd string) (User, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	user := User{
		UserId:   userId,
		GsbrCode: gsbrcd,
	}

	var firstName *string
	var lastName *string
	var lastIPAddress *string
	var allowDefaultKeys bool

	err := c.pool.QueryRow(ctx, GetUserProfileID, userId, gsbrcd).Scan(&user.ProfileId, &user.NgDeviceId, &user.Email, &user.UniqueNick, &firstName, &lastName, &user.OpenHost, &lastIPAddress, &allowDefaultKeys)
	if err != nil {
		return User{}, err
	}

	if firstName != nil {
		user.FirstName = *firstName
	}

	if lastName != nil {
		user.LastName = *lastName
	}

	banExists, banTOS, _, banReason, err := c.findUserBan(ctx, &user, time.Now().UTC())
	if err != nil {
		return User{}, err
	}
	if banExists && banTOS {
		return User{BanReason: banReason}, ErrProfileBannedTOS
	}
	user.Restricted, user.BanReason = banExists, banReason

	return user, nil
}

// findUserBan looks for a running ban of the profile, its console or its device IDs.
func (c *Connection) findUserBan(ctx context.Context, user *User, now time.Time) (exists, tos bool, devices []uint32, reason string, err error) {
	err = c.pool.QueryRow(ctx, SearchUserBan, user.NgDeviceId, user.ProfileId, int64(user.UserId), now).Scan(&exists, &tos, &devices, &reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil, "", nil
	}
	return exists, tos, devices, reason, err
}
