package sake

import (
	"errors"
	"unicode/utf16"
	"unicode/utf8"

	"wwfc/common"
	"wwfc/database"
	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/jackc/pgx/v5"
)

// Batch 143: one Team Plaza for the US and the Japanese game (owner 2026-12-25). Each game still stores its teams in its own
// table. Whoever searches, opens or rates a team also reaches the other game's table (SakeTable.Partner), and every name
// goes out in the length of the asking game (fitText in fillResponseValues). "plaza_separate" in ffc_match.json switches the
// sharing off, read live.

// partnerOf is the other game's table id, "" when there is none or the sharing is off.
func partnerOf(table *SakeTable) string {
	if table == nil || table.Partner == "" || ffcmatch.GetConfig().PlazaSeparate {
		return ""
	}
	return table.Partner
}

// getSakeRecords is db.GetSakeRecords (a test replaces it).
var getSakeRecords = func(gameID int, owners []int32, tableID string, ids []int32, fields []string, expr string) ([]database.SakeRecord, error) {
	return db.GetSakeRecords(gameID, owners, tableID, ids, fields, expr)
}

// getSharedRecords is getSakeRecords for a public read: the table's own records, then those of the other game's table. A record
// keeps the table it is stored in, and a player with a team in both is shown with the own table's. The two tables number their records on their own, so one of the other table whose number
// the own table has too is left out: opening or rating it would mean the own one.
func getSharedRecords(gameID int, table *SakeTable, owners []int32, tableID string, ids []int32, fields []string, expr string) ([]database.SakeRecord, error) {
	records, err := getSakeRecords(gameID, owners, tableID, ids, fields, expr)
	partner := partnerOf(table)
	if err != nil || partner == "" {
		return records, err
	}
	others, err := getSakeRecords(gameID, owners, partner, ids, fields, expr)
	if err != nil {
		logging.Error("SAKE", "Failed to read the other game's Team Plaza:", err) // the own teams are still shown
	}
	if err != nil || len(others) == 0 {
		return records, nil
	}
	numbers := make([]int32, len(others))
	for i, r := range others {
		numbers[i] = r.RecordId
	}
	same, err := getSakeRecords(gameID, nil, tableID, numbers, nil, "")
	if err != nil {
		logging.Error("SAKE", "Failed to compare the two Team Plaza tables:", err)
		return records, nil
	}
	taken := map[int32]bool{}
	for _, r := range same {
		taken[r.RecordId] = true
	}
	owns := map[int32]bool{}
	for _, r := range records {
		owns[r.OwnerId] = true
	}
	for _, r := range others {
		if !taken[r.RecordId] && !owns[r.OwnerId] {
			records = append(records, r)
		}
	}
	return records, nil
}

// rateShared rates a record of the table, or of the other game's table if the own one has no such record.
func rateShared(gameInfo common.GameInfo, table *SakeTable, tableID string, recordID, rater int32, rating byte) (num, sum int64, err error) {
	num, sum, err = db.RateSakeRecord(gameInfo.GameID, tableID, recordID, rater, rating)
	if partner := partnerOf(table); partner != "" && errors.Is(err, pgx.ErrNoRows) {
		return db.RateSakeRecord(gameInfo.GameID, partner, recordID, rater, rating)
	}
	return num, sum, err
}

// fitText cuts a text to at most limit UTF-16 units, the way the DS counts, and never through a character.
func fitText(s string, limit int) string {
	units := 0
	for i, r := range s {
		n := utf16.RuneLen(r)
		if n < 1 || r == utf8.RuneError {
			n = 1
		}
		if units += n; units > limit {
			return s[:i]
		}
	}
	return s
}

// fieldLimit is the longest text a field of a Team Plaza table may hold.
func fieldLimit(table *SakeTable, field string) (int, bool) {
	if table == nil || !table.TeamPlaza {
		return 0, false
	}
	f, ok := table.Fields[field]
	return f.LengthLimit, ok && f.Type == database.SakeFieldTypeUnicodeString && f.LengthLimit > 0
}
