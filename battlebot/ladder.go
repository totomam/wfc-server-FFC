package battlebot

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 203 (owner): the ladder. The bot has 20 levels, from the game's own AI (1) to the strongest fair one (20), about as far apart as
// each other (ffc_replay 1.23, levels "l1" to "l20"). A player who beats the bot three times in a row (ladderRow) meets the next level in the next
// battle, a rematch in the same connection too; one who loses three in a row the one below. The bot's name says which level it is. The level is kept with what the bot remembers of a player (memory.go):
// battle_bot_remember_days, off = no ladder.

// LadderLevels is the number of levels.
const LadderLevels = 20

const defaultLadderStart = 10

// OnLadder reports whether the bot plays host by level.
func OnLadder(host uint32) bool {
	c := ffcmatch.GetConfig()
	return c.BattleBotLadder && c.BattleBotRememberDays > 0 && host != 0 && !Seer(host) &&
		(len(c.BattleBotLadderHosts) == 0 || slices.Contains(c.BattleBotLadderHosts, host))
}

// ladderStart is the level for a player without one.
func ladderStart() int {
	if n := ffcmatch.GetConfig().BattleBotLadderStart; n != 0 {
		return min(max(n, 1), LadderLevels)
	}
	return defaultLadderStart
}

// tierLevel is Level and Row of a player in one tier.
type tierLevel struct {
	Level int `json:"level"`
	Row   int `json:"row,omitempty"`
}

// TierLadder reports whether host has a level for each tier (batch 204, battle_bot_ladder_tiers). The tier is that of the five the player shows
// before a battle.
func TierLadder(host uint32) bool {
	return ffcmatch.GetConfig().BattleBotLadderTiers && OnLadder(host)
}

// LadderLevel is host's level now in tier ("" = not known yet, or the same in all), 1 to LadderLevels. The first level in a tier is the one
// the player had before there were tiers, or the start.
func LadderLevel(host uint32, tier string) int {
	memMu.Lock()
	defer memMu.Unlock()
	readMemories()
	forgetOld()
	m := memories[host]
	if m == nil {
		return ladderStart()
	}
	if t, ok := m.Tiers[tier]; ok && ffcmatch.GetConfig().BattleBotLadderTiers && t.Level >= 1 && t.Level <= LadderLevels {
		return t.Level
	}
	if m.Level >= 1 && m.Level <= LadderLevels {
		return m.Level
	}
	return ladderStart()
}

// defaultLadderRow: so many battles won, or lost, in a row move a player's level by one (batch 204, owner; it was 2). Then the count starts again.
const defaultLadderRow = 3

// ladderRow is battle_bot_ladder_row, 1 to 10.
func ladderRow() int {
	if n := ffcmatch.GetConfig().BattleBotLadderRow; n > 0 {
		return min(n, 10)
	}
	return defaultLadderRow
}

// LadderResult counts a battle of host in tier (as for LadderLevel) against the bot at level played, and moves the level once ladderRow() in a row went the same way: up if
// the player won them, down if not. It returns the level of the next battle, 0 if host is not on the ladder.
func LadderResult(host uint32, tier string, played int, won bool) int {
	if !OnLadder(host) || played < 1 || played > LadderLevels {
		return 0
	}
	memMu.Lock()
	readMemories()
	m := memoryOf(host)
	if m.FiveAt == 0 && m.Five != [5]int{} {
		m.FiveAt = m.At // kept before batch 184
	}
	if !ffcmatch.GetConfig().BattleBotLadderTiers {
		tier = ""
	}
	before := m.Row
	if tier != "" {
		before = m.Tiers[tier].Row
	}
	row := max(before, 0) + 1
	if !won {
		row = min(before, 0) - 1
	}
	next, left := played, row
	if row >= ladderRow() {
		next, left = min(played+1, LadderLevels), 0
	} else if row <= -ladderRow() {
		next, left = max(played-1, 1), 0
	}
	if tier == "" {
		m.Level, m.Row = next, left
	} else {
		if m.Tiers == nil {
			m.Tiers = map[string]tierLevel{}
		}
		m.Tiers[tier] = tierLevel{Level: next, Row: left}
	}
	m.At = Now().Unix()
	forgetOld()
	memMu.Unlock()
	if MemoryFile != "" {
		memSaves.Add(1)
		go func() { defer memSaves.Done(); saveMemories() }()
	}
	logging.Info("BATTLEBOT", "Host", aurora.Cyan(host), "won:", won, "at level", aurora.Cyan(played), tierNote(tier)+"- in a row", aurora.Cyan(row), "- next level", aurora.Cyan(next))
	return next
}

// ladderOf is the number of an AI level "l1" to "l20", 0 for the others.
func ladderOf(level string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(level, "l"))
	if err != nil || n < 1 || n > LadderLevels || level != "l"+strconv.Itoa(n) {
		return 0
	}
	return n
}

// LadderOf is ladderOf for the relay.
func LadderOf(level string) int { return ladderOf(level) }

// ladderName is the bot's name at level n. The Japanese game holds 4 characters: "Lv12".
func ladderName(n int, jp bool) string {
	if jp {
		return "Lv" + strconv.Itoa(n)
	}
	if own := ffcmatch.GetConfig().BattleBotLadderNames; len(own) == LadderLevels && plainName(own[n-1]) {
		return own[n-1]
	}
	return "Bot Lv" + strconv.Itoa(n) // 8 characters, the game's name field, at 10 and above
}

// tierNote is the tier for a log line.
func tierNote(tier string) string {
	if tier == "" {
		return ""
	}
	return "in tier " + tier + " "
}

// tierLadderName is the bot's name at level n of tier: "S+ Lv12", "S+12" in the Japanese game.
func tierLadderName(tier string, n int, jp bool) string {
	if jp {
		return tier + strconv.Itoa(n)
	}
	return tier + " Lv" + strconv.Itoa(n)
}

// plainName: a name the game's status line and name field can hold.
func plainName(s string) bool {
	return s != "" && len(s) <= 8 && s == strings.TrimSpace(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return r < 0x20 || r > 0x7e || strings.ContainsRune(`|\=:`, r)
	})
}

var (
	levelHookMu sync.Mutex
	levelHook   func(host uint32)
)

// SetLevelHook installs the function told when the bot's name for host may have changed (gpcm, at start: the friend list).
func SetLevelHook(f func(host uint32)) {
	levelHookMu.Lock()
	levelHook = f
	levelHookMu.Unlock()
}

// LevelShown tells it, off the caller's locks.
func LevelShown(host uint32) {
	levelHookMu.Lock()
	f := levelHook
	levelHookMu.Unlock()
	if f != nil && OnLadder(host) {
		go f(host)
	}
}
