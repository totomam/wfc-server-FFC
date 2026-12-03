package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"wwfc/ffclimit"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Player patch page (rollout 2026-11-30): unlisted, no login, like /ffc/restore_fc.
//   GET /ffc/patch          small static HTML page: file name, size, SHA-256, download link, short how-to
//   GET /ffc/patch/<name>   the patch file itself (attachment)
// The file lives in a data folder outside git (config.xml <ffcPatchDir>, default "ffc_patch" in the server working
// dir). The folder must hold exactly ONE regular file named like a patch (*.xdelta, *.bps, *.ips, <= 64 chars) and at
// most ffcPatchMaxBytes; zero, several, a symlink or an oversized file = both routes 404 (logged once per change). An
// optional notes.txt (<= ffcPatchNotesMax bytes, shown as escaped plain text) carries release details such as the base
// ROM checksum. Stop serving = move the file out of the folder (no restart). Put a new file in with a temporary name
// that does not end in a patch extension, then rename it: the server re-reads and re-hashes the file whenever its
// name, size or mtime changes, and always serves the bytes it hashed.

const (
	ffcPatchMaxBytes = 16 << 20
	ffcPatchNotesMax = 4096
	ffcPatchCSP      = "default-src 'none'; style-src 'unsafe-inline'"
)

var (
	ffcPatchDir    = "ffc_patch"
	ffcPatchNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	ffcPatchExts   = []string{".xdelta", ".bps", ".ips"}

	ffcPatchMu    sync.Mutex
	ffcPatchCache ffcPatchFile
	ffcPatchLast  string // last logged problem (logged once per change)
)

type ffcPatchFile struct {
	name  string
	size  int64
	mtime time.Time
	data  []byte
	sum   string // hex SHA-256 of data
	notes string
}

func ffcPatchIsPatchName(name string) bool {
	if !ffcPatchNameRe.MatchString(name) {
		return false
	}
	low := strings.ToLower(name)
	for _, e := range ffcPatchExts {
		if strings.HasSuffix(low, e) && len(low) > len(e) {
			return true
		}
	}
	return false
}

func ffcPatchProblem(msg string) {
	if msg != ffcPatchLast {
		ffcPatchLast = msg
		logging.Error("API", "FFC patch page:", msg)
	}
}

// ffcPatchCurrent returns the one patch file in ffcPatchDir (cached by name/size/mtime), or false.
func ffcPatchCurrent() (ffcPatchFile, bool) {
	ffcPatchMu.Lock()
	defer ffcPatchMu.Unlock()

	entries, err := os.ReadDir(ffcPatchDir)
	if err != nil {
		ffcPatchCache = ffcPatchFile{}
		ffcPatchProblem("no folder " + ffcPatchDir)
		return ffcPatchFile{}, false
	}
	var found []os.DirEntry
	for _, e := range entries {
		if ffcPatchIsPatchName(e.Name()) {
			found = append(found, e)
		}
	}
	if len(found) != 1 {
		ffcPatchCache = ffcPatchFile{}
		ffcPatchProblem(strconv.Itoa(len(found)) + " patch files in " + ffcPatchDir + " (need exactly 1)")
		return ffcPatchFile{}, false
	}
	name := found[0].Name()
	path := filepath.Join(ffcPatchDir, name)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		ffcPatchCache = ffcPatchFile{}
		ffcPatchProblem(name + " is not a regular file")
		return ffcPatchFile{}, false
	}
	if st.Size() <= 0 || st.Size() > ffcPatchMaxBytes {
		ffcPatchCache = ffcPatchFile{}
		ffcPatchProblem(name + " is empty or over " + strconv.Itoa(ffcPatchMaxBytes) + " bytes")
		return ffcPatchFile{}, false
	}

	c := ffcPatchCache
	if c.data == nil || c.name != name || c.size != st.Size() || !c.mtime.Equal(st.ModTime()) {
		f, err := os.Open(path)
		if err != nil {
			ffcPatchCache = ffcPatchFile{}
			ffcPatchProblem("cannot open " + name)
			return ffcPatchFile{}, false
		}
		data, err := io.ReadAll(io.LimitReader(f, ffcPatchMaxBytes+1))
		f.Close()
		if err != nil || len(data) == 0 || len(data) > ffcPatchMaxBytes {
			ffcPatchCache = ffcPatchFile{}
			ffcPatchProblem("cannot read " + name)
			return ffcPatchFile{}, false
		}
		sum := sha256.Sum256(data)
		c = ffcPatchFile{name: name, size: st.Size(), mtime: st.ModTime(), data: data, sum: hex.EncodeToString(sum[:])}
		logging.Notice("API", "FFC patch page serves", aurora.Cyan(name), aurora.Cyan(len(data)), "bytes, SHA-256", aurora.Cyan(c.sum))
		ffcPatchLast = ""
	}
	c.notes = ""
	if nst, err := os.Lstat(filepath.Join(ffcPatchDir, "notes.txt")); err == nil && nst.Mode().IsRegular() && nst.Size() <= ffcPatchNotesMax {
		if b, err := os.ReadFile(filepath.Join(ffcPatchDir, "notes.txt")); err == nil && len(b) <= ffcPatchNotesMax {
			c.notes = string(b)
		}
	}
	ffcPatchCache = c
	return c, true
}

func ffcPatchMethodOK(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	return true
}

func ffcPatchLimited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	http.Error(w, "Too many requests. Try again later.", http.StatusTooManyRequests)
}

func ffcPatchPageHTML(p ffcPatchFile) string {
	name := html.EscapeString(p.name)
	var b strings.Builder
	b.WriteString(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>FFC modded battles patch</title>
<style>
:root{--bg:#fff;--fg:#1b1b1b;--mut:#666;--line:#ddd;--acc:#2a7a3b}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#9a9a9a;--line:#333;--acc:#5fc46f}}
body{margin:0;padding:16px;background:var(--bg);color:var(--fg);font:14px/1.45 system-ui,sans-serif;max-width:560px}
h1{font-size:17px;margin:0 0 8px}h2{font-size:14px;margin:18px 0 4px}
p,li{font-size:13px}.mut{color:var(--mut)}
code,pre{font:12px/1.4 ui-monospace,monospace;word-break:break-all;white-space:pre-wrap}
.box{border:1px solid var(--line);border-radius:8px;padding:10px 12px;margin:10px 0}
a.btn{display:inline-block;margin-top:6px;padding:8px 16px;border-radius:6px;background:var(--acc);color:#fff;text-decoration:none}
</style></head><body>
<h1>Fossil Fighters: Champions: modded battles patch</h1>
<p class="mut">Optional. Without it you can still battle online with your own unmodified game and the server's DNS.
The patch adds modded battles (you choose modded or original rules before each battle) and Team Plaza.</p>
<div class="box">
<div>File: <code>`)
	b.WriteString(name)
	b.WriteString(`</code> (`)
	b.WriteString(strconv.FormatInt(p.size, 10))
	b.WriteString(` bytes)</div>
<div>SHA-256: <code>`)
	b.WriteString(p.sum)
	b.WriteString(`</code></div>
<a class="btn" href="/ffc/patch/`)
	b.WriteString(name)
	b.WriteString(`" download>Download the patch</a>
</div>
`)
	if strings.TrimSpace(p.notes) != "" {
		b.WriteString(`<div class="box"><pre>`)
		b.WriteString(html.EscapeString(p.notes))
		b.WriteString("</pre></div>\n")
	}
	b.WriteString(`<h2>What you need</h2>
<p>Your own copy of Fossil Fighters: Champions (USA) as an unmodified .nds file. This is a patch, not a game: it does
nothing without your own copy.</p>
<h2>PC (Windows, macOS, Linux)</h2>
<ul><li>Use an xdelta patcher such as Delta Patcher: original file = your .nds, patch = the file above, then Apply.</li>
<li>Or on the command line: <code>xdelta3 -d -s original.nds patch.xdelta patched.nds</code></li></ul>
<h2>Phone</h2>
<ul><li>Android: UniPatcher (ROM = your .nds, patch = the file above).</li>
<li>Any phone or tablet browser: Rom Patcher JS (choose your .nds and the patch, then Apply patch).</li></ul>
<h2>Console</h2>
<p>A game card can't be patched. Patch your .nds on a PC or phone first, then copy the patched file to your
flashcart or to the SD card used by TWiLight Menu++ (DSi or 3DS) and set the DNS on the console.</p>
<h2>Emulator</h2>
<p>Load the patched .nds in melonDS (or another emulator with Wi-Fi) and set its DNS to the server.</p>
<p class="mut">If the patcher reports a checksum error, your copy is a different version or already modified.</p>
</body></html>
`)
	return b.String()
}

// HandleFFCPatchPage: GET /ffc/patch.
func HandleFFCPatchPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/ffc/patch" {
		http.NotFound(w, r)
		return
	}
	if !ffcPatchMethodOK(w, r) {
		return
	}
	if !ffclimit.Allow(ffclimit.FFCPatchPage, ffclimit.IPv6KeyBy64(ffcClientIP(r))) {
		ffcPatchLimited(w)
		return
	}
	p, ok := ffcPatchCurrent()
	if !ok {
		http.NotFound(w, r)
		return
	}
	body := []byte(withSourceFooter(ffcPatchPageHTML(p)))
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", ffcPatchCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

// HandleFFCPatchFile: GET /ffc/patch/<name> (the current file's name only).
func HandleFFCPatchFile(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/ffc/patch/")
	if !ffcPatchIsPatchName(name) {
		http.NotFound(w, r)
		return
	}
	if !ffcPatchMethodOK(w, r) {
		return
	}
	p, ok := ffcPatchCurrent()
	if !ok || p.name != name {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", `"`+p.sum+`"`)
	h.Set("Content-Type", "application/octet-stream")
	if r.Method != http.MethodHead {
		ip := ffclimit.IPv6KeyBy64(ffcClientIP(r))
		charge := ffcPatchChargeable(r, `"`+p.sum+`"`, p.mtime, len(p.data))
		if charge && (!ffclimit.Allow(ffclimit.FFCPatchDownload, ip) || !ffclimit.Allow(ffclimit.FFCPatchGlobal, "global")) {
			ffcPatchLimited(w)
			return
		}
		h.Set("Content-Disposition", `attachment; filename="`+p.name+`"`)
		// The file is ~1 MB: a slow link needs more than the server-wide WriteTimeout. Only this response gets the
		// longer deadline; an unsupported writer (tests) is fine without it.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(ffcPatchWriteTimeout))
	}
	// ServeContent: Range, If-Range, If-None-Match (the ETag above) and If-Modified-Since for free.
	cw := &ffcCountWriter{ResponseWriter: w}
	http.ServeContent(cw, r, p.name, p.mtime, bytes.NewReader(p.data))
	if r.Method == http.MethodGet && cw.status == http.StatusOK && cw.err == nil {
		logging.Info("API", "FFC patch downloaded:", aurora.Cyan(p.name))
	}
}

// ffcPatchWriteTimeout replaces the server WriteTimeout for the patch download.
const ffcPatchWriteTimeout = 5 * time.Minute

// ffcCountWriter records the status and the first write error of a response (to log full downloads only).
type ffcCountWriter struct {
	http.ResponseWriter
	status int
	err    error
}

func (c *ffcCountWriter) WriteHeader(code int) {
	c.status = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *ffcCountWriter) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	n, err := c.ResponseWriter.Write(b)
	if err != nil && c.err == nil {
		c.err = err
	}
	return n, err
}

// Unwrap lets http.ResponseController reach the real writer.
func (c *ffcCountWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// ffcPatchChargeable (ops review 2026-12-03): only a full download costs a limiter token. Free: a conditional request
// answered 304 (If-None-Match = the ETag, or If-Modified-Since not older than the file) and a resume (Range starting
// past byte 0, honoured: no If-Range or If-Range = the ETag). A Range from byte 0 or a suffix range of half the file
// or more is charged, so "bytes=0-" can't be used to fetch the whole file for free.
func ffcPatchChargeable(r *http.Request, etag string, mtime time.Time, size int) bool {
	if inm := r.Header.Get("If-None-Match"); inm != "" {
		for _, t := range strings.Split(inm, ",") {
			if t = strings.TrimSpace(t); t == etag || t == "*" || t == "W/"+etag {
				return false // 304
			}
		}
	} else if ims := r.Header.Get("If-Modified-Since"); ims != "" {
		if t, err := http.ParseTime(ims); err == nil && !mtime.Truncate(time.Second).After(t) {
			return false // 304
		}
	}
	rg := r.Header.Get("Range")
	if rg == "" || !strings.HasPrefix(rg, "bytes=") {
		return true
	}
	if ir := r.Header.Get("If-Range"); ir != "" && ir != etag {
		return true // stale If-Range: the full file is sent
	}
	for _, spec := range strings.Split(strings.TrimPrefix(rg, "bytes="), ",") {
		spec = strings.TrimSpace(spec)
		a, b, ok := strings.Cut(spec, "-")
		if !ok {
			return true
		}
		if a == "" { // suffix range: the last b bytes
			n, err := strconv.Atoi(b)
			if err != nil || n*2 >= size {
				return true
			}
			continue
		}
		start, err := strconv.Atoi(a)
		if err != nil || start <= 0 {
			return true
		}
	}
	return false
}
