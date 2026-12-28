// Package replayvideo keeps the queue and the files of replay videos (batch 178). A player asks for a video of one of their own
// recorded battles; a render worker on another machine takes the job, plays the battle in the game and uploads the video; this server
// keeps it for a while and deletes it. Nothing is rendered here. api/ffc_video.go has the HTTP side.
package replayvideo

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
)

// Message ids in a record (relay/record.go; the layouts are the relay's).
const (
	idTeam   = 0x100b4 // lobby team: +8 the player's name, UTF-16
	idSetup  = 0x100ba // battle setup: +4 the sender's side
	idMove   = 0x100c9
	idAttack = 0x100d7
	idEnd    = 0x100e5
)

const (
	recordFileMax  = 16 << 20  // a compressed record; real ones are under 100 KB
	recordLinesMax = 200000    // the relay keeps 100000 messages
	recordTextMax  = 128 << 20 // unpacked
	nameMax        = 16
)

// Leg is one side of a record.
type Leg struct {
	PID    uint32 `json:"pid"`
	Region string `json:"region"`
}

// Battle is one battle of a record. Index counts from 1.
type Battle struct {
	Index    int
	StartMs  int64
	EndMs    int64
	SideLegs *[2]int // the leg that played side 0 and side 1; nil = not known
	names    [2]string
	moves    int
}

// CanRender: both setups are there and something was played.
func (b Battle) CanRender() bool { return b.SideLegs != nil && b.moves > 0 }

// Names of the two legs' players in this battle.
func (b Battle) Names() [2]string { return b.names }

type line struct {
	t   float64
	leg int
	hex string
}

// Record is what is needed of a relay record.
type Record struct {
	Start   time.Time
	Legs    [2]Leg
	Battles []Battle
	lines   []line
}

var errRecord = errors.New("not a usable battle record")

// recordName: <UTC start>_<profile>_<profile>.jsonl.gz, the names relay/record.go gives.
var recordName = regexp.MustCompile(`^(\d{8}-\d{6})_(\d{1,10})_(\d{1,10})\.jsonl\.gz$`)

// ParseName reads the two profile ids and the start out of a record's file name.
func ParseName(name string) (start time.Time, pids [2]uint32, ok bool) {
	m := recordName.FindStringSubmatch(name)
	if m == nil {
		return
	}
	start, err := time.Parse("20060102-150405", m[1])
	a, errA := strconv.ParseUint(m[2], 10, 32)
	b, errB := strconv.ParseUint(m[3], 10, 32)
	return start, [2]uint32{uint32(a), uint32(b)}, err == nil && errA == nil && errB == nil
}

// Load reads the record name in dir.
func Load(dir, name string) (*Record, error) {
	if _, _, ok := ParseName(name); !ok {
		return nil, errRecord
	}
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > recordFileMax {
		return nil, errRecord
	}
	z, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errRecord, err)
	}
	return read(io.LimitReader(z, recordTextMax))
}

func read(r io.Reader) (*Record, error) {
	rec, dec, seen := &Record{}, json.NewDecoder(r), false
	for {
		var l struct {
			Summary *struct {
				Start string `json:"start"`
				Legs  []Leg  `json:"legs"`
			} `json:"summary"`
			Series string  `json:"series"`
			T      float64 `json:"t"`
			Hold   float64 `json:"hold_ms"`
			From   int     `json:"from"`
			Kind   int     `json:"kind"`
			Hex    string  `json:"hex"`
		}
		if err := dec.Decode(&l); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("%w: %v", errRecord, err)
		}
		switch {
		case l.Summary != nil:
			s := l.Summary
			if len(s.Legs) != 2 {
				return nil, errRecord
			}
			start, err := time.Parse(time.RFC3339Nano, s.Start)
			if err != nil {
				return nil, errRecord
			}
			rec.Start, rec.Legs, seen = start, [2]Leg(s.Legs), true
		case l.Series == "" && l.Kind == 1 && (l.From == 0 || l.From == 1):
			if len(rec.lines) >= recordLinesMax {
				return nil, errRecord
			}
			rec.lines = append(rec.lines, line{l.T - l.Hold, l.From, l.Hex})
		}
	}
	if !seen {
		return nil, errRecord
	}
	slices.SortStableFunc(rec.lines, func(a, b line) int {
		if a.t < b.t {
			return -1
		} else if a.t > b.t {
			return 1
		}
		return 0
	})
	rec.findBattles()
	return rec, nil
}

// frames calls f with the id and body (from the id on) of every game frame in a message: [u8 1][u8 type][u16 length][u32 id]...
func frames(h string, f func(id uint32, body []byte)) {
	b, err := hex.DecodeString(h)
	if err != nil {
		return
	}
	for i := 0; i+8 <= len(b); {
		n := int(binary.LittleEndian.Uint16(b[i+2:]))
		if n < 4 || i+n > len(b) {
			return
		}
		if b[i] == 1 && n >= 8 {
			f(binary.LittleEndian.Uint32(b[i+4:]), b[i+4:i+n])
		}
		i += n
	}
}

func ms(t float64) int64 { return int64(math.RoundToEven(t)) }

// findBattles: a battle starts at the first setup and ends at the first end message after it (the same rule as the export the renderer
// was written for).
func (r *Record) findBattles() {
	type open struct {
		b      Battle
		from   [2]bool
		side   [2]int
		closed bool
	}
	var all []*open
	var cur *open
	var names [2]string
	for _, l := range r.lines {
		setup, end, side, move := false, false, -1, false
		frames(l.hex, func(id uint32, body []byte) {
			switch id {
			case idTeam:
				if n := name(body); n != "" {
					names[l.leg] = n
				}
			case idSetup:
				setup = true
				if len(body) >= 8 && side < 0 {
					if s := binary.LittleEndian.Uint32(body[4:]); s <= 1 {
						side = int(s)
					}
				}
			case idEnd:
				end = true
			case idMove, idAttack:
				move = true
			}
		})
		if setup {
			if cur == nil || cur.closed || cur.from[l.leg] {
				if cur != nil && !cur.closed {
					cur.b.EndMs, cur.closed = ms(l.t), true
				}
				cur = &open{b: Battle{Index: len(all) + 1, StartMs: ms(l.t)}, side: [2]int{-1, -1}}
				all = append(all, cur)
			}
			cur.from[l.leg] = true
			if side >= 0 && cur.side[side] < 0 {
				cur.side[side] = l.leg
			}
			cur.b.names = names
		}
		if cur != nil && !cur.closed && move {
			cur.b.moves++
		}
		if cur != nil && !cur.closed && end {
			cur.b.EndMs, cur.closed = ms(l.t), true
		}
	}
	if cur != nil && !cur.closed && len(r.lines) > 0 {
		cur.b.EndMs = ms(r.lines[len(r.lines)-1].t)
	}
	for _, o := range all {
		if o.side[0] >= 0 && o.side[1] >= 0 && o.side[0] != o.side[1] {
			o.b.SideLegs = &[2]int{o.side[0], o.side[1]}
		}
		r.Battles = append(r.Battles, o.b)
	}
}

// name is the player's name in a lobby team, without anything that could break a line or a page.
func name(body []byte) string {
	var u []uint16
	for i := 8; i+2 <= len(body) && len(u) < nameMax; i += 2 {
		c := binary.LittleEndian.Uint16(body[i:])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsGraphic(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, string(utf16.Decode(u))))
}

// Entry is a battle a player can ask a video of.
type Entry struct {
	Record  string
	Battle  int
	Started time.Time
	Names   [2]string // by leg
	Mine    int       // the player's leg
	Bot     bool      // the other side was the battle bot
	View    int       // the leg that played side 0: a video shows the battle from that side
	Regions [2]string // "US" or "JP"
}

// entryCache keeps the battles of records that were read (a record never changes).
var (
	entryMu    sync.Mutex
	entryCache = map[string][]Entry{}
)

const (
	entryCacheMax = 500
	recordsRead   = 40 // records looked through for one list
)

// Battles lists the newest battles of the profiles, at most limit. isBot tells a battle bot's id. Without jp a battle with a player on
// the Japanese version is left out, and skipped says that there was one.
func Battles(dir string, mine map[uint32]bool, limit int, jp bool, isBot func(uint32) bool) (out []Entry, skipped bool, err error) {
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	entryMu.Lock() // one at a time: reading records is work for the one core
	defer entryMu.Unlock()
	for i, read := len(files)-1, 0; i >= 0 && len(out) < limit && read < recordsRead; i-- {
		n := files[i].Name()
		_, pids, ok := ParseName(n)
		if !ok || !mine[pids[0]] && !mine[pids[1]] {
			continue
		}
		read++
		es, ok := entryCache[n]
		if !ok {
			es = entries(dir, n)
			if len(entryCache) >= entryCacheMax {
				clear(entryCache)
			}
			entryCache[n] = es
		}
		for k := len(es) - 1; k >= 0 && len(out) < limit; k-- {
			e := es[k]
			if !mine[pids[0]] {
				e.Mine = 1
			}
			e.Bot = isBot(pids[1-e.Mine])
			if !jp && (e.Regions[e.Mine] != "US" || !e.Bot && e.Regions[1-e.Mine] != "US") { // the bot plays the US version
				skipped = true
				continue
			}
			out = append(out, e)
		}
	}
	return out, skipped, nil
}

func entries(dir, n string) (out []Entry) {
	r, err := Load(dir, n)
	if err != nil {
		return nil
	}
	for _, b := range r.Battles {
		if b.CanRender() {
			out = append(out, Entry{Record: n, Battle: b.Index, Started: r.Start.Add(time.Duration(b.StartMs) * time.Millisecond).UTC(), Names: b.names,
				View: b.SideLegs[0], Regions: [2]string{r.Legs[0].Region, r.Legs[1].Region}})
		}
	}
	return out
}
