package api

import (
	"strings"
	"testing"
)

// Batch 150: Team Plaza's connection errors are on the error page and in both languages of the crossplay page.
func TestPlazaErrorsAreExplained(t *testing.T) {
	for _, code := range []string{"40455", "40755", "41155"} {
		if !strings.Contains(ffcErrorsHTML, code) {
			t.Error("not on /ffc/errors:", code)
		}
		if strings.Count(ffcCrossplayHTML, code) != 2 {
			t.Error("not in both languages of /ffc/crossplay:", code)
		}
	}
}
