//go:build !unix

package editor

import "io/fs"

func fileUID(fs.FileInfo) (int, bool) { return 0, false }
