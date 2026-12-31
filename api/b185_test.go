package api

import (
	"regexp"
	"strings"
	"testing"
)

// Batch 185: a lost Wi-Fi (54xxx) has its own entry, and the search on the page shows only that one for 54010. 53xxx is the connection test, as 52xxx.
func TestLostWiFiIsExplained(t *testing.T) {
	for code, want := range map[string]string{"54010": "Codes starting with 54, and 53300 to 53999", "53010": "Codes starting with 52, and 53000 to 53299"} {
		var found []string
		for _, m := range regexp.MustCompile(`data-c="([^"]*)"><div class="code">([^<]*)<`).FindAllStringSubmatch(ffcErrorsHTML, -1) {
			for _, k := range strings.Fields(m[1]) {
				if strings.HasPrefix(code, k) || strings.HasPrefix(k, code) { // the page's prefixMatch
					found = append(found, m[2])
				}
			}
		}
		if len(found) != 1 || found[0] != want {
			t.Error(code, "shows", found)
		}
	}
	if !strings.Contains(ffcCrossplayHTML, "Starting with 54:") || !strings.Contains(ffcCrossplayHTML, "。54 で始まる") {
		t.Error("not in both languages of /ffc/crossplay")
	}
}
