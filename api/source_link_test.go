package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSourceLinkURL(t *testing.T) {
	for _, c := range []struct{ repo, commit, want string }{
		{"", "abc123", "https://github.com/totomam/wfc-server-FFC/tree/abc123"},
		{"https://example.org/x/y/", "0123abcd", "https://example.org/x/y/tree/0123abcd"},
		{"https://example.org/x/y", "unknown", "https://example.org/x/y"},
		{"javascript:alert(1)", "", "https://github.com/totomam/wfc-server-FFC"},
		{"https://example.org/x", "abc\"><script>", "https://example.org/x"},
	} {
		if got := sourceLinkURL(c.repo, c.commit); got != c.want {
			t.Errorf("%v: %q", c, got)
		}
	}
}

func TestSourceFooterFallbacks(t *testing.T) {
	oldURL, oldCommit := sourceRepoURL, BuildCommit
	t.Cleanup(func() { sourceRepoURL, BuildCommit = oldURL, oldCommit })
	sourceRepoURL = "https://example.org/fork"
	f := sourceFooterHTML()
	if !strings.Contains(f, "Source code (AGPL-3.0)") || !strings.Contains(f, `href="https://example.org/fork`) {
		t.Fatal(f)
	}
	if rev := buildRevision(); rev == "" {
		t.Fatal("empty revision")
	}
	// test binaries carry no vcs.revision: the ldflags variable is used, then "unknown"
	if buildRevision() == "unknown" {
		BuildCommit = "deadbeef0123456789"
		if !strings.Contains(sourceFooterHTML(), "/tree/deadbeef0123456789") || !strings.Contains(sourceFooterHTML(), "version deadbeef0123<") {
			t.Fatal(sourceFooterHTML())
		}
	}
}

func TestPagesCarryFooter(t *testing.T) {
	ffcPatchTestDir(t)
	old := selfRestoreEnabled
	selfRestoreEnabled = true
	t.Cleanup(func() { selfRestoreEnabled = old })
	rec := httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("GET", "/ffc/restore_fc", nil))
	if !strings.Contains(rec.Body.String(), "Source code (AGPL-3.0)") {
		t.Fatal("restore_fc")
	}
	rec = httptest.NewRecorder()
	HandleFFCWidget(rec, httptest.NewRequest("GET", "/ffc/widget", nil))
	if !strings.Contains(rec.Body.String(), "Source code (AGPL-3.0)") {
		t.Fatal("widget")
	}
}

// <sourceURL>request</sourceURL>: no repository link (the repository is private); the footer offers the source on
// request through the Discord instead, still with the running version.
func TestSourceFooterOnRequest(t *testing.T) {
	old := sourceRepoURL
	t.Cleanup(func() { sourceRepoURL = old })
	sourceRepoURL = " Request "
	f := sourceFooterHTML()
	if strings.Contains(f, "github.com") || !strings.Contains(f, "Source code (AGPL-3.0) on request") ||
		!strings.Contains(f, `href="https://discord.gg/Qrtjxj4"`) || !strings.Contains(f, "version ") {
		t.Fatal(f)
	}
}
