package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The room list is for this host only (owner): a remote peer gets 404 and never reaches the handler.
func TestLoopbackOnlyGroups(t *testing.T) {
	reached := false
	h := loopbackOnly(func(w http.ResponseWriter, r *http.Request) { reached = true })
	for _, c := range []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:5555", true}, {"[::1]:5555", true}, {"203.0.113.7:5555", false}, {"[2001:db8::1]:5555", false}, {"garbage", false},
	} {
		reached = false
		req := httptest.NewRequest("GET", "/api/groups?game=fossilfighters", nil)
		req.RemoteAddr = c.addr
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		rec := httptest.NewRecorder()
		h(rec, req)
		if reached != c.want {
			t.Fatalf("%s: reached=%v want %v", c.addr, reached, c.want)
		}
		if !c.want && rec.Code != http.StatusNotFound {
			t.Fatalf("%s: code %d want 404", c.addr, rec.Code)
		}
	}
}
