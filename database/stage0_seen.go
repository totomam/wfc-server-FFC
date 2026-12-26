package database

// Stage-0 patch status per console (batch 12 audit item E, ready for the public patch launch). A stage-0 "boot" Nd
// request (nas/dls_boot.go) only ever comes from the patched ROM - stock games never ask - so it is noted here per
// DWC userid (the console) and game code: first and last time seen. Per profile it is a join, the same userid +
// gsbrcd-prefix match as ProfilesOfUser:
//
//	SELECT u.profile_id, s.first_seen_at, s.last_seen_at FROM users u
//	JOIN ffc_stage0_seen s ON s.user_id = u.user_id AND u.gsbrcd LIKE s.gamecd || '%';
//
// Keyed by userid, not profile_id, on purpose: the boot request names the console, not a save, and a userid survives a
// friend-code restore (restore_requests.go moves profile_id only), so nothing here has to follow a restore or undo.
// Never an IP address: only the userid the request's SVCLOC token was issued for (nas dlsUser), the game code and the
// two timestamps.
//
// last_seen_at moves at most once an hour per console (the WHERE on the upsert), so a loader visiting the Wi-Fi menu
// repeatedly is one write an hour, not one per visit; the NAS side also skips the call within the hour (in memory).
const ffcStage0SeenTable = `
CREATE TABLE IF NOT EXISTS public.ffc_stage0_seen (
	user_id bigint NOT NULL,
	gamecd character varying(4) NOT NULL,
	first_seen_at timestamp without time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_seen_at timestamp without time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (user_id, gamecd)
);`

const queryNoteStage0Seen = `INSERT INTO ffc_stage0_seen (user_id, gamecd) SELECT $1::bigint, $2::varchar WHERE EXISTS (SELECT 1 FROM users WHERE user_id = $1::bigint)
ON CONFLICT (user_id, gamecd) DO UPDATE SET last_seen_at = CURRENT_TIMESTAMP
WHERE ffc_stage0_seen.last_seen_at < CURRENT_TIMESTAMP - interval '1 hour'`

func (c *Connection) CreateStage0SeenTable() error {
	ctx, cancel := c.migrateCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, ffcStage0SeenTable)
	return err
}

// NoteStage0Seen records (for a console with a profile here) that console userID asked a stage-0 boot manifest for game gamecd (4 characters).
func (c *Connection) NoteStage0Seen(userID uint64, gamecd string) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, queryNoteStage0Seen, int64(userID), gamecd)
	return err
}
