package nas

import (
	"crypto/rand"
	"crypto/rsa"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Every block that is not a valid pre master secret gives 48 random bytes; a valid one gives the secret.
func TestB162PreMasterSecret(t *testing.T) {
	c := setupDSTest(t)
	enc := func(p []byte) []byte {
		b, err := rsa.EncryptPKCS1v15(rand.Reader, c.pub, p) //nolint:staticcheck // the consoles' TLS has nothing newer
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	pms := make([]byte, 48)
	pms[0], pms[47] = 3, 9
	if got, err := dsPreMasterSecret(enc(pms)); err != nil || string(got) != string(pms) {
		t.Fatalf("valid: %x %v", got, err)
	}
	version := append([]byte{3, 1}, pms[2:]...)
	junk := make([]byte, 128)
	junk[127] = 5
	for name, b := range map[string][]byte{"version": enc(version), "short": enc(pms[:47]), "long": enc(append(pms, 1)), "junk": junk} {
		one, err := dsPreMasterSecret(b)
		two, err2 := dsPreMasterSecret(b)
		if err != nil || err2 != nil || len(one) != 48 || string(one) == string(two) || string(one) == string(pms) || string(one[2:]) == string(version[2:]) {
			t.Errorf("%s: %x %x %v %v", name, one, two, err, err2)
		}
	}
}

// A damaged key block and a damaged Finished look the same to the client: an answer that does not verify.
func TestB162SameAnswerForDamagedHandshakes(t *testing.T) {
	var errs []string
	for _, at := range []int{0x20, 0x95} { // in the key block, in the Finished
		c := setupDSTest(t)
		c.corruptAt = at
		_, err := dsConnect(t, c)
		if err == nil {
			t.Fatalf("damaged at %#x, but it connected", at)
		}
		errs = append(errs, err.Error())
		if c.sid != nil {
			t.Fatal("session kept")
		}
	}
	if errs[0] != errs[1] {
		t.Fatalf("%q and %q", errs[0], errs[1])
	}
}

// An older list put back counts at once.
func TestB162OlderNameListIsRead(t *testing.T) {
	savedPath, savedTime, savedSize, savedWords := profanityFilePath, lastModTime, lastSize, profanityWords.Load()
	defer func() {
		profanityFilePath, lastModTime, lastSize = savedPath, savedTime, savedSize
		profanityWords.Store(savedWords)
	}()
	profanityFilePath = filepath.Join(t.TempDir(), "list.txt")
	write := func(s string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(profanityFilePath, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(profanityFilePath, at, at); err != nil {
			t.Fatal(err)
		}
		if isProfanityFileCached() {
			t.Fatal("not seen as another file")
		}
		if err := CacheProfanityFile(); err != nil {
			t.Fatal(err)
		}
		if !isProfanityFileCached() {
			t.Fatal("read, but not seen as current")
		}
	}
	has := func(w string) bool { _, ok := (*profanityWords.Load())[w]; return ok }
	now := time.Now().Truncate(time.Second)
	write("madeupone\nmadeuptwo\n", now)
	write("madeupone\n", now.Add(-time.Hour))
	if has("madeuptwo") || !has("madeupone") {
		t.Fatal("the older list is not in use")
	}
	write("madeupthree\n", now.Add(-time.Hour)) // the same time, another size
	if !has("madeupthree") {
		t.Fatal("the changed list is not in use")
	}
}
