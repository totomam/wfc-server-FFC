package common

import (
	"os"
	"strings"
	"testing"
)

// Balance editor config: the example ships it disabled with the documented defaults; a config without the block
// gets the same defaults; explicit values are honored.
func TestBalanceEditorDefaults(t *testing.T) {
	example, err := os.ReadFile("../config_example.xml")
	if err != nil {
		t.Fatal(err)
	}
	base := strings.NewReplacer("CHANGE_ME_DB_PASSWORD", "s3cret-db", "CHANGE_ME_API_SECRET", "a-real-admin-secret").Replace(string(example))
	want := BalanceEditorConfig{false, "127.0.0.1", 8443, "", "", "/opt/wfc/editor/passwd.hash", "/opt/wfc/balance/catalog", "", 15, 8, 32, 4}
	withLoadedConfig(t, base, func(c Config) {
		if c.BalanceEditor != want {
			t.Fatalf("example: %+v", c.BalanceEditor)
		}
	})
	i, j := strings.Index(base, "<balanceEditor>"), strings.Index(base, "</balanceEditor>")
	without := base[:i] + base[j+len("</balanceEditor>"):]
	withLoadedConfig(t, without, func(c Config) {
		if c.BalanceEditor != want {
			t.Fatalf("absent: %+v", c.BalanceEditor)
		}
	})
	custom := strings.Replace(without, "</Config>", "<balanceEditor><enabled>true</enabled><port>9443</port><dir>/tmp/x</dir><idleMinutes>5</idleMinutes><maxConns>4</maxConns></balanceEditor></Config>", 1)
	withLoadedConfig(t, custom, func(c Config) {
		b := c.BalanceEditor
		if !b.Enabled || b.Port != 9443 || b.Dir != "/tmp/x" || b.IdleMinutes != 5 || b.MaxHours != 8 || b.MaxConns != 4 || b.Address != "127.0.0.1" {
			t.Fatalf("custom: %+v", b)
		}
	})
}
