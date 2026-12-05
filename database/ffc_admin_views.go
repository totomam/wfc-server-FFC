package database

import (
	"context"
	"strconv"
	"time"
)

// Read-only helpers for the ops batch of 2026-12-05: the public health endpoint (Ping), the NAS lockdown switch
// (ConsoleHasProfile), and two admin views (ListActiveBans, ListAltGroups). None of them write.

// Ping runs "select 1" with a short budget of its own (the health endpoint must answer fast even when the
// database does not).
func (c *Connection) Ping(timeout time.Duration) error {
	parent := c.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	var one int
	return c.pool.QueryRow(ctx, `SELECT 1`).Scan(&one)
}

// ConsoleHasProfile: true when any profile row exists for this NAS user id (the console's WFC id).
func (c *Connection) ConsoleHasProfile(userID uint64) (bool, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var ok bool
	err := c.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE user_id = $1)`, int64(userID)).Scan(&ok)
	return ok, err
}

// ActiveBan is one profile under a ban that has not expired.
type ActiveBan struct {
	ProfileID    uint32    `json:"pid"`
	GsbrCode     string    `json:"gsbrcd"`
	InGameName   string    `json:"name"`
	Reason       string    `json:"reason"`
	ReasonHidden string    `json:"reason_hidden"`
	Moderator    string    `json:"moderator"`
	TOS          bool      `json:"tos"`
	Issued       time.Time `json:"issued"`
	Expires      time.Time `json:"expires"`
}

const listActiveBans = `SELECT profile_id, gsbrcd, COALESCE(last_ingamesn, ''), COALESCE(ban_reason, ''),
	COALESCE(ban_reason_hidden, ''), COALESCE(ban_moderator, ''), COALESCE(ban_tos, false), ban_issued, ban_expires
	FROM users WHERE has_ban = true AND (ban_expires IS NULL OR ban_expires > now())
	ORDER BY ban_issued DESC NULLS LAST LIMIT $1`

func (c *Connection) ListActiveBans(limit int) ([]ActiveBan, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, listActiveBans, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActiveBan{}
	for rows.Next() {
		var b ActiveBan
		var issued, expires *time.Time
		if err := rows.Scan(&b.ProfileID, &b.GsbrCode, &b.InGameName, &b.Reason, &b.ReasonHidden, &b.Moderator, &b.TOS, &issued, &expires); err != nil {
			return nil, err
		}
		if issued != nil {
			b.Issued = *issued
		}
		if expires != nil {
			b.Expires = *expires
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// AltProfile is one profile inside an AltGroup.
type AltProfile struct {
	ProfileID  uint32    `json:"pid"`
	GsbrCode   string    `json:"gsbrcd"`
	InGameName string    `json:"name"`
	CreatedAt  time.Time `json:"created_at"`
	Banned     bool      `json:"banned"`
}

// AltGroup: profiles that share one console (NAS user id) or one last-seen IP address. Basis is "console" or "ip".
// Key is the user id for console groups; for IP groups it is an opaque group number, so the admin view never
// shows the address itself. DistinctIPs (console groups only) is how many different last-seen IPs the group's
// profiles have: a console group spread over many unrelated addresses can mean a shared emulator firmware image
// rather than one person (SharedFirmwarePossible, set at 3 or more).
type AltGroup struct {
	Basis                  string       `json:"basis"`
	Key                    string       `json:"key"`
	Profiles               []AltProfile `json:"profiles"`
	DistinctIPs            int          `json:"distinct_ips,omitempty"`
	SharedFirmwarePossible bool         `json:"shared_firmware_possible,omitempty"`
}

// altSharedFirmwareIPs: console groups seen from this many different addresses get SharedFirmwarePossible.
const altSharedFirmwareIPs = 3

const listAltRows = `SELECT user_id, profile_id, gsbrcd, COALESCE(last_ingamesn, ''), COALESCE(last_ip_address, ''),
	COALESCE(created_at, 'epoch'::timestamp), COALESCE(has_ban, false)
	FROM users ORDER BY user_id, profile_id`

type altRow struct {
	userID int64
	p      AltProfile
	ip     string
}

// ListAltGroups returns every console group and every IP group with two or more profiles.
func (c *Connection) ListAltGroups() ([]AltGroup, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, listAltRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []altRow
	for rows.Next() {
		var r altRow
		if err := rows.Scan(&r.userID, &r.p.ProfileID, &r.p.GsbrCode, &r.p.InGameName, &r.ip, &r.p.CreatedAt, &r.p.Banned); err != nil {
			return nil, err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return groupAlts(all), nil
}

// groupAlts is the pure part of ListAltGroups (unit-tested without a database).
func groupAlts(all []altRow) []AltGroup {
	byConsole := map[int64][]altRow{}
	var consoleOrder []int64
	byIP := map[string][]altRow{}
	var ipOrder []string
	for _, r := range all {
		if _, ok := byConsole[r.userID]; !ok {
			consoleOrder = append(consoleOrder, r.userID)
		}
		byConsole[r.userID] = append(byConsole[r.userID], r)
		if r.ip != "" {
			if _, ok := byIP[r.ip]; !ok {
				ipOrder = append(ipOrder, r.ip)
			}
			byIP[r.ip] = append(byIP[r.ip], r)
		}
	}
	out := []AltGroup{}
	for _, uid := range consoleOrder {
		rs := byConsole[uid]
		if len(rs) < 2 {
			continue
		}
		g := AltGroup{Basis: "console", Key: strconv.FormatInt(uid, 10)}
		ips := map[string]bool{}
		for _, r := range rs {
			g.Profiles = append(g.Profiles, r.p)
			if r.ip != "" {
				ips[r.ip] = true
			}
		}
		g.DistinctIPs = len(ips)
		g.SharedFirmwarePossible = len(ips) >= altSharedFirmwareIPs
		out = append(out, g)
	}
	n := 0
	for _, ip := range ipOrder {
		rs := byIP[ip]
		if len(rs) < 2 {
			continue
		}
		n++
		g := AltGroup{Basis: "ip", Key: "ip-" + strconv.Itoa(n)}
		for _, r := range rs {
			g.Profiles = append(g.Profiles, r.p)
		}
		out = append(out, g)
	}
	return out
}
