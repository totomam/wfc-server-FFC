package database

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"wwfc/common"

	"github.com/jackc/pgx/v4"
)

// Ownership checks for the Discord bot (batch 14; owner: prove console ownership without DMs, idea from Retro
// Rewind's friend-bot, nothing copied). A "friend bot" here is a one-time challenge profile id from the same range as
// the /link challenges (ChallengePIDMin..ChallengePIDMax): it is never a users row, can't become one (login.go and
// user.go refuse to create or move a profile into ReservedProfileIDMin..), and never logs in, so to a console it is a
// friend that never comes online. How the server sees it (FFC.md "Ownership checks"): a DS keeps its friend roster
// itself and, at every GPCM login, sends `addbuddy` for each roster entry the server doesn't list as a buddy - this
// server lists none (WiiLink keeps no buddy table), so a code added in the roster reaches gpcm/friend.go addFriend at
// the next login, one-sided (the other side never needs to exist or answer).
//
//   kind 'verify'  - a linked player re-proves control of a linked profile: the check's challenge must be added by that
//                    profile within OwnerCheckTTL. Sets ffc_discord_links.verified_at (the bot's "verified owner").
//   kind 'restore' - a main-server mod checks which candidate of a restore review (R-code) is the requester's console.
//                    Two signals, kept apart because they are not equally strong:
//                      friend_at  the candidate profile added the check's code (as 'verify': binds the console to
//                                 whoever saw the code, i.e. the Discord player the mod gave it to);
//                      login_at   the candidate profile completed a GPCM login inside the window (a console stuck in
//                                 error 60000 never reaches the friend sync - its login is answered with the
//                                 throwaway id and the game disconnects - so this is the only thing such a console
//                                 can show). Weaker: ANY connect of that console counts, whoever is behind it, and a
//                                 stuck player retries often. login_count and presented_old (the login carried the
//                                 profile id of the friend code typed on the restore page, i.e. the save holds it;
//                                 an edited save can carry any id) help the mod judge it.
//
// Neither signal proves who owns the OLD friend code: a check shows which console the Discord player controls, so a
// restore doesn't move a friend code onto someone else's console. The mod still confirms the code itself (RestoreConfirmText
// in the bot). No IP is read or stored. Rows are swept after ChallengeReuseAfter (they also keep challenge ids unique).

const ffcOwnerCheckTables = `
CREATE TABLE IF NOT EXISTS public.ffc_owner_checks (
	id bigserial PRIMARY KEY,
	kind character varying NOT NULL CHECK (kind IN ('verify', 'restore')),
	discord_id character varying NOT NULL CHECK (discord_id ~ '^[0-9]{1,20}$'),
	profile_id bigint NOT NULL,
	challenge_pid bigint NOT NULL,
	review_ref bigint NOT NULL DEFAULT 0,
	old_pid bigint NOT NULL DEFAULT 0,
	started_by character varying NOT NULL DEFAULT '' CHECK (started_by ~ '^[0-9]{0,20}$'),
	created_at timestamp without time zone NOT NULL,
	expires_at timestamp without time zone NOT NULL,
	friend_at timestamp without time zone,
	login_at timestamp without time zone,
	login_count integer NOT NULL DEFAULT 0,
	presented_old boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS ffc_owner_checks_challenge_idx ON public.ffc_owner_checks (challenge_pid, created_at);
CREATE INDEX IF NOT EXISTS ffc_owner_checks_profile_idx ON public.ffc_owner_checks (profile_id, expires_at);
CREATE INDEX IF NOT EXISTS ffc_owner_checks_ref_idx ON public.ffc_owner_checks (review_ref) WHERE review_ref <> 0;
ALTER TABLE public.ffc_discord_links ADD COLUMN IF NOT EXISTS verified_at timestamp without time zone;`

const (
	OwnerCheckTTL = 10 * time.Minute
	// Open (unexpired, not proved by the friend code) checks at once: per Discord account for 'verify', per review
	// for 'restore'.
	maxOpenVerifyChecks  = 3
	maxOpenRestoreChecks = 5
	// ReservedProfileIDMin..: the server's own ids (its serial profiles from 1000000000, Plaza ghost owner 999000001,
	// link and ownership challenges). No login, restore or profile id update may create or move a profile to one a
	// client asks for, so nobody can log in as a friend bot (was ">= 1000000000" before batch 14).
	ReservedProfileIDMin = 999000000
)

var (
	ErrOwnerCheckNotLinked     = errors.New("not_linked")
	ErrOwnerCheckTooMany       = errors.New("too_many_checks")
	ErrOwnerCheckNotCandidate  = errors.New("not_a_candidate")
	ErrOwnerCheckCandidateGone = errors.New("candidate_gone")
	ErrOwnerCheckReviewClosed  = errors.New("review_closed")
	ErrOwnerCheckBadKind       = errors.New("bad_kind")
	ErrOwnerCheckNotFound      = errors.New("not_found")
)

// IsReservedProfileID: no real profile may be created at or moved to pid.
func IsReservedProfileID(pid uint32) bool { return pid >= ReservedProfileIDMin }

// pickChallengePID takes the challenge allocation lock and returns a free challenge id: not a profile, and not handed
// out by a link request or an ownership check within ChallengeReuseAfter. Two starts at once never get the same id.
func pickChallengePID(ctx context.Context, tx pgx.Tx, now time.Time) (int64, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7203105)`); err != nil {
		return 0, err
	}
	var challenge int64
	err := tx.QueryRow(ctx, `SELECT g FROM generate_series($1::bigint, $2::bigint) g
		WHERE NOT EXISTS (SELECT 1 FROM ffc_discord_link_requests r WHERE r.challenge_pid = g AND r.created_at > $3)
		AND NOT EXISTS (SELECT 1 FROM ffc_owner_checks o WHERE o.challenge_pid = g AND o.created_at > $3)
		AND NOT EXISTS (SELECT 1 FROM users WHERE profile_id = g)
		ORDER BY random() LIMIT 1`, int64(ChallengePIDMin), int64(ChallengePIDMax), now.Add(-ChallengeReuseAfter)).Scan(&challenge)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrLinkNoChallenge
	}
	return challenge, err
}

type OwnerCheckStart struct {
	CheckID       int64     `json:"check_id"`
	Kind          string    `json:"kind"`
	ProfileID     uint32    `json:"profile_id"`
	Name          string    `json:"name"`
	ChallengeCode string    `json:"challenge_code"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// StartVerifyCheck: discordID re-proves friendCode's profile, which must be linked to discordID.
func (c *Connection) StartVerifyCheck(discordID, friendCode string, now time.Time) (OwnerCheckStart, error) {
	if !ValidDiscordID(discordID) {
		return OwnerCheckStart{}, ErrBadDiscordID
	}
	digits := fcDigits(friendCode)
	if len(digits) != 12 {
		return OwnerCheckStart{}, ErrLinkBadFriendCode
	}
	fc, _ := strconv.ParseUint(digits, 10, 64)
	pid := uint32(fc & 0xffffffff)
	if pid == 0 {
		return OwnerCheckStart{}, ErrLinkBadFriendCode
	}
	now = now.UTC()
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return OwnerCheckStart{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var gsbrcd, name string
	err = tx.QueryRow(ctx, `SELECT u.gsbrcd, COALESCE(NULLIF(u.last_ingamesn, ''), NULLIF(n.name, ''), '') FROM ffc_discord_links l
		JOIN users u ON u.profile_id = l.profile_id LEFT JOIN ffc_lb_names n ON n.profile_id = l.profile_id
		WHERE l.profile_id = $1 AND l.discord_id = $2`, int64(pid), discordID).Scan(&gsbrcd, &name)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && len(gsbrcd) < 4) {
		return OwnerCheckStart{}, ErrOwnerCheckNotLinked
	}
	if err != nil {
		return OwnerCheckStart{}, err
	}
	if p, ok := common.FriendCodePID(digits, gsbrcd[:4]); !ok || p != pid {
		return OwnerCheckStart{}, ErrLinkBadFriendCode
	}
	var open int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM ffc_owner_checks WHERE kind = 'verify' AND discord_id = $1 AND friend_at IS NULL AND expires_at > $2`,
		discordID, now).Scan(&open); err != nil {
		return OwnerCheckStart{}, err
	}
	if open >= maxOpenVerifyChecks {
		return OwnerCheckStart{}, ErrOwnerCheckTooMany
	}
	res, err := insertOwnerCheck(ctx, tx, "verify", discordID, pid, gsbrcd, 0, 0, "", now)
	if err != nil {
		return OwnerCheckStart{}, err
	}
	res.Name = name
	return res, tx.Commit(ctx)
}

// StartRestoreCheck: mod modID asks Discord player discordID to show that candidate pid of pending review ref is
// their console.
func (c *Connection) StartRestoreCheck(ref int64, pid uint32, discordID, modID string, now time.Time) (OwnerCheckStart, error) {
	if !ValidDiscordID(discordID) || !ValidDiscordID(modID) {
		return OwnerCheckStart{}, ErrBadDiscordID
	}
	now = now.UTC()
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return OwnerCheckStart{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var pending, exists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ffc_restore_requests WHERE review_ref = $1),
		EXISTS(SELECT 1 FROM ffc_restore_requests WHERE review_ref = $1 AND status = 'pending_review')`, ref).Scan(&exists, &pending); err != nil {
		return OwnerCheckStart{}, err
	}
	switch {
	case !exists:
		return OwnerCheckStart{}, ErrRestoreReviewNotFound
	case !pending:
		return OwnerCheckStart{}, ErrOwnerCheckReviewClosed
	}
	var typedFC string
	var gsbrcd, name *string
	err = tx.QueryRow(ctx, `SELECT r.friend_code, u.gsbrcd, u.last_ingamesn FROM ffc_restore_requests r
		LEFT JOIN users u ON u.profile_id = r.new_profile_id AND u.user_id = r.new_user_id
		WHERE r.review_ref = $1 AND r.status = 'pending_review' AND r.new_profile_id = $2 ORDER BY r.id LIMIT 1`, ref, int64(pid)).Scan(&typedFC, &gsbrcd, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return OwnerCheckStart{}, ErrOwnerCheckNotCandidate
	}
	if err != nil {
		return OwnerCheckStart{}, err
	}
	if gsbrcd == nil || len(*gsbrcd) < 4 {
		return OwnerCheckStart{}, ErrOwnerCheckCandidateGone
	}
	var open int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM ffc_owner_checks WHERE kind = 'restore' AND review_ref = $1 AND friend_at IS NULL AND expires_at > $2`,
		ref, now).Scan(&open); err != nil {
		return OwnerCheckStart{}, err
	}
	if open >= maxOpenRestoreChecks {
		return OwnerCheckStart{}, ErrOwnerCheckTooMany
	}
	// The profile id of the friend code the player typed, in the candidate's game (0 when it doesn't fit).
	oldPID, ok := common.FriendCodePID(friendCodeDigits(typedFC), (*gsbrcd)[:4])
	if !ok {
		oldPID = 0
	}
	res, err := insertOwnerCheck(ctx, tx, "restore", discordID, pid, *gsbrcd, ref, oldPID, modID, now)
	if err != nil {
		return OwnerCheckStart{}, err
	}
	if name != nil {
		res.Name = *name
	}
	return res, tx.Commit(ctx)
}

func insertOwnerCheck(ctx context.Context, tx pgx.Tx, kind, discordID string, pid uint32, gsbrcd string, ref int64, oldPID uint32, modID string, now time.Time) (OwnerCheckStart, error) {
	challenge, err := pickChallengePID(ctx, tx, now)
	if err != nil {
		return OwnerCheckStart{}, err
	}
	expires := now.Add(OwnerCheckTTL)
	var id int64
	if err = tx.QueryRow(ctx, `INSERT INTO ffc_owner_checks (kind, discord_id, profile_id, challenge_pid, review_ref, old_pid, started_by, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`, kind, discordID, int64(pid), challenge, ref, int64(oldPID), modID, now, expires).Scan(&id); err != nil {
		return OwnerCheckStart{}, err
	}
	return OwnerCheckStart{CheckID: id, Kind: kind, ProfileID: pid, ExpiresAt: expires,
		ChallengeCode: common.CalcFriendCodeString(uint32(challenge), gsbrcd[:4])}, nil
}

// CompleteOwnerCheckFriend: profile pid sent addbuddy for challenge. Marks the open check with that challenge for
// that profile (nothing for another profile, an expired check or one already proved); a 'verify' check also sets the
// link's verified_at, as long as the profile is still linked to the same Discord account. id 0 = nothing matched.
func (c *Connection) CompleteOwnerCheckFriend(pid, challenge uint32, now time.Time) (id int64, kind string, err error) {
	now = now.UTC()
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var discordID string
	err = tx.QueryRow(ctx, `UPDATE ffc_owner_checks SET friend_at = $3
		WHERE friend_at IS NULL AND id = (SELECT id FROM ffc_owner_checks WHERE profile_id = $1 AND challenge_pid = $2 AND friend_at IS NULL
			AND created_at <= $3 AND expires_at > $3 ORDER BY id DESC LIMIT 1)
		RETURNING id, kind, discord_id`, int64(pid), int64(challenge), now).Scan(&id, &kind, &discordID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	if kind == "verify" {
		if _, err = tx.Exec(ctx, `UPDATE ffc_discord_links SET verified_at = $3 WHERE profile_id = $1 AND discord_id = $2`,
			int64(pid), discordID, now); err != nil {
			return 0, "", err
		}
	}
	return id, kind, tx.Commit(ctx)
}

// NoteOwnerCheckLogin: profile pid completed a GPCM login; presented is the profile id the console's save asked for
// (0 = none). Counts it on every open 'restore' check of that profile. Returns how many checks it touched.
func (c *Connection) NoteOwnerCheckLogin(pid, presented uint32, now time.Time) (int64, error) {
	now = now.UTC()
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, `UPDATE ffc_owner_checks SET login_at = COALESCE(login_at, $3), login_count = login_count + 1,
		presented_old = presented_old OR ($2 <> 0 AND old_pid = $2)
		WHERE kind = 'restore' AND profile_id = $1 AND created_at <= $3 AND expires_at > $3`, int64(pid), int64(presented), now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

type OwnerCheck struct {
	CheckID      int64      `json:"check_id"`
	Kind         string     `json:"kind"`
	DiscordID    string     `json:"discord_id"`
	ProfileID    uint32     `json:"profile_id"`
	Ref          string     `json:"ref,omitempty"` // "R-12" for a restore check
	StartedBy    string     `json:"started_by,omitempty"`
	State        string     `json:"state"` // verified | connected | pending | expired
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	FriendAt     *time.Time `json:"friend_at"`
	LoginAt      *time.Time `json:"login_at"`
	LoginCount   int        `json:"login_count"`
	PresentedOld bool       `json:"presented_old"`
}

// state: verified (the code was added) wins; a restore check that only saw a login is connected; else pending
// until it expires.
func (o *OwnerCheck) setState(now time.Time) {
	switch {
	case o.FriendAt != nil:
		o.State = "verified"
	case o.LoginAt != nil:
		o.State = "connected"
	case now.UTC().Before(o.ExpiresAt):
		o.State = "pending"
	default:
		o.State = "expired"
	}
}

const selectOwnerCheck = `SELECT id, kind, discord_id, profile_id, review_ref, started_by, created_at, expires_at, friend_at, login_at,
	login_count, presented_old FROM ffc_owner_checks`

func scanOwnerCheck(row pgx.Row, now time.Time) (OwnerCheck, error) {
	var o OwnerCheck
	var pid, ref int64
	if err := row.Scan(&o.CheckID, &o.Kind, &o.DiscordID, &pid, &ref, &o.StartedBy, &o.CreatedAt, &o.ExpiresAt, &o.FriendAt, &o.LoginAt,
		&o.LoginCount, &o.PresentedOld); err != nil {
		return o, err
	}
	o.ProfileID = uint32(pid)
	if ref != 0 {
		o.Ref = "R-" + strconv.FormatInt(ref, 10)
	}
	o.setState(now)
	return o, nil
}

// OwnerCheckByID: one check (ErrOwnerCheckNotFound when swept or never made).
func (c *Connection) OwnerCheckByID(id int64, now time.Time) (OwnerCheck, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	o, err := scanOwnerCheck(c.pool.QueryRow(ctx, selectOwnerCheck+` WHERE id = $1`, id), now)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, ErrOwnerCheckNotFound
	}
	return o, err
}

// OwnerChecksForReviews: the restore checks of reviews refs, newest first (at most 20 per review).
func (c *Connection) OwnerChecksForReviews(refs []int64, now time.Time) ([]OwnerCheck, error) {
	out := []OwnerCheck{}
	if len(refs) == 0 {
		return out, nil
	}
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, `SELECT id, kind, discord_id, profile_id, review_ref, started_by, created_at, expires_at, friend_at, login_at,
		login_count, presented_old FROM (
			SELECT *, row_number() OVER (PARTITION BY review_ref ORDER BY id DESC) AS n FROM ffc_owner_checks
			WHERE kind = 'restore' AND review_ref = ANY($1)) x
		WHERE n <= 20 ORDER BY review_ref DESC, id DESC`, refs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		o, err := scanOwnerCheck(rows, now)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ParseReviewRefs: "R-12,13" -> [12 13] (at most 50; false on anything else).
func ParseReviewRefs(s string) ([]int64, bool) {
	var out []int64
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if len(part) > 1 && (part[0] == 'R' || part[0] == 'r') {
			part = strings.TrimPrefix(part[1:], "-")
		}
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil || n <= 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, len(out) > 0 && len(out) <= 50
}

// SweepOwnerChecks deletes checks older than ChallengeReuseAfter (after that their challenge ids may be reissued).
func (c *Connection) SweepOwnerChecks(now time.Time) (int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, `DELETE FROM ffc_owner_checks WHERE created_at < $1`, now.UTC().Add(-ChallengeReuseAfter))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
