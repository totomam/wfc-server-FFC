package database

import (
	"errors"
	"strconv"
	"time"
	"wwfc/common"

	"github.com/jackc/pgx/v5"
)

// FFC battle records, active playtime and Discord links (package ffcplay records them; api/ffc_bot.go serves
// them to the Discord bot on loopback). Nothing here is written unless config.xml <discordBot><enabled> is true.
//
//   ffc_battles              one row per friend/Anybody match the server saw reserved (RESV_OK), written when it
//                            ends: NATNEG pair result, whether it connected, when it ended and why. Batch 89: friend
//                            battles (GP RESV_OK, mtype 3) and Battle with Anyone (QR2 RESV_OK, mtype 0), plus the
//                            relay state, NATNEG cookie and relay record file of the session.
//   ffc_playtime_daily       active seconds per profile per SERVER day (common.CurrentServerDay, 06:00
//                            America/New_York by default; rows written before 2026-12-07 are UTC days and are
//                            left as they are). Idle menu time is not counted, see ffcplay.
//   ffc_discord_links        profile -> Discord account (one account, many profiles; one account per profile).
//   ffc_discord_link_requests a /link attempt: the player adds the one-time challenge friend code in game; the
//                            server sees that addbuddy from the profile and completes the link.

const ffcPlayTables = `
CREATE TABLE IF NOT EXISTS public.ffc_battles (
	id bigserial PRIMARY KEY,
	host_pid bigint NOT NULL,
	guest_pid bigint NOT NULL,
	mtype smallint NOT NULL,
	reserved_at timestamp without time zone NOT NULL,
	natneg_result smallint,
	natneg_at timestamp without time zone,
	connected boolean NOT NULL DEFAULT false,
	ended_at timestamp without time zone,
	end_reason character varying NOT NULL DEFAULT '' CHECK (LENGTH(end_reason) <= 32)
);
CREATE INDEX IF NOT EXISTS ffc_battles_host_idx ON public.ffc_battles (host_pid);
CREATE INDEX IF NOT EXISTS ffc_battles_guest_idx ON public.ffc_battles (guest_pid);
ALTER TABLE public.ffc_battles ADD COLUMN IF NOT EXISTS who_left character varying NOT NULL DEFAULT '' CHECK (LENGTH(who_left) <= 8);
-- Batch 42: the two players share a console device id / an IPv4 /24 (IPv6 /64) at reservation; booleans only.
ALTER TABLE public.ffc_battles ADD COLUMN IF NOT EXISTS same_console boolean NOT NULL DEFAULT false;
ALTER TABLE public.ffc_battles ADD COLUMN IF NOT EXISTS same_network boolean NOT NULL DEFAULT false;
-- Batch 89: how the session's NATNEG went through the relay, and the relay record it left (NULL = not known).
ALTER TABLE public.ffc_battles ADD COLUMN IF NOT EXISTS relay_state character varying CHECK (relay_state IN ('relayed', 'fallback', 'not_selected', 'none'));
ALTER TABLE public.ffc_battles ADD COLUMN IF NOT EXISTS fallback_why character varying CHECK (LENGTH(fallback_why) <= 64);
ALTER TABLE public.ffc_battles ADD COLUMN IF NOT EXISTS natneg_cookie bigint;
ALTER TABLE public.ffc_battles ADD COLUMN IF NOT EXISTS record_file character varying CHECK (LENGTH(record_file) <= 128);
CREATE INDEX IF NOT EXISTS ffc_battles_cookie_idx ON public.ffc_battles (natneg_cookie) WHERE natneg_cookie IS NOT NULL;
CREATE INDEX IF NOT EXISTS ffc_battles_record_idx ON public.ffc_battles (record_file) WHERE record_file IS NOT NULL;

CREATE TABLE IF NOT EXISTS public.ffc_playtime_daily (
	profile_id bigint NOT NULL,
	day date NOT NULL,
	active_s integer NOT NULL DEFAULT 0,
	match_s integer NOT NULL DEFAULT 0,
	search_s integer NOT NULL DEFAULT 0,
	lobby_s integer NOT NULL DEFAULT 0,
	PRIMARY KEY (profile_id, day)
);

CREATE TABLE IF NOT EXISTS public.ffc_discord_links (
	profile_id bigint PRIMARY KEY,
	discord_id character varying NOT NULL CHECK (discord_id ~ '^[0-9]{1,20}$'),
	device character varying NOT NULL DEFAULT '' CHECK (LENGTH(device) <= 16),
	linked_at timestamp without time zone NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')
);
CREATE INDEX IF NOT EXISTS ffc_discord_links_discord_idx ON public.ffc_discord_links (discord_id);

CREATE TABLE IF NOT EXISTS public.ffc_discord_link_requests (
	id bigserial PRIMARY KEY,
	discord_id character varying NOT NULL CHECK (discord_id ~ '^[0-9]{1,20}$'),
	profile_id bigint NOT NULL,
	challenge_pid bigint NOT NULL,
	created_at timestamp without time zone NOT NULL,
	expires_at timestamp without time zone NOT NULL,
	done_at timestamp without time zone
);
CREATE INDEX IF NOT EXISTS ffc_discord_link_requests_challenge_idx ON public.ffc_discord_link_requests (challenge_pid, created_at);
CREATE INDEX IF NOT EXISTS ffc_discord_link_requests_profile_idx ON public.ffc_discord_link_requests (profile_id);
CREATE INDEX IF NOT EXISTS ffc_discord_link_requests_discord_idx ON public.ffc_discord_link_requests (discord_id, created_at);`

// Challenge profile ids: a range no real profile uses (real ones are 6xxxxxxxx and 1000000000+, server-made
// ghosts 999000001+) and none can be created in (IsReservedProfileID). A challenge id is never reissued within
// ChallengeReuseAfter, by a link request or an ownership check (ffc_owner_checks.go).
const (
	ChallengePIDMin     = 999100000
	ChallengePIDMax     = 999199999
	ChallengeTTL        = 15 * time.Minute
	ChallengeReuseAfter = 30 * 24 * time.Hour
	// Per Discord account: open (unexpired, not done) requests at once.
	maxOpenLinkRequests = 3
	// Batch 37 (red team B4): per Discord account, /link starts in any 24 h.
	MaxLinkRequestsPerDay = 10
)

var (
	ErrLinkBadFriendCode   = errors.New("bad_friend_code")
	ErrLinkUnknownProfile  = errors.New("unknown_profile")
	ErrLinkOtherAccount    = errors.New("linked_to_other_account")
	ErrLinkAlreadyLinked   = errors.New("already_linked")
	ErrLinkTooManyRequests = errors.New("too_many_requests")
	ErrLinkNoChallenge     = errors.New("no_free_challenge")
	ErrBadDiscordID        = errors.New("bad_discord_id")
	// ErrLinkConsoleOtherAccount (batch 37): CompleteDiscordLink refused, the console belongs to another account.
	ErrLinkConsoleOtherAccount = errors.New("console_linked_to_other_account")
)

func (c *Connection) CreateFFCPlayTables() error {
	ctx, cancel := c.migrateCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, ffcPlayTables+ffcOwnerCheckTables+ffcBattleResultTables)
	return err
}

// ValidDiscordID: a Discord snowflake as decimal text.
func ValidDiscordID(s string) bool {
	if len(s) == 0 || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}

// IsChallengePID: cheap range check for gpcm's addbuddy hot path.
func IsChallengePID(pid uint32) bool {
	return pid >= ChallengePIDMin && pid <= ChallengePIDMax
}

type Battle struct {
	ID           int64      `json:"id"`
	HostPID      uint32     `json:"host_pid"`
	GuestPID     uint32     `json:"guest_pid"`
	MType        int        `json:"mtype"`
	ReservedAt   time.Time  `json:"reserved_at"`
	NatnegResult *int       `json:"natneg_result"`
	NatnegAt     *time.Time `json:"natneg_at"`
	Connected    bool       `json:"connected"`
	EndedAt      *time.Time `json:"ended_at"`
	EndReason    string     `json:"end_reason"`
	WhoLeft      string     `json:"who_left"` // host, guest, both, unknown or "" (stats off)
	// Batch 42: worked out once at reservation (gpcm ffc_same_origin.go); never an address or a device id.
	SameConsole bool `json:"same_console"`
	SameNetwork bool `json:"same_network"`
	// Batch 89 (written, not served): RelayState relayed | fallback | not_selected | none, FallbackWhy (fallback only),
	// the NATNEG session cookie and the relay record's file name. ""/0 = not known (NULL).
	RelayState   string `json:"-"`
	FallbackWhy  string `json:"-"`
	NatnegCookie uint32 `json:"-"`
	RecordFile   string `json:"-"`
}

// Relay states of a battle session (batch 89, ffc_battles.relay_state), decided by natneg when it connects the pair:
// relayed (both consoles were sent to the relay), fallback (the pair's last relayed attempt failed, so this one went
// direct; fallback_why says why), not_selected (relaying was possible but the A/B share or the safety pause sent it
// direct), none (the relay is off or not for this pair: same region without relay_all, unresolved peer).
const (
	RelayStateRelayed     = "relayed"
	RelayStateFallback    = "fallback"
	RelayStateNotSelected = "not_selected"
	RelayStateNone        = "none"
)

// MTypeAnyone (batch 89): the match type of a Battle with Anyone session in ffc_battles: the DWC "anybody" match
// type (DWC_MATCH_TYPE_ANYBODY = 0), the reservation's own type and the searchers' dwc_mtype. Friend battles are 3.
// The bot API's battle feed leaves these rows out (BattlesSince) until the bot handles Anyone sessions.
const MTypeAnyone = 0

// BattleOrigin (batch 42): whether a battle's two profiles share a console device id (SameConsole) or a home
// connection (SameNetwork: the same IPv4 /24 or IPv6 /64 at reservation). The Discord bot leaves such a session
// unrated unless mods allowed the pair.
type BattleOrigin struct {
	SameConsole, SameNetwork bool
}

func (c *Connection) InsertBattle(b Battle) (int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var id int64
	err := c.pool.QueryRow(ctx, `INSERT INTO ffc_battles (host_pid, guest_pid, mtype, reserved_at, natneg_result, natneg_at, connected, ended_at, end_reason, who_left,
		same_console, same_network, relay_state, fallback_why, natneg_cookie, record_file)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16) RETURNING id`,
		int64(b.HostPID), int64(b.GuestPID), b.MType, b.ReservedAt.UTC(), b.NatnegResult, utcPtr(b.NatnegAt), b.Connected, utcPtr(b.EndedAt), truncate(b.EndReason, 32),
		truncate(b.WhoLeft, 8), b.SameConsole, b.SameNetwork, relayStateOrNil(b.RelayState), nullStr(truncate(b.FallbackWhy, 64)), cookieOrNil(b.NatnegCookie),
		nullStr(truncate(b.RecordFile, 128))).Scan(&id)
	if err != nil {
		return id, err
	}
	return id, c.linkBattleResults(id, truncate(b.RecordFile, 128))
}

// relayStateOrNil: a known relay state, else NULL (the column's CHECK refuses anything else).
func relayStateOrNil(s string) *string {
	switch s {
	case RelayStateRelayed, RelayStateFallback, RelayStateNotSelected, RelayStateNone:
		return &s
	}
	return nil
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func cookieOrNil(c uint32) *int64 {
	if c == 0 {
		return nil
	}
	v := int64(c)
	return &v
}

// SetBattleRecordFile (batch 89): the relay wrote the record of the session with NATNEG cookie between profiles a and b
// after its ffc_battles row was written; the newest such row without a file gets it. 0 rows = no such session (a bot
// match, or recording off when it was reserved).
func (c *Connection) SetBattleRecordFile(cookie, a, b uint32, file string, vanished uint32) (int64, error) {
	if cookie == 0 || file == "" {
		return 0, nil
	}
	ctx, cancel := c.callCtx()
	defer cancel()
	var id int64
	err := c.pool.QueryRow(ctx, `UPDATE ffc_battles SET record_file = $1,
		who_left = CASE WHEN who_left = '' THEN '' WHEN $5 = host_pid THEN 'host' WHEN $5 = guest_pid THEN 'guest' ELSE who_left END
		WHERE id = (SELECT id FROM ffc_battles
		WHERE natneg_cookie = $2 AND record_file IS NULL AND ((host_pid = $3 AND guest_pid = $4) OR (host_pid = $4 AND guest_pid = $3))
		ORDER BY id DESC LIMIT 1) RETURNING id`, truncate(file, 128), int64(cookie), int64(a), int64(b), int64(vanished)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return 1, c.linkBattleResults(id, truncate(file, 128))
}

// SetBattleNatnegFailed: the pair's NATNEG session failed, reported after its ffc_battles row was written without a
// result (both consoles had already hung up). A row that has a result, or is older than two minutes, stays.
func (c *Connection) SetBattleNatnegFailed(cookie, a, b uint32, result int, at time.Time) (int64, error) {
	if cookie == 0 {
		return 0, nil
	}
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, `UPDATE ffc_battles SET natneg_result = $1, natneg_at = $2, end_reason = 'natneg_failed'
		WHERE id = (SELECT id FROM ffc_battles WHERE natneg_cookie = $3 AND natneg_result IS NULL AND NOT connected
		AND ended_at > $6 AND ((host_pid = $4 AND guest_pid = $5) OR (host_pid = $5 AND guest_pid = $4))
		ORDER BY id DESC LIMIT 1)`, result, at.UTC(), int64(cookie), int64(a), int64(b), at.UTC().Add(-2*time.Minute))
	return tag.RowsAffected(), err
}

func fcDigits(s string) string {
	out := make([]byte, 0, 12)
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			out = append(out, s[i])
		}
	}
	return string(out)
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// AddPlaytime adds seconds to a profile's row for day (a server day's date, given as UTC midnight).
func (c *Connection) AddPlaytime(pid uint32, day time.Time, active, match, search, lobby int) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, `INSERT INTO ffc_playtime_daily (profile_id, day, active_s, match_s, search_s, lobby_s)
		VALUES ($1, $2::date, $3, $4, $5, $6)
		ON CONFLICT (profile_id, day) DO UPDATE SET active_s = ffc_playtime_daily.active_s + EXCLUDED.active_s,
			match_s = ffc_playtime_daily.match_s + EXCLUDED.match_s, search_s = ffc_playtime_daily.search_s + EXCLUDED.search_s,
			lobby_s = ffc_playtime_daily.lobby_s + EXCLUDED.lobby_s`,
		int64(pid), day.UTC().Format("2006-01-02"), active, match, search, lobby)
	return err
}

type LinkStart struct {
	RequestID      int64     `json:"request_id"`
	ProfileID      uint32    `json:"profile_id"`
	Name           string    `json:"name"`
	ChallengeCode  string    `json:"challenge_code"`
	ExpiresAt      time.Time `json:"expires_at"`
	AlreadyYours   bool      `json:"already_yours"`
	PlayerGameCode string    `json:"-"`
}

// StartDiscordLink checks friendCode, refuses a profile linked to another account, and issues a challenge id.
func (c *Connection) StartDiscordLink(discordID, friendCode string, now time.Time) (LinkStart, error) {
	if !ValidDiscordID(discordID) {
		return LinkStart{}, ErrBadDiscordID
	}
	digits := fcDigits(friendCode)
	if len(digits) != 12 {
		return LinkStart{}, ErrLinkBadFriendCode
	}
	fc, _ := strconv.ParseUint(digits, 10, 64)
	pid := uint32(fc & 0xffffffff)
	if pid == 0 {
		return LinkStart{}, ErrLinkBadFriendCode
	}
	now = now.UTC()
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return LinkStart{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var gsbrcd, name string
	err = tx.QueryRow(ctx, `SELECT u.gsbrcd, COALESCE(NULLIF(u.last_ingamesn, ''), NULLIF(n.name, ''), '') FROM users u
		LEFT JOIN ffc_lb_names n ON n.profile_id = u.profile_id WHERE u.profile_id = $1`, int64(pid)).Scan(&gsbrcd, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return LinkStart{}, ErrLinkUnknownProfile
	}
	if err != nil {
		return LinkStart{}, err
	}
	if len(gsbrcd) < 4 {
		return LinkStart{}, ErrLinkUnknownProfile
	}
	if p, ok := common.FriendCodePID(digits, gsbrcd[:4]); !ok || p != pid {
		return LinkStart{}, ErrLinkBadFriendCode
	}

	var owner string
	err = tx.QueryRow(ctx, `SELECT discord_id FROM ffc_discord_links WHERE profile_id = $1`, int64(pid)).Scan(&owner)
	if err == nil {
		if owner == discordID {
			return LinkStart{ProfileID: pid, Name: name, AlreadyYours: true}, ErrLinkAlreadyLinked
		}
		return LinkStart{}, ErrLinkOtherAccount
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return LinkStart{}, err
	}

	var open int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM ffc_discord_link_requests WHERE discord_id = $1 AND done_at IS NULL AND expires_at > $2`,
		discordID, now).Scan(&open); err != nil {
		return LinkStart{}, err
	}
	if open >= maxOpenLinkRequests {
		return LinkStart{}, ErrLinkTooManyRequests
	}
	// Batch 37 (red team B4): at most MaxLinkRequestsPerDay /link starts per Discord account in any 24 h.
	var today int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM ffc_discord_link_requests WHERE discord_id = $1 AND created_at > $2`,
		discordID, now.Add(-24*time.Hour)).Scan(&today); err != nil {
		return LinkStart{}, err
	}
	if today >= MaxLinkRequestsPerDay {
		return LinkStart{}, ErrLinkTooManyRequests
	}

	// Serialize challenge allocation (two /link at once must not get the same id); shared with the ownership checks.
	challenge, err := pickChallengePID(ctx, tx, now, pid)
	if err != nil {
		return LinkStart{}, err
	}
	expires := now.Add(ChallengeTTL)
	var id int64
	if err = tx.QueryRow(ctx, `INSERT INTO ffc_discord_link_requests (discord_id, profile_id, challenge_pid, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`, discordID, int64(pid), challenge, now, expires).Scan(&id); err != nil {
		return LinkStart{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return LinkStart{}, err
	}
	return LinkStart{
		RequestID:     id,
		ProfileID:     pid,
		Name:          name,
		ChallengeCode: common.CalcFriendCodeString(uint32(challenge), gsbrcd[:4]),
		ExpiresAt:     expires,
	}, nil
}

// CompleteDiscordLink: profile pid added challenge as a friend. Links it when an open request matches. linked is
// false (nil error) when nothing matched (expired, already done, someone else's challenge).
func (c *Connection) CompleteDiscordLink(pid, challenge uint32, device string, now time.Time) (linked bool, discordID string, err error) {
	now = now.UTC()
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return false, "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var reqID int64
	err = tx.QueryRow(ctx, `SELECT id, discord_id FROM ffc_discord_link_requests
		WHERE profile_id = $1 AND challenge_pid = $2 AND done_at IS NULL AND expires_at > $3
		ORDER BY id DESC LIMIT 1 FOR UPDATE`, int64(pid), int64(challenge), now).Scan(&reqID, &discordID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	// Batch 37 (red team B3, /link social engineering): the console already belongs to ANOTHER Discord account (one
	// of its other saves is linked there). A player tricked into adding someone's "friend code" (the challenge) would
	// otherwise link this save to the trickster. The request is closed (status failed) and nothing is linked; a
	// console shared by two people with their own Discord accounts needs a mod for the second link.
	var otherOwner bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users me JOIN users u ON u.user_id = me.user_id AND u.profile_id <> me.profile_id
		JOIN ffc_discord_links l ON l.profile_id = u.profile_id WHERE me.profile_id = $1 AND l.discord_id <> $2)`, int64(pid), discordID).Scan(&otherOwner); err != nil {
		return false, "", err
	}
	if otherOwner {
		if _, err = tx.Exec(ctx, `UPDATE ffc_discord_link_requests SET done_at = $2 WHERE id = $1`, reqID, now); err != nil {
			return false, "", err
		}
		if err = tx.Commit(ctx); err != nil {
			return false, "", err
		}
		return false, discordID, ErrLinkConsoleOtherAccount
	}
	tag, err := tx.Exec(ctx, `INSERT INTO ffc_discord_links (profile_id, discord_id, device, linked_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (profile_id) DO NOTHING`, int64(pid), discordID, truncate(device, 16), now)
	if err != nil {
		return false, "", err
	}
	if _, err = tx.Exec(ctx, `UPDATE ffc_discord_link_requests SET done_at = $2 WHERE id = $1`, reqID, now); err != nil {
		return false, "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, "", err
	}
	return tag.RowsAffected() == 1, discordID, nil
}

type LinkRequestStatus struct {
	RequestID int64      `json:"request_id"`
	DiscordID string     `json:"discord_id"`
	ProfileID uint32     `json:"profile_id"`
	State     string     `json:"state"` // pending | linked | expired | failed
	ExpiresAt time.Time  `json:"expires_at"`
	DoneAt    *time.Time `json:"done_at"`
}

func (c *Connection) DiscordLinkRequest(id int64, now time.Time) (LinkRequestStatus, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var s LinkRequestStatus
	var pid int64
	var owner *string
	err := c.pool.QueryRow(ctx, `SELECT r.id, r.discord_id, r.profile_id, r.expires_at, r.done_at, l.discord_id
		FROM ffc_discord_link_requests r LEFT JOIN ffc_discord_links l ON l.profile_id = r.profile_id WHERE r.id = $1`, id).
		Scan(&s.RequestID, &s.DiscordID, &pid, &s.ExpiresAt, &s.DoneAt, &owner)
	if err != nil {
		return s, err
	}
	s.ProfileID = uint32(pid)
	switch {
	case s.DoneAt != nil && owner != nil && *owner == s.DiscordID:
		s.State = "linked"
	case s.DoneAt != nil:
		s.State = "failed" // challenge seen but the profile was meanwhile linked to someone else / unlinked
	case now.UTC().After(s.ExpiresAt):
		s.State = "expired"
	default:
		s.State = "pending"
	}
	return s, nil
}

// UnlinkDiscord removes pid's link. discordID "" = any owner (moderator unlink); otherwise only if it is theirs.
func (c *Connection) UnlinkDiscord(pid uint32, discordID string) (bool, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var tagRows int64
	if discordID == "" {
		tag, err := c.pool.Exec(ctx, `DELETE FROM ffc_discord_links WHERE profile_id = $1`, int64(pid))
		if err != nil {
			return false, err
		}
		tagRows = tag.RowsAffected()
	} else {
		tag, err := c.pool.Exec(ctx, `DELETE FROM ffc_discord_links WHERE profile_id = $1 AND discord_id = $2`, int64(pid), discordID)
		if err != nil {
			return false, err
		}
		tagRows = tag.RowsAffected()
	}
	return tagRows == 1, nil
}

type DiscordProfile struct {
	ProfileID  uint32    `json:"profile_id"`
	DiscordID  string    `json:"discord_id"`
	Name       string    `json:"name"`    // in-game name, else the modded leaderboard name
	IGN        string    `json:"ign"`     // the save's in-game name (users.last_ingamesn)
	LBName     string    `json:"lb_name"` // the modded ROM's leaderboard name (ffc_lb_names), "" when none
	FriendCode string    `json:"friend_code"`
	Game       string    `json:"game"` // the save's game code: VDEE (US) or VDEJ (Japan) (batch 153)
	Device     string    `json:"device"`
	LinkedAt   time.Time `json:"linked_at"`
	Banned     bool      `json:"banned"` // an active game-server ban (/api/ban) on this profile
}

// activeBanSQL is true for a users row (alias u) with an active ban, the same rule as the login check.
const activeBanSQL = `(COALESCE(u.has_ban, false) AND (u.ban_expires IS NULL OR u.ban_expires > (now() AT TIME ZONE 'UTC')))`

// DiscordProfiles: the profiles linked to discordID ("" = every link).
func (c *Connection) DiscordProfiles(discordID string) ([]DiscordProfile, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, `SELECT l.profile_id, l.discord_id, COALESCE(NULLIF(u.last_ingamesn, ''), NULLIF(n.name, ''), ''),
		COALESCE(u.last_ingamesn, ''), COALESCE(n.name, ''), COALESCE(u.gsbrcd, ''), l.device, l.linked_at, `+activeBanSQL+`
		FROM ffc_discord_links l LEFT JOIN users u ON u.profile_id = l.profile_id LEFT JOIN ffc_lb_names n ON n.profile_id = l.profile_id
		WHERE $1 = '' OR l.discord_id = $1 ORDER BY l.discord_id, l.linked_at`, discordID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscordProfile{}
	for rows.Next() {
		var p DiscordProfile
		var pid int64
		var gsbrcd string
		var banned *bool
		if err := rows.Scan(&pid, &p.DiscordID, &p.Name, &p.IGN, &p.LBName, &gsbrcd, &p.Device, &p.LinkedAt, &banned); err != nil {
			return nil, err
		}
		p.ProfileID = uint32(pid)
		p.Banned = banned != nil && *banned
		if len(gsbrcd) >= 4 {
			p.FriendCode, p.Game = common.CalcFriendCodeString(p.ProfileID, gsbrcd[:4]), gsbrcd[:4]
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// BannedLink is a linked profile with an active ban.
type BannedLink struct {
	ProfileID uint32 `json:"profile_id"`
	DiscordID string `json:"discord_id"`
}

// BannedLinks: every linked profile with an active game-server ban.
func (c *Connection) BannedLinks() ([]BannedLink, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, `SELECT l.profile_id, l.discord_id FROM ffc_discord_links l JOIN users u ON u.profile_id = l.profile_id
		WHERE `+activeBanSQL+` ORDER BY l.discord_id, l.profile_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BannedLink{}
	for rows.Next() {
		var b BannedLink
		var pid int64
		if err := rows.Scan(&pid, &b.DiscordID); err != nil {
			return nil, err
		}
		b.ProfileID = uint32(pid)
		out = append(out, b)
	}
	return out, rows.Err()
}

// TransferDiscord moves every profile linked to Discord account from onto account to (a player who lost their
// Discord account; the bot moves the ratings). Returns how many links moved.
func (c *Connection) TransferDiscord(from, to string) (int64, error) {
	if !ValidDiscordID(from) || !ValidDiscordID(to) || from == to {
		return 0, ErrBadDiscordID
	}
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, `UPDATE ffc_discord_links SET discord_id = $2 WHERE discord_id = $1`, from, to)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ModdedResult is one confirmed modded-ROM battle report (match_results: both consoles reported the same outcome).
type ModdedResult struct {
	ID        int64     `json:"id"`
	PidA      uint32    `json:"pid_a"`
	PidB      uint32    `json:"pid_b"`
	WinnerPID uint32    `json:"winner_pid"` // 0 for a draw
	Draw      bool      `json:"draw"`
	CreatedAt time.Time `json:"created_at"`
}

// ConfirmedResults: confirmed modded-ROM battle results between profiles a and b (either order) created in
// [from, to), oldest first. Abandon rows (no report) are left out.
func (c *Connection) ConfirmedResults(a, b uint32, from, to time.Time) ([]ModdedResult, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, `SELECT id, pid_a, pid_b, COALESCE(winner_pid, 0), draw, created_at FROM match_results
		WHERE ((pid_a = $1 AND pid_b = $2) OR (pid_a = $2 AND pid_b = $1)) AND status = 'confirmed' AND COALESCE(source, '') <> 'abandon'
		AND created_at >= $3 AND created_at < $4 ORDER BY created_at, id LIMIT 100`, int64(a), int64(b), from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ModdedResult{}
	for rows.Next() {
		var r ModdedResult
		var pa, pb, w int64
		if err := rows.Scan(&r.ID, &pa, &pb, &w, &r.Draw, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.PidA, r.PidB, r.WinnerPID = uint32(pa), uint32(pb), uint32(w)
		if r.Draw {
			r.WinnerPID = 0
		}
		r.CreatedAt = r.CreatedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

type BotBattle struct {
	ID           int64     `json:"id"`
	HostPID      uint32    `json:"host_pid"`
	GuestPID     uint32    `json:"guest_pid"`
	HostDiscord  string    `json:"host_discord"`
	GuestDiscord string    `json:"guest_discord"`
	HostName     string    `json:"host_name"`
	GuestName    string    `json:"guest_name"`
	MType        int       `json:"mtype"`
	StartedAt    time.Time `json:"started_at"`
	EndedAt      time.Time `json:"ended_at"`
	DurationS    int64     `json:"duration_s"`
	EndReason    string    `json:"end_reason"`
	HostBanned   bool      `json:"host_banned"`
	GuestBanned  bool      `json:"guest_banned"`
	// Batch 42: booleans only (no address, prefix or device id is ever served).
	SameConsole bool `json:"same_console"`
	SameNetwork bool `json:"same_network"`
	// NoRecord (batch 198): the consoles were connected directly, so there is no recording and no result of the server.
	NoRecord bool `json:"no_record,omitempty"`
}

// BattlesSince: connected, ended battles with id > after (oldest first), with the players' Discord ids when
// linked (empty otherwise). Batch 89: Battle with Anyone rows (MTypeAnyone) are left out, so the bot keeps seeing the
// friend battles it saw before they were recorded (owner 2026-12-21: Anyone is casual by default, decided in the bot later).
func (c *Connection) BattlesSince(after int64, limit int) ([]BotBattle, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, `SELECT b.id, b.host_pid, b.guest_pid, COALESCE(lh.discord_id, ''), COALESCE(lg.discord_id, ''),
		COALESCE(NULLIF(nh.name, ''), uh.last_ingamesn, ''), COALESCE(NULLIF(ng.name, ''), ug.last_ingamesn, ''),
		b.mtype, COALESCE(b.natneg_at, b.reserved_at), b.ended_at, b.end_reason,
		COALESCE(uh.has_ban, false) AND (uh.ban_expires IS NULL OR uh.ban_expires > (now() AT TIME ZONE 'UTC')),
		COALESCE(ug.has_ban, false) AND (ug.ban_expires IS NULL OR ug.ban_expires > (now() AT TIME ZONE 'UTC')),
		b.same_console, b.same_network,
		b.record_file IS NULL AND COALESCE(b.relay_state IN ('fallback', 'not_selected', 'none'), false)
		FROM ffc_battles b
		LEFT JOIN ffc_discord_links lh ON lh.profile_id = b.host_pid LEFT JOIN ffc_discord_links lg ON lg.profile_id = b.guest_pid
		LEFT JOIN users uh ON uh.profile_id = b.host_pid LEFT JOIN users ug ON ug.profile_id = b.guest_pid
		LEFT JOIN ffc_lb_names nh ON nh.profile_id = b.host_pid LEFT JOIN ffc_lb_names ng ON ng.profile_id = b.guest_pid
		WHERE b.id > $1 AND b.connected AND b.ended_at IS NOT NULL AND b.mtype <> $3 ORDER BY b.id LIMIT $2`, after, limit, MTypeAnyone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BotBattle{}
	for rows.Next() {
		var b BotBattle
		var h, g int64
		var hb, gb *bool
		if err := rows.Scan(&b.ID, &h, &g, &b.HostDiscord, &b.GuestDiscord, &b.HostName, &b.GuestName, &b.MType, &b.StartedAt, &b.EndedAt, &b.EndReason,
			&hb, &gb, &b.SameConsole, &b.SameNetwork, &b.NoRecord); err != nil {
			return nil, err
		}
		b.HostBanned, b.GuestBanned = hb != nil && *hb, gb != nil && *gb
		b.HostPID, b.GuestPID = uint32(h), uint32(g)
		b.DurationS = int64(b.EndedAt.Sub(b.StartedAt) / time.Second)
		out = append(out, b)
	}
	return out, rows.Err()
}

type Playtime struct {
	ActiveS int64 `json:"active_s"`
	MatchS  int64 `json:"match_s"`
	SearchS int64 `json:"search_s"`
	LobbyS  int64 `json:"lobby_s"`
}

type DiscordPlaytime struct {
	All   Playtime `json:"all"`
	Week  Playtime `json:"last_7_days"`
	Today Playtime `json:"today"`
	// Per server day active seconds (last 400 days), for per-day XP caps.
	Days map[string]int64 `json:"days"`
}

// PlaytimeForDiscord sums the playtime of every profile linked to discordID.
func (c *Connection) PlaytimeForDiscord(discordID string, now time.Time) (DiscordPlaytime, error) {
	out := DiscordPlaytime{Days: map[string]int64{}}
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, `SELECT p.day, SUM(p.active_s), SUM(p.match_s), SUM(p.search_s), SUM(p.lobby_s)
		FROM ffc_playtime_daily p JOIN ffc_discord_links l ON l.profile_id = p.profile_id
		WHERE l.discord_id = $1 GROUP BY p.day`, discordID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	// "today" and the last 7 days are server days (common.CurrentServerDay).
	todayDate := common.CurrentServerDay().Date(now)
	today := todayDate.Format("2006-01-02")
	weekStart := todayDate.AddDate(0, 0, -6).Format("2006-01-02")
	horizon := todayDate.AddDate(0, 0, -400).Format("2006-01-02")
	for rows.Next() {
		var day time.Time
		var p Playtime
		if err := rows.Scan(&day, &p.ActiveS, &p.MatchS, &p.SearchS, &p.LobbyS); err != nil {
			return out, err
		}
		d := day.Format("2006-01-02")
		add := func(t *Playtime) {
			t.ActiveS += p.ActiveS
			t.MatchS += p.MatchS
			t.SearchS += p.SearchS
			t.LobbyS += p.LobbyS
		}
		add(&out.All)
		if d >= weekStart {
			add(&out.Week)
		}
		if d == today {
			add(&out.Today)
		}
		if d >= horizon {
			out.Days[d] = p.ActiveS
		}
	}
	return out, rows.Err()
}

// SweepLinkRequests deletes finished/expired link requests older than ChallengeReuseAfter (they only exist to
// keep challenge ids from being reissued).
func (c *Connection) SweepLinkRequests(now time.Time) (int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, `DELETE FROM ffc_discord_link_requests WHERE created_at < $1`, now.UTC().Add(-ChallengeReuseAfter))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
