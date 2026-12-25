package nas

import (
	"io"
	"net"
	"net/http/httptest"
	"testing"

	"wwfc/ffclimit"
)

// A save code is letters and digits.
func TestSaveCodeCharacters(t *testing.T) {
	saved := allowedGameCodes
	defer func() { allowedGameCodes = saved }()
	allowedGameCodes = []string{"VDE"}
	for save, want := range map[string]string{"VDEEabcdefg": "001", "VDEJ0123456": "001", "VDEE\\id\\5": "103", "VDEE abc": "103", "VDEEabc\n": "103", "VDEE\xe3\x82\xab": "103"} {
		f := lockdownLoginFields("1234567890123")
		f["gamecd"], f["gsbrcd"], f["unitcd"], f["cfc"] = []byte("VDEE"), []byte(save), []byte("0"), []byte("1234567890123456")
		if save[:4] == "VDEJ" {
			f["gamecd"] = []byte("VDEJ")
		}
		if got := login("NAS", f)["returncd"]; got != want {
			t.Errorf("%q: %s, want %s", save, got, want)
		}
	}
}

// The bare address of the server leads a browser to the player pages; the consoles' host names and other paths don't change.
func TestStartPage(t *testing.T) {
	for _, c := range []struct {
		method, host, path string
		start              bool
	}{
		{"GET", "192.0.2.1", "/", true}, {"GET", "192.0.2.1:80", "/ffc", true}, {"HEAD", "192.0.2.1", "/ffc/", true}, {"GET", "[2001:db8::1]:80", "/", true},
		{"POST", "192.0.2.1", "/", false}, {"GET", "192.0.2.1", "/x", false}, {"GET", "", "/", false},
		{"GET", "nas.nintendowifi.net", "/", false}, {"GET", "conntest.nintendowifi.net", "/", false},
	} {
		r := httptest.NewRequest(c.method, "http://192.0.2.1"+c.path, nil)
		r.Host = c.host
		w := httptest.NewRecorder()
		handleUnknown(w, r)
		if got := w.Code == 302 && w.Header().Get("Location") == "/ffc/crossplay"; got != c.start || (!c.start && w.Code != 404) {
			t.Errorf("%s %s%s: %d %q", c.method, c.host, c.path, w.Code, w.Header().Get("Location"))
		}
	}
}

// More encrypted connections than any console makes are closed before the handshake; another address still gets in.
func TestEncryptedConnectionLimit(t *testing.T) {
	ffclimit.Reset()
	defer ffclimit.Reset()
	setupDSTest(t)
	ffclimit.Disabled.Store(false)
	try := func(addr string) error {
		c := &tlsConnection{Conn: addrConn{rtPipeConn{r: eof{}}, addr}}
		_, err := c.Read(make([]byte, 1))
		return err
	}
	for i := 0; i < int(ffclimit.TLSHandshake.Burst); i++ {
		if err := try("192.0.2.45:1"); err == errTLSLimit {
			t.Fatal("refused after", i)
		}
	}
	if err := try("192.0.2.45:2"); err != errTLSLimit {
		t.Errorf("over the limit: %v", err)
	}
	if err := try("192.0.2.46:1"); err == errTLSLimit {
		t.Error("another address was refused too")
	}
}

type eof struct{}

func (eof) Read([]byte) (int, error) { return 0, io.EOF }

type addrConn struct {
	rtPipeConn
	addr string
}

func (c addrConn) RemoteAddr() net.Addr {
	a, _ := net.ResolveTCPAddr("tcp", c.addr)
	return a
}
