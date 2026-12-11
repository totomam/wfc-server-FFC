package nas

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"wwfc/common"
	"wwfc/logging"
)

// Regression coverage for the NAS auth logging fix: the passwd field must
// never be logged, at any verbosity, and the other per-field logging must
// only appear once debug logging is enabled (it used to always log at Info).
func TestParseAuthRequestNeverLogsPasswd(t *testing.T) {
	// logging has no level getter; restore to the zero-value default (no
	// logging) that holds before anything in this binary calls SetLevel.
	defer logging.SetLevel(0)

	enc := func(s string) string { return common.Base64DwcEncoding.EncodeToString([]byte(s)) }

	const secretPasswd = "super-secret-password-hash"
	const gamecdValue = "ABCJ"

	newRequest := func() *http.Request {
		form := url.Values{}
		form.Set("unitcd", enc("0"))
		form.Set("passwd", enc(secretPasswd))
		form.Set("gamecd", enc(gamecdValue))
		req := httptest.NewRequest(http.MethodPost, "/pr", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req
	}

	runCaptured := func(level int) string {
		logging.SetLevel(level)

		var buf bytes.Buffer
		log.SetOutput(&buf)
		defer log.SetOutput(os.Stderr)

		if _, err := parseAuthRequest(newRequest()); err != nil {
			t.Fatalf("parseAuthRequest failed: %v", err)
		}

		return buf.String()
	}

	// Even with every level enabled, passwd must never appear.
	out := runCaptured(5)
	if strings.Contains(out, secretPasswd) {
		t.Fatalf("passwd value was logged: %s", out)
	}
	if !strings.Contains(out, gamecdValue) {
		t.Fatalf("expected other fields to log at debug level, got: %s", out)
	}

	// At the old Info level, the per-field logging must no longer appear
	// (it's debug-only now), and passwd still must not appear.
	out = runCaptured(4)
	if strings.Contains(out, secretPasswd) {
		t.Fatalf("passwd value was logged at Info level: %s", out)
	}
	if strings.Contains(out, gamecdValue) {
		t.Fatalf("expected per-field logging to be debug-only, but gamecd showed at Info level: %s", out)
	}
}

// Batch 12 audit item B: at full debug logging every credential field is logged by name only (with its length),
// never its value, while ordinary fields (gsbrcd included: an identifier, not an auth secret) still log in full.
func TestParseAuthRequestRedactsSecretFields(t *testing.T) {
	defer logging.SetLevel(0)
	logging.SetLevel(5)

	enc := func(s string) string { return common.Base64DwcEncoding.EncodeToString([]byte(s)) }
	secrets := map[string]string{
		"passwd":    "secret-passwd-value",
		"token":     "NDS/SVCLOC/secret-token-value",
		"challenge": "secret-challenge-value",
		"authtoken": "secret-authtoken-value",
		"Response":  "secret-response-value", // matched case-insensitively
	}
	form := url.Values{}
	form.Set("unitcd", enc("0"))
	form.Set("gsbrcd", enc("CPJJabcd"))
	form.Set("action", enc("boot"))
	for k, v := range secrets {
		form.Set(k, enc(v))
	}
	req := httptest.NewRequest(http.MethodPost, "/download", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	fields, err := parseAuthRequest(req)
	if err != nil {
		t.Fatalf("parseAuthRequest failed: %v", err)
	}
	out := buf.String()
	for k, v := range secrets {
		if strings.Contains(out, v) {
			t.Fatalf("%s value was logged: %s", k, out)
		}
		if !strings.Contains(out, k) {
			t.Fatalf("expected the field name %s to stay in the log: %s", k, out)
		}
		if string(fields[k]) != v {
			t.Fatalf("redaction must only affect the log, not the parsed value of %s", k)
		}
	}
	if n := strings.Count(out, "<redacted, "); n != len(secrets) {
		t.Fatalf("expected %d redacted values, got %d: %s", len(secrets), n, out)
	}
	for _, want := range []string{"CPJJabcd", "boot"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected non-secret value %q in the debug log: %s", want, out)
		}
	}
}
