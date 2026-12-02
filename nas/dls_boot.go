package nas

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"
	"wwfc/ffcboot"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Stage-0 loader (ffc-decomp docs/online/STAGE0.md, s116-online): the frozen ROM patch asks "boot" on every Wi-Fi
// top menu visit for a SIGNED manifest (built + signed offline by tools/online_boot.py; the server never signs or
// checks it, the console does), then fetches each part with "bootpart" in 16 KB chunks (v2: the part's own chunk size, attr1 "k<KB>"). Parts are content-addressed
// (boot/parts/<hex16>.bin, hex16 = first 8 SHA-512 bytes), so every mode/event manifest can share them and an
// upload never races a download in progress. Stock games never ask.
var bootDir = "./boot"

const (
	bootManifestMax = 16 * 1024 // S0_STAGING
	bootChunk       = 16 * 1024 // S0_CHUNK (stage-0 v1; v2 default)
)

// bootChunkSize: stage-0 v2 (FFC-DECOMP s206-stage0v2, item 10) sends attr1 = "k<KB>" (1..16) = the part's chunk size;
// v1 sent the part index (digits) and always used 16 KB chunks.
func bootChunkSize(attr1 []byte) (int, bool) {
	s := string(attr1)
	if len(s) < 2 || s[0] != 'k' {
		return bootChunk, true
	}
	kb, err := strconv.Atoi(s[1:])
	if err != nil || kb < 1 || kb > 16 || strconv.Itoa(kb) != s[1:] {
		return 0, false
	}
	return kb * 1024, true
}

var bootPartName = regexp.MustCompile(`^[0-9a-f]{16}$`)

// dlsBoot: manifest for the request's mode (attr1, modes.tsv) / dated event / base file, else "NONE" (= the console
// stays stock).
func dlsBoot(moduleName string, fields map[string][]byte) []byte {
	path := modeFile(bootDir, string(fields["rhgamecd"]), fields, time.Now())
	data, err := os.ReadFile(path)
	if err != nil || len(data) > bootManifestMax || len(data) < 4 || string(data[:4]) != "FFCM" {
		if err == nil {
			logging.Error(moduleName, "boot manifest invalid:", aurora.Cyan(path))
		}
		logging.Info(moduleName, "Boot: no package for mode", aurora.Cyan(bootModeName(fields)), "player", aurora.Cyan(bootPlayerTag(fields)))
		return []byte("NONE")
	}
	if m, err := ffcboot.Parse(data); err == nil {
		logging.Info(moduleName, "Boot: served", aurora.Cyan(filepath.Base(path)), "mode", aurora.Cyan(bootModeName(fields)),
			"counter", aurora.Cyan(m.Counter), "parts", aurora.Cyan(len(m.Parts)), "player", aurora.Cyan(bootPlayerTag(fields)))
	} else {
		logging.Info(moduleName, "Boot: served", aurora.Cyan(filepath.Base(path)), "mode", aurora.Cyan(bootModeName(fields)),
			"(unparsed:", err.Error()+")", "player", aurora.Cyan(bootPlayerTag(fields)))
	}
	return data
}

// Log helpers (rollout 2026-11-30): one Info line per manifest request and per part (first chunk only). The player tag
// is the first 8 hex of HMAC-SHA256(key, DWC userid): the same player gets the same tag across lines (and across
// restarts when config.xml has an apiSecret, which is the key), but the userid can't be read back from it.
var (
	bootTagOnce   sync.Once
	bootTagKey    []byte
	bootTagSecret string // config apiSecret, set by StartServer
)

func bootPlayerTag(fields map[string][]byte) string {
	uid := fields["userid"]
	if len(uid) == 0 {
		return "-"
	}
	bootTagOnce.Do(func() {
		if bootTagSecret != "" {
			bootTagKey = []byte("ffc-boot-tag|" + bootTagSecret)
			return
		}
		bootTagKey = make([]byte, 32)
		_, _ = rand.Read(bootTagKey)
	})
	mac := hmac.New(sha256.New, bootTagKey)
	mac.Write(uid)
	return hex.EncodeToString(mac.Sum(nil)[:4])
}

func bootModeName(fields map[string][]byte) string {
	if m := string(fields["attr1"]); m != "" && validEventName(m) {
		return m
	} else if m != "" {
		return "(invalid)"
	}
	return "default"
}

// dlsBootPart: chunk attr2 of part attr3 (hex16). Anything else -> "NONE" (wrong length = the console refuses it).
func dlsBootPart(moduleName string, fields map[string][]byte) []byte {
	name := string(fields["attr3"])
	chunk, err := strconv.Atoi(string(fields["attr2"]))
	size, okSize := bootChunkSize(fields["attr1"])
	if !bootPartName.MatchString(name) || err != nil || !okSize || chunk < 0 || chunk > 4096 {
		return []byte("NONE")
	}
	data, err := os.ReadFile(filepath.Join(bootDir, "parts", name+".bin"))
	if err != nil {
		logging.Error(moduleName, "boot part missing:", aurora.Cyan(name))
		return []byte("NONE")
	}
	lo := chunk * size
	if lo >= len(data) {
		return []byte("NONE")
	}
	if chunk == 0 {
		logging.Info(moduleName, "Boot: part", aurora.Cyan(name), aurora.Cyan(len(data)), "bytes, player", aurora.Cyan(bootPlayerTag(fields)))
	}
	hi := min(lo+size, len(data))
	return data[lo:hi]
}
