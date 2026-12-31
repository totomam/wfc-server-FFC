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

// Batch 202 (owner): the ladder. The bot has 20 levels, from the game's own AI (1) to the strongest fair one (20), about as far apart as
// each other (ffc_replay 1.23, levels "l1" to "l20"). A player who beats the bot twice in a row meets the next level in the next
// battle, a rematch in the same connection too; one who loses twice in a row the one below. The bot's name says which level it is. The level is kept with what the bot remembers of a player (memory.go):
// battle_bot_remember_days, off = no ladder.

// LadderLevels is the number of levels.
const LadderLevels = 20

const defaultLadderStart = 10

// ladderNames: at most 8 characters, the game's name field. battle_bot_ladder_names replaces them.
var ladderNames = [LadderLevels]string{"1 Egg", "2 Hatch", "3 Rookie", "4 Digger", "5 Scout", "6 Ranger", "7 Hunter", "8 Raider", "9 Knight", "10 Ace",
	"11 Elite", "12 Pro", "13 Chief", "14 Baron", "15 Duke", "16 Hero", "17 Champ", "18 King", "19 Titan", "20 Boss"}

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

// LadderLevel is host's level now, 1 to LadderLevels.
func LadderLevel(host uint32) int {
	memMu.Lock()
	defer memMu.Unlock()
	readMemories()
	forgetOld()
	if m := memories[host]; m != nil && m.Level >= 1 && m.Level <= LadderLevels {
		return m.Level
	}
	return ladderStart()
}

// ladderRow: so many battles won, or lost, in a row move a player's level by one. Then the count starts again.
const ladderRow = 2

// LadderResult counts a battle of host against the bot at level played, and moves the level once ladderRow in a row went the same way: up if
// the player won them, down if not. It returns the level of the next battle, 0 if host is not on the ladder.
func LadderResult(host uint32, played int, won bool) int {
	if !OnLadder(host) || played < 1 || played > LadderLevels {
		return 0
	}
	memMu.Lock()
	readMemories()
	m := memoryOf(host)
	if m.FiveAt == 0 && m.Five != [5]int{} {
		m.FiveAt = m.At // kept before batch 184
	}
	switch {
	case won:
		m.Row = max(m.Row, 0) + 1
	default:
		m.Row = min(m.Row, 0) - 1
	}
	next, row := played, m.Row
	if row >= ladderRow {
		next, m.Row = min(played+1, LadderLevels), 0
	} else if row <= -ladderRow {
		next, m.Row = max(played-1, 1), 0
	}
	m.Level, m.At = next, Now().Unix()
	forgetOld()
	memMu.Unlock()
	if MemoryFile != "" {
		memSaves.Add(1)
		go func() { defer memSaves.Done(); saveMemories() }()
	}
	logging.Info("BATTLEBOT", "Host", aurora.Cyan(host), "won:", won, "at level", aurora.Cyan(played), "- in a row", aurora.Cyan(row), "- next level", aurora.Cyan(next))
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
	return ladderNames[n-1]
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
