package editor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Audit log: <dir>/audit.log, JSON lines, 0600. Never holds a password, cookie, CSRF token or hash.

type auditRow struct {
	File  int    `json:"file"`
	ID    int    `json:"id"`
	Name  string `json:"name,omitempty"`
	Field int    `json:"field"`
	Old   *int64 `json:"old"`
	New   *int64 `json:"new"`
}

type auditEntry struct {
	Time      time.Time  `json:"time"`
	IP        string     `json:"ip"`
	Action    string     `json:"action"`
	Mode      string     `json:"mode,omitempty"`
	OldSerial *uint32    `json:"old_serial,omitempty"`
	OldCRC    string     `json:"old_crc,omitempty"`
	NewSerial *uint32    `json:"new_serial,omitempty"`
	NewCRC    string     `json:"new_crc,omitempty"`
	Entry     string     `json:"entry,omitempty"` // rollback source / history entry written
	Note      string     `json:"note,omitempty"`
	HistoryOK *bool      `json:"history_ok,omitempty"` // publish / rollback / remove: was the history copy written
	History   string     `json:"history,omitempty"`    // its entry name, or why it failed
	Rows      []auditRow `json:"rows,omitempty"`
}

type auditLog struct {
	mu  sync.Mutex
	dir func() string
}

func (a *auditLog) write(e auditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	dir := a.dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	p := filepath.Join(dir, "audit.log")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}
