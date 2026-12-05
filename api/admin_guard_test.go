package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminLoopbackOnly(t *testing.T) {
	mux := http.NewServeMux()
	RegisterHandlers(mux)
	old := adminLoopbackOnly
	t.Cleanup(func() { adminLoopbackOnly = old })

	routes := []string{"/api/ban", "/api/unban", "/api/kick", "/api/ffc/admin/boot", "/api/ffc/admin/flagged",
		"/api/ffc/admin/restore_fc", "/api/ffc/admin/restore_fc/undo", "/api/ffc/admin/banned", "/api/ffc/admin/table",
		"/api/ffc/admin/alts", "/api/ffc/admin/bans", "/api/ffc/admin/lockdown", "/api/ffc/admin/ui"}
	adminHit := func(path, remote string, hdr map[string]string) int {
		req := httptest.NewRequest("POST", path, strings.NewReader("{}"))
		req.RemoteAddr = remote
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}

	adminLoopbackOnly = true
	for _, p := range routes {
		for _, remote := range []string{"203.0.113.9:5555", "[2001:db8::1]:80", "10.0.0.5:1"} {
			if c := adminHit(p, remote, map[string]string{"X-Forwarded-For": "127.0.0.1", "X-Real-IP": "127.0.0.1"}); c != 404 {
				t.Errorf("%s from %s: %d, want 404", p, remote, c)
			}
		}
		// loopback gets past the guard (the handler itself then answers something other than the guard's 404 body)
		for _, remote := range []string{"127.0.0.1:5555", "[::1]:5555"} {
			req := httptest.NewRequest("POST", p, strings.NewReader("{}"))
			req.RemoteAddr = remote
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if strings.Contains(rec.Body.String(), "404 page not found") {
				t.Errorf("%s from %s: refused", p, remote)
			}
		}
	}

	adminLoopbackOnly = false
	for _, p := range routes {
		req := httptest.NewRequest("POST", p, strings.NewReader("{}"))
		req.RemoteAddr = "203.0.113.9:5555"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "404 page not found") {
			t.Errorf("%s: guard active while the option is off", p)
		}
	}
}

func TestIsLoopbackAddr(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1:1": true, "127.9.9.9:1": true, "[::1]:1": true, "[::ffff:127.0.0.1]:1": true,
		"8.8.8.8:1": false, "[2001:db8::1]:1": false, "localhost:1": false, "": false} {
		if got := isLoopbackAddr(addr); got != want {
			t.Errorf("%q: %v", addr, got)
		}
	}
}
