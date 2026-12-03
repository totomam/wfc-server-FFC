package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"wwfc/ffclimit"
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

// Ops re-review 2026-12-03: the limiter charges by the status actually sent. A request that ServeContent answers
// 304 is free (repeatable past the burst); everything else costs a token, including If-None-Match / If-Modified-Since
// forms that only looked like a match (ServeContent stops at the first invalid If-None-Match piece and sends 200) and
// every Range form (bytes=1-, bytes=1-,1-, bytes=-1,1-).
func TestFFCPatchChargedByStatus(t *testing.T) {
	dir := ffcPatchTestDir(t)
	data := []byte("0123456789abcdef")
	path := filepath.Join(dir, "p.xdelta")
	os.WriteFile(path, data, 0o644)
	probe := httptest.NewRecorder()
	HandleFFCPatchFile(probe, httptest.NewRequest("GET", "/ffc/patch/p.xdelta", nil))
	etag, lm := probe.Header().Get("ETag"), probe.Header().Get("Last-Modified")
	get := func(h ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/ffc/patch/p.xdelta", nil)
		req.RemoteAddr = "10.9.9.9:1"
		for i := 0; i+1 < len(h); i += 2 {
			req.Header.Set(h[i], h[i+1])
		}
		rec := httptest.NewRecorder()
		HandleFFCPatchFile(rec, req)
		return rec
	}
	burst := int(ffclimit.FFCPatchDownload.Burst)
	free := [][]string{
		{"If-None-Match", etag},
		{"If-None-Match", "W/" + etag},
		{"If-None-Match", `"x", ` + etag},
		{"If-Modified-Since", lm},
		{"Range", "bytes=1-", "If-None-Match", etag},
	}
	for _, h := range free {
		ffclimit.Reset()
		for i := 0; i < burst+3; i++ {
			if rec := get(h...); rec.Code != 304 {
				t.Fatalf("%v request %d: %d, want 304 (free)", h, i, rec.Code)
			}
		}
	}
	charged := [][]string{
		{},
		{"If-None-Match", "foo, " + etag},
		{"If-None-Match", "W/x, *"},
		{"If-None-Match", `"old"`},
		{"Range", "bytes=1-"},
		{"Range", "bytes=1-,1-"},
		{"Range", "bytes=-1,1-"},
		{"Range", "bytes=0-"},
		{"Range", "bytes=x"},
	}
	for _, h := range charged {
		ffclimit.Reset()
		for i := 0; i < burst; i++ {
			if rec := get(h...); rec.Code == 429 || rec.Code == 304 {
				t.Fatalf("%v request %d: %d, want served", h, i, rec.Code)
			}
		}
		rec := get(h...)
		if rec.Code != 429 || rec.Body.Len() > 100 || rec.Header().Get("Content-Range") != "" || rec.Header().Get("Content-Disposition") != "" {
			t.Fatalf("%v past the burst: %d %q %v, want a bare 429", h, rec.Code, rec.Body.String(), rec.Header())
		}
	}
	// If-Modified-Since against an epoch mtime: ServeContent ignores it (sends 200), so it is charged.
	epoch := time.Unix(0, 0)
	os.Chtimes(path, epoch, epoch)
	ffcPatchCache = ffcPatchFile{}
	ffclimit.Reset()
	for i := 0; i < burst; i++ {
		get("If-Modified-Since", epoch.UTC().Format(http.TimeFormat))
	}
	if rec := get("If-Modified-Since", epoch.UTC().Format(http.TimeFormat)); rec.Code != 429 {
		t.Fatalf("epoch mtime + If-Modified-Since past the burst: %d, want 429", rec.Code)
	}
}
