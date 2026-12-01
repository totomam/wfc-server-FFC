package ffcbonus

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Info pages (package 104 "Info" button, Nd action "hub" attr1 "info"): the owner writes <Dir>/<gamecd>.info, one
// page per block, blocks separated by a line holding only "---". Changing the file changes the console text at once
// (no package signing). Pages are cut to the client's 2,048-byte hub reply (nas/dls_hub.go hubMax) in order.

// InfoPageMax: one console message box (about 5 lines of 28 characters; a longer page is cut by the box).
const InfoPageMax = 360

func infoPath(gamecd string) string { return filepath.Join(Dir, gamecd+".info") }

// InfoPages returns the owner's pages (nil = no file). A page that is too long or not printable ASCII is skipped.
func InfoPages(gamecd string) ([]string, error) {
	if !validCode(gamecd) {
		return nil, ErrCode
	}
	b, err := os.ReadFile(infoPath(gamecd))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pages []string
	for _, p := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n---\n") {
		p = strings.Trim(p, "\n")
		if p == "" || len(p) > InfoPageMax || !ValidText(p) {
			continue
		}
		pages = append(pages, p)
	}
	return pages, nil
}
