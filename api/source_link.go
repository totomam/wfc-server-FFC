package api

import (
	"html"
	"runtime/debug"
	"strings"
)

// AGPL-3.0 section 13: every served HTML page offers the running version's source. The footer links the repository
// (config.xml <sourceURL>, default below) at the running commit.

const defaultSourceRepoURL = "https://github.com/totomam/wfc-server-FFC"

var (
	// sourceRepoURL is config.xml <sourceURL>; empty = defaultSourceRepoURL.
	sourceRepoURL string

	// BuildCommit can be set at link time (-ldflags "-X wwfc/api.BuildCommit=<sha>") for builds without VCS info
	// (go build -buildvcs=false, builds from a source tarball). Build info (vcs.revision) wins when present.
	BuildCommit string
)

// buildRevision: vcs.revision of the running binary, else BuildCommit, else "unknown".
func buildRevision() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && s.Value != "" {
				return s.Value
			}
		}
	}
	if BuildCommit != "" {
		return BuildCommit
	}
	return "unknown"
}

func commitSafe(c string) bool {
	if c == "" || len(c) > 64 {
		return false
	}
	for _, r := range c {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

// sourceLinkURL: the repository URL plus /tree/<commit> when the commit is known.
func sourceLinkURL(repo, commit string) string {
	if repo == "" || !(strings.HasPrefix(repo, "https://") || strings.HasPrefix(repo, "http://")) {
		repo = defaultSourceRepoURL
	}
	repo = strings.TrimRight(repo, "/")
	if commitSafe(commit) {
		return repo + "/tree/" + commit
	}
	return repo
}

// sourceFooterHTML is the footer block, ready to put before </body>: the privacy notice link (ops 2026-12-05) and the
// source link. No script, so the pages' CSPs are unaffected.
func sourceFooterHTML() string {
	commit := buildRevision()
	short := commit
	if len(short) > 12 {
		short = short[:12]
	}
	src := `<a href="` + html.EscapeString(sourceLinkURL(sourceRepoURL, commit)) + `" target="_blank" rel="noopener noreferrer">Source code (AGPL-3.0)</a>`
	if sourceOnRequest() {
		src = `Source code (AGPL-3.0) on request: <a href="` + sourceRequestURL + `" target="_blank" rel="noopener noreferrer">ask in our Discord</a>`
	}
	return `<p class="src" style="margin:2em 0 .5em;font-size:.8em;opacity:.7"><a href="/ffc/privacy" target="_blank" rel="noopener noreferrer">Privacy</a> - ` +
		src + ` - version ` + html.EscapeString(short) + `</p>
`
}

// withSourceFooter inserts the footer before the page's last </body>.
func withSourceFooter(page string) string {
	i := strings.LastIndex(page, "</body>")
	if i < 0 {
		return page + sourceFooterHTML()
	}
	return page[:i] + sourceFooterHTML() + page[i:]
}

// sourceRequestURL is where players ask for the source when the repository is private (config.xml
// <sourceURL>request</sourceURL>, owner 2026-12-12: the repository stays private, the pages offer the source on
// request instead of linking a repository players can't open).
const sourceRequestURL = "https://discord.gg/Qrtjxj4"

func sourceOnRequest() bool { return strings.EqualFold(strings.TrimSpace(sourceRepoURL), "request") }
