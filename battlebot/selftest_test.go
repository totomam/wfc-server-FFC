package battlebot

import (
	"testing"
	"time"

	"wwfc/ffcmatch"
)

// Batch 90: the bot takes no reservation until its AI has started and answered a team request; a broken AI (the
// first live match: the process could not start) keeps it out of every match.
func TestSelfTestGatesReservations(t *testing.T) {
	savedPoll, savedRetry := selfTestPoll.Load(), selfTestRetry.Load()
	selfTestPoll.Store(int64(10 * time.Millisecond))
	selfTestRetry.Store(int64(10 * time.Millisecond))
	t.Cleanup(func() {
		selfTestPoll.Store(savedPoll)
		selfTestRetry.Store(savedRetry)
		ResetForTest()
		ffcmatch.SetConfigForTest(ffcmatch.Default)
	})
	const bot = 999000001
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}, BattleBotSim: "/nonexistent/a",
		BattleBotMemMB: -1})
	ResetForTest()
	SelfTestStateForTest(false)

	// Not tested yet: refused, without waiting.
	useFake(t)
	if _, err := Begin(600000301, bot); err != ErrAINotReady {
		t.Fatalf("before the self-test: %v, want ErrAINotReady", err)
	}
	waitAI := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			if ok, _ := AIReady(); ok == want {
				return
			}
			if time.Now().After(deadline) {
				ok, why := AIReady()
				t.Fatalf("AIReady %v (%s), want %v", ok, why, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitAI(true)
	m, err := Begin(600000301, bot)
	if err != nil || m == nil {
		t.Fatalf("after a passing self-test: %v", err)
	}
	stopSelfTestsForTest(t)
	ResetForTest()
	SelfTestStateForTest(false)

	// An AI that cannot start (another sim path, so the result is for a new key): every reservation is refused.
	useFake(t, "FAKE_MODE=die_on_start")
	c := ffcmatch.GetConfig()
	c.BattleBotSim = "/nonexistent/b"
	ffcmatch.SetConfigForTest(c)
	waitAI(false)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) { // until the first result is in
		ok, why := AIReady()
		if !ok && why != "not tested yet" {
			break
		}
		if ok || time.Now().After(deadline) {
			t.Fatalf("broken AI: ready %v (%s)", ok, why)
		}
	}
	if _, err := Begin(600000302, bot); err != ErrAINotReady {
		t.Fatalf("broken AI: %v, want ErrAINotReady", err)
	}
	stopSelfTestsForTest(t) // before useFake's cleanup restores the AI's command line
}

// stopSelfTestsForTest stops new self-tests (bypass) and waits for one in progress to finish.
func stopSelfTestsForTest(t *testing.T) {
	t.Helper()
	SelfTestStateForTest(true)
	deadline := time.Now().Add(15 * time.Second)
	for {
		selfTestMu.Lock()
		running := selfTestRunning
		selfTestMu.Unlock()
		if !running {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a self-test is still running")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Builder review of 90: the self-test's process takes no battle_bot_max seat and does not queue for aiSlot, so it
// passes while every seat is taken and a match holds the AI slot.
func TestSelfTestExemptFromSeatsAndSlot(t *testing.T) {
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{999000001}, BattleBotMax: 1,
		BattleBotMemMB: -1})
	t.Cleanup(func() { ffcmatch.SetConfigForTest(ffcmatch.Default) })
	useFake(t)
	held, err := StartSim() // a match's process: the only seat
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if _, err := StartSim(); err != ErrSimFull {
		t.Fatalf("second match process: %v, want ErrSimFull", err)
	}
	aiSlot <- struct{}{} // a match's request holds the AI slot
	defer func() { <-aiSlot }()
	start := time.Now()
	if ok, why := runSelfTest(); !ok {
		t.Fatalf("self-test with all seats taken and the slot held: %s", why)
	}
	if SimsRunning() != 1 {
		t.Fatalf("SimsRunning %d after the self-test, want 1 (the match's)", SimsRunning())
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the self-test waited for the AI slot")
	}
}
