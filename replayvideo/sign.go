package replayvideo

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The uploads come over plain http, so nothing secret is sent: the operator gives the machine that makes a video a one-time code for that
// job, and every request is signed with it. The code works until the job is done or its lease ends.
//
//	X-FFC-Time       seconds since 1970, at most signWindow away from this server's clock
//	X-FFC-Nonce      16 to 64 hex digits, used once
//	X-FFC-Body       SHA-256 of the body, hex
//	X-FFC-Signature  HMAC-SHA256(code, "FFCVIDEO1\nMETHOD\nTARGET\nTIME\nNONCE\nBODY"), hex; TARGET = path and query as sent
//
// An answer is signed too: X-FFC-Signature = HMAC-SHA256(code, "FFCVIDEO1-REPLY\nNONCE\nSTATUS\nBODY") with the request's nonce and the
// SHA-256 of the answer.
const (
	HeaderTime      = "X-FFC-Time"
	HeaderNonce     = "X-FFC-Nonce"
	HeaderBody      = "X-FFC-Body"
	HeaderSignature = "X-FFC-Signature"

	signWindow = 2 * time.Minute
)

var ErrSignature = errors.New("bad signature")

func mac(key string, parts ...string) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(h.Sum(nil))
}

// SignRequest is a request's signature; SignReply an answer's.
func SignRequest(key, method, target, at, nonce, body string) string {
	return mac(key, "FFCVIDEO1", method, target, at, nonce, body)
}

func SignReply(key, nonce string, status int, body string) string {
	return mac(key, "FFCVIDEO1-REPLY", nonce, strconv.Itoa(status), body)
}

var (
	nonceForm = regexp.MustCompile(`^[0-9a-f]{16,64}$`)
	hashForm  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Verifier checks requests and remembers the nonces of the last minutes.
type Verifier struct {
	mu     sync.Mutex
	nonces map[string]time.Time
	begin  time.Time // requests from before this start are refused: their nonces may have been used already
	Now    func() time.Time
}

func NewVerifier(now func() time.Time) *Verifier {
	return &Verifier{nonces: map[string]time.Time{}, begin: now(), Now: now}
}

// Check returns the nonce and the body's announced SHA-256. The caller still has to compare the body with it.
func (v *Verifier) Check(key string, r *http.Request) (nonce, body string, err error) {
	at, nonce, body := r.Header.Get(HeaderTime), r.Header.Get(HeaderNonce), r.Header.Get(HeaderBody)
	sec, perr := strconv.ParseInt(at, 10, 64)
	if key == "" || perr != nil || !nonceForm.MatchString(nonce) || !hashForm.MatchString(body) {
		return "", "", ErrSignature
	}
	want := SignRequest(key, r.Method, r.RequestURI, at, nonce, body)
	if !hmac.Equal([]byte(want), []byte(r.Header.Get(HeaderSignature))) {
		return "", "", ErrSignature
	}
	now, t := v.Now(), time.Unix(sec, 0)
	if t.Before(now.Add(-signWindow)) || t.After(now.Add(signWindow)) || t.Before(v.begin.Truncate(time.Second)) {
		return "", "", ErrSignature
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for n, until := range v.nonces {
		if now.After(until) {
			delete(v.nonces, n)
		}
	}
	if _, used := v.nonces[nonce]; used {
		return "", "", ErrSignature
	}
	v.nonces[nonce] = t.Add(signWindow + time.Second)
	return nonce, body, nil
}
