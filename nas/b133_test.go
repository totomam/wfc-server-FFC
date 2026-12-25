package nas

import (
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// A login form with far more fields than a console sends is refused with one short line in the log.
func TestTooManyAuthFields(t *testing.T) {
	buf := logLevel4(t)
	form := url.Values{}
	for i := 0; i <= maxAuthFields; i++ {
		form.Set("f"+strconv.Itoa(i)+strings.Repeat("x\n", 50), "a")
	}
	r := httptest.NewRequest("POST", "/ac", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := parseAuthRequest(r); err == nil {
		t.Error("accepted")
	}
	if s := buf.String(); strings.Count(s, "\n") != 1 || len(s) > 300 {
		t.Errorf("%d bytes logged", len(s))
	}
}
