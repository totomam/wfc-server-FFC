package nas

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"wwfc/logging"
)

// Batch 12 audit item D: the retired v1 actions get each action's own "nothing available" answer with HTTP 200 and an
// Info line (no Error); a genuinely unknown action is still 400 + Error.
func TestRetiredV1ActionsAnswerNothingAvailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(handleDownloadEndpoint))
	defer srv.Close()

	post := func(action string) (int, []byte) {
		resp, err := http.Post(srv.URL+"/download", "application/x-www-form-urlencoded",
			strings.NewReader(ndForm(map[string]string{"action": action, "rhgamecd": "VDEE", "userid": "4242"})))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, b
	}

	var buf bytes.Buffer
	logging.SetLevel(4)
	log.SetOutput(&buf)
	defer func() {
		log.SetOutput(os.Stderr)
		logging.SetLevel(0)
	}()

	code, body := post("package")
	if code != http.StatusOK || string(body) != "NONE" {
		t.Fatalf("package: %d %q, want 200 NONE", code, body)
	}

	code, body = post("BALANCE") // actions are matched case-insensitively
	if code != http.StatusOK || len(body) != 16 || string(body[:4]) != "FFCB" || body[4] != 1 ||
		binary.LittleEndian.Uint16(body[8:10]) != 0 || binary.LittleEndian.Uint32(body[12:16]) != crc32.ChecksumIEEE(body[:12]) {
		t.Fatalf("balance: %d % x, want 200 + the empty FFCB v1 table", code, body)
	}

	out := buf.String()
	if strings.Contains(out, "E[") || strings.Count(out, "Retired v1 Nd action") != 2 {
		t.Fatalf("want two Info lines and no Error, got: %q", out)
	}

	buf.Reset()
	if code, _ := post("nosuchaction"); code != http.StatusBadRequest {
		t.Fatalf("unknown action: %d, want 400", code)
	}
	if !strings.Contains(buf.String(), "Unknown action") {
		t.Fatalf("unknown action should still log an Error: %q", buf.String())
	}
}
