package nas

import (
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// A login form with many repeated fields leaves one line in the log.
func TestRepeatedFieldsAreOneLine(t *testing.T) {
	buf := logLevel4(t)
	form := url.Values{"userid": {"YQ**"}}
	for i := 0; i < 100; i++ {
		form["f"+strconv.Itoa(i)] = []string{"a", "b"}
	}
	r := httptest.NewRequest("POST", "/ac", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	f, err := parseAuthRequest(r)
	if err != nil || len(f) != 1 || string(f["userid"]) != "a" {
		t.Errorf("fields %v, %v", f, err)
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 || !strings.Contains(buf.String(), "100") {
		t.Errorf("%d lines", n)
	}
}
