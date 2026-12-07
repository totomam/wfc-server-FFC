package api

import (
	"net/http"
	"sort"
	"strconv"
	"time"
	"wwfc/common"
	"wwfc/database"
	"wwfc/logging"
)

// Dashboard stats (FFC.md "Stats collection"; tables in database/ffc_stats.go, filled with <ffcStats><enabled>).
//   GET /api/ffc/admin/stats_daily?days=N   (moderator; N server days including today, default 14, max 120)
// Returns the daily snapshots, downloads per item, restore page funnel, country totals and the Battle with Anyone
// searches summarised per server day (counts by outcome, median wait). No IP addresses, no player names.

const (
	statsDailyDefaultDays = 14
	statsDailyMaxDays     = 120
)

// ffcStatsSince is the database read (a seam for tests).
var ffcStatsSince = func(fromDay, fromTime time.Time) (database.StatsDaily, error) {
	return db.StatsSince(fromDay, fromTime)
}

// searchDay is one server day of Battle with Anyone searches.
type searchDay struct {
	Day              string  `json:"day"`
	Searches         int     `json:"searches"`
	Matched          int     `json:"matched"`
	Cancelled        int     `json:"cancelled"`
	Timeout          int     `json:"timeout"`
	Disconnect       int     `json:"disconnect"`
	MedianWaitS      float64 `json:"median_wait_s"`
	MedianMatchWaitS float64 `json:"median_matched_wait_s"`
}

func HandleFFCAdminStatsDaily(w http.ResponseWriter, r *http.Request) {
	q, err := parseGet(r, w, RoleModerator)
	if err != nil {
		return
	}
	days := statsDailyDefaultDays
	if v := q.Get("days"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil && n > 0 {
			days = n
		}
	}
	days = min(days, statsDailyMaxDays)
	sd := common.CurrentServerDay()
	now := ffcNow()
	fromDay := sd.Date(now).AddDate(0, 0, -(days - 1))
	fromTime, _ := sd.Bounds(fromDay.Add(12 * time.Hour))
	st, err := ffcStatsSince(fromDay, fromTime)
	if err != nil {
		logging.Error("API", "Failed to read dashboard stats:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, map[string]any{
		"days":           days,
		"from":           fromDay.Format("2006-01-02"),
		"day_reset":      map[string]any{"zone": sd.Loc.String(), "hour": sd.Hour},
		"snapshots":      emptyIfNil(st.Snapshots),
		"downloads":      emptyIfNil(st.Downloads),
		"restore_funnel": emptyIfNil(st.Funnel),
		"countries":      emptyIfNil(st.Countries),
		"searches":       summariseSearches(st.Searches, sd),
	})
}

func emptyIfNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// summariseSearches groups searches by the server day they started in.
func summariseSearches(ss []database.Search, sd common.ServerDay) []searchDay {
	byDay := map[string]*searchDay{}
	waits := map[string][]int{}
	matchWaits := map[string][]int{}
	for _, s := range ss {
		day := sd.Date(s.StartedAt).Format("2006-01-02")
		d := byDay[day]
		if d == nil {
			d = &searchDay{Day: day}
			byDay[day] = d
		}
		d.Searches++
		switch s.Outcome {
		case database.SearchMatched:
			d.Matched++
			matchWaits[day] = append(matchWaits[day], s.WaitMS)
		case database.SearchCancelled:
			d.Cancelled++
		case database.SearchTimeout:
			d.Timeout++
		default:
			d.Disconnect++
		}
		waits[day] = append(waits[day], s.WaitMS)
	}
	out := make([]searchDay, 0, len(byDay))
	for day, d := range byDay {
		d.MedianWaitS = medianSeconds(waits[day])
		d.MedianMatchWaitS = medianSeconds(matchWaits[day])
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return out
}

func medianSeconds(ms []int) float64 {
	if len(ms) == 0 {
		return 0
	}
	s := append([]int(nil), ms...)
	sort.Ints(s)
	var m float64
	if len(s)%2 == 1 {
		m = float64(s[len(s)/2])
	} else {
		m = float64(s[len(s)/2-1]+s[len(s)/2]) / 2
	}
	return float64(int(m/100+0.5)) / 10 // seconds, one decimal
}
