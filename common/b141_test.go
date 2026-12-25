package common

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A ticket is still good after a restart, and only with the key file of the run that made it.
func TestLoginTicketOutlivesARestart(t *testing.T) {
	key, iv, magic := loginTicketKey, loginTicketIV, loginTicketMagic
	defer func() { loginTicketKey, loginTicketIV, loginTicketMagic = key, iv, magic }()
	restart := func() {
		loginTicketKey, loginTicketIV, loginTicketMagic = generateRandom(16), generateRandom(16), generateRandom(4)
	}
	load := func(path string) {
		t.Helper()
		if err := LoadLoginTicketKey(path); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "login_ticket.key")
	restart()
	load(path)
	ticket := GPCMLoginTicket{ProfileID: 1000000001}.Marshal()
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 || st.Size() != 36 {
		t.Fatalf("key file: %v, %v", st, err)
	}
	restart()
	var got GPCMLoginTicket
	if err := got.Unmarshal(ticket); !errors.Is(err, ErrTokenMagic) {
		t.Errorf("a ticket of another key: %v", err)
	}
	load(path)
	if err := got.Unmarshal(ticket); err != nil || got.ProfileID != 1000000001 {
		t.Errorf("after the restart: %+v, %v", got, err)
	}

	// A damaged file is replaced, and the key of this run is used.
	for _, bad := range [][]byte{nil, []byte("short"), make([]byte, 100)} {
		if err := os.WriteFile(path, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		restart()
		mine := bytes.Clone(loginTicketKey)
		load(path)
		if b, _ := os.ReadFile(path); len(b) != 36 || !bytes.Equal(b[:16], mine) || !bytes.Equal(loginTicketKey, mine) {
			t.Errorf("a file of %d bytes: %d bytes afterwards", len(bad), len(b))
		}
	}

	// Without a place to keep it, the key of this run stays.
	mine := bytes.Clone(loginTicketKey)
	if err := LoadLoginTicketKey(filepath.Join(t.TempDir(), "missing", "key")); err == nil || !bytes.Equal(loginTicketKey, mine) {
		t.Errorf("no folder: %v", err)
	}
}
