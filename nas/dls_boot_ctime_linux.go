package nas

import (
	"os"
	"syscall"
)

// ctimeOf: the inode change time (an in-place write that restores the mtime, e.g. touch -r or cp -p, still moves it).
// Linux only (the production host); other systems use dls_boot_ctime_other.go.
func ctimeOf(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ctim.Nano()
	}
	return 0
}
