package common

import (
	"errors"
	"io"
	"os"
)

// ErrNotRegular: the path is a FIFO, socket, device or directory. Request handlers that must answer quickly (the NAS
// Nd actions) never read those: a read from a FIFO with no writer, or from a device, can block the handler for good.
var ErrNotRegular = errors.New("not a regular file")

// ErrTooLarge: the file is larger than the caller's limit.
var ErrTooLarge = errors.New("file too large")

// OpenRegular opens path for reading without blocking on a FIFO (O_NONBLOCK where the platform has it) and refuses
// anything but a regular file (symlinks are followed).
func OpenRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|oNonblock, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, ErrNotRegular
	}
	return f, nil
}

// ReadRegularFile is os.ReadFile for request paths: regular files only (OpenRegular), at most max bytes (max <= 0 = no
// limit; larger -> ErrTooLarge).
func ReadRegularFile(path string, max int64) ([]byte, error) {
	f, err := OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if max > 0 {
		r = io.LimitReader(f, max+1)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if max > 0 && int64(len(b)) > max {
		return nil, ErrTooLarge
	}
	return b, nil
}
