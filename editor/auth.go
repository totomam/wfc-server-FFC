package editor

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/term"
)

// Password hash: argon2id PHC string `$argon2id$v=19$m=65536,t=3,p=2$<salt>$<hash>` (unpadded standard base64).
const (
	argonMem     = 64 * 1024
	argonTime    = 3
	argonThreads = 2
	argonSaltLen = 16
	argonKeyLen  = 32
	MinPassword  = 16
)

var b64 = base64.RawStdEncoding

type argonHash struct {
	m, t      uint32
	p         uint8
	salt, key []byte
}

// HashPassword returns the PHC string of pw with a fresh random salt.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMem, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMem, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// parseHash parses a PHC argon2id string, refusing parameters outside sane bounds (a hash file can't make login
// allocate gigabytes).
func parseHash(s string) (*argonHash, error) {
	parts := strings.Split(strings.TrimSpace(s), "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v=19" {
		return nil, errors.New("password hash: not an argon2id v=19 PHC string")
	}
	h := &argonHash{}
	for _, kv := range strings.Split(parts[3], ",") {
		k, v, ok := strings.Cut(kv, "=")
		n, err := strconv.ParseUint(v, 10, 32)
		if !ok || err != nil {
			return nil, errors.New("password hash: parameters")
		}
		switch k {
		case "m":
			h.m = uint32(n)
		case "t":
			h.t = uint32(n)
		case "p":
			if n > 255 {
				return nil, errors.New("password hash: parameters")
			}
			h.p = uint8(n)
		default:
			return nil, errors.New("password hash: parameters")
		}
	}
	if h.t < 1 || h.t > 16 || h.p < 1 || h.p > 16 || h.m < 8*uint32(h.p) || h.m > 1<<20 {
		return nil, errors.New("password hash: parameters out of bounds")
	}
	var err error
	if h.salt, err = b64.DecodeString(parts[4]); err != nil || len(h.salt) < 8 {
		return nil, errors.New("password hash: salt")
	}
	if h.key, err = b64.DecodeString(parts[5]); err != nil || len(h.key) < 16 || len(h.key) > 64 {
		return nil, errors.New("password hash: key")
	}
	return h, nil
}

func (h *argonHash) verify(pw string) bool {
	k := argon2.IDKey([]byte(pw), h.salt, h.t, h.m, h.p, uint32(len(h.key)))
	return subtle.ConstantTimeCompare(k, h.key) == 1
}

// PasswdMain is `wwfc -editor-passwd FILE`: reads the new password twice from stdin (no echo on a terminal,
// at least MinPassword characters) and writes its argon2id hash to FILE (0600). Exit 0 ok, 1 refused, 2 error.
func PasswdMain(path string, stdin *os.File, out io.Writer) int {
	if term.IsTerminal(int(stdin.Fd())) {
		return passwdRun(path, func(prompt string) (string, error) {
			fmt.Fprint(out, prompt)
			b, err := term.ReadPassword(int(stdin.Fd()))
			fmt.Fprintln(out)
			return string(b), err
		}, out)
	}
	sc := bufio.NewScanner(stdin)
	return passwdRun(path, func(string) (string, error) {
		if !sc.Scan() {
			if sc.Err() != nil {
				return "", sc.Err()
			}
			return "", io.ErrUnexpectedEOF
		}
		return strings.TrimRight(sc.Text(), "\r"), nil
	}, out)
}

func passwdRun(path string, read func(prompt string) (string, error), out io.Writer) int {
	if path == "" {
		fmt.Fprintln(out, "usage: wwfc -editor-passwd FILE")
		return 2
	}
	a, err := read("New balance editor password: ")
	if err != nil {
		fmt.Fprintln(out, "error: reading the password:", err)
		return 2
	}
	b, err := read("Repeat it: ")
	if err != nil {
		fmt.Fprintln(out, "error: reading the password:", err)
		return 2
	}
	if subtle.ConstantTimeCompare([]byte(a), []byte(b)) != 1 {
		fmt.Fprintln(out, "refused: the two passwords differ")
		return 1
	}
	if len([]rune(a)) < MinPassword {
		fmt.Fprintf(out, "refused: at least %d characters\n", MinPassword)
		return 1
	}
	h, err := HashPassword(a)
	if err != nil {
		fmt.Fprintln(out, "error:", err)
		return 2
	}
	if err := writeFile0600(path, []byte(h+"\n")); err != nil {
		fmt.Fprintln(out, "error:", err)
		return 2
	}
	fmt.Fprintln(out, "password hash written to", path)
	return 0
}

// writeFile0600 writes data atomically with mode 0600 (temp file in the same directory + rename).
func writeFile0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ed-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
