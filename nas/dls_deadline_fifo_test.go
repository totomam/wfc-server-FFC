//go:build unix

package nas

import (
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"
)

// A local file that would block a reader (a FIFO with no writer) is refused at once, never read.
func TestNdBlockingFileRefused(t *testing.T) {
	shrinkNdDeadlines(t, 2*time.Second, 3*time.Second)
	oldBoot := bootDir
	bootDir = t.TempDir()
	defer func() { bootDir = oldBoot }()
	if err := syscall.Mkfifo(bootDir+"/VDEE.bin", 0o644); err != nil {
		t.Skip("mkfifo:", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(handleDownloadEndpoint))
	defer srv.Close()
	got, took := ndPost(t, srv.URL, map[string]string{"action": "boot", "rhgamecd": "VDEE"})
	if got != "NONE" || took > 500*time.Millisecond {
		t.Fatalf("boot manifest = FIFO: %q after %v, want NONE at once", got, took)
	}
}
