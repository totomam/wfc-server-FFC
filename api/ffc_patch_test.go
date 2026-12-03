package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wwfc/ffclimit"
)

func ffcPatchTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := ffcPatchDir
	ffcPatchDir = dir
	ffcPatchCache = ffcPatchFile{}
	ffclimit.Reset()
	t.Cleanup(func() { ffcPatchDir = old; ffcPatchCache = ffcPatchFile{}; ffclimit.Reset() })
	return dir
}

func patchPage(method, ip string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/ffc/patch", nil)
	req.RemoteAddr = ip + ":1234"
	rec := httptest.NewRecorder()
	HandleFFCPatchPage(rec, req)
	return rec
}

func patchFile(method, name, ip string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/ffc/patch/"+name, nil)
	req.RemoteAddr = ip + ":1234"
	rec := httptest.NewRecorder()
	HandleFFCPatchFile(rec, req)
	return rec
}

func TestFFCPatchNoFile404(t *testing.T) {
	dir := ffcPatchTestDir(t)
	if rec := patchPage("GET", "10.0.0.1"); rec.Code != 404 {
		t.Fatal("empty dir page", rec.Code)
	}
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.xdelta.part"), []byte("x"), 0o644) // upload in progress: not a patch name
	if rec := patchPage("GET", "10.0.0.1"); rec.Code != 404 {
		t.Fatal("no patch page", rec.Code)
	}
	ffcPatchDir = filepath.Join(dir, "missing")
	if rec := patchPage("GET", "10.0.0.1"); rec.Code != 404 {
		t.Fatal("missing dir", rec.Code)
	}
}

func TestFFCPatchServes(t *testing.T) {
	dir := ffcPatchTestDir(t)
	data := []byte("VCD\xd6 fake xdelta body")
	os.WriteFile(filepath.Join(dir, "ffc_stage0.xdelta"), data, 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("Base ROM SHA-1: abc <b>x</b>"), 0o644)
	sum := sha256.Sum256(data)
	hexsum := hex.EncodeToString(sum[:])

	rec := patchPage("GET", "10.0.0.2")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatal(rec.Code, rec.Header())
	}
	for _, want := range []string{hexsum, "ffc_stage0.xdelta", `href="/ffc/patch/ffc_stage0.xdelta"`, "Base ROM SHA-1: abc &lt;b&gt;x&lt;/b&gt;",
		"xdelta3 -d -s original.nds patch.xdelta patched.nds", "noindex"} {
		if !strings.Contains(body, want) {
			t.Fatal("missing", want)
		}
	}
	noFooter := strings.Replace(body, sourceFooterHTML(), "", 1)
	if noFooter == body {
		t.Fatal("no source footer")
	}
	for _, bad := range []string{"<script", "<b>x", "http://", "https://", "<img", "<link"} {
		if strings.Contains(noFooter, bad) {
			t.Fatal("has", bad)
		}
	}
	if rec.Header().Get("Content-Security-Policy") != ffcPatchCSP || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal(rec.Header())
	}
	if rec := patchPage("HEAD", "10.0.0.2"); rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatal("head", rec.Code)
	}
	if rec := patchPage("POST", "10.0.0.2"); rec.Code != 405 {
		t.Fatal("post", rec.Code)
	}

	rec = patchFile("GET", "ffc_stage0.xdelta", "10.0.0.2")
	if rec.Code != 200 || rec.Body.String() != string(data) || rec.Header().Get("Content-Type") != "application/octet-stream" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), `filename="ffc_stage0.xdelta"`) || rec.Header().Get("ETag") != `"`+hexsum+`"` {
		t.Fatal(rec.Code, rec.Header())
	}
	for _, name := range []string{"other.xdelta", "../config.xml", "notes.txt", "ffc_stage0.XDELTA2", ""} {
		if rec := patchFile("GET", name, "10.0.0.2"); rec.Code != 404 {
			t.Fatal(name, rec.Code)
		}
	}
	// Replaced file (new size/mtime): new hash, old name gone.
	data2 := []byte("second build, longer body")
	os.Remove(filepath.Join(dir, "ffc_stage0.xdelta"))
	os.WriteFile(filepath.Join(dir, "ffc_stage0_v2.xdelta"), data2, 0o644)
	sum2 := sha256.Sum256(data2)
	if rec := patchPage("GET", "10.0.0.3"); !strings.Contains(rec.Body.String(), hex.EncodeToString(sum2[:])) {
		t.Fatal("new hash not shown")
	}
	if rec := patchFile("GET", "ffc_stage0.xdelta", "10.0.0.3"); rec.Code != 404 {
		t.Fatal("old name still served", rec.Code)
	}
	// Two patch files = ambiguous = 404.
	os.WriteFile(filepath.Join(dir, "b.bps"), []byte("x"), 0o644)
	if rec := patchPage("GET", "10.0.0.3"); rec.Code != 404 {
		t.Fatal("two files", rec.Code)
	}
}

func TestFFCPatchSizeAndSymlink(t *testing.T) {
	dir := ffcPatchTestDir(t)
	big := filepath.Join(dir, "big.xdelta")
	f, _ := os.Create(big)
	f.Truncate(ffcPatchMaxBytes + 1)
	f.Close()
	if rec := patchPage("GET", "10.0.0.4"); rec.Code != 404 {
		t.Fatal("oversize", rec.Code)
	}
	os.Remove(big)
	target := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(target, []byte("secret"), 0o644)
	if err := os.Symlink(target, filepath.Join(dir, "link.xdelta")); err != nil {
		t.Skip("no symlinks")
	}
	if rec := patchFile("GET", "link.xdelta", "10.0.0.4"); rec.Code != 404 {
		t.Fatal("symlink served", rec.Code)
	}
}

func TestFFCPatchRateLimit(t *testing.T) {
	dir := ffcPatchTestDir(t)
	os.WriteFile(filepath.Join(dir, "p.xdelta"), []byte("data"), 0o644)
	now := time.Unix(1_800_000_000, 0)
	oldNow := ffclimit.Now
	ffclimit.Now = func() time.Time { return now }
	defer func() { ffclimit.Now = oldNow }()

	for i := 0; i < int(ffclimit.FFCPatchDownload.Burst); i++ {
		if rec := patchFile("GET", "p.xdelta", "10.0.0.5"); rec.Code != 200 {
			t.Fatal("download", i, rec.Code)
		}
	}
	if rec := patchFile("GET", "p.xdelta", "10.0.0.5"); rec.Code != 429 {
		t.Fatal("not limited", rec.Code)
	}
	if rec := patchFile("GET", "p.xdelta", "10.0.0.6"); rec.Code != 200 {
		t.Fatal("other ip limited", rec.Code)
	}
	for i := 0; i < int(ffclimit.FFCPatchPage.Burst); i++ {
		patchPage("GET", "10.0.0.7")
	}
	if rec := patchPage("GET", "10.0.0.7"); rec.Code != 429 {
		t.Fatal("page not limited", rec.Code)
	}
	now = now.Add(11 * time.Minute)
	if rec := patchFile("GET", "p.xdelta", "10.0.0.5"); rec.Code != 200 {
		t.Fatal("no refill", rec.Code)
	}
}
