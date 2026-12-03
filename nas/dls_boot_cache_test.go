package nas

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestBootFileCache(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.bin")
	write := func(b []byte) {
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte("one"))
	a, err := readBootFile(p, 0)
	if err != nil || string(a) != "one" {
		t.Fatal(a, err)
	}
	b, _ := readBootFile(p, 0)
	if &a[0] != &b[0] {
		t.Fatal("second read not served from the cache")
	}
	write([]byte("two"))
	if c, _ := readBootFile(p, 0); string(c) != "two" {
		t.Fatalf("replaced file: %q", c)
	}
	os.Remove(p)
	if _, err := readBootFile(p, 0); err == nil {
		t.Fatal("removed file still served")
	}
}

func TestBootRepeatCount(t *testing.T) {
	now := time.Now()
	bootRepeat.Lock()
	delete(bootRepeat.m, "k") // the counter is process-wide: start clean on every -count run
	bootRepeat.Unlock()
	for i := 1; i <= 5; i++ {
		if n := bootRepeatCount("k", now); n != i {
			t.Fatal(i, n)
		}
	}
	if n := bootRepeatCount("k", now.Add(bootRepeatWindow+time.Second)); n != 1 {
		t.Fatal(n)
	}
}

// Ops review 2026-12-03: a changed manifest (new counter) gets a new repeat key, so its "served" line is not suppressed.
func TestBootRepeatKeyCounterChange(t *testing.T) {
	a := bootRepeatKey("/opt/wfc/boot/m.bin", "abcd1234", []byte("FFCM\x01"))
	if a != bootRepeatKey("/x/m.bin", "abcd1234", []byte("FFCM\x01")) {
		t.Error("same manifest, same player: keys differ")
	}
	if a == bootRepeatKey("/opt/wfc/boot/m.bin", "abcd1234", []byte("FFCM\x02")) {
		t.Error("new counter: same key")
	}
}

// A file rewritten in place with its old size and mtime restored still misses the cache (ctime moves).
func TestBootCacheCtime(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ctime is checked on Linux only")
	}
	p := filepath.Join(t.TempDir(), "m.bin")
	if err := os.WriteFile(p, []byte("AAAA"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi0, _ := os.Stat(p)
	if d, err := readBootFile(p, 1024); err != nil || string(d) != "AAAA" {
		t.Fatal(d, err)
	}
	time.Sleep(20 * time.Millisecond)
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteAt([]byte("BBBB"), 0)
	f.Close()
	os.Chtimes(p, fi0.ModTime(), fi0.ModTime())
	if d, err := readBootFile(p, 1024); err != nil || string(d) != "BBBB" {
		t.Errorf("in-place rewrite with restored mtime: got %q, %v", d, err)
	}
}
