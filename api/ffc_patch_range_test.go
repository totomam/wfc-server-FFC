package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestFFCPatchRangeAndConditional(t *testing.T) {
	dir := ffcPatchTestDir(t)
	data := []byte("0123456789abcdef")
	os.WriteFile(filepath.Join(dir, "p.xdelta"), data, 0o644)

	n := 0
	get := func(hdr, val string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/ffc/patch/p.xdelta", nil)
		n++
		req.RemoteAddr = "10.0.0." + strconv.Itoa(n) + ":1"
		if hdr != "" {
			req.Header.Set(hdr, val)
		}
		rec := httptest.NewRecorder()
		HandleFFCPatchFile(rec, req)
		return rec
	}
	if rec := get("Range", "bytes=4-7"); rec.Code != 206 || rec.Body.String() != "4567" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	full := get("", "")
	if full.Code != 200 || full.Body.String() != string(data) || full.Header().Get("Last-Modified") == "" {
		t.Fatal(full.Code, full.Header())
	}
	if rec := get("If-Modified-Since", full.Header().Get("Last-Modified")); rec.Code != 304 {
		t.Fatal("If-Modified-Since", rec.Code)
	}
	if rec := get("If-None-Match", full.Header().Get("ETag")); rec.Code != 304 {
		t.Fatal("If-None-Match", rec.Code)
	}
}

func TestFFCPatchChargeable(t *testing.T) {
	const etag = `"abc"`
	mt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	req := func(h ...string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/ffc/patch/x", nil)
		for i := 0; i+1 < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		return r
	}
	cases := []struct {
		r    *http.Request
		want bool
	}{
		{req(), true},
		{req("If-None-Match", etag), false},
		{req("If-None-Match", `"old"`), true},
		{req("If-Modified-Since", mt.Format(http.TimeFormat)), false},
		{req("If-Modified-Since", mt.Add(-time.Hour).Format(http.TimeFormat)), true},
		// ops re-review: every Range is charged (these three fetched the whole file for free before)
		{req("Range", "bytes=1-"), true},
		{req("Range", "bytes=1-,1-"), true},
		{req("Range", "bytes=-1,1-"), true},
		{req("Range", "bytes=500000-"), true},
		{req("Range", "bytes=500000-", "If-Range", etag), true},
		{req("Range", "bytes=0-"), true},
		{req("Range", "bytes=-100"), true},
		{req("Range", "bytes=x"), true},
		{req("Range", "bytes=1-", "If-None-Match", etag), false}, // 304 wins over Range
	}
	for i, c := range cases {
		if got := ffcPatchChargeable(c.r, etag, mt); got != c.want {
			t.Errorf("case %d %v: %v, want %v", i, c.r.Header, got, c.want)
		}
	}
}
