package battlebot

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 173: play in the browser, first stage. A person on the page /ffc/play takes the server's seat in a friend battle. The console
// side is the battle bot's (gpcm, natneg, relay/bot.go) and the bot's simulator is the referee: it says whose turn it is and which moves
// there are, and the person picks one of those. Nothing a browser sends reaches a console: every message is built here from a listed move.
//
// A room is one profile of browser_play_profiles; the person who holds it is a Person. This file has no network code: api/ffc_play.go
// serves the page, gpcm asks whether a room is held, relay/bot_person.go shows the battle and takes the answers.

// Timing, in nanoseconds (atomic: tests shrink it while the relay reads it).
var (
	browserAnswerWait = atomicDur(60 * time.Second) // for one choice; then the AI makes it
	browserGoneAfter  = atomicDur(2 * time.Minute)  // the page has not asked for this long: the person is gone
)

func atomicDur(d time.Duration) *atomic.Int64 {
	v := new(atomic.Int64)
	v.Store(int64(d))
	return v
}

// BrowserAnswerWait is the time for one choice.
func BrowserAnswerWait() time.Duration { return dur(browserAnswerWait) }

// SetBrowserTimesForTest changes both times (0 = as it is) and returns a function that puts them back.
func SetBrowserTimesForTest(answer, gone time.Duration) (restore func()) {
	a, g := browserAnswerWait.Load(), browserGoneAfter.Load()
	if answer > 0 {
		browserAnswerWait.Store(int64(answer))
	}
	if gone > 0 {
		browserGoneAfter.Store(int64(gone))
	}
	return func() { browserAnswerWait.Store(a); browserGoneAfter.Store(g) }
}

// BrowserMissed choices in a row and the seat gives up.
const BrowserMissed = 3

const (
	browserMinKey = 16
	browserLogMax = 14
	browserMemMin = 90 << 20 // available memory below which nobody new gets in
)

// BrowserOn reports whether people can play in the browser: switched on, with a key of a sensible length and a valid profile.
func BrowserOn() bool {
	c := ffcmatch.GetConfig()
	return c.BrowserPlay && len(c.BrowserPlayKey) >= browserMinKey && len(BrowserProfiles()) > 0
}

// BrowserProfiles are the usable ids of browser_play_profiles: in the bots' range, and not a battle bot's.
func BrowserProfiles() (out []uint32) {
	for _, p := range ffcmatch.GetConfig().BrowserPlayProfiles {
		if ValidBotPID(p) && !Listed(p) && len(out) < 16 {
			out = append(out, p)
		}
	}
	return out
}

// BrowserKeyOK compares the page's key with browser_play_key.
func BrowserKeyOK(key string) bool {
	return BrowserOn() && subtle.ConstantTimeCompare([]byte(key), []byte(ffcmatch.GetConfig().BrowserPlayKey)) == 1
}

// IsBrowser reports whether pid is a profile people play from the browser now.
func IsBrowser(pid uint32) bool {
	if !ValidBotPID(pid) || !BrowserOn() {
		return false
	}
	for _, p := range BrowserProfiles() {
		if p == pid {
			return true
		}
	}
	return false
}

// IsSeat: the server plays this profile, by the battle bot or for a person in the browser.
func IsSeat(pid uint32) bool { return IsBot(pid) || IsBrowser(pid) }

// SeatLabel names the kind of seat in the log.
func SeatLabel(pid uint32) string {
	if ValidBotPID(pid) && !Listed(pid) {
		return "Browser player"
	}
	return "Battle bot"
}

// seatWord is the word this package's own log lines start with.
func seatWord(pid uint32) string {
	if l := SeatLabel(pid); l != "Battle bot" {
		return l
	}
	return "Bot"
}

// SeatName is the name a console sees for pid.
func SeatName(pid uint32, jp bool) string {
	if Listed(pid) {
		return BotNameFor(jp)
	}
	if p := PersonOf(pid); p != nil {
		return p.NameFor(jp)
	}
	if jp {
		return "Web"
	}
	return "Browser"
}

// The names of vivosaurs and moves (made from ffcbot/data/vivo/vivosaur_stats.json): v = row -> name, s = row -> its move ids by skill
// slot (the team skill last), a = move id -> name and what it does.
//
//go:embed browser_names.json
var browserNamesJSON []byte

type browserNames struct {
	Vivosaurs map[int]string    `json:"v"`
	Slots     map[int][]int     `json:"s"`
	Attacks   map[int][2]string `json:"a"`
}

var browserNameTable = sync.OnceValue(func() (n browserNames) {
	if err := json.Unmarshal(browserNamesJSON, &n); err != nil {
		panic("battlebot/browser_names.json: " + err.Error())
	}
	return n
})

// VivosaurName is the game's short name of a row.
func VivosaurName(row int) string {
	if n := browserNameTable().Vivosaurs[row]; n != "" {
		return n
	}
	return "Vivosaur " + strconv.Itoa(row)
}

// Fighter shown on the page.
type PageFighter struct {
	Slot   int    `json:"slot"`
	Row    int    `json:"row"`
	Name   string `json:"name"`
	LP     int    `json:"lp"`
	MaxLP  int    `json:"max"`
	Zone   int    `json:"zone"` // 0, 3, 4 attack zone, 1, 2, 5 support zone
	Status string `json:"status,omitempty"`
}

// PageMove is one listed attack.
type PageMove struct {
	Actor  int    `json:"by"`   // own slot
	Side   int    `json:"side"` // the target's: 0 the console, 1 the person's own
	Target int    `json:"at"`
	Slot   int    `json:"slot"`
	Name   string `json:"name"`
	Info   string `json:"info,omitempty"`
	FP     int    `json:"fp"`
}

// PageTurn is a rotation of the own formation.
type PageTurn struct {
	Shift int `json:"shift"`
	FP    int `json:"fp"` // the change
}

// PageView is what the page shows. Side "me" is the person's (1), "them" the console's (0).
type PageView struct {
	Phase   string        `json:"phase"` // waiting | joining | lobby | pick | battle | result
	Ask     string        `json:"ask,omitempty"`
	AskID   int           `json:"ask_id,omitempty"`
	Me      string        `json:"me"`
	Them    string        `json:"them,omitempty"`
	Five    []string      `json:"five"`
	Team    int           `json:"team"`
	Preview []string      `json:"preview,omitempty"`
	Mine    []PageFighter `json:"mine,omitempty"`
	Theirs  []PageFighter `json:"theirs,omitempty"`
	FP      [2]int        `json:"fp"` // mine, theirs
	MyTurn  bool          `json:"my_turn"`
	Moves   []PageMove    `json:"moves,omitempty"`
	Turns   []PageTurn    `json:"turns,omitempty"`
	Log     []string      `json:"log,omitempty"`
	Note    string        `json:"note,omitempty"`
	Result  string        `json:"result,omitempty"` // won | lost | draw | over
}

// What the page can be asked.
const (
	AskPick    = "pick"
	AskMove    = "move"
	AskRematch = "rematch"
)

// Choice is the person's answer. Exactly one kind counts, by what was asked.
type Choice struct {
	Kind   string // attack | rotate | end | give_up | pick | rematch
	Move   Move   // attack: a listed one
	Shift  int    // rotate
	Change int    // rotate: the listed FP change
	Trio   [3]int // pick: positions 0..4 of the five, the first starts in the attack zone
	Yes    bool   // rematch
}

// Person holds a room.
type Person struct {
	pid   uint32
	token string
	name  string

	mu       sync.Mutex
	version  int
	view     PageView
	seen     time.Time
	left     bool
	team     Team
	extras   [2]Extra
	inMatch  bool
	until    time.Time // the question's end, zero = none
	legal    []Move
	choice   *Choice
	missed   int
	slotRows [2]map[int]int // by side: slot -> row, also of the ones knocked out
	maxLP    [2]map[int]int
}

var (
	roomsMu sync.Mutex
	rooms   = map[uint32]*Person{}
	// browserHook is told when a room is taken or left, in its own goroutine.
	browserHook func(pid uint32, here bool)
)

// SetBrowserHook installs the function told when a person takes or leaves the room of pid (gpcm, at start).
func SetBrowserHook(f func(pid uint32, here bool)) {
	roomsMu.Lock()
	browserHook = f
	roomsMu.Unlock()
}

// Answers of the page's requests.
var (
	ErrBrowserBusy  = errors.New("busy")        // no seat or too little memory
	ErrBrowserTaken = errors.New("taken")       // someone else holds the room
	ErrBrowserName  = errors.New("bad_name")    // not a name the game can show
	ErrBrowserTeam  = errors.New("bad_team")    // no such team
	ErrBrowserGone  = errors.New("not_here")    // the token holds no room
	ErrBrowserStale = errors.New("too_late")    // the question is over
	ErrBrowserMove  = errors.New("not_allowed") // not one of the listed answers
	// ErrNoPerson: nobody holds the room, or that person is in a battle (Begin).
	ErrNoPerson = errors.New("nobody waits at the page")
)

// ValidBrowserName: up to 8 characters every console can show, none with a meaning in the game's texts or the status line.
func ValidBrowserName(s string) bool {
	if len(s) < 1 || len(s) > 8 || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" .-!?'", r)) {
			return false
		}
	}
	return true
}

// browserMemory is the machine's available memory in bytes, -1 = not known (tests replace it).
var browserMemory = func() int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return -1
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if w := strings.Fields(sc.Text()); len(w) >= 2 && w[0] == "MemAvailable:" {
			if kb, err := strconv.ParseInt(w[1], 10, 64); err == nil {
				return kb << 10
			}
		}
	}
	return -1
}

func browserMemoryShort() bool {
	m := browserMemory()
	return m >= 0 && m < browserMemMin
}

// BrowserTeams are the ready-made teams with five vivosaurs, by their place in the pool.
func BrowserTeams() (names map[int][]string, err error) {
	teams, err := Pool()
	if err != nil {
		return nil, err
	}
	names = map[int][]string{}
	for i, t := range teams {
		if len(t.Bench) == 2 {
			names[i] = fiveNames(t)
		}
	}
	return names, nil
}

func fiveNames(t Team) []string {
	return []string{VivosaurName(t.Rows[0]), VivosaurName(t.Rows[1]), VivosaurName(t.Rows[2]), VivosaurName(t.Bench[0].Row), VivosaurName(t.Bench[1].Row)}
}

// browserTeam is pool team i as a person plays it: the plain formation, and nobody's name on the vivosaurs.
func browserTeam(i int) (Team, bool) {
	teams, err := Pool()
	if err != nil || i < 0 || i >= len(teams) || len(teams[i].Bench) != 2 {
		return Team{}, false
	}
	t := teams[i]
	t.Formation, t.Credit = 0, ""
	t.Lobby = [5]int{t.Rows[0], t.Rows[1], t.Rows[2], t.Bench[0].Row, t.Bench[1].Row}
	return t, true
}

// TakeRoom gives the room of pid to a person; the token is theirs alone. The name has passed ValidBrowserName and the word filter.
func TakeRoom(pid uint32, name string, team int) (token string, err error) {
	if !ValidBrowserName(name) {
		return "", ErrBrowserName
	}
	t, ok := browserTeam(team)
	if !ok {
		return "", ErrBrowserTeam
	}
	if !IsBrowser(pid) {
		return "", ErrBrowserTaken
	}
	if Active() >= ffcmatch.GetConfig().BattleBotLimit() || browserMemoryShort() {
		return "", ErrBrowserBusy
	}
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	roomsMu.Lock()
	defer roomsMu.Unlock()
	if old := rooms[pid]; old != nil && !old.Gone() {
		return "", ErrBrowserTaken
	}
	p := &Person{pid: pid, token: hex.EncodeToString(b[:]), name: name, team: t, extras: [2]Extra{t.Bench[0], t.Bench[1]}, seen: Now(),
		slotRows: [2]map[int]int{{}, {}}, maxLP: [2]map[int]int{{}, {}}}
	p.view = PageView{Phase: "waiting", Me: name, Five: fiveNames(t), Team: team}
	p.version = 1
	rooms[pid] = p
	logging.Notice("BATTLEBOT", "Browser room", aurora.Cyan(pid), "taken")
	tellRoom(pid, true)
	go p.watch()
	return p.token, nil
}

func tellRoom(pid uint32, here bool) { // under roomsMu
	if browserHook != nil {
		go browserHook(pid, here)
	}
}

// PersonOf is who holds the room of pid now, nil = nobody.
func PersonOf(pid uint32) *Person {
	roomsMu.Lock()
	defer roomsMu.Unlock()
	p := rooms[pid]
	if p == nil {
		return nil
	}
	if p.Gone() || !IsBrowser(pid) {
		delete(rooms, pid)
		logging.Notice("BATTLEBOT", "Browser room", aurora.Cyan(pid), "is free again")
		tellRoom(pid, false)
		return nil
	}
	return p
}

// PersonByToken finds the room a token holds.
func PersonByToken(token string) *Person {
	if len(token) != 48 {
		return nil
	}
	for _, pid := range BrowserProfiles() {
		if p := PersonOf(pid); p != nil && subtle.ConstantTimeCompare([]byte(p.token), []byte(token)) == 1 {
			return p
		}
	}
	return nil
}

// watch frees the room once its page has gone.
func (p *Person) watch() {
	for !p.Gone() {
		time.Sleep(5 * time.Second)
	}
	PersonOf(p.pid)
}

// Gone: the person left, or the page has not asked for two minutes.
func (p *Person) Gone() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.left || Now().Sub(p.seen) > dur(browserGoneAfter)
}

// Leave gives the room up.
func (p *Person) Leave() {
	p.mu.Lock()
	p.left = true
	p.mu.Unlock()
	PersonOf(p.pid)
}

// NameFor is the name for a console; the Japanese game holds 4 characters.
func (p *Person) NameFor(jp bool) string {
	n := p.name
	if jp && len(n) > 4 {
		n = strings.TrimSpace(n[:4])
	}
	return n
}

// Team is the team the person has chosen.
func (p *Person) Team() (Team, [2]Extra) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.team, p.extras
}

// SetTeam changes the team between battles.
func (p *Person) SetTeam(team int) error {
	t, ok := browserTeam(team)
	if !ok {
		return ErrBrowserTeam
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.view.Phase != "waiting" && p.view.Phase != "result" {
		return ErrBrowserStale
	}
	p.team, p.extras = t, [2]Extra{t.Bench[0], t.Bench[1]}
	p.view.Five, p.view.Team = fiveNames(t), team
	p.version++
	return nil
}

// View answers the page: what to show when it changed since version have, and the seconds left for the question.
func (p *Person) View(have int) (v *PageView, version, left int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = Now()
	if !p.until.IsZero() {
		left = max(0, int(p.until.Sub(Now())/time.Second))
	}
	if have == p.version {
		return nil, p.version, left
	}
	c := p.view // its slices are replaced, never changed
	return &c, p.version, left
}

// Answer takes the person's answer to question id. n is the number of the move, shift the rotation, trio the pick.
func (p *Person) Answer(id int, kind string, n, shift int, trio []int, yes bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = Now()
	if p.view.Ask == "" || id != p.view.AskID || p.choice != nil {
		return ErrBrowserStale
	}
	c := &Choice{Kind: kind}
	switch {
	case p.view.Ask == AskMove && kind == "attack":
		if n < 0 || n >= len(p.legal) {
			return ErrBrowserMove
		}
		c.Move = p.legal[n]
	case p.view.Ask == AskMove && kind == "rotate":
		found := false
		for _, t := range p.view.Turns {
			if t.Shift == shift {
				c.Shift, c.Change, found = shift, t.FP, true
			}
		}
		if !found {
			return ErrBrowserMove
		}
	case p.view.Ask == AskMove && (kind == "end" || kind == "give_up"):
	case p.view.Ask == AskPick && kind == AskPick:
		if len(trio) != 3 || trio[0] == trio[1] || trio[0] == trio[2] || trio[1] == trio[2] {
			return ErrBrowserMove
		}
		for i, t := range trio {
			if t < 0 || t > 4 {
				return ErrBrowserMove
			}
			c.Trio[i] = t
		}
	case p.view.Ask == AskRematch && kind == AskRematch:
		c.Yes = yes
	default:
		return ErrBrowserMove
	}
	p.choice, p.missed = c, 0
	p.endAskLocked()
	p.view.Note = ""
	return nil
}

func (p *Person) endAskLocked() {
	p.view.Ask, p.view.Moves, p.view.Turns, p.legal, p.until = "", nil, nil, nil, time.Time{}
	p.version++
}

func (p *Person) askLocked(what string, wait time.Duration) {
	p.view.Ask, p.choice, p.until = what, nil, time.Time{}
	p.view.AskID++
	if wait > 0 {
		p.until = Now().Add(wait)
	}
	p.version++
}

// Take returns the answer once it is there (once). missed: the time is over; how many in a row, else 0.
func (p *Person) Take() (c *Choice, missed int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c = p.choice; c != nil {
		p.choice = nil
		return c, 0
	}
	if p.view.Ask != "" && !p.until.IsZero() && !Now().Before(p.until) {
		p.missed++
		p.endAskLocked()
		return nil, p.missed
	}
	return nil, 0
}

// NoteNoMove: the referee ended the turn, there was nothing left to choose.
const NoteNoMove = "No move left: your turn is over."

// SetNote shows a line above the battle.
func (p *Person) SetNote(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.view.Note != s {
		p.view.Note = s
		p.version++
	}
}

func (p *Person) begin() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inMatch {
		return false
	}
	p.inMatch, p.missed, p.choice = true, 0, nil
	p.view.Phase, p.view.Note, p.view.Result = "joining", "", ""
	p.version++
	return true
}

// matchOver: the console is gone; the room waits for the next one.
func (p *Person) matchOver(note string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if note == "" {
		note = p.view.Note
	}
	p.inMatch, p.choice = false, nil
	p.endAskLocked()
	v := PageView{Phase: "waiting", AskID: p.view.AskID, Me: p.view.Me, Five: p.view.Five, Team: p.view.Team, Note: note,
		Result: p.view.Result, Log: p.view.Log, Them: p.view.Them, Mine: p.view.Mine, Theirs: p.view.Theirs, FP: p.view.FP}
	if v.Result == "" {
		v.Log, v.Them, v.Mine, v.Theirs = nil, "", nil, nil
	}
	p.view = v
}

// ShowLobby: the console is connected and chooses its team.
func (p *Person) ShowLobby() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.view = PageView{Phase: "lobby", AskID: p.view.AskID, Me: p.view.Me, Five: p.view.Five, Team: p.view.Team}
	p.slotRows, p.maxLP = [2]map[int]int{{}, {}}, [2]map[int]int{{}, {}}
	p.version++
}

// AskThree shows the console's five and asks for the person's three.
func (p *Person) AskThree(them string, rows [5]int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.view.Phase, p.view.Them, p.view.Preview = "pick", them, nil
	for _, r := range rows {
		if r != 0 {
			p.view.Preview = append(p.view.Preview, VivosaurName(r))
		}
	}
	p.askLocked(AskPick, BrowserAnswerWait())
}

// ShowBattle shows the referee's answer; ask: it is the person's turn, with the moves listed.
func (p *Person) ShowBattle(lines []Line, ask bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.view.Phase, p.view.MyTurn, p.view.Result = "battle", ask, ""
	fp := p.stateLocked(lines)
	p.view.Log = p.eventsLocked(lines)
	p.view.Moves, p.view.Turns, p.legal = nil, nil, nil
	if !ask {
		p.view.Ask, p.until = "", time.Time{}
		p.version++
		return
	}
	if p.view.Note == NoteNoMove { // of an earlier turn
		p.view.Note = ""
	}
	legal := LegalMoves(lines, 1)
	turns := map[int]int{}
	still := map[[4]int]int{} // the FP left by the same attack without a rotation
	for _, m := range legal {
		if m.Shift == 0 {
			still[[4]int{m.Actor[1], m.Target[0], m.Target[1], m.Slot}] = m.FPLeft
		}
	}
	for _, m := range legal {
		if m.Shift != 0 {
			if f, ok := still[[4]int{m.Actor[1], m.Target[0], m.Target[1], m.Slot}]; ok && m.Shift >= -3 && m.Shift <= 3 {
				turns[m.Shift] = m.FPLeft - f
			}
			continue
		}
		at := browserNameTable().Attacks[m.Attack]
		if at[0] == "" {
			at[0] = "Move " + strconv.Itoa(m.Slot+1)
		}
		p.legal = append(p.legal, m)
		p.view.Moves = append(p.view.Moves, PageMove{Actor: m.Actor[1], Side: m.Target[0], Target: m.Target[1], Slot: m.Slot, Name: at[0], Info: at[1], FP: fp - m.FPLeft})
	}
	for _, s := range []int{-3, -2, -1, 1, 2, 3} {
		if f, ok := turns[s]; ok {
			p.view.Turns = append(p.view.Turns, PageTurn{s, f})
		}
	}
	p.askLocked(AskMove, BrowserAnswerWait())
}

// stateLocked reads the state line. It returns the person's FP.
func (p *Person) stateLocked(lines []Line) int {
	for i := len(lines) - 1; i >= 0; i-- { // the last one: of the moment, or of the end of a turn when the answer has no other
		st, ok := lines[i]["state"].(map[string]any)
		if !ok {
			continue
		}
		if fp, ok := pairOf(st["fp"]); ok {
			p.view.FP = [2]int{fp[1], fp[0]}
		}
		sides, _ := st["vivosaurs"].([]any)
		if len(sides) != 2 {
			break
		}
		var out [2][]PageFighter
		for side := range sides {
			alive := map[int]Line{}
			vs, _ := sides[side].([]any)
			for _, v := range vs {
				m, _ := v.(map[string]any)
				if w := Line(m); w.Int("slot") >= 1 && w.Int("slot") <= 3 {
					alive[w.Int("slot")] = w
					p.slotRows[side][w.Int("slot")], p.maxLP[side][w.Int("slot")] = w.Int("row"), w.Int("max_lp")
				}
			}
			for slot := 1; slot <= 3; slot++ {
				row, ok := p.slotRows[side][slot]
				if !ok {
					continue
				}
				f := PageFighter{Slot: slot, Row: row, Name: VivosaurName(row), MaxLP: p.maxLP[side][slot]}
				if w, ok := alive[slot]; ok {
					f.LP, f.Zone, f.Status = max(0, w.Int("lp")), w.Int("zone"), statusText(w.Int("status"))
				}
				out[side] = append(out[side], f)
			}
		}
		p.view.Theirs, p.view.Mine = out[0], out[1]
		break
	}
	return p.view.FP[0]
}

func statusText(bits int) string {
	var out []string
	for i, s := range []string{"poisoned", "asleep", "scared", "enraged", "confused", "excited"} {
		if bits > 0 && bits&(4<<i) != 0 {
			out = append(out, s)
		}
	}
	return strings.Join(out, ", ")
}

// eventsLocked writes the last events of the referee's detailed answer.
func (p *Person) eventsLocked(lines []Line) []string {
	who := func(v any) string {
		q, ok := pairOf(v)
		if !ok || q[0] < 0 || q[0] > 1 {
			return "?"
		}
		return [2]string{"their ", "your "}[q[0]] + VivosaurName(p.slotRows[q[0]][q[1]])
	}
	var out []string
	add := func(format string, a ...any) {
		s := fmt.Sprintf(format, a...)
		out = append(out, strings.ToUpper(s[:1])+s[1:])
		if len(out) > 4*browserLogMax {
			out = append(out[:0:0], out[len(out)-browserLogMax:]...)
		}
	}
	for _, l := range lines {
		switch l.Type() {
		case "command":
			a, ok := pairOf(l["actor"])
			if !ok || a[0] < 0 || a[0] > 1 {
				continue
			}
			ids, name := browserNameTable().Slots[p.slotRows[a[0]][a[1]]], "a move"
			if s := l.Int("skill_slot"); s >= 0 && s < len(ids) {
				name = browserNameTable().Attacks[ids[s]][0]
			}
			add("%s uses %s", who(l["actor"]), name)
		case "hit":
			switch {
			case l.Str("result") == "miss":
				add("it misses %s", who(l["target"]))
			case l.Int("damage") > 0:
				s := ""
				if l.Str("result") == "crit" {
					s = " (critical)"
				}
				if ko, _ := l["ko"].(bool); ko {
					s += ", knocked out"
				}
				add("%s loses %d%s", who(l["target"]), l.Int("damage"), s)
			}
		case "lp":
			ko, _ := l["ko"].(bool)
			change := 0
			if f, ok := l["change"].(float64); ok {
				change = int(f)
			}
			s := ""
			if ko {
				s = ", knocked out"
			}
			if change < 0 {
				add("%s loses %d%s", who(l["vivosaur"]), -change, s)
			} else if change > 0 {
				add("%s recovers %d", who(l["vivosaur"]), change)
			}
		case "move":
			if s := l.Int("side"); s == 0 {
				add("they rotate")
			} else if s == 1 {
				add("you rotate")
			}
		}
	}
	return append([]string(nil), out[max(0, len(out)-browserLogMax):]...)
}

// ShowResult ends the battle on the page. winner is the side, -1 a draw, -2 not known. ask: whether to offer a rematch.
func (p *Person) ShowResult(winner int, note string, ask bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.endAskLocked()
	p.view.Phase, p.view.MyTurn, p.choice = "result", false, nil
	p.view.Result = map[int]string{1: "won", 0: "lost", -1: "draw"}[winner]
	if p.view.Result == "" {
		p.view.Result = "over"
	}
	p.view.Note = note
	if ask {
		p.askLocked(AskRematch, 0)
	}
}

// HasResult: the page shows how the battle ended.
func (p *Person) HasResult() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.view.Phase == "result"
}

// Hurry gives an open question without an end one from now: the console waits for the answer.
func (p *Person) Hurry() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.view.Ask != "" && p.until.IsZero() {
		p.until = Now().Add(BrowserAnswerWait())
		p.version++
	}
}

// RotateMessage is the 0x100c9 body (as the simulator writes it) for a rotation of side by shift steps that changes its FP by change.
func RotateMessage(side, shift, change int) []byte {
	dir := 0
	if shift < 0 {
		dir, shift = 1, -shift
	}
	b := binary.LittleEndian.AppendUint32(nil, 0x100c9)
	for _, v := range []int{0, side, dir, change, shift, 1} {
		b = binary.LittleEndian.AppendUint32(b, uint32(int32(v)))
	}
	return b
}

// ResetRoomsForTest frees every room (tests only).
func ResetRoomsForTest() {
	roomsMu.Lock()
	rooms, browserHook = map[uint32]*Person{}, nil
	roomsMu.Unlock()
}

// SetBrowserMemoryForTest replaces the memory reading and returns a function that puts it back.
func SetBrowserMemoryForTest(f func() int64) (restore func()) {
	old := browserMemory
	browserMemory = f
	return func() { browserMemory = old }
}
