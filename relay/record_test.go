package relay

import (
	"bufio"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wwfc/relay/xplay"
)

// Batch 75: a relayed match is recorded: both legs' round trips, and every message as the sender sent it.
func TestRelayRecordsMatch(t *testing.T) {
	valueRulesOff(t) // made-up message types: this is about the transport
	dir := t.TempDir()
	old := RecordDir
	RecordDir = dir
	defer func() { RecordDir = old }()

	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	const pidUS, pidJP = uint32(100), uint32(200)
	r.ExpectPair(pidUS, xplay.US, pidJP, xplay.JP)
	us := dialConsole(t, r.LocalAddr(), pidUS, 1)
	jp := dialConsole(t, r.LocalAddr(), pidJP, 2)
	defer us.conn.Close()
	defer jp.conn.Close()
	us.handshake()
	jp.handshake()

	payload := frame(0, usTeamPacket(1, 0xA1B2C3D4))
	us.sendApp(payload)
	jp.recvApp()
	back := frame(0, []byte{0x00, 0x02, 0x00, 0x00, 0xbe, 0xef})
	jp.sendApp(back)
	us.recvApp()
	time.Sleep(50 * time.Millisecond) // let the last acks land

	r.Close() // writes the in-progress match

	files, _ := filepath.Glob(filepath.Join(dir, "*_100_200.jsonl.gz"))
	if len(files) != 1 {
		t.Fatalf("want one record file, got %v", files)
	}
	f, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	if !sc.Scan() {
		t.Fatal("empty record")
	}
	var head struct{ Summary Summary }
	if err := json.Unmarshal(sc.Bytes(), &head); err != nil {
		t.Fatal(err)
	}
	s := head.Summary
	if s.Legs[0].PID != pidUS || s.Legs[0].Region != "US" || s.Legs[1].PID != pidJP || s.Legs[1].Region != "JP" {
		t.Fatalf("legs %+v", s.Legs)
	}
	for i, g := range s.Legs {
		if g.RTTSamples == 0 || g.RTTMinMs < 0 || g.RTTMinMs > g.RTTMaxMs {
			t.Fatalf("leg %d rtt %+v", i, g)
		}
	}
	if s.OneWayMs <= 0 || s.ProcP50Us <= 0 {
		t.Fatalf("no latency figures: %+v", s)
	}
	if s.SameRegion || s.Legs[0].ConnectedMs <= 0 || s.Legs[1].LastMsgMs < s.Legs[1].FirstMsgMs || s.Legs[0].LastHeardMs <= 0 {
		t.Fatalf("batch 76 fields: %+v", s)
	}
	var evs []recEvent
	var tls []timeline
	for sc.Scan() {
		if strings.Contains(sc.Text(), `"series"`) {
			var tl timeline
			if err := json.Unmarshal(sc.Bytes(), &tl); err != nil {
				t.Fatal(err)
			}
			tls = append(tls, tl)
			continue
		}
		var e recEvent
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		evs = append(evs, e)
	}
	if len(tls) != 12 || tls[0].Series != "rtt_ms" || len(tls[0].Points) != s.Legs[0].RTTSamples {
		t.Fatalf("timelines %+v", tls)
	}
	var sawUS, sawJP bool
	for _, e := range evs {
		if e.From == 0 && e.Kind == 1 && e.Hex == hex.EncodeToString(payload) {
			sawUS = true // kept in the sender's own (US) layout, not transcoded
		}
		if e.From == 1 && e.Hex == hex.EncodeToString(back) {
			sawJP = true
		}
	}
	if !sawUS || !sawJP || s.Events != len(evs) {
		t.Fatalf("events us=%v jp=%v n=%d/%d", sawUS, sawJP, len(evs), s.Events)
	}
	// No addresses in the record.
	raw, _ := os.ReadFile(files[0])
	zr2, _ := gzip.NewReader(strings.NewReader(string(raw)))
	b := make([]byte, 1<<20)
	n, _ := zr2.Read(b)
	if strings.Contains(string(b[:n]), "127.0.0.1") {
		t.Fatal("address stored in the record")
	}
}

// A resent message's ack is ambiguous and gives no round-trip sample; a first-time one does.
func TestRecordKarn(t *testing.T) {
	p := &pair{pidA: 1, pidB: 2, created: time.Now()}
	p.rec = newRecorder(p)
	l := &link{pr: p, idx: 0, sendSeq: 1}
	l.pending = []*outMsg{{seq: 1, firstSent: time.Now(), resent: true}}
	l.ack(2) // ack = next seq expected
	if len(p.rec.legs[0].rttMs) != 0 {
		t.Fatal("sample from a resent message")
	}
	l.pending = []*outMsg{{seq: 2, firstSent: time.Now().Add(-30 * time.Millisecond)}}
	l.ack(3)
	if g := p.rec.legs[0].rttMs; len(g) != 1 || g[0] < 29 {
		t.Fatalf("samples %v", g)
	}
	// An unbound link (no pair) records nothing and does not panic.
	(&link{sendSeq: 1, pending: []*outMsg{{seq: 1}}}).ack(2)
}

func TestRecordCapsAndPrune(t *testing.T) {
	old := recMaxBytes
	recMaxBytes = 100 // one 8-byte message plus its 64-byte overhead fits, a second does not
	defer func() { recMaxBytes = old }()
	p := &pair{pidA: 1, pidB: 2, created: time.Now()}
	rc := newRecorder(p)
	rc.message(0, true, 1, make([]byte, 8), time.Now())
	rc.message(1, true, 1, make([]byte, 8), time.Now())
	if len(rc.events) != 1 || rc.dropped != 1 || rc.legs[1].msgsIn != 1 {
		t.Fatalf("cap: %d kept %d dropped", len(rc.events), rc.dropped)
	}

	dir := t.TempDir()
	for _, n := range []string{"20261201-000000_1_2.jsonl.gz", "20261202-000000_1_2.jsonl.gz", "20261203-000000_1_2.jsonl.gz"} {
		_ = os.WriteFile(filepath.Join(dir, n), make([]byte, 100), 0o600)
	}
	pruneRecords(dir, 250, recMaxAge, time.Now())
	left, _ := filepath.Glob(filepath.Join(dir, "*.jsonl.gz"))
	if len(left) != 2 || strings.Contains(strings.Join(left, ","), "20261201") {
		t.Fatalf("prune left %v", left)
	}
	// Age: a record older than 90 days goes even when the directory is small.
	oldT := time.Now().Add(-91 * 24 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "20261202-000000_1_2.jsonl.gz"), oldT, oldT)
	pruneRecords(dir, 1<<30, recMaxAge, time.Now())
	left, _ = filepath.Glob(filepath.Join(dir, "*.jsonl.gz"))
	if len(left) != 1 || !strings.Contains(left[0], "20261203") {
		t.Fatalf("age prune left %v", left)
	}
	if recMaxBytes > 4<<20 || recMaxAge != 90*24*time.Hour {
		t.Fatal("caps loosened")
	}
}
