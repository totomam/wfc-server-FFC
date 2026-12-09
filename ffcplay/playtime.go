// Package ffcplay records, for the Discord bot (api/ffc_bot.go), what the server can see of FFC play: battles
// (RESV_OK pairings, their NATNEG result and when they ended), active playtime per profile per SERVER day
// (common.CurrentServerDay: 06:00 America/New_York by default; rows written before 2026-12-07 are UTC days), and
// Discord link challenges seen in addbuddy. Everything is off unless config.xml <discordBot><enabled> is true
// (Configure). The GPCM/NATNEG hooks only touch memory under a short mutex; database writes go through one
// writer goroutine with a bounded queue (a full queue drops the write with a warning, it never blocks a hook).
package ffcplay

import (
	"time"
	"wwfc/common"
)

// GPCM status values (FFC, observed on the live server 2026-12):
//
//	1 online / menu    3 searching (Battle with Anyone)    5 reserving a match
//	2 in a match (the side that sent RESERVATION)          6 in a match (the side that answered RESV_OK)
//
// Playtime rules (ops decision 2026-12-06, same as the playtime ranking given to the owner):
//   - in a match (2/6): counted up to matchCap (2 h) per unbroken stretch (owner 2026-12-09: a session holds several
//     console-to-console rematches without any status change, so the old 45-min cap undercounted real play; 2 h covers
//     real sessions while a console left sitting in a finished battle stops earning). A console that dies mid-match
//     still ends the stretch through gapReset or the connection closing;
//   - searching (3): counted, up to searchCap per stretch;
//   - anything else (menu): only lobbyGrace after the player's last command that is not a keep-alive ("ka" is sent
//     every ~2 min by an idle console);
//   - a gap of gapReset or more between two commands, or the connection closing, ends the stretch uncounted.
const (
	matchCap   = 2 * time.Hour
	searchCap  = 10 * time.Minute
	lobbyGrace = 180 * time.Second
	gapReset   = 15 * time.Minute
)

func inMatch(status string) bool { return status == "2" || status == "6" }

// Credit is seconds credited to one server day.
type Credit struct {
	Day                          time.Time // the server day's date, as UTC midnight
	Active, Match, Search, Lobby float64
}

// playState is one profile's clock. Pure: no locking, no I/O (playtime_test.go drives it directly).
type playState struct {
	status    string
	lastEvent time.Time // last command of any kind
	lastReal  time.Time // last command that was not a keep-alive
	stretch   time.Duration
}

// advance credits the time since the last event under the current status, then records an event at t.
// keepAlive: the event is only a "ka". It returns the credits, one per server day the credited time falls in (a
// stretch that crosses the day reset is split between the two days); nil when nothing was credited.
func (s *playState) advance(t time.Time, keepAlive bool) []Credit {
	var out []Credit
	if !s.lastEvent.IsZero() {
		d := t.Sub(s.lastEvent)
		if d < 0 {
			d = 0
		}
		if d >= gapReset {
			s.stretch = 0
		} else if d > 0 {
			// The credited part of [lastEvent, t]: match/search count from lastEvent (up to the stretch cap), the
			// menu counts [max(lastEvent, lastReal), min(t, lastReal+lobbyGrace)].
			var from, to time.Time
			kind := kindLobby
			switch {
			case inMatch(s.status):
				kind = kindMatch
				from, to = s.lastEvent, s.lastEvent.Add(capped(d, matchCap, s.stretch))
				s.stretch += d
			case s.status == "3":
				kind = kindSearch
				from, to = s.lastEvent, s.lastEvent.Add(capped(d, searchCap, s.stretch))
				s.stretch += d
			default:
				if !s.lastReal.IsZero() {
					from = s.lastEvent
					if s.lastReal.After(from) {
						from = s.lastReal
					}
					to = t
					if end := s.lastReal.Add(lobbyGrace); end.Before(to) {
						to = end
					}
				}
			}
			if to.After(from) {
				out = splitCredit(from, to, kind, common.CurrentServerDay())
			}
		}
	}
	s.lastEvent = t
	if !keepAlive {
		s.lastReal = t
	}
	return out
}

const (
	kindLobby = iota
	kindMatch
	kindSearch
)

// splitCredit turns the credited interval [from, to) into one Credit per server day it touches.
func splitCredit(from, to time.Time, kind int, day common.ServerDay) []Credit {
	var out []Credit
	for from.Before(to) {
		end := day.NextReset(from)
		if end.After(to) {
			end = to
		}
		sec := end.Sub(from).Seconds()
		c := Credit{Day: day.Date(from), Active: sec}
		switch kind {
		case kindMatch:
			c.Match = sec
		case kindSearch:
			c.Search = sec
		default:
			c.Lobby = sec
		}
		out = append(out, c)
		from = end
	}
	return out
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
