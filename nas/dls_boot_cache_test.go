package nas

import (
	"os"
	"path/filepath"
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
