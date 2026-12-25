package nas

import (
	"bytes"
	"encoding/binary"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"wwfc/common"
	"wwfc/ffclimit"
	"wwfc/logging"
)

func logLevel4(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	logging.SetLevel(4)
	t.Cleanup(func() { log.SetOutput(os.Stderr); logging.SetLevel(0) })
	return &buf
}

// A refused team or vivosaur name is in the log, since the game doesn't say which one it was; accepted names are not.
func TestRefusedNamesAreLogged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profanity.txt")
	if err := os.WriteFile(path, []byte("badword\nother\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldPath, oldWords, oldTime := profanityFilePath, profanityWords.Load(), lastModTime
	profanityFilePath, lastModTime = path, time.Time{}
	profanityWords.Store(nil)
	defer func() { profanityFilePath, lastModTime = oldPath, oldTime; profanityWords.Store(oldWords) }()
	buf := logLevel4(t)
	utf16le := func(s string) (b []byte) {
		for _, c := range utf16.Encode([]rune(s)) {
			b = binary.LittleEndian.AppendUint16(b, c)
		}
		return b
	}
	askIn := func(encoding string, words ...string) string {
		enc := func(s string) string { return common.Base64DwcEncoding.EncodeToString([]byte(s)) }
		text := strings.Join(words, "\t")
		if encoding == "UTF-16LE" {
			text = string(utf16le(text))
		}
		form := url.Values{"unitcd": {enc("0")}, "wenc": {enc(encoding)}, "userid": {enc("4242")}, "words": {enc(text)},
			"passwd": {enc("private1")}, "macadr": {enc("private2")}}
		r := httptest.NewRequest(http.MethodPost, "/pr", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		buf.Reset()
		handleAuthProfanityEndpoint(w, r)
		if w.Code != 200 {
			t.Fatalf("%q: code %d", words, w.Code)
		}
		if strings.Contains(buf.String(), "private") {
			t.Fatalf("the password or the console address is in the log: %s", buf.String())
		}
		return buf.String()
	}
	ask := func(words ...string) string { return askIn("UTF-8", words...) }
	if l := ask("Team", "Rex", "", "Paki"); strings.Contains(l, "Name filter") {
		t.Errorf("accepted names logged: %s", l)
	}
	l := ask("Team", "Rex", "B4dword", "Tops", "other")
	if !strings.Contains(l, "Name filter refused") || !strings.Contains(l, "B4dword, other") || !strings.Contains(l, "4242") ||
		strings.Contains(l, "Rex") || strings.Count(l, "\n") != 1 {
		t.Errorf("log: %q", l)
	}
	// As the game sends it: a team name and five vivosaur slots, one of them empty.
	if l := askIn("UTF-16LE", "チーム", "Rex", "BADWORD", "", "ティラノ", "Paki"); !strings.Contains(l, "BADWORD") ||
		strings.Contains(l, "Rex") || strings.Contains(l, "チーム") || strings.Count(l, "\n") != 1 {
		t.Errorf("UTF-16LE: %q", l)
	}
	if l := ask(strings.Split(strings.Repeat("other\t", 40)+"other", "\t")...); strings.Count(l, "other") != maxRefusedLogged {
		t.Errorf("%d names in the line, want %d", strings.Count(l, "other"), maxRefusedLogged)
	}
}

// Internet tests past the log limit are answered and counted without a warning; other rules still warn.
func TestConnTestLimitIsQuiet(t *testing.T) {
	ffclimit.Reset()
	defer ffclimit.Reset()
	buf := logLevel4(t)
	for i := 0; i < 15; i++ {
		ffclimit.Allow(ffclimit.ConnTestLog, "192.0.2.7")
	}
	if buf.Len() != 0 || ffclimit.Counts()["conntest_log"] != 5 {
		t.Errorf("log %q, counted %d", buf.String(), ffclimit.Counts()["conntest_log"])
	}
	for i := 0; i < 30; i++ {
		ffclimit.Allow(ffclimit.GPCMLogin, "192.0.2.7")
	}
	if strings.Count(buf.String(), "over the limit") != 1 {
		t.Errorf("another rule: %q", buf.String())
	}
}
