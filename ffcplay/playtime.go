// Package ffcplay records, for the Discord bot (api/ffc_bot.go), what the server can see of FFC play: battles
// (RESV_OK pairings, their NATNEG result and when they ended), active playtime per profile per UTC day, and
// Discord link challenges seen in addbuddy. Everything is off unless config.xml <discordBot><enabled> is true
// (Configure). The GPCM/NATNEG hooks only touch memory under a short mutex; database writes go through one
// writer goroutine with a bounded queue (a full queue drops the write with a warning, it never blocks a hook).
package ffcplay

import (
	"time"
)

// GPCM status values (FFC, observed on the live server 2026-12):
//
//	1 online / menu    3 searching (Battle with Anyone)    5 reserving a match
//	2 in a match (the side that sent RESERVATION)          6 in a match (the side that answered RESV_OK)
//
// Playtime rules (ops decision 2026-12-06, same as the playtime ranking given to the owner):
//   - in a match (2/6): counted, up to matchCap per uninterrupted stretch (a longer stretch is someone sitting in a
//     finished match);
//   - searching (3): counted, up to searchCap per stretch;
//   - anything else (menu): only lobbyGrace after the player's last command that is not a keep-alive ("ka" is sent
//     every ~2 min by an idle console);
//   - a gap of gapReset or more between two commands, or the connection closing, ends the stretch uncounted.
const (
	matchCap   = 45 * time.Minute
	searchCap  = 10 * time.Minute
	lobbyGrace = 180 * time.Second
	gapReset   = 15 * time.Minute
)

func inMatch(status string) bool { return status == "2" || status == "6" }

// Credit is seconds credited to one UTC day.
type Credit struct {
	Day                          time.Time // UTC midnight
	Active, Match, Search, Lobby float64
}

// playState is one profile's clock. Pure: no locking, no I/O (playtime_test.go drives it directly).
type playState struct {
	status    string
	lastEvent time.Time // last command of any kind
	lastReal  time.Time // last command that was not a keep-alive
	stretch   time.Duration
}

func dayOf(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

// advance credits the time since the last event under the current status, then records an event at t.
// keepAlive: the event is only a "ka". It returns the credit (zero Day when nothing was credited).
func (s *playState) advance(t time.Time, keepAlive bool) Credit {
	var c Credit
	if !s.lastEvent.IsZero() {
		d := t.Sub(s.lastEvent)
		if d < 0 {
			d = 0
		}
		if d >= gapReset {
			s.stretch = 0
		} else if d > 0 {
			var got time.Duration
			switch {
			case inMatch(s.status):
				got = capped(d, matchCap, s.stretch)
				s.stretch += d
				c.Match = got.Seconds()
			case s.status == "3":
				got = capped(d, searchCap, s.stretch)
				s.stretch += d
				c.Search = got.Seconds()
			default:
				if !s.lastReal.IsZero() {
					from := s.lastEvent
					if s.lastReal.After(from) {
						from = s.lastReal
					}
					to := t
					if end := s.lastReal.Add(lobbyGrace); end.Before(to) {
						to = end
					}
					if to.After(from) {
						got = to.Sub(from)
					}
				}
				c.Lobby = got.Seconds()
			}
			c.Active = got.Seconds()
			if got > 0 {
				c.Day = dayOf(t)
			}
		}
	}
	s.lastEvent = t
	if !keepAlive {
		s.lastReal = t
	}
	return c
}

func capped(d, limit, used time.Duration) time.Duration {
	left := limit - used
	if left <= 0 {
		return 0
	}
	if d < left {
		return d
	}
	return left
}

// setStatus switches status at t (after advance credited the time before it). A new status starts a new stretch.
func (s *playState) setStatus(status string) {
	if status != s.status {
		s.status = status
		s.stretch = 0
	}
}
