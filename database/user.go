package database

import (
	"errors"
	"math/rand"
	"time"
)

const (
	InsertUser              = `INSERT INTO users (user_id, gsbrcd, password, ng_device_id, email, unique_nick) VALUES ($1, $2, $3, $4, $5, $6) RETURNING profile_id`
	InsertUserWithProfileID = `INSERT INTO users (profile_id, user_id, gsbrcd, password, ng_device_id, email, unique_nick) VALUES ($1, $2, $3, $4, $5, $6, $7)`

	// Code audit of release 2dcfbc3, tier 2 item 7: atomic equivalents of the two queries above, used by
	// login.go's tryCreateGPCMUser only once the UNIQUE (user_id, gsbrcd) constraint is confirmed present
	// (usersUserIDGsbrcdUnique in schema.go) - ON CONFLICT (user_id, gsbrcd) requires a matching unique
	// constraint or index to exist, or Postgres rejects the statement outright. DO NOTHING means a losing
	// INSERT returns zero rows (pgx.ErrNoRows from .Scan), rather than racing the old separate exists-check.
	InsertUserOnConflict = `INSERT INTO users (user_id, gsbrcd, password, ng_device_id, email, unique_nick) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, gsbrcd) DO NOTHING RETURNING profile_id`
	InsertUserWithProfileIDOnConflict = `INSERT INTO users (profile_id, user_id, gsbrcd, password, ng_device_id, email, unique_nick) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (user_id, gsbrcd) DO NOTHING RETURNING profile_id`
	UpdateUserTable         = `UPDATE users SET firstname = CASE WHEN $3 THEN $2 ELSE firstname END, lastname = CASE WHEN $5 THEN $4 ELSE lastname END, open_host = CASE WHEN $7 THEN $6 ELSE open_host END WHERE profile_id = $1`
	UpdateUserProfileID     = `UPDATE users SET profile_id = $3 WHERE user_id = $1 AND gsbrcd = $2`
	UpdateUserNGDeviceID    = `UPDATE users SET ng_device_id = $2 WHERE profile_id = $1`
	GetUser                 = `SELECT user_id, gsbrcd, email, unique_nick, firstname, lastname, open_host, last_ip_address, last_ingamesn, created_at FROM users WHERE profile_id = $1`
	ClearProfileQuery       = `DELETE FROM users WHERE profile_id = $1 RETURNING user_id, gsbrcd, email, unique_nick, firstname, lastname, open_host, last_ip_address, last_ingamesn`
	DoesUserExist           = `SELECT EXISTS(SELECT 1 FROM users WHERE user_id = $1 AND gsbrcd = $2)`
	IsProfileIDInUse        = `SELECT EXISTS(SELECT 1 FROM users WHERE profile_id = $1)`
	DeleteUserSession       = `DELETE FROM sessions WHERE profile_id = $1`
	GetUserProfileID        = `SELECT profile_id, ng_device_id, email, unique_nick, firstname, lastname, open_host, last_ip_address, allow_default_keys FROM users WHERE user_id = $1 AND gsbrcd = $2`
	UpdateUserLastIPAddress = `UPDATE users SET last_ip_address = $2, last_ingamesn = $3, last_ip_at = CURRENT_TIMESTAMP WHERE profile_id = $1`

	// Code audit of release 2dcfbc3, tier 3 item 8: used right after a brand new throwaway profile is created,
	// to flag the same "probably the same player, different save/ID" signal the self-service restore's own
	// candidate lookup (restore_requests.go) uses, as its own event for the operator to see.
	SelectPriorProfileOfConsole = `SELECT profile_id FROM users WHERE profile_id <> $2
AND (user_id = $1 OR ($3::bigint <> 0 AND ng_device_id && ARRAY[$3::bigint])) ORDER BY profile_id LIMIT 1`
	SelectOtherProfileWithSameInGameName = `SELECT profile_id FROM users WHERE last_ingamesn = $1 AND profile_id != $2 LIMIT 1`
	UpdateUserBan                        = `UPDATE users SET has_ban = true, ban_issued = $2, ban_expires = $3, ban_reason = $4, ban_reason_hidden = $5, ban_moderator = $6, ban_tos = $7 WHERE profile_id = $1`
	DisableUserBan                       = `UPDATE users SET has_ban = false WHERE profile_id = $1`
)

type User struct {
	ProfileId          uint32
	UserId             uint64
	GsbrCode           string
	NgDeviceId         []uint32
	Email              string
	UniqueNick         string
	FirstName          string
	LastName           string
	Restricted         bool
	RestrictedDeviceId uint32
	BanReason          string
	OpenHost           bool
	LastInGameSn       string
	LastIPAddress      string
	Created            bool
	CreatedAt          time.Time
	// PriorProfileId (ops review 2026-12-03): when this login created a profile, another, older profile of the same
	// console (user_id, or a shared ng_device_id) - a returning save handed a throwaway profile (DS error 60000).
	PriorProfileId uint32
}

var (
	ErrProfileIDInUse         = errors.New("profile ID is already in use")
	ErrReservedProfileIDRange = errors.New("profile ID is in reserved range")
)

func (c *Connection) CreateUser(user *User) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	if user.ProfileId == 0 {
		return c.pool.QueryRow(ctx, InsertUser, user.UserId, user.GsbrCode, "", user.NgDeviceId, user.Email, user.UniqueNick).Scan(&user.ProfileId)
	}

	if IsReservedProfileID(user.ProfileId) {
		return ErrReservedProfileIDRange
	}

	var exists bool
	err := c.pool.QueryRow(ctx, IsProfileIDInUse, user.ProfileId).Scan(&exists)
	if err != nil {
		return err
	}

	if exists {
		return ErrProfileIDInUse
	}

	_, err = c.pool.Exec(ctx, InsertUserWithProfileID, user.ProfileId, user.UserId, user.GsbrCode, "", user.NgDeviceId, user.Email, user.UniqueNick)
	return err
}

func (c *Connection) UpdateProfileID(user *User, newProfileId uint32) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	if IsReservedProfileID(newProfileId) {
		return ErrReservedProfileIDRange
	}

	var exists bool
	err := c.pool.QueryRow(ctx, IsProfileIDInUse, newProfileId).Scan(&exists)
	if err != nil {
		return err
	}

	if exists {
		return ErrProfileIDInUse
	}

	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err = tx.Exec(ctx, UpdateUserProfileID, user.UserId, user.GsbrCode, newProfileId); err != nil {
		return err
	}
	// A Discord link (ffc_play.go) follows the profile to its new id (admin restore_fc).
	if user.ProfileId != 0 {
		if err = moveProfileRows(ctx, tx, user.ProfileId, newProfileId); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	user.ProfileId = newProfileId
	return nil
}

func GetUniqueUserID() uint64 {
	// Not guaranteed unique but doesn't matter in practice if multiple people have the same user ID.
	return uint64(rand.Int63n(0x80000000000))
}

// UpdateProfile stores a profile change; user is changed only when it was stored.
func (c *Connection) UpdateProfile(user *User, data map[string]string) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	firstName, firstNameExists := data["firstname"]
	lastName, lastNameExists := data["lastname"]
	openHost, openHostExists := data["wl:oh"]
	openHostBool := openHostExists && openHost != "0"

	_, err := c.pool.Exec(ctx, UpdateUserTable, user.ProfileId, firstName, firstNameExists, lastName, lastNameExists, openHostBool, openHostExists)
	if err != nil {
		return err
	}

	if firstNameExists {
		user.FirstName = firstName
	}

	if lastNameExists {
		user.LastName = lastName
	}

	if openHostExists {
		user.OpenHost = openHostBool
	}
	return nil
}

func (c *Connection) GetProfile(profileId uint32) (User, bool) {
	ctx, cancel := c.callCtx()
	defer cancel()
	user := User{}
	row := c.pool.QueryRow(ctx, GetUser, profileId)
	err := row.Scan(&user.UserId, &user.GsbrCode, &user.Email, &user.UniqueNick, &user.FirstName, &user.LastName, &user.OpenHost, &user.LastIPAddress, &user.LastInGameSn, &user.CreatedAt)
	if err != nil {
		return User{}, false
	}

	user.ProfileId = profileId
	return user, true
}

// BanUser reports whether the profile exists and is now banned.
func (c *Connection) BanUser(profileId uint32, tos bool, length time.Duration, reason string, reasonHidden string, moderator string) (found bool, err error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, UpdateUserBan, profileId, time.Now().UTC(), time.Now().UTC().Add(length), reason, reasonHidden, moderator, tos)
	return err == nil && tag.RowsAffected() > 0, err
}

// UnbanUser reports whether the profile exists.
func (c *Connection) UnbanUser(profileId uint32) (found bool, err error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, DisableUserBan, profileId)
	return err == nil && tag.RowsAffected() > 0, err
}

func (c *Connection) SearchUserBan(profileId uint32, ngDeviceId uint32, ipAddress string, lastIpAddress string) (
	tos bool, issued time.Time, expires time.Time, reason string, bannedProfileId uint32, gsbrCode string, inGameName string, err error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	row := c.pool.QueryRow(ctx, SearchUserBanInfo, ngDeviceId, profileId, ipAddress, lastIpAddress)
	var hasBan bool
	var bannedNgDeviceId []uint32
	err = row.Scan(&hasBan, &tos, &issued, &expires, &reason, &bannedNgDeviceId, &bannedProfileId, &gsbrCode, &inGameName)
	if err == nil && !hasBan {
		err = errors.New("no ban found")
	}
	if len(gsbrCode) > 4 {
		gsbrCode = gsbrCode[:4]
	}
	return tos, issued, expires, reason, bannedProfileId, gsbrCode, inGameName, err
}

// ProfileBanned reports whether the profile, or another save of the same console, has an active ban (the login rule).
func (c *Connection) ProfileBanned(profileId uint32) (banned bool, err error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	err = c.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users u WHERE `+activeBanSQL+` AND (u.profile_id = $1
		OR (u.user_id <> 0 AND u.user_id = (SELECT user_id FROM users WHERE profile_id = $1))))`, int64(profileId)).Scan(&banned)
	return banned, err
}

// DeleteUsersForTest removes the rows of the given user ids (live-database tests of other packages only).
func (c *Connection) DeleteUsersForTest(userIDs ...uint64) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	for _, id := range userIDs {
		if _, err := c.pool.Exec(ctx, `DELETE FROM users WHERE user_id = $1`, int64(id)); err != nil {
			return err
		}
	}
	return nil
}
