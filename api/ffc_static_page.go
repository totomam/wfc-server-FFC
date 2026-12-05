package api

import (
	"net/http"
	"strconv"
)

// writeStaticPage sends a small self-contained HTML page with the restore page's headers: a strict CSP, no MIME
// sniffing, no framing, no referrer.
func writeStaticPage(w http.ResponseWriter, r *http.Request, page string, csp string) {
	body := []byte(page)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

// staticPageMethodOK answers 405 for anything but GET/HEAD.
func staticPageMethodOK(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	return true
}
