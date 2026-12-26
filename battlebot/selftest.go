package battlebot

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"
)

// Batch 90: the AI self-test. The first live bot match (2026-12-21) failed because the AI process could not start
// inside the wwfc unit's sandbox (a static i386 simulator under SystemCallArchitectures=native: "Bad system call"),
// and the player got a communication error. The bot now takes a reservation only after its AI has started in this
// very process and answered one team request; until then, and after a failure, begin refuses with ErrAINotReady and
// the player matches as if the bot were not there.
//
// The test runs in the background (never on a reservation path): when the bot is on and the simulator, the data pack
// or their files change, again a minute after a failure, and every selfTestEvery while healthy. A change of state is
// logged once (an error when the AI fails).

// ErrAINotReady: the AI has not passed its self-test (yet).
var ErrAINotReady = errors.New("battle bot AI has not passed its self-test")

// Timings (atomics: tests shorten them while the loop runs).
var selfTestEvery, selfTestRetry, selfTestTimeout, selfTestPoll atomic.Int64

func init() {
	selfTestEvery.Store(int64(30 * time.Minute))
	selfTestRetry.Store(int64(time.Minute))
	selfTestTimeout.Store(int64(10 * time.Second))
	selfTestPoll.Store(int64(5 * time.Second))
}

func dur(a *atomic.Int64) time.Duration { return time.Duration(a.Load()) }

var (
	selfTestMu        sync.Mutex
	selfTestKey       string // the sim, pack and their mtimes the result is for
	selfTestOK        bool
	selfTestWhy       string
	selfTestAt        time.Time
	selfTestRunning   bool
	selfTestStarted   sync.Once
	selfTestBypass    bool // tests that do not test the self-test
	selfTestLastState = "unknown"
)

// aiKey identifies what the self-test result is for.
func aiKey(c ffcmatch.Config) string {
	key := c.BattleBotSimPath() + "|" + c.BattleBotPackPath() + "|" + c.BattleBotAISocket
	for _, p := range []string{c.BattleBotSimPath(), c.BattleBotPackPath()} {
		if st, err := os.Stat(p); err == nil {
			key += fmt.Sprintf("|%d.%d", st.ModTime().UnixNano(), st.Size())
		}
	}
	return key
}

// StartSelfTest starts the background self-test (idempotent). wwfc calls it at startup; AIReady also starts it.
func StartSelfTest() { selfTestStarted.Do(func() { go selfTestLoop() }) }

// AIReady reports whether the AI passed its self-test for the current configuration, and starts the background
// checker. Never blocks.
func AIReady() (bool, string) {
	StartSelfTest()
	selfTestMu.Lock()
	defer selfTestMu.Unlock()
	if selfTestBypass {
		return true, ""
	}
	if selfTestKey != aiKey(ffcmatch.GetConfig()) {
		return false, "not tested yet"
	}
	return selfTestOK, selfTestWhy
}

func selfTestLoop() {
	for {
		c := ffcmatch.GetConfig()
		if c.BattleBot || BrowserOn() {
			key := aiKey(c)
			selfTestMu.Lock()
			due := !selfTestBypass && (key != selfTestKey || (!selfTestOK && time.Since(selfTestAt) >= dur(&selfTestRetry)) ||
				(selfTestOK && time.Since(selfTestAt) >= dur(&selfTestEvery)))
			due = due && !selfTestRunning
			if due {
				selfTestRunning = true
			}
			selfTestMu.Unlock()
			if due {
				ok, why := runSelfTest()
				selfTestMu.Lock()
				selfTestKey, selfTestOK, selfTestWhy, selfTestAt, selfTestRunning = key, ok, why, time.Now(), false
				state := "ok"
				if !ok {
					state = "failed: " + why
				}
				changed := state != selfTestLastState
				selfTestLastState = state
				selfTestMu.Unlock()
				if changed {
					if ok {
						logging.Notice("BATTLEBOT", "AI self-test passed: the bot takes reservations")
					} else {
						logging.Error("BATTLEBOT", "AI self-test FAILED, the bot takes no reservations:", why)
					}
				}
			}
		}
		time.Sleep(dur(&selfTestPoll))
	}
}

// runSelfTest starts the AI exactly as a match does and asks for one team.
func runSelfTest() (ok bool, why string) {
	defer func() {
		if r := recover(); r != nil {
			ok, why = false, fmt.Sprint("panic: ", r)
		}
	}()
	sim, err := startSimExempt()
	if err != nil {
		return false, "the AI process did not start: " + err.Error()
	}
	defer sim.Close()
	lines, err := sim.Do(map[string]any{"op": "team", "side": 1, "rows": []int{2, 138, 159}, "kaseki": []int{904, 904, 904},
		"rank": 20, "formation": 0, "name": "selftest", "seed": 1, "team_skill": 1}, dur(&selfTestTimeout))
	if err != nil {
		return false, "the AI did not answer a team request: " + err.Error()
	}
	for _, l := range lines {
		if l.Type() == "team" {
			if msgs, _ := l["messages"].([]any); len(msgs) >= 4 {
				return true, ""
			}
		}
	}
	return false, "the AI's team answer has no team"
}

// SelfTestStateForTest sets the self-test result directly (tests only). bypass true: every reservation may go ahead.
func SelfTestStateForTest(bypass bool) {
	selfTestMu.Lock()
	selfTestBypass = bypass
	selfTestKey, selfTestOK, selfTestWhy, selfTestAt, selfTestLastState = "", false, "", time.Time{}, "unknown"
	selfTestMu.Unlock()
}
