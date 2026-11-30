//go:build unix

package editor

import (
	"io/fs"
	"syscall"
)

// fileUID is the owner of a file (unix only).
func fileUID(st fs.FileInfo) (int, bool) {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(s.Uid), true
	}
	return 0, false
}
