package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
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
