package battlebot

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"wwfc/battlebot/fakesim"
	"wwfc/ffcmatch"
)

// aiService stands in for the systemd socket unit: one fake process per connection.
func aiService(t *testing.T, env ...string) (path string, ended chan struct{}) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "ai.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ended = make(chan struct{}, 16)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			f, err := c.(*net.UnixConn).File()
			c.Close()
			if err != nil {
				return
			}
			name, args, fakeEnv := fakesim.Command("TestFakeServeNoop", env...)
			cmd := exec.Command(name, args...)
			cmd.Env, cmd.Stdin, cmd.Stdout = fakeEnv, f, f
			if cmd.Start() != nil {
				return
			}
			f.Close()
			go func() { _ = cmd.Wait(); ended <- struct{}{} }()
		}
	}()
	return path, ended
}

func TestB159AIService(t *testing.T) {
	path, ended := aiService(t)
	c := ffcmatch.Config{BattleBot: true, BattleBotAISocket: path, BattleBotMax: 1}
	ffcmatch.SetConfigForTest(c)
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	for i := 0; i < 3; i++ {
		s, err := startSimProcess()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := startSimProcess(); err != ErrSimFull {
			t.Fatalf("a second one with one seat: %v", err)
		}
		ls, err := s.Do(map[string]any{"op": "team", "side": 1, "name": "T", "rows": []int{1, 2, 3}}, 5*time.Second)
		if err != nil || ls[0].Type() != "team" {
			t.Fatalf("%v %v", ls, err)
		}
		s.Close()
		s.Close()
		if n := SimsRunning(); n != 0 {
			t.Fatalf("%d seats taken after closing", n)
		}
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("the process outlives its connection")
		}
	}
}

func TestB159AIServiceFailures(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotAISocket: filepath.Join(t.TempDir(), "none")})
	if _, err := startSimProcess(); err == nil {
		t.Fatal("no service, but no error")
	}
	path, _ := aiService(t, "FAKE_MODE=die_on_start")
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotAISocket: path})
	if _, err := startSimProcess(); err == nil {
		t.Fatal("it died at the start, but no error")
	}
	path, _ = aiService(t, "FAKE_MODE=die_on_choose")
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotAISocket: path})
	s, err := startSimProcess()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Do(map[string]any{"op": "choose", "side": 1}, 5*time.Second); err == nil {
		t.Fatal("it died, but no error")
	}
	if n := SimsRunning(); n != 0 {
		t.Fatalf("%d seats taken", n)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

// With the real service (FFC_BOT_TEST_SOCKET; skipped without it).
func TestB159RealService(t *testing.T) {
	path := os.Getenv("FFC_BOT_TEST_SOCKET")
	if path == "" {
		t.Skip("FFC_BOT_TEST_SOCKET not set")
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotAISocket: path})
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	if ok, why := runSelfTest(); !ok {
		t.Fatal(why)
	}
}
