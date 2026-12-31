package main

import (
	"strings"
	"testing"
)

// A lost Wi-Fi (54000-54299, reported as 54010 in Team Plaza battles) has its own steps, not the ones for joining the Wi-Fi.
func TestLostWiFiText(t *testing.T) {
	for _, code := range []string{"54000", "54010", "054010", "54299"} {
		if s := ErrorTextFor(&Config{}, ErrorTable, code); !strings.Contains(s, "Wi-Fi connection dropped") || !strings.Contains(s, "Play close to the router") ||
			strings.Contains(s, "WEP") {
			t.Error(code, s)
		}
	}
	for _, code := range []string{"53000", "53110", "53299"} { // the connection test failed: nobody was online yet
		if s := ErrorTextFor(&Config{}, ErrorTable, code); !strings.Contains(s, "no internet") || strings.Contains(s, "dropped") || strings.Contains(s, "lost") {
			t.Error(code, s)
		}
	}
}
