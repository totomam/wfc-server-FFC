package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Tournament dates (batch 17c, owner: "pickers instead of typed dates"). The date options offer presets by
// autocomplete ("in 1 hour", "tonight 8 PM ET", "tomorrow 8 PM ET", "Saturday 2 PM ET" ...); a picked preset sends
// the canonical "YYYY-MM-DD HH:MM" (Eastern), which ParseWhen reads back. Free text still works: the old
// "YYYY-MM-DD HH:MM" and a few plain forms ("in 2 hours", "tonight", "tomorrow 7pm", "saturday 2 pm", "9:30pm").
// The reply shows the time as a Discord timestamp, so the mod sees it in their own time zone to confirm. Pure.

// whenLayout: the canonical value of a picked preset (Eastern, the bot's zone).
const whenLayout = "2006-01-02 15:04"

// whenLayoutZone: the canonical value for a time in the repeated hour of the fall-back night, whose plain form would
// read back as the first (EDT) occurrence.
const whenLayoutZone = "2006-01-02 15:04 MST"

// whenValue: the canonical value of t (whenLayout, plus the zone abbreviation only when the plain form is ambiguous).
func whenValue(t time.Time, loc *time.Location) string {
	l := t.In(loc)
	plain := l.Format(whenLayout)
	if back, err := time.ParseInLocation(whenLayout, plain, loc); err == nil && back.Equal(l.Truncate(time.Minute)) {
		return plain
	}
	return l.Format(whenLayoutZone)
}

// wallForward: t was built from the wall clock want ("2006-01-02 15:04") in loc. When that wall time does not exist
// (the spring-forward gap, 02:00-02:59), Go's time.Date moves it BACK an hour (02:30 -> 01:30 EST); move it forward
// instead (02:30 -> 03:30 EDT), so a time typed in the gap is never earlier than the clock time asked for.
func wallForward(t time.Time, want string, loc *time.Location) time.Time {
	if t.In(loc).Format(whenLayout) != want {
		return t.Add(time.Hour)
	}
	return t
}

var (
	reIn = regexp.MustCompile(`^in (\d{1,3}) ?(m|min|mins|minute|minutes|h|hr|hrs|hour|hours|d|day|days)$`)
	// reAgo: "2 hours ago", "30 min ago" (batch 58, WR-M39: a past time for /mod match enter).
	reAgo     = regexp.MustCompile(`^(\d{1,3}) ?(m|min|mins|minute|minutes|h|hr|hrs|hour|hours|d|day|days) ago$`)
	reClock   = regexp.MustCompile(`^(\d{1,2})(?::(\d{2}))? ?(am|pm|a\.m\.|p\.m\.)?$`)
	weekdayOf = map[string]time.Weekday{"sunday": time.Sunday, "sun": time.Sunday, "monday": time.Monday, "mon": time.Monday,
		"tuesday": time.Tuesday, "tue": time.Tuesday, "tues": time.Tuesday, "wednesday": time.Wednesday, "wed": time.Wednesday,
		"thursday": time.Thursday, "thu": time.Thursday, "thurs": time.Thursday, "friday": time.Friday, "fri": time.Friday,
		"saturday": time.Saturday, "sat": time.Saturday}
)

// parseClock: "8", "8pm", "8 pm", "20:00", "8:30 pm" -> hour, minute. A bare hour 1-11 is PM (tournaments are in the
// evening for most players; "8" means 8 PM), 12 is noon.
func parseClock(s string) (int, int, bool) {
	m := reClock.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, 0, false
	}
	h, _ := strconv.Atoi(m[1])
	mi := 0
	if m[2] != "" {
		mi, _ = strconv.Atoi(m[2])
	}
	if mi > 59 || h > 23 {
		return 0, 0, false
	}
	switch strings.ReplaceAll(m[3], ".", "") {
	case "am":
		if h > 12 || h == 0 {
			return 0, 0, false
		}
		if h == 12 {
			h = 0
		}
	case "pm":
		if h > 12 || h == 0 {
			return 0, 0, false
		}
		if h != 12 {
			h += 12
		}
	default:
		if m[2] == "" && h >= 1 && h <= 11 {
			h += 12
		}
	}
	return h, mi, true
}

// ParseWhen reads a tournament time typed or picked by a mod, in loc (Eastern), relative to now. ok=false when it
// can't be read. The result may be in the past: the caller checks that.
func ParseWhen(raw string, now time.Time, loc *time.Location) (time.Time, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	for _, suf := range []string{" eastern", " et", " est", " edt"} {
		s = strings.TrimSpace(strings.TrimSuffix(s, suf))
	}
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return time.Time{}, false
	}
	// DST audit 2026-12-15: a canonical value in the repeated fall-back hour carries its zone abbreviation
	// ("2027-11-07 01:40 EST", see whenValue); read it before the suffix is stripped.
	// Only the exact canonical form is read this way: "20:00 EST" typed in summer keeps meaning 8 PM Eastern below.
	if z := strings.Join(strings.Fields(raw), " "); len(z) > len(whenLayout) {
		if t, err := time.ParseInLocation(whenLayoutZone, z, loc); err == nil && whenValue(t, loc) == z {
			return t, true
		}
	}
	if t, err := time.ParseInLocation(whenLayout, s, loc); err == nil {
		return wallForward(t, s, loc), true
	}
	now = now.In(loc)
	if m := reIn.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		unit := time.Minute
		switch m[2][0] {
		case 'h':
			unit = time.Hour
		case 'd':
			// DST audit 2026-12-15: "in 1 day" is the same clock time tomorrow, also across a DST change (it was
			// now + 24 h: 9 PM on the spring-forward day for "in 1 day" at 8 PM the evening before).
			return now.AddDate(0, 0, n).Truncate(time.Minute), true
		}
		return now.Add(time.Duration(n) * unit).Truncate(time.Minute), true
	}
	if m := reAgo.FindStringSubmatch(s); m != nil { // batch 58 (WR-M39)
		n, _ := strconv.Atoi(m[1])
		switch m[2][0] {
		case 'h':
			return now.Add(-time.Duration(n) * time.Hour).Truncate(time.Minute), true
		case 'd':
			return now.AddDate(0, 0, -n).Truncate(time.Minute), true
		}
		return now.Add(-time.Duration(n) * time.Minute).Truncate(time.Minute), true
	}
	day := func(offset int, h, mi int) time.Time {
		t := time.Date(now.Year(), now.Month(), now.Day()+offset, h, mi, 0, 0, loc)
		return wallForward(t, time.Date(now.Year(), now.Month(), now.Day()+offset, h, mi, 0, 0, time.UTC).Format(whenLayout), loc)
	}
	first, rest, _ := strings.Cut(s, " ")
	clock := func(def int) (int, int, bool) {
		if rest == "" {
			return def, 0, true
		}
		return parseClock(strings.TrimPrefix(strings.TrimPrefix(rest, "at "), "@ "))
	}
	switch first {
	case "tonight":
		h, mi, ok := clock(20)
		if !ok || h < 12 {
			return time.Time{}, false
		}
		return day(0, h, mi), true
	case "today":
		if h, mi, ok := clock(20); ok {
			return day(0, h, mi), true
		}
		return time.Time{}, false
	case "yesterday": // batch 58 (WR-M39): "yesterday 9pm" for /mod match enter
		if h, mi, ok := clock(20); ok {
			return day(-1, h, mi), true
		}
		return time.Time{}, false
	case "tomorrow":
		if h, mi, ok := clock(20); ok {
			return day(1, h, mi), true
		}
		return time.Time{}, false
	case "next":
		first, rest, _ = strings.Cut(rest, " ")
	}
	if wd, ok := weekdayOf[first]; ok {
		h, mi, ok := clock(20)
		if !ok {
			return time.Time{}, false
		}
		off := (int(wd) - int(now.Weekday()) + 7) % 7
		t := day(off, h, mi)
		if !t.After(now) {
			t = day(off+7, h, mi)
		}
		return t, true
	}
	if h, mi, ok := parseClock(s); ok { // a time alone: today, or tomorrow when it has passed
		t := day(0, h, mi)
		if !t.After(now) {
			t = day(1, h, mi)
		}
		return t, true
	}
	return time.Time{}, false
}

// WhenPreset is one suggestion of the date pickers.
type WhenPreset struct {
	Label string
	At    time.Time
}

// WhenPresets: the suggestions at now (loc = Eastern): in 1 and 2 hours (rounded up to 5 minutes), tonight 8 PM
// (until 7:30 PM), tomorrow 8 PM, then the coming Friday 8 PM, Saturday 2 PM and 8 PM and Sunday 2 PM (each only
// once, and never the same time as an earlier preset).
func WhenPresets(now time.Time, loc *time.Location) []WhenPreset {
	now = now.In(loc)
	r := now.Truncate(5 * time.Minute)
	if r.Before(now) {
		r = r.Add(5 * time.Minute)
	}
	out := []WhenPreset{{"In 1 hour", r.Add(time.Hour)}, {"In 2 hours", r.Add(2 * time.Hour)}}
	day := func(offset, h int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+offset, h, 0, 0, 0, loc)
	}
	seen := map[int64]bool{}
	for _, p := range out {
		seen[p.At.Unix()] = true
	}
	// Batch 100: "In 1 hour" can be 8 PM exactly; Discord refuses a menu that has a value twice.
	for _, p := range []WhenPreset{{"Tonight 8 PM ET", day(0, 20)}, {"Tomorrow 8 PM ET", day(1, 20)}} {
		if p.At.Sub(now) >= 30*time.Minute && !seen[p.At.Unix()] {
			seen[p.At.Unix()] = true
			out = append(out, p)
		}
	}
	for _, w := range []struct {
		wd   time.Weekday
		h    int
		name string
	}{{time.Friday, 20, "Friday 8 PM ET"}, {time.Saturday, 14, "Saturday 2 PM ET"}, {time.Saturday, 20, "Saturday 8 PM ET"}, {time.Sunday, 14, "Sunday 2 PM ET"}} {
		off := (int(w.wd) - int(now.Weekday()) + 7) % 7
		t := day(off, w.h)
		if !t.After(now.Add(30 * time.Minute)) {
			t = day(off+7, w.h)
		}
		if seen[t.Unix()] {
			continue
		}
		seen[t.Unix()] = true
		out = append(out, WhenPreset{w.name, t})
	}
	return out
}

// whenShort: "Sat Dec 12, 8:00 PM ET" (the zone is the bot's, always Eastern in practice).
func whenShort(t time.Time, loc *time.Location) string {
	return t.In(loc).Format("Mon Jan 2, 3:04 PM") + " ET"
}

// WhenChoices: the autocomplete suggestions for a typed date: what the typed text means (when it reads as a future
// time), then the presets that match it (all of them when none does). Values are canonical (whenLayout).
func WhenChoices(typed string, now time.Time, loc *time.Location) [][2]string {
	var out [][2]string
	typed = strings.TrimSpace(typed)
	if t, ok := ParseWhen(typed, now, loc); ok && t.After(now) {
		out = append(out, [2]string{truncRunes(fmt.Sprintf("%s → %s", typed, whenShort(t, loc)), 100), whenValue(t, loc)})
	}
	ps := WhenPresets(now, loc)
	low := strings.ToLower(typed)
	var match [][2]string
	for _, p := range ps {
		if low == "" || strings.Contains(strings.ToLower(p.Label), low) {
			match = append(match, [2]string{p.Label + " · " + whenShort(p.At, loc), whenValue(p.At, loc)})
		}
	}
	if len(match) == 0 {
		for _, p := range ps {
			match = append(match, [2]string{p.Label + " · " + whenShort(p.At, loc), whenValue(p.At, loc)})
		}
	}
	return append(out, match...)
}

// WhenConfirm: how a stored tournament time is shown back to the mod: "<t:..:F> (<t:..:R>)".
func WhenConfirm(t time.Time) string { return ts(t, "F") + " (" + ts(t, "R") + ")" }

// PastWhenPresets: the suggestions for a time that has passed (batch 55, U26: /mod match enter): 30 minutes and 1, 2
// and 3 hours ago (rounded down to 5 minutes), tonight 8 PM and 9 PM once they are over, yesterday 8 PM and 9 PM.
func PastWhenPresets(now time.Time, loc *time.Location) []WhenPreset {
	now = now.In(loc)
	r := now.Truncate(5 * time.Minute)
	out := []WhenPreset{{"30 minutes ago", r.Add(-30 * time.Minute)}, {"1 hour ago", r.Add(-time.Hour)},
		{"2 hours ago", r.Add(-2 * time.Hour)}, {"3 hours ago", r.Add(-3 * time.Hour)}}
	day := func(offset, h int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+offset, h, 0, 0, 0, loc)
	}
	for _, h := range []int{20, 21} {
		if t := day(0, h); t.Before(now) {
			out = append(out, WhenPreset{fmt.Sprintf("Today %d PM ET", h-12), t})
		}
	}
	return append(out, WhenPreset{"Yesterday 8 PM ET", day(-1, 20)}, WhenPreset{"Yesterday 9 PM ET", day(-1, 21)})
}

// PastWhenChoices: the autocomplete suggestions for a past time: what the typed text means (when it reads as a past
// time), then the presets that match it (all of them when none does). Values are canonical (whenLayout).
func PastWhenChoices(typed string, now time.Time, loc *time.Location) [][2]string {
	var out [][2]string
	typed = strings.TrimSpace(typed)
	if t, ok := ParseWhen(typed, now, loc); ok && !t.After(now) {
		out = append(out, [2]string{truncRunes(fmt.Sprintf("%s → %s", typed, whenShort(t, loc)), 100), whenValue(t, loc)})
	}
	low := strings.ToLower(typed)
	var match, all [][2]string
	for _, p := range PastWhenPresets(now, loc) {
		c := [2]string{p.Label + " · " + whenShort(p.At, loc), whenValue(p.At, loc)}
		all = append(all, c)
		if low == "" || strings.Contains(strings.ToLower(p.Label), low) {
			match = append(match, c)
		}
	}
	if len(match) == 0 {
		match = all
	}
	return append(out, match...)
}

// whenExample: a time to type, a week ahead at 8 PM ("2027-01-07 20:00").
func whenExample(now time.Time, loc *time.Location) string {
	n := now.In(loc)
	return time.Date(n.Year(), n.Month(), n.Day()+7, 20, 0, 0, 0, loc).Format(whenLayout)
}
