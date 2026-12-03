//go:build !linux

package nas

import "os"

// ctimeOf: no portable ctime outside Linux (Stat_t field names differ, Windows has none); the boot cache then checks
// inode, size and mtime only.
func ctimeOf(os.FileInfo) int64 { return 0 }
