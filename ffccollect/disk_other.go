//go:build !linux

package ffccollect

func diskPct(dir string) *float64 { return nil }
