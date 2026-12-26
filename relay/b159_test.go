package relay

import (
	"errors"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// busyOnce has no turn on the AI for the first question; its process is fine.
type busyOnce struct {
	asked  int
	closed bool
	answer []Line
	always bool
}

func (b *busyOnce) Do(map[string]any, time.Duration) ([]Line, error) {
	if b.asked++; b.asked == 1 || b.always {
		return nil, battlebot.ErrAIBusy
	}
	return b.answer, nil
}
func (b *busyOnce) Close() { b.closed = true }

func driverFor(s battlebot.Sim) *aiDriver {
	return &aiDriver{sim: s, level: "hard", timeout: time.Second, ops: make(chan aiOp, 4), quit: make(chan struct{})}
}

func TestB159BusyAsksAgain(t *testing.T) {
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true})
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	started := 0
	saved := battlebot.StartSim
	battlebot.StartSim = func() (battlebot.Sim, error) { started++; return nil, errors.New("no") }
	defer func() { battlebot.StartSim = saved }()

	s := &busyOnce{answer: parseLines(t, append(stateLines(1, 510), attackLines(510)...)...)}
	d := driverFor(s)
	if err := d.handle(aiOp{kind: aiChoose, seq: 1}); err != nil {
		t.Fatal(err)
	}
	if d.answer == nil || started != 0 || s.closed || d.restarted != "" {
		t.Fatalf("answer %v, %d new processes, closed %v, restarted %q", d.answer, started, s.closed, d.restarted)
	}
	d = driverFor(&busyOnce{always: true})
	if err := d.handle(aiOp{kind: aiChoose, seq: 1}); !errors.Is(err, battlebot.ErrAIBusy) || started != 0 {
		t.Fatalf("%v, %d new processes", err, started)
	}
	// The driver has already failed: no new process.
	d = driverFor(&busyOnce{})
	d.fail("the AI is too far behind")
	if d.restart(errors.New("ended")) || started != 0 {
		t.Fatalf("restarted after a failure, %d new processes", started)
	}
}
