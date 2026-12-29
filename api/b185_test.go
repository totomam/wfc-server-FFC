package api

import (
	"regexp"
	"strings"
	"testing"
)

// Batch 185: a lost Wi-Fi (53xxx, 54xxx) has its own entry, and the search on the page shows only that one for 54010.
func TestLostWiFiIsExplained(t *testing.T) {
	var found []string
	for _, m := range regexp.MustCompile(`data-c="([^"]*)"><div class="code">([^<]*)<`).FindAllStringSubmatch(ffcErrorsHTML, -1) {
		for _, k := range strings.Fields(m[1]) {
			if strings.HasPrefix("54010", k) || strings.HasPrefix(k, "54010") { // the page's prefixMatch
				found = append(found, m[2])
			}
		}
	}
	if len(found) != 1 || found[0] != "Codes starting with 53 or 54" {
		t.Error("54010 shows", found)
	}
	if !strings.Contains(ffcCrossplayHTML, "Starting with 53 or 54") || !strings.Contains(ffcCrossplayHTML, "53・54 で始まる") {
		t.Error("not in both languages of /ffc/crossplay")
	}
}
