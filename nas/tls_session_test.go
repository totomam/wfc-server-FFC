package nas

import (
	"bytes"
	"crypto/rand"
	"crypto/rc4"
	"crypto/rsa"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"wwfc/ffclimit"
)

// dsTestClient follows the DS SSL client (FFC-DECOMP src/ov000: send_client_hello, rcv_server_hello,
// ssl_connect_try, create_key_block, send_change_cipher_spec_and_finished, rcv_finished, cache_session):
// SSLv3, ciphers {RC4-MD5, RC4-SHA}, one cached session (ID + master secret) offered in the next ClientHello.
type dsTestClient struct {
	pub     *rsa.PublicKey
	ciphers []uint16
	// cached session
	sid    []byte
	master []byte
	// test only: answer a server Finished that does not verify with our own Finished anyway
	finishAnyway bool
	// test only: write the full-handshake ClientKeyExchange+CCS+Finished in pieces, split at these offsets
	splits []int
	// test only: flip one byte of that write at this offset (0 = off)
	corruptAt int
	// test only: stop after the server's hello done, before sending a key exchange (the stock Team Plaza client)
	quitBeforeKeyExchange bool
}

type dsTestResult struct {
	resumed bool
	sid     []byte
	cw, cr  *rc4.Cipher
	cmac    macFunction
	smac    macFunction
	conn    net.Conn
}

func readRecord(r io.Reader) ([]byte, error) {
	h := make([]byte, 5)
	if _, err := io.ReadFull(r, h); err != nil {
		return nil, err
	}
	b := make([]byte, int(binary.BigEndian.Uint16(h[3:])))
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return append(h, b...), nil
}

func (c *dsTestClient) handshake(conn net.Conn) (*dsTestResult, error) {
	fh := newFinishedHash(VersionSSL30)
	clientRandom := make([]byte, 32)
	rand.Read(clientRandom)

	body := []byte{0x03, 0x00}
	body = append(body, clientRandom...)
	offer := c.sid != nil
	if offer {
		body = append(body, 0x20)
		body = append(body, c.sid...)
	} else {
		body = append(body, 0)
	}
	body = append(body, 0, byte(2*len(c.ciphers)))
	for _, cs := range c.ciphers {
		body = append(body, byte(cs>>8), byte(cs))
	}
	body = append(body, 1, 0)
	hs := append([]byte{0x01, 0, byte(len(body) >> 8), byte(len(body))}, body...)
	rec := append([]byte{0x16, 0x03, 0x00, byte(len(hs) >> 8), byte(len(hs))}, hs...)
	fh.Write(hs)
	if _, err := conn.Write(rec); err != nil {
		return nil, err
	}

	sh, err := readRecord(conn)
	if err != nil {
		return nil, err
	}
	if sh[0] != 0x16 || sh[5] != 0x02 {
		return nil, errors.New("no server hello")
	}
	fh.Write(sh[5:])
	m := sh[9:]
	serverRandom := m[2:34]
	sidLen := int(m[34])
	sid := bytes.Clone(m[35 : 35+sidLen])
	cs := binary.BigEndian.Uint16(m[35+sidLen:])
	if cs != dsCipherRC4MD5 {
		return nil, errors.New("unexpected cipher")
	}
	res := &dsTestResult{sid: sid, conn: conn}

	keys := func(master []byte) {
		cmacK, smacK, ck, sk, _, _ := keysFromMasterSecret(VersionSSL30, master, clientRandom, serverRandom, 16, 16, 0)
		res.cw, _ = rc4.NewCipher(ck)
		res.cr, _ = rc4.NewCipher(sk)
		res.cmac = macMD5(VersionSSL30, cmacK)
		res.smac = macMD5(VersionSSL30, smacK)
	}
	clientFinished := func(master []byte) []byte {
		msg := append([]byte{0x14, 0, 0, 0x24}, fh.clientSum(master)[:36]...)
		r, _ := encryptTLS(res.cmac, res.cw, msg, 0, []byte{0x16, 0x03, 0x00, 0x00, 0x28})
		fh.Write(msg)
		return append([]byte{0x14, 0x03, 0x00, 0x00, 0x01, 0x01}, r...)
	}
	readServerFinished := func(master []byte) error {
		ccs, err := readRecord(conn)
		if err != nil {
			return err
		}
		if !bytes.Equal(ccs, []byte{0x14, 0x03, 0x00, 0x00, 0x01, 0x01}) {
			return errors.New("no change cipher spec")
		}
		fin, err := readRecord(conn)
		if err != nil {
			return err
		}
		p := fin[5:]
		res.cr.XORKeyStream(p, p)
		want := append([]byte{0x14, 0, 0, 0x24}, fh.serverSum(master)[:36]...)
		mac := res.smac.MAC(nil, make([]byte, 8), []byte{0x16, 0x03, 0x00, 0x00, 0x28}, p[:0x28], nil)
		if !bytes.Equal(p[:0x28], want) || !bytes.Equal(p[0x28:], mac) {
			return errors.New("server finished does not verify")
		}
		fh.Write(p[:0x28])
		return nil
	}

	if offer && sidLen == 32 && bytes.Equal(sid, c.sid) {
		// abbreviated: server CCS + Finished first, then ours
		res.resumed = true
		keys(c.master)
		if err := readServerFinished(c.master); err != nil {
			if c.finishAnyway {
				conn.Write(clientFinished(c.master))
			}
			return nil, err
		}
		if _, err := conn.Write(clientFinished(c.master)); err != nil {
			return nil, err
		}
		return res, nil
	}

	// full handshake: certificate + hello done
	for _, want := range []byte{0x0B, 0x0E} {
		r, err := readRecord(conn)
		if err != nil {
			return nil, err
		}
		if r[5] != want {
			return nil, errors.New("unexpected handshake message")
		}
		fh.Write(r[5:])
	}
	if c.quitBeforeKeyExchange {
		return nil, errDSTestQuit
	}
	pms := make([]byte, 48)
	rand.Read(pms)
	pms[0], pms[1] = 3, 0
	enc, err := rsa.EncryptPKCS1v15(rand.Reader, c.pub, pms) //nolint:staticcheck // the consoles' TLS has nothing newer
	if err != nil {
		return nil, err
	}
	cke := append([]byte{0x10, 0, 0, 0x80}, enc...)
	fh.Write(cke)
	master := make([]byte, 48)
	prf30(master, pms, []byte("master secret"), append(bytes.Clone(clientRandom), serverRandom...))
	keys(master)
	out := append([]byte{0x16, 0x03, 0x00, 0x00, 0x84}, cke...)
	out = append(out, clientFinished(master)...)
	if c.corruptAt > 0 {
		out[c.corruptAt] ^= 0xFF
	}
	prev := 0
	for _, at := range append(append([]int{}, c.splits...), len(out)) {
		if _, err := conn.Write(out[prev:at]); err != nil {
			return nil, err
		}
		prev = at
	}
	if err := readServerFinished(master); err != nil {
		return nil, err
	}
	if sidLen == 32 { // cache_session
		c.sid, c.master = sid, master
	} else {
		c.sid, c.master = nil, nil
	}
	return res, nil
}

// echo checks application data both ways (client seq 1, server seq 1).
func (r *dsTestResult) echo(t *testing.T, msg string) {
	t.Helper()
	p := []byte(msg)
	rec, _ := encryptTLS(r.cmac, r.cw, p, 1, []byte{0x17, 0x03, 0x00, byte(len(p) >> 8), byte(len(p))})
	if _, err := r.conn.Write(rec); err != nil {
		t.Fatal(err)
	}
	back, err := readRecord(r.conn)
	if err != nil {
		t.Fatal(err)
	}
	b := back[5:]
	r.cr.XORKeyStream(b, b)
	if string(b[:len(b)-16]) != msg {
		t.Fatalf("echo %q, got %q", msg, b[:len(b)-16])
	}
}

var dsTestKeyOnce sync.Once
var dsTestKey *rsa.PrivateKey

func setupDSTest(t *testing.T) *dsTestClient {
	t.Helper()
	ffclimit.Disabled.Store(true) // many connections from one address
	t.Cleanup(func() { ffclimit.Disabled.Store(false) })
	dsTestKeyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 1024)
		if err != nil {
			panic(err)
		}
		dsTestKey = k
	})
	oldKey, oldRec, oldCache, oldWii := rsaKeyDS, serverCertsRecordDS, dsSessions, rsaKeyWii
	rsaKeyDS, rsaKeyWii = dsTestKey, nil
	serverCertsRecordDS = dsCertsRecord(bytes.Repeat([]byte{0xAA}, 300), bytes.Repeat([]byte{0xBB}, 200))
	dsSessions = newDSSessionCache(dsSessionMax, dsSessionTTL)
	t.Cleanup(func() { rsaKeyDS, serverCertsRecordDS, dsSessions, rsaKeyWii = oldKey, oldRec, oldCache, oldWii })
	return &dsTestClient{pub: &dsTestKey.PublicKey, ciphers: []uint16{0x0004, 0x0005}}
}

var errDSTestQuit = errors.New("test client quit before its key exchange")

// dsTestWrap, when set, wraps the server side of dsConnect's pipe.
var dsTestWrap func(net.Conn) net.Conn

type writeLog struct {
	net.Conn
	mu     sync.Mutex
	writes [][]byte
}

func (w *writeLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writes = append(w.writes, append([]byte{}, p...))
	w.mu.Unlock()
	return w.Conn.Write(p)
}

// dsConnect runs one connection: the server side is a tlsConnection that echoes one read.
func dsConnect(t *testing.T, c *dsTestClient) (*dsTestResult, error) {
	t.Helper()
	cli, srv := net.Pipe()
	srvErr := make(chan error, 1)
	srv.SetDeadline(time.Now().Add(20 * time.Second))
	go func() {
		var conn net.Conn = srv
		if dsTestWrap != nil {
			conn = dsTestWrap(srv)
		}
		sc := &tlsConnection{Conn: conn}
		buf := make([]byte, 256)
		n, err := sc.Read(buf)
		if err == nil {
			_, err = sc.Write(buf[:n])
		}
		srvErr <- err
		srv.Close()
	}()
	cli.SetDeadline(time.Now().Add(20 * time.Second))
	res, err := c.handshake(cli)
	if err != nil {
		cli.Close()
		<-srvErr
		return nil, err
	}
	res.echo(t, "POST /ac HTTP/1.1")
	if err := <-srvErr; err != nil {
		return nil, err
	}
	cli.Close()
	return res, nil
}

func TestDSSessionFullThenResume(t *testing.T) {
	c := setupDSTest(t)
	r1, err := dsConnect(t, c)
	if err != nil {
		t.Fatal(err)
	}
	if r1.resumed || len(r1.sid) != 32 || dsSessions.len() != 1 {
		t.Fatalf("full: resumed %v sid %d cached %d", r1.resumed, len(r1.sid), dsSessions.len())
	}
	// the DS reuses one session for several connections (NAS login + word filter)
	for i := 0; i < 3; i++ {
		r, err := dsConnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		if !r.resumed || !bytes.Equal(r.sid, r1.sid) {
			t.Fatalf("connection %d not resumed", i+2)
		}
	}
	if dsSessions.len() != 1 {
		t.Fatalf("cached %d", dsSessions.len())
	}
}

func TestDSSessionIDsRandom(t *testing.T) {
	c := setupDSTest(t)
	seen := map[string]bool{}
	for i := 0; i < 4; i++ {
		c.sid, c.master = nil, nil
		r, err := dsConnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		if seen[string(r.sid)] || bytes.Equal(r.sid, make([]byte, 32)) {
			t.Fatal("repeated or zero session ID")
		}
		seen[string(r.sid)] = true
	}
}

func TestDSSessionMiss(t *testing.T) {
	c := setupDSTest(t)
	c.sid = make([]byte, 32) // unknown ID (e.g. from before a server restart)
	rand.Read(c.sid)
	c.master = make([]byte, 48)
	old := c.sid
	r, err := dsConnect(t, c)
	if err != nil {
		t.Fatal(err)
	}
	if r.resumed || bytes.Equal(r.sid, old) {
		t.Fatal("unknown session resumed")
	}
	if r2, err := dsConnect(t, c); err != nil || !r2.resumed {
		t.Fatalf("new session not resumable: %v", err)
	}
}

func TestDSSessionRestart(t *testing.T) {
	c := setupDSTest(t)
	if _, err := dsConnect(t, c); err != nil {
		t.Fatal(err)
	}
	dsSessions = newDSSessionCache(dsSessionMax, dsSessionTTL) // restart = empty cache
	r, err := dsConnect(t, c)
	if err != nil || r.resumed {
		t.Fatalf("resumed after restart (err %v)", err)
	}
}

func TestDSSessionExpired(t *testing.T) {
	c := setupDSTest(t)
	now := time.Now()
	dsSessions.now = func() time.Time { return now }
	if _, err := dsConnect(t, c); err != nil {
		t.Fatal(err)
	}
	now = now.Add(dsSessionTTL - time.Second)
	if r, err := dsConnect(t, c); err != nil || !r.resumed {
		t.Fatalf("not resumed before TTL: %v", err)
	}
	now = now.Add(2 * time.Second)
	old := c.sid
	r, err := dsConnect(t, c)
	if err != nil {
		t.Fatal(err)
	}
	if r.resumed || bytes.Equal(r.sid, old) {
		t.Fatal("expired session resumed")
	}
}

func TestDSSessionWrongCipher(t *testing.T) {
	c := setupDSTest(t)
	if _, err := dsConnect(t, c); err != nil {
		t.Fatal(err)
	}
	// same ID, but the cached suite (RC4-MD5) is not offered: full handshake, new ID (the server still answers
	// RC4-MD5 there, as before this change)
	c.ciphers = []uint16{0x0005, 0x000A}
	old := c.sid
	r, err := dsConnect(t, c)
	if err != nil {
		t.Fatal(err)
	}
	if r.resumed || bytes.Equal(r.sid, old) {
		t.Fatal("resumed without the cached cipher suite")
	}
}

func TestDSSessionVersionMismatch(t *testing.T) {
	setupDSTest(t)
	id, _ := newDSSessionID()
	dsSessions.put("", id, make([]byte, 48), VersionTLS10, dsCipherRC4MD5)
	if _, _, ok := dsSessions.get(id[:], VersionSSL30, []uint16{dsCipherRC4MD5}); ok {
		t.Fatal("version mismatch resumed")
	}
	if _, _, ok := dsSessions.get(id[:], VersionTLS10, []uint16{dsCipherRC4MD5}); !ok {
		t.Fatal("matching version missed")
	}
}

func TestDSSessionBadFinishedDrops(t *testing.T) {
	c := setupDSTest(t)
	if _, err := dsConnect(t, c); err != nil {
		t.Fatal(err)
	}
	good := c.master
	c.finishAnyway = true
	c.master = make([]byte, 48) // right ID, wrong secret: server Finished fails on the client, the connection ends
	if _, err := dsConnect(t, c); err == nil {
		t.Fatal("wrong master secret accepted")
	}
	// the server never got a valid client Finished for that ID: it must have dropped it
	if dsSessions.len() != 0 {
		t.Fatalf("session kept after a failed resume (%d)", dsSessions.len())
	}
	c.master, c.finishAnyway = good, false
	if r, err := dsConnect(t, c); err != nil || r.resumed {
		t.Fatalf("dropped session resumed (err %v)", err)
	}
}

func TestDSSessionConcurrent(t *testing.T) {
	setupDSTest(t)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := &dsTestClient{pub: &dsTestKey.PublicKey, ciphers: []uint16{0x0004, 0x0005}}
			for j := 0; j < 4; j++ {
				r, err := dsConnect(t, c)
				if err != nil {
					errs <- err
					return
				}
				if (j > 0) != r.resumed {
					errs <- errors.New("unexpected resume state")
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if dsSessions.len() != 16 {
		t.Fatalf("cached %d, want 16", dsSessions.len())
	}
}

func TestDSSessionCacheBound(t *testing.T) {
	c := newDSSessionCache(4, time.Minute)
	now := time.Now()
	c.now = func() time.Time { return now }
	var ids [][32]byte
	for i := 0; i < 6; i++ {
		id, _ := newDSSessionID()
		ids = append(ids, id)
		c.put("", id, bytes.Repeat([]byte{byte(i)}, 48), VersionSSL30, dsCipherRC4MD5)
		now = now.Add(time.Second)
	}
	if c.len() != 4 {
		t.Fatalf("len %d", c.len())
	}
	for i, id := range ids {
		_, _, ok := c.get(id[:], VersionSSL30, []uint16{dsCipherRC4MD5})
		if ok != (i >= 2) {
			t.Fatalf("entry %d present %v", i, ok)
		}
	}
	if _, _, ok := c.get([]byte{1, 2, 3}, VersionSSL30, []uint16{dsCipherRC4MD5}); ok {
		t.Fatal("short ID")
	}
}

func TestDSHelloPrefixFallback(t *testing.T) {
	// a modern TLS ClientHello does not match the DS prefixes; the consumed bytes are returned for the next parser
	in := []byte{0x16, 0x03, 0x01, 0x02, 0x00, 0x01}
	got, which, err := readBytesAny(bytes.NewReader(in), dsClientHelloPrefixes, nil)
	if err != errUnexpectedBytes || which != -1 || !bytes.Equal(got, in[:len(got)]) || len(got) == 0 {
		t.Fatalf("got % x %d %v", got, which, err)
	}
	for i, p := range dsClientHelloPrefixes {
		_, which, err := readBytesAny(bytes.NewReader(p), dsClientHelloPrefixes, nil)
		if err != nil || which != i {
			t.Fatalf("prefix %d: %d %v", i, which, err)
		}
	}
}

// dsRecordSession runs one connection and sends the given application records (client sequence from 1); the
// server echoes every record it accepts. tamper(i, record) may change record i after encryption. It returns the
// number of echoes received and the server's first Read error.
func dsRecordSession(t *testing.T, c *dsTestClient, msgs []string, tamper func(int, []byte) []byte) (*dsTestResult, int, error) {
	t.Helper()
	cli, srv := net.Pipe()
	srvErr := make(chan error, 1)
	srv.SetDeadline(time.Now().Add(20 * time.Second))
	go func() {
		sc := &tlsConnection{Conn: srv}
		buf := make([]byte, 256)
		for {
			n, err := sc.Read(buf)
			if err != nil {
				srvErr <- err
				srv.Close()
				return
			}
			if _, err = sc.Write(buf[:n]); err != nil {
				srvErr <- err
				srv.Close()
				return
			}
		}
	}()
	cli.SetDeadline(time.Now().Add(20 * time.Second))
	res, err := c.handshake(cli)
	if err != nil {
		t.Fatal(err)
	}
	echoes := 0
	for i, m := range msgs {
		p := []byte(m)
		rec, _ := encryptTLS(res.cmac, res.cw, p, uint64(i+1), []byte{0x17, 0x03, 0x00, byte(len(p) >> 8), byte(len(p))})
		if tamper != nil {
			rec = tamper(i, rec)
		}
		if _, err := cli.Write(rec); err != nil {
			break
		}
		back, err := readRecord(cli)
		if err != nil {
			break
		}
		b := back[5:]
		res.cr.XORKeyStream(b, b)
		if string(b[:len(b)-16]) != m {
			t.Fatalf("echo %d: %q", i, b[:len(b)-16])
		}
		echoes++
	}
	cli.Close()
	return res, echoes, <-srvErr
}

var recMsgs = []string{"POST /ac HTTP/1.1", "Host: nas.nintendowifi.net", "action=login"}

func TestDSRecordMACFullAndResumed(t *testing.T) {
	c := setupDSTest(t)
	r, n, err := dsRecordSession(t, c, recMsgs, nil)
	if r.resumed || n != len(recMsgs) || err != io.EOF && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("full: resumed %v echoes %d err %v", r.resumed, n, err)
	}
	r, n, err = dsRecordSession(t, c, recMsgs, nil)
	if !r.resumed || n != len(recMsgs) || err != io.EOF && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("resumed: resumed %v echoes %d err %v", r.resumed, n, err)
	}
}

func TestDSRecordMACTampered(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		c := setupDSTest(t)
		if resumed {
			if _, err := dsConnect(t, c); err != nil {
				t.Fatal(err)
			}
		}
		// flip one ciphertext bit of the 2nd record's payload: RC4 decrypts it to a flipped plaintext bit
		_, n, err := dsRecordSession(t, c, recMsgs, func(i int, r []byte) []byte {
			if i == 1 {
				r[6] ^= 0x01
			}
			return r
		})
		if n != 1 || err == nil || err.Error() != "bad record MAC" {
			t.Fatalf("resumed %v: echoes %d err %v", resumed, n, err)
		}
		// a bit flip in the MAC itself
		_, n, err = dsRecordSession(t, c, recMsgs[:1], func(i int, r []byte) []byte { r[len(r)-1] ^= 0x80; return r })
		if n != 0 || err == nil || err.Error() != "bad record MAC" {
			t.Fatalf("resumed %v (mac): echoes %d err %v", resumed, n, err)
		}
	}
}

func TestDSRecordMACSequence(t *testing.T) {
	c := setupDSTest(t)
	// the client reuses sequence 1 for the 2nd record (a replayed or reordered record)
	_, n, err := dsRecordSession(t, c, recMsgs[:2], func(i int, r []byte) []byte { return r })
	if n != 2 || err == nil || err.Error() == "bad record MAC" {
		t.Fatalf("in order: echoes %d err %v", n, err)
	}
	cli, srv := net.Pipe()
	srvErr := make(chan error, 1)
	srv.SetDeadline(time.Now().Add(20 * time.Second))
	go func() {
		sc := &tlsConnection{Conn: srv}
		buf := make([]byte, 256)
		var err error
		for err == nil {
			var k int
			if k, err = sc.Read(buf); err == nil {
				_, err = sc.Write(buf[:k])
			}
		}
		srvErr <- err
		srv.Close()
	}()
	cli.SetDeadline(time.Now().Add(20 * time.Second))
	res, err := c.handshake(cli)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		p := []byte(recMsgs[i])
		rec, _ := encryptTLS(res.cmac, res.cw, p, 1, []byte{0x17, 0x03, 0x00, byte(len(p) >> 8), byte(len(p))})
		if _, err := cli.Write(rec); err != nil {
			break
		}
		if i == 0 {
			if _, err := readRecord(cli); err != nil {
				t.Fatal(err)
			}
		}
	}
	cli.Close()
	if err := <-srvErr; err == nil || err.Error() != "bad record MAC" {
		t.Fatalf("sequence reuse accepted: %v", err)
	}
}

func TestDSRecordMACAlert(t *testing.T) {
	c := setupDSTest(t)
	// one data record (seq 1), then a close_notify alert (seq 2, record type 0x15 in the MAC): a clean EOF
	cli, srv := net.Pipe()
	srv.SetDeadline(time.Now().Add(20 * time.Second))
	srvErr := make(chan error, 1)
	go func() {
		sc := &tlsConnection{Conn: srv}
		buf := make([]byte, 256)
		var err error
		for err == nil {
			var k int
			if k, err = sc.Read(buf); err == nil {
				_, err = sc.Write(buf[:k])
			}
		}
		srvErr <- err
		srv.Close()
	}()
	cli.SetDeadline(time.Now().Add(20 * time.Second))
	res, err := c.handshake(cli)
	if err != nil {
		t.Fatal(err)
	}
	p := []byte(recMsgs[0])
	rec, _ := encryptTLS(res.cmac, res.cw, p, 1, []byte{0x17, 0x03, 0x00, byte(len(p) >> 8), byte(len(p))})
	cli.Write(rec)
	if _, err := readRecord(cli); err != nil {
		t.Fatal(err)
	}
	alert := []byte{0x01, 0x00} // warning, close_notify
	rec, _ = encryptTLS(res.cmac, res.cw, alert, 2, []byte{0x15, 0x03, 0x00, 0x00, 0x02})
	cli.Write(rec)
	if err := <-srvErr; err != io.EOF {
		t.Fatalf("close_notify: %v", err)
	}
	cli.Close()
}

// TestDSKeyExchangeSplit: the DS may send ClientKeyExchange + CCS + Finished (0xCC bytes) in several TCP
// segments. A full handshake must work for a split at every offset, including inside the CCS + Finished
// header (0x89..0x93).
func TestDSKeyExchangeSplit(t *testing.T) {
	c := setupDSTest(t)
	for at := 1; at < 0xCC; at++ {
		c.sid, c.master = nil, nil
		c.splits = []int{at}
		res, err := dsConnect(t, c)
		if err != nil {
			t.Fatalf("split at %#x: %v", at, err)
		}
		if res.resumed {
			t.Fatalf("split at %#x: resumed", at)
		}
	}
	// two splits inside the header
	c.sid, c.master = nil, nil
	c.splits = []int{0x8C, 0x90}
	if _, err := dsConnect(t, c); err != nil {
		t.Fatalf("splits 0x8C+0x90: %v", err)
	}
}

// TestDSKeyExchangeSplitBadHeader: a wrong byte in the CCS + Finished header is still refused when it
// arrives in a short segment.
func TestDSKeyExchangeSplitBadHeader(t *testing.T) {
	c := setupDSTest(t)
	c.splits = []int{0x8C}
	c.corruptAt = 0x8B // CCS length byte
	if _, err := dsConnect(t, c); err == nil {
		t.Fatal("bad CCS header accepted")
	}
}

// TestDSCCSFinishedOneWrite: the server sends ChangeCipherSpec and its Finished in one write (6 + 5 + 0x38
// bytes), on a full handshake and on a resume.
func TestDSCCSFinishedOneWrite(t *testing.T) {
	c := setupDSTest(t)
	var w *writeLog
	dsTestWrap = func(n net.Conn) net.Conn { w = &writeLog{Conn: n}; return w }
	defer func() { dsTestWrap = nil }()
	for _, resume := range []bool{false, true} {
		res, err := dsConnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		if res.resumed != resume {
			t.Fatalf("resumed = %v", res.resumed)
		}
		w.mu.Lock()
		var ccs []byte
		for _, b := range w.writes {
			if i := bytes.Index(b, []byte{0x14, 0x03, 0x00, 0x00, 0x01, 0x01}); i >= 0 {
				ccs = b[i:]
			}
		}
		w.mu.Unlock()
		if len(ccs) != 6+5+0x38 || ccs[6] != 0x16 {
			t.Fatalf("resume=%v: %d bytes from the CCS to the end of its write, want CCS + Finished (%d)", resume, len(ccs), 6+5+0x38)
		}
	}
}

// Batch 146: a session outlives a long evening, and the log line tells the cases apart without the ID.
func TestDSSessionOfferState(t *testing.T) {
	if dsSessionTTL < 6*time.Hour {
		t.Fatalf("sessions are kept only %v", dsSessionTTL)
	}
	now := time.Now()
	c := newDSSessionCache(4, time.Hour)
	c.now = func() time.Time { return now }
	id, _ := newDSSessionID()
	check := func(id []byte, want string) {
		t.Helper()
		if got := c.offerState(id); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check(nil, "no earlier session offered")
	check(id[:], "offered a session the server does not have")
	c.put("", id, make([]byte, 48), VersionSSL30, dsCipherRC4MD5)
	now = now.Add(34 * time.Second)
	check(id[:], "offered a known session, age 34s")
	now = now.Add(time.Hour)
	check(id[:], "offered an expired session, age 1h0m34s")
}
