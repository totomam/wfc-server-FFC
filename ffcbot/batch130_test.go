package main

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// exampleConfig writes the example config with these changes to path and loads it.
func exampleConfig(t *testing.T, path string, change map[string]any) *Config {
	t.Helper()
	raw, err := os.ReadFile("ffcbot.example.json")
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "rating_modes") // the tests switch it
	for k, v := range change {
		m[k] = v
	}
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A config reload switches rating_modes on and off, and finds every other changed setting that needs a restart.
func TestReloadedConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ffcbot.json")
	run := exampleConfig(t, path, nil)
	for _, on := range []any{nil, true, true, false, true, nil} {
		change := map[string]any{}
		if on != nil {
			change["rating_modes"] = on
		}
		nc := exampleConfig(t, path, change)
		run = reloaded(run, nc)
		if run.RatingModes != (on == true) {
			t.Fatalf("rating_modes %v in the file, running %v", on, run.RatingModes)
		}
		if k := restartKeys(run, nc); len(k) != 0 {
			t.Fatalf("rating_modes %v: needs a restart for %v", on, k)
		}
	}
	nc := exampleConfig(t, path, map[string]any{"database_url": "postgres://other", "pair_weekly_rated": 7})
	got := reloaded(run, nc)
	if k := restartKeys(got, nc); !slices.Equal(k, []string{"database_url", "pair_weekly_rated"}) {
		t.Fatal("needs a restart:", k)
	}
	if got.DatabaseURL != run.DatabaseURL || got.PairWeeklyRated != run.PairWeeklyRated {
		t.Fatal("a setting that needs a restart changed")
	}
}

// The whole reload, as on SIGHUP: the switch works, and the log names a setting it kept but not its value.
func TestReloadConfigPostgres(t *testing.T) {
	b, _, _, _ := modesBot(t)
	b.cfgPath = filepath.Join(t.TempDir(), "ffcbot.json")
	b.cfgp.Store(exampleConfig(t, b.cfgPath, nil))
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	for _, on := range []bool{true, false} {
		exampleConfig(t, b.cfgPath, map[string]any{"rating_modes": on, "database_url": "postgres://private-value"})
		out.Reset()
		b.reloadConfig()
		if b.cfg().RatingModes != on {
			t.Fatalf("rating_modes %v after a reload with %v", !on, on)
		}
		if l := out.String(); !strings.Contains(l, "the running value stays: database_url\n") || strings.Contains(l, "private-value") {
			t.Fatal(l)
		}
	}
}
