package common

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// deploy/ffc_bot_ai.py ends the AI when its connection closes: one that goes by itself, and one that hangs.
func TestB161AIServiceEndsAHungAI(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	script, err := filepath.Abs("../deploy/ffc_bot_ai.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		ai       []string
		min, max time.Duration
	}{
		{"goes by itself", []string{"/bin/cat"}, 0, 2 * time.Second},
		{"hangs", []string{"/bin/sleep", "60"}, time.Second, 10 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			client, err := net.Dial("unix", l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			conn, err := l.Accept()
			if err != nil {
				t.Fatal(err)
			}
			f, err := conn.(*net.UnixConn).File()
			conn.Close()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(py, append([]string{"-IS", script}, c.ai...)...)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = f, f, os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			f.Close()
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				t.Fatal("it ended before the connection:", err)
			case <-time.After(700 * time.Millisecond):
			}
			start := time.Now()
			client.Close()
			select {
			case err := <-done:
				if took := time.Since(start); err != nil || took < c.min || took > c.max {
					t.Fatalf("%v after %v", err, took)
				}
			case <-time.After(c.max + 5*time.Second):
				_ = cmd.Process.Kill()
				t.Fatal("still running")
			}
		})
	}
}
