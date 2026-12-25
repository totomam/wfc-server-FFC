package relay

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand"
	"net"
	"testing"
	"time"

	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

// simConsole is a stand-in for a stock console acting as a GT2 connector toward the relay: it sends its
// own ClientChallenge, completes the handshake, then exchanges reliable app data. It uses the real
// relay/gt2 codec, so the test exercises the relay against a faithful peer (loopback, prefix mode 0).
type simConsole struct {
	t            *testing.T
	conn         *net.UDPConn
	rng          *rand.Rand
	pid          uint32
	sendSeq      uint16
	recvExpected uint16
	recvInit     bool
	seen         map[uint16]bool
	wait         time.Duration // read deadline per frame (0 = 2 s)
}

func dialConsole(t *testing.T, relayAddr net.Addr, pid uint32, seed int64) *simConsole {
	c, err := net.DialUDP("udp", nil, relayAddr.(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	// Batch 78: like the GameSpy SDK, both sides start at seq 0 and each expects the other's first message at 0.
	return &simConsole{t: t, conn: c, rng: rand.New(rand.NewSource(seed)), pid: pid, sendSeq: 0, recvInit: true, seen: map[uint16]bool{}}
}

func (c *simConsole) sendReliable(typ byte, payload []byte) {
	ack := uint16(0)
	if c.recvInit {
		ack = c.recvExpected // next seq expected (gt2Message.c)
	}
	_, _ = c.conn.Write(gt2.BuildReliable(0, typ, c.sendSeq, ack, payload))
	c.sendSeq++
}

func (c *simConsole) sendAck(seq uint16) {
	_, _ = c.conn.Write(gt2.BuildAck(0, seq))
}

// readFrame returns the next reliable control frame, acking and de-duplicating as it goes. Unreliable
// control (acks the relay sends us) is consumed and skipped.
func (c *simConsole) readFrame() (gt2.Frame, bool) {
	buf := make([]byte, 2048)
	wait := c.wait
	if wait == 0 {
		wait = 2 * time.Second
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(wait))
	for {
		n, err := c.conn.Read(buf)
		if err != nil {
			return gt2.Frame{}, false
		}
		f, ok := gt2.ParseControl(buf[:n], 0)
		if !ok || !f.Reliable {
			continue
		}
		// Batch 78: strict, like a real console: only the expected seq is delivered; anything else is re-acked
		// with the next seq expected and skipped (a future seq waits for the gap to be filled).
		if f.Seq != c.recvExpected {
			c.sendAck(c.recvExpected)
			continue
		}
		c.recvExpected++
		c.sendAck(c.recvExpected)
		return f, true
	}
}

func (c *simConsole) handshake() {
	cc := gt2.GenChallenge(c.rng)
	c.sendReliable(gt2.TypeClientChallenge, cc)

	for {
		f, ok := c.readFrame()
		if !ok {
			c.t.Fatalf("pid %d: timed out waiting for ServerChallenge", c.pid)
		}
		if f.Type != gt2.TypeServerChallenge {
			continue
		}
		if len(f.Payload) < 2*gt2.ChallengeLen {
			c.t.Fatalf("pid %d: short ServerChallenge", c.pid)
		}
		if !gt2.CheckResponse(cc, f.Payload[:gt2.ChallengeLen]) {
			c.t.Fatalf("pid %d: relay's response to our challenge did not verify", c.pid)
		}
		cs := f.Payload[gt2.ChallengeLen : 2*gt2.ChallengeLen]
		resp := gt2.GetResponse(cs, c.rng)
		connStr := append(resp, []byte(fmt.Sprintf("%d\x00", c.pid))...)
		c.sendReliable(gt2.TypeClientResponse, connStr)
		break
	}
	for {
		f, ok := c.readFrame()
		if !ok {
			c.t.Fatalf("pid %d: timed out waiting for Accept", c.pid)
		}
		if f.Type == gt2.TypeAccept {
			return
		}
	}
}

func (c *simConsole) sendApp(gameBuf []byte) { c.sendAppKind(1, gameBuf) }

// sendAppKind sends a buffer the DWC way: an 8-byte [total][kind]"DT" header, then the data in <=1465
// chunks, each its own GT2 reliable message.
func (c *simConsole) sendAppKind(kind uint16, buf []byte) {
	hdr := make([]byte, 8)
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(len(buf)))
	binary.LittleEndian.PutUint16(hdr[4:6], kind)
	hdr[6], hdr[7] = 'D', 'T'
	c.sendReliable(gt2.TypeAppReliable, hdr)
	for i := 0; i < len(buf); i += 1465 {
		end := i + 1465
		if end > len(buf) {
			end = len(buf)
		}
		c.sendReliable(gt2.TypeAppReliable, buf[i:end])
	}
}

// recvApp reassembles one DWC reliable message: the DT header then data chunks until the total is reached.
func (c *simConsole) recvApp() (uint16, []byte) {
	var total int
	var kind uint16
	var buf []byte
	gotHeader := false
	for {
		f, ok := c.readFrame()
		if !ok {
			c.t.Fatalf("pid %d: timed out waiting for app data", c.pid)
		}
		if f.Type != gt2.TypeAppReliable {
			continue
		}
		if !gotHeader {
			if len(f.Payload) < 8 || f.Payload[6] != 'D' || f.Payload[7] != 'T' {
				c.t.Fatalf("pid %d: expected a DT header, got %v", c.pid, f.Payload)
			}
			total = int(binary.LittleEndian.Uint32(f.Payload[0:4]))
			kind = binary.LittleEndian.Uint16(f.Payload[4:6])
			gotHeader = true
			if total == 0 {
				return kind, nil
			}
			continue
		}
		buf = append(buf, f.Payload...)
		if len(buf) >= total {
			return kind, buf
		}
	}
}

// frame wraps an app body in the app framing the relay parses: [u8 kind=1][u8 type][u16 len incl header].
func frame(typ byte, body []byte) []byte {
	out := []byte{frameKindApp, typ}
	out = binary.LittleEndian.AppendUint16(out, uint16(len(body)+4))
	return append(out, body...)
}

func usTeamPacket(idx uint32, w14 uint32) []byte {
	b := make([]byte, xplay.PacketSize(xplay.US))
	binary.LittleEndian.PutUint32(b[0:4], xplay.TeamPacketID)
	binary.LittleEndian.PutUint32(b[4:8], idx)
	binary.LittleEndian.PutUint32(b[8+0x14:], w14) // Data w14 (US) -> JP 0x0c
	return b
}

func TestRelayEndToEnd(t *testing.T) {
	valueRulesOff(t) // made-up message types: this is about the transport
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	const pidUS, pidJP = uint32(100), uint32(200)
	r.ExpectPair(pidUS, xplay.US, pidJP, xplay.JP)

	us := dialConsole(t, r.LocalAddr(), pidUS, 1)
	jp := dialConsole(t, r.LocalAddr(), pidJP, 2)
	defer us.conn.Close()
	defer jp.conn.Close()

	us.handshake()
	jp.handshake()

	// US console sends a team packet (to be transcoded to JP) and a non-team frame (to pass through).
	other := frame(0, []byte{0x00, 0x02, 0x00, 0x00, 0xde, 0xad}) // id 0x200, not a transcoded message
	payload := append(frame(0, usTeamPacket(1, 0xA1B2C3D4)), other...)
	us.sendApp(payload)

	_, got := jp.recvApp()

	// First frame: [kind][type][u16 len incl header], transcoded to JP layout.
	if got[0] != frameKindApp || got[1] != 0 {
		t.Fatalf("kind/type not preserved: %#x %#x", got[0], got[1])
	}
	flen := int(binary.LittleEndian.Uint16(got[2:]))
	if flen != xplay.PacketSize(xplay.JP)+4 {
		t.Fatalf("transcoded frame len %#x, want JP+4 %#x", flen, xplay.PacketSize(xplay.JP)+4)
	}
	body := got[4:flen]
	if binary.LittleEndian.Uint32(body[0:]) != xplay.TeamPacketID {
		t.Fatalf("not a team packet after transcode")
	}
	if binary.LittleEndian.Uint32(body[4:]) != 1 {
		t.Fatalf("idx not preserved: %d", binary.LittleEndian.Uint32(body[4:]))
	}
	if got := binary.LittleEndian.Uint32(body[8+0x0c:]); got != 0xA1B2C3D4 {
		t.Fatalf("w14 did not move to JP offset: %#x", got)
	}

	// Second frame: non-transcoded, byte-for-byte unchanged.
	rest := got[flen:]
	if !bytes.Equal(rest, other) {
		t.Fatalf("passthrough frame mangled: %v", rest)
	}
}

func TestRelayReverseDirectionTranscodes(t *testing.T) {
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	const pidUS, pidJP = uint32(11), uint32(22)
	r.ExpectPair(pidUS, xplay.US, pidJP, xplay.JP)

	us := dialConsole(t, r.LocalAddr(), pidUS, 3)
	jp := dialConsole(t, r.LocalAddr(), pidJP, 4)
	defer us.conn.Close()
	defer jp.conn.Close()
	us.handshake()
	jp.handshake()

	// JP sends a JP-layout team packet; US must receive a US-layout one.
	jpBody := make([]byte, xplay.PacketSize(xplay.JP))
	binary.LittleEndian.PutUint32(jpBody[0:4], xplay.TeamPacketID)
	binary.LittleEndian.PutUint32(jpBody[4:8], 1)
	binary.LittleEndian.PutUint32(jpBody[8+0x0c:], 0x0BADF00D) // JP w14 -> US 0x14
	jp.sendApp(frame(0, jpBody))

	_, got := us.recvApp()
	flen := int(binary.LittleEndian.Uint16(got[2:]))
	if flen != xplay.PacketSize(xplay.US)+4 {
		t.Fatalf("reverse transcode len %#x, want US+4 %#x", flen, xplay.PacketSize(xplay.US)+4)
	}
	body := got[4:flen]
	if v := binary.LittleEndian.Uint32(body[8+0x14:]); v != 0x0BADF00D {
		t.Fatalf("JP w14 did not move to US offset: %#x", v)
	}
}

// TestRelayDWCReframe covers the DWC transport layer: a large passthrough message reassembled across chunks
// and re-fragmented intact, and a DWC kind-2 message forwarded without transcoding.
func TestRelayDWCReframe(t *testing.T) {
	valueRulesOff(t) // made-up message types: this is about the transport
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.ExpectPair(1, xplay.US, 2, xplay.JP)
	us := dialConsole(t, r.LocalAddr(), 1, 7)
	jp := dialConsole(t, r.LocalAddr(), 2, 8)
	defer us.conn.Close()
	defer jp.conn.Close()
	us.handshake()
	jp.handshake()

	// (a) A large passthrough game message (unknown id, > dwcChunk) must survive reassembly + re-fragmentation.
	body := make([]byte, 3000)
	binary.LittleEndian.PutUint32(body, 0x9999) // unknown id -> passthrough
	for i := 4; i < len(body); i++ {
		body[i] = byte(i * 7)
	}
	gameBuf := frame(0, body) // one game frame, 3004 bytes
	us.sendApp(gameBuf)
	kind, got := jp.recvApp()
	if kind != 1 {
		t.Fatalf("kind %d, want 1", kind)
	}
	if !bytes.Equal(got, gameBuf) {
		t.Fatalf("large passthrough corrupted: len %d want %d", len(got), len(gameBuf))
	}

	// (b) A DWC kind-2 message (console matchmaking traffic) is forwarded untouched, never transcoded or framed.
	teamish := append(make([]byte, 4), bytes.Repeat([]byte{0xb4, 0, 1, 0}, 6)...)
	us.sendAppKind(2, teamish)
	kind, got = jp.recvApp()
	if kind != 2 {
		t.Fatalf("kind %d, want 2", kind)
	}
	if !bytes.Equal(got, teamish) {
		t.Fatal("kind-2 message was altered")
	}
}
