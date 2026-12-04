package ffcmatch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// loadFile points ConfigPath at a file with the given contents and forces a re-read.
func loadFile(t *testing.T, body string) Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffc_match.json")
	if body != "" {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldPath := ConfigPath
	ConfigPath = path
	mu.Lock()
	cfgCheck, cfgMtime = time.Time{}, time.Time{}
	mu.Unlock()
	t.Cleanup(func() {
		ConfigPath = oldPath
		SetConfigForTest(Default)
	})
	return GetConfig()
}

// Ops review S1: the live file has "enabled": false and no widen/hold keys; both features must stay off.
func TestWidenAndHoldOffWithoutKeys(t *testing.T) {
	for _, body := range []string{`{"enabled": false}`, `{"enabled": true}`, `{}`, ""} {
		c := loadFile(t, body)
		if c.WidenHostState || c.HoldEmptyMs != 0 {
			t.Fatalf("file %q: widen=%v hold=%d, want both off", body, c.WidenHostState, c.HoldEmptyMs)
		}
		f := "dwc_mver = 3 and dwc_pid != 42 and dwc_mtype = 0 and dwc_hoststate = 2"
		if got := WidenHostState(f); got != f {
			t.Fatalf("file %q: filter widened to %q", body, got)
		}
	}
}

// Explicit keys switch the features on whatever "enabled" says.
func TestWidenAndHoldOwnKeys(t *testing.T) {
	for _, en := range []string{"false", "true"} {
		c := loadFile(t, `{"enabled": `+en+`, "widen_hoststate": true, "hold_empty_ms": 8000}`)
		if !c.WidenHostState || c.HoldEmptyMs != 8000 {
			t.Fatalf("enabled=%s: widen=%v hold=%d, want on", en, c.WidenHostState, c.HoldEmptyMs)
		}
		if c.Enabled != (en == "true") {
			t.Fatalf("enabled=%s read as %v", en, c.Enabled)
		}
		f := "dwc_mver = 3 and dwc_pid != 42 and dwc_mtype = 0 and dwc_hoststate = 2"
		if got := WidenHostState(f); got == f {
			t.Fatalf("enabled=%s: filter not widened", en)
		}
	}
}
