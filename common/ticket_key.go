package common

import (
	"errors"
	"io/fs"
	"os"
)

// Batch 141: a console keeps its login ticket while it is switched on (Team Plaza, seen on a DS on 2026-12-25), so tickets have
// to outlive a restart of the server. Their key is kept in a file only the server can read.

// LoadLoginTicketKey takes the login ticket key from the file at path, or saves the current one there if there is none yet.
// Call it before the first login. After an error the key of this run stays in use, as before.
func LoadLoginTicketKey(path string) error {
	size := len(loginTicketKey) + len(loginTicketIV) + len(loginTicketMagic)
	data, err := ReadRegularFile(path, int64(size))
	if err == nil && len(data) == size {
		a, b := len(loginTicketKey), len(loginTicketKey)+len(loginTicketIV)
		loginTicketKey, loginTicketIV, loginTicketMagic = data[:a:a], data[a:b:b], data[b:]
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrTooLarge) {
		return err
	}
	data = append(append(append(make([]byte, 0, size), loginTicketKey...), loginTicketIV...), loginTicketMagic...)
	tmp := path + ".tmp"
	_ = os.Remove(tmp) // left over from an interrupted start
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
