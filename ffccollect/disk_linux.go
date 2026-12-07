//go:build linux

package ffccollect

import "syscall"

// diskPct: used share (0..100) of the filesystem holding dir, as df reports it (nil: unknown).
func diskPct(dir string) *float64 {
	if dir == "" {
		return nil
	}
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil || s.Blocks == 0 {
		return nil
	}
	used := float64(s.Blocks-s.Bfree) * float64(s.Bsize)
	avail := float64(s.Bavail) * float64(s.Bsize)
	if used+avail <= 0 {
		return nil
	}
	p := used / (used + avail) * 100
	p = float64(int(p*10+0.5)) / 10
	return &p
}
