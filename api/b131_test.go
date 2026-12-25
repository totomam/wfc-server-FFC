package api

import (
	"regexp"
	"strings"
	"testing"
)

// The intro of the error code page points at two entries: the 3DS one by its title, the one about names as the last.
func TestErrorPageIntroPointsRight(t *testing.T) {
	titles := regexp.MustCompile(`<div class="code">([^<]*)</div>`).FindAllStringSubmatch(ffcErrorsHTML, -1)
	if len(titles) == 0 || !strings.Contains(titles[len(titles)-1][1], "message about a name") {
		t.Fatalf("the last entry is not the one about names: %v", titles)
	}
	n := 0
	for _, m := range titles {
		if strings.HasPrefix(m[1], "003-xxxx") {
			n++
		}
	}
	if n != 1 || !strings.Contains(ffcErrorsHTML, "see the 003-xxxx entry") || strings.Count(ffcErrorsHTML, "last entry") != 1 {
		t.Errorf("the 3DS entry: %d found, or the intro does not name it", n)
	}
}
