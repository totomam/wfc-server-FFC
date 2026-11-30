package common

import (
	"os"
	"strings"
	"testing"
)

// R6 (audit 2026-11-30): the self-service friend-code restore kill switch defaults to off when config.xml
// doesn't mention it at all, and can be explicitly turned on.
func TestSelfRestoreEnabledDefault(t *testing.T) {
	example, err := os.ReadFile("../config_example.xml")
	if err != nil {
		t.Fatal(err)
	}
	base := strings.NewReplacer("CHANGE_ME_DB_PASSWORD", "s3cret-db", "CHANGE_ME_API_SECRET", "a-real-admin-secret").Replace(string(example))

	withLoadedConfig(t, base, func(c Config) {
		if c.SelfRestoreEnabled == nil || *c.SelfRestoreEnabled {
			t.Fatalf("expected the default to be false, got %v", c.SelfRestoreEnabled)
		}
	})

	enabled := strings.Replace(base, "</Config>", "<selfRestoreEnabled>true</selfRestoreEnabled></Config>", 1)
	withLoadedConfig(t, enabled, func(c Config) {
		if c.SelfRestoreEnabled == nil || !*c.SelfRestoreEnabled {
			t.Fatalf("expected an explicit true to be honored, got %v", c.SelfRestoreEnabled)
		}
	})
}

// withLoadedConfig loads xmlText as config.xml in a fresh temp dir, calls check with the result, and resets the
// package-level config cache before and after (mirrors loadConfigFrom in config_secrets_test.go, which only
// reports a panic rather than returning the loaded Config).
func withLoadedConfig(t *testing.T, xmlText string, check func(Config)) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/config.xml", []byte(xmlText), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	cmutex.Lock()
	configLoaded, config = false, Config{}
	cmutex.Unlock()
	defer func() {
		cmutex.Lock()
		configLoaded, config = false, Config{}
		cmutex.Unlock()
	}()
	check(GetConfig())
}
