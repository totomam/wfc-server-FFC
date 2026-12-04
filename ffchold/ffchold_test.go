package ffchold

import (
	"testing"
	"time"
)

func TestStopReleasesAndDrains(t *testing.T) {
	t.Cleanup(ResetForTest)
	released := make(chan time.Duration, 1)
	if !Begin() {
		t.Fatal("Begin refused before Stop")
	}
	start := time.Now()
	go func() {
		defer End()
		select {
		case <-time.After(8 * time.Second):
		case <-Stopping():
		}
		released <- time.Since(start)
	}()
	time.Sleep(20 * time.Millisecond)
	if left := StopAndDrain(time.Second); left != 0 {
		t.Fatalf("%d holds left after drain", left)
	}
	if el := <-released; el > 500*time.Millisecond {
		t.Fatalf("hold released after %v", el)
	}
	if Begin() {
		t.Fatal("Begin accepted after Stop")
	}
	Stop() // idempotent
	ResetForTest()
	if !Begin() {
		t.Fatal("Begin refused after reset")
	}
	End()
}

func TestDrainGivesUp(t *testing.T) {
	t.Cleanup(ResetForTest)
	Begin()
	defer End()
	start := time.Now()
	if left := StopAndDrain(30 * time.Millisecond); left != 1 {
		t.Fatalf("left = %d, want 1", left)
	}
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("drain took %v", el)
	}
}
