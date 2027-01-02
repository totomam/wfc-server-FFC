package relay

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 84: the bot's AI link. Each bot match has one aiDriver: a goroutine that owns the match's serve-mode process
// (battlebot.StartSim) and runs its requests one at a time, so the relay (which drives the bot under its lock, every
// 20 ms) never waits on the process. The relay queues requests (msg: a game message for the battle log; choose: the
// bot's next command; reset: a new battle) and polls for the latest choose answer. Any failure (the process will not
// start, dies, takes longer than battle_bot_decision_ms, or answers something unexpected) is final for the match:
// failed() reports it and the bot gives up cleanly.
//
// The bot's setup messages come from the serve "team" request: 0x100ba + three 0x100d1 for the picked pool team, and
// the lobby preview 0x100b4 is built here from the same records (batch 86: on the simulator's own 0x100b4 from 1.2): the five 0x60-byte
// records at +0xf8 are the 0x100d1 records (+0x10) of the team and of two more vivosaurs (a second "team" request),
// the five (1, row) pairs at +0xd4 list them, the name is the bot's; the rest of the header is the template's
// (bot_templates.go, a real legal team).

type aiOpKind int

const (
	aiMsg aiOpKind = iota
	aiChoose
	aiReset
	aiPick  // batch 87: counter-pick the fielded three from the host's lobby preview
	aiTeam  // batch 105: build another team, for a rematch
	aiLook  // batch 173: the battle as it stands, for the page
	aiLevel // batch 203: another level and name, for a rematch
	aiClose // batch 203: closeAfter
	aiEnd   // batch 203: who won, for a knockout the AI was not told about
)

type aiOp struct {
	kind aiOpKind
	side int
	hex  string
	seq  uint64
	opp  [5]int // aiPick: the host's five preview rows
	host uint32 // aiPick: whose they are
	// aiTeam
	team   battlebot.Team
	extras [2]battlebot.Extra
	// aiLevel
	bot  uint32           // the seat; host as for aiPick
	tier string           // the host's tier, "" = not known
	told func(winner int) // aiEnd
	then func()           // aiClose
	trio *[3]int          // aiPick: the person's own three (positions in the five) instead of a counter-pick
}

// aiAnswer is one choose answer.
type aiAnswer struct {
	seq     uint64
	wires   [][]byte // game bodies (from the id on) to send, in order; empty if none
	end     string   // "" | "ko" | "draw" | "turn" (not the bot's turn: waiting is the side to move)
	waiting int
	winner  int
	how     string
	stalled bool   // batch 91: the AI's own guard says the bot has not attacked for many turns (ffc_replay 1.11)
	lines   []Line // batch 173: the whole answer, only for a person
}

type aiDriver struct {
	level   string
	timeout time.Duration
	jp      bool // batch 91: the host is a JP console (nicknames up to 8 characters)
	team    battlebot.Team
	extras  [2]battlebot.Extra
	names   map[int]string // batch 189: the vivosaurs' names by row number, for the current team (only the driver's goroutine); nil = a person plays
	colours map[int]colour // batch 191: the same for their colours
	name    string
	ops     chan aiOp
	quit    chan struct{}

	mu       sync.Mutex
	sim      battlebot.Sim
	ready    bool
	due      int      // batch 190: teams asked for (newTeam) and not built yet; what is ready until then is an older one
	lobby    []byte   // 0x100b4 frame
	setup    [][]byte // 0x100ba + 3x 0x100d1 bodies
	err      string
	seq      uint64 // last choose asked
	answer   *aiAnswer
	askedAt  time.Time
	closed   bool
	lastMs   int
	decision int
	// batch 155, a trial: this battle keeps the two attack rules (keepClause, attackFirst); a coin decides at its start.
	attackRules atomic.Bool
	fighting    atomic.Bool // in a battle: counted in aiFighting
	msgs        []aiOp      // batch 158: this battle's messages, for a new process (only the driver's goroutine)
	restarted   string      // why the process was replaced; once in a match (mu)
	battle      int         // resets so far (only the driver's goroutine)
	times       []int       // ms of each decision (mu)
	asked       int         // questions asked again (mu)
	replaced    []string    // moves not played (mu)
	attacked    bool        // the bot's turn has had a damaging attack or a Charge (only the driver's goroutine uses it)
	// batch 87 counter-pick: picking holds the setup back until the pick for the current lobby is made; picked is the
	// fielded three of the last pick and pickNote how it was made (for the record and log).
	picking  bool
	picked   [3]int
	pickNote string
	// batch 173: a person plays, the AI only keeps the rules (relay/bot_person.go). Set before the driver starts.
	person  bool
	looking atomic.Bool // an aiLook is queued
	seen    []Line      // its answer (mu)
}

// aiQueue bounds the requests waiting for the process (a battle has a few hundred messages; the process keeps up).
const aiQueue = 512

func newAIDriver(level string, team battlebot.Team, extras [2]battlebot.Extra, name string, timeout time.Duration, jp, person bool) *aiDriver {
	d := &aiDriver{level: level, team: team, extras: extras, name: name, timeout: timeout, jp: jp, person: person,
		ops: make(chan aiOp, aiQueue), quit: make(chan struct{})}
	go d.run()
	return d
}

func (d *aiDriver) fail(why string) {
	d.mu.Lock()
	if d.err == "" {
		d.err = why
	}
	sim := d.sim
	d.mu.Unlock()
	if sim != nil {
		sim.Close()
	}
}

// failed is the reason the AI cannot go on ("" while it is fine).
func (d *aiDriver) failed() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.err
}

func (d *aiDriver) run() {
	defer func() {
		if r := recover(); r != nil {
			d.fail(fmt.Sprint("AI driver panic: ", r))
		}
	}()
	sim, err := battlebot.StartSim()
	if err != nil {
		d.fail(err.Error())
		return
	}
	d.mu.Lock()
	d.sim = sim
	closed := d.closed
	d.mu.Unlock()
	if closed {
		sim.Close()
		return
	}
	if err := d.buildTeam(); err != nil {
		d.fail(err.Error())
		return
	}
	for {
		select {
		case <-d.quit:
			return
		case op := <-d.ops:
			err := d.handle(op)
			if err != nil {
				d.fail(err.Error())
				return
			}
		}
	}
}

// teamTimeout: a team request is two replays' worth of work; give it more room than one decision.
// lobbyBodyLen is the 0x100b4 body length (from its id; the frame adds 4).
const lobbyBodyLen = 0x2d8

func (d *aiDriver) teamTimeout() time.Duration { return max(2*d.timeout, 10*time.Second) }

// teamRecords asks the AI for a team. It returns the four setup bodies (0x100ba + three 0x100d1) and, from
// ffc_replay 1.2 on, the simulator's own 0x100b4 lobby body (nil from 1.1, which sends only the four).
func (d *aiDriver) teamRecords(rows, kaseki [3]int, seed uint32) ([][]byte, []byte, error) {
	req := map[string]any{"op": "team", "side": botSide, "rows": rows[:], "kaseki": kaseki[:], "rank": 20,
		"formation": d.team.Formation, "name": d.name, "seed": seed, "team_skill": 1}
	// Batch 189: character names (bot_names.go). ffc_replay 1.8 keeps the characters the DS font can draw and cuts to the region's length.
	if d.names != nil {
		req["nicknames"] = []string{d.names[rows[0]], d.names[rows[1]], d.names[rows[2]]}
	}
	if d.jp {
		req["region"] = "JP"
	}
	lines, err := d.sim.Do(req, d.teamTimeout())
	if err != nil {
		return nil, nil, err
	}
	for _, l := range lines {
		if l.Type() != "team" {
			continue
		}
		msgs, _ := l["messages"].([]any)
		if len(msgs) != 4 && len(msgs) != 5 {
			break
		}
		var out [][]byte
		var lobby []byte
		for i, m := range msgs {
			mm, _ := m.(map[string]any)
			h, _ := mm["hex"].(string)
			b, err := hex.DecodeString(h)
			if i == 4 { // 1.2: the lobby preview, sent in the lobby only (never added with msg)
				if err != nil || len(b) != lobbyBodyLen || binary.LittleEndian.Uint32(b) != idTeam ||
					binary.LittleEndian.Uint32(b[4:]) != botSide {
					return nil, nil, errors.New("the AI's lobby team is not a side-1 0x100b4")
				}
				lobby = b
				continue
			}
			want, sideAt := uint32(idVivosaur), 8 // 0x100d1: side at +8; 0x100ba: side at +4
			if i == 0 {
				want, sideAt = idSetup, 4
			}
			if err != nil || len(b) < 12 || binary.LittleEndian.Uint32(b) != want || binary.LittleEndian.Uint32(b[sideAt:]) != botSide {
				return nil, nil, errors.New("the AI's team message is not a side-1 setup message")
			}
			if i == 0 && len(b) != 0x34 || i > 0 && len(b) != 0x78 {
				return nil, nil, fmt.Errorf("the AI's team message %d has length %#x", i, len(b))
			}
			if i > 0 {
				if c, ok := d.colours[rows[i-1]]; ok {
					c.paint(b)
				}
			}
			out = append(out, b)
		}
		return out, lobby, nil
	}
	return nil, nil, errors.New("the AI made no team")
}

// buildTeam makes the bot's setup messages and lobby preview for the match's team.
func (d *aiDriver) buildTeam() error {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	if !d.person {
		d.names, d.colours = newNames(d.five(), d.jp, rng), newColours(d.five(), rng)
	}
	setup, simLobby, err := d.teamRecords(d.team.Rows, d.team.Kaseki, rng.Uint32()|1)
	if err != nil {
		return err
	}
	more, _, err := d.teamRecords([3]int{d.extras[0].Row, d.extras[1].Row, d.team.Rows[0]},
		[3]int{d.extras[0].Kaseki, d.extras[1].Kaseki, d.team.Kaseki[0]}, 1)
	if err != nil {
		return err
	}
	recs := [5][]byte{setup[1][0x10:0x70], setup[2][0x10:0x70], setup[3][0x10:0x70], more[1][0x10:0x70], more[2][0x10:0x70]}
	rows := [5]int{d.team.Rows[0], d.team.Rows[1], d.team.Rows[2], d.extras[0].Row, d.extras[1].Row}
	lobby := buildLobbyTeam(simLobby, d.name, rows, recs)
	d.mu.Lock()
	d.setup, d.lobby, d.ready, d.picked = setup, lobby, true, d.team.Rows
	d.mu.Unlock()
	return nil
}

// buildLobbyTeam builds the bot's 0x100b4 frame: the bot's name, five rows and records on a base body. Batch 86: the
// base is the simulator's own 0x100b4 (ffc_replay 1.2: name, rank, three records, everything else 0, so no player's
// data) when it made one; only with 1.1 does it fall back to the template header from a recorded console.
func buildLobbyTeam(simBody []byte, name string, rows [5]int, recs [5][]byte) []byte {
	var b []byte
	if len(simBody) == lobbyBodyLen {
		b = make([]byte, 4, 4+lobbyBodyLen)
		b[0] = 1
		binary.LittleEndian.PutUint16(b[2:], uint16(4+lobbyBodyLen))
		b = append(b, simBody...)
	} else {
		b = botTeam() // frame: 4-byte frame header, then the body
	}
	body := b[4:]
	binary.LittleEndian.PutUint32(body[4:], botSide)
	for i := 0x08; i < 0x1a; i++ {
		body[i] = 0
	}
	for i, u := range utf16.Encode([]rune(name)) {
		if i >= 8 {
			break
		}
		binary.LittleEndian.PutUint16(body[0x08+2*i:], u)
	}
	for i, r := range rows {
		binary.LittleEndian.PutUint16(body[0xd4+4*i:], 1)
		binary.LittleEndian.PutUint16(body[0xd6+4*i:], uint16(r))
		copy(body[0xf8+0x60*i:0xf8+0x60*(i+1)], recs[i])
	}
	return b
}

// handle does op; a failure that need not end the match gets a second try.
func (d *aiDriver) handle(op aiOp) error {
	err := d.do(op)
	switch {
	case errors.Is(err, battlebot.ErrAIBusy): // batch 159: its process is fine
		d.askedAgain()
		return d.do(op)
	case err != nil && d.restart(err):
		return d.do(op)
	}
	return err
}

// aiFighting is how many bot matches are in a battle: only those share the thinking time (batch 158; before, one in a lobby counted).
var aiFighting atomic.Int32

func (d *aiDriver) fight(on bool) {
	if d.fighting.Swap(on) != on {
		if on {
			aiFighting.Add(1)
		} else {
			aiFighting.Add(-1)
		}
	}
}

// aiRestartWait: how long a new process may wait for the seat of the one it replaces.
const aiRestartWait = 3 * time.Second

// restart (batch 158) replaces a process that ended, hung or answered nonsense, once in a match, and tells the new one this battle
// so far. It keeps no other state, so the battle goes on.
func (d *aiDriver) restart(cause error) bool {
	d.mu.Lock()
	old, closed, again := d.sim, d.closed || d.err != "", d.restarted != ""
	if !closed && !again {
		d.restarted = cause.Error()
	}
	d.mu.Unlock()
	if closed || again {
		return false
	}
	logging.Warn("RELAY", "battle bot AI:", cause.Error()+"; starting a new process,", len(d.msgs), "messages")
	d.askedAgain()
	old.Close()
	sim, err := battlebot.StartSim()
	for end := time.Now().Add(aiRestartWait); errors.Is(err, battlebot.ErrSimFull) && time.Now().Before(end); { // the old one is still leaving
		time.Sleep(50 * time.Millisecond)
		sim, err = battlebot.StartSim()
	}
	if err != nil {
		logging.Warn("RELAY", "battle bot AI: no new process:", err.Error())
		return false
	}
	d.mu.Lock()
	d.sim, closed = sim, d.closed || d.err != ""
	d.mu.Unlock()
	if closed {
		sim.Close()
		return false
	}
	for _, m := range d.msgs {
		if err := d.tell(m); err != nil {
			logging.Warn("RELAY", "battle bot AI: the new process:", err.Error())
			return false
		}
	}
	d.askedAgain()
	return true
}

// tell gives the AI one message of the battle.
func (d *aiDriver) tell(op aiOp) error {
	lines, err := d.sim.Do(map[string]any{"op": "msg", "from": op.side, "hex": op.hex}, d.timeout)
	if err != nil {
		return err
	}
	for _, l := range lines {
		if l.Type() == "error" {
			return errors.New("the AI refused a message: " + l.Str("error"))
		}
	}
	if len(lines) == 0 || lines[0].Type() != "ok" {
		return errors.New("the AI did not take a message")
	}
	return nil
}

// summary is for the match record.
func (d *aiDriver) summary() *BotAI {
	d.mu.Lock()
	defer d.mu.Unlock()
	t := slices.Clone(d.times)
	slices.Sort(t)
	s := &BotAI{Decisions: d.decision, AskedAgain: d.asked, Restarted: d.restarted, Replaced: slices.Clone(d.replaced)}
	if len(t) > 0 {
		s.MedianMs, s.MaxMs = t[len(t)/2], t[len(t)-1]
	}
	return s
}

func (d *aiDriver) do(op aiOp) error {
	switch op.kind {
	case aiMsg:
		if err := d.tell(op); err != nil {
			return err
		}
		d.msgs = append(d.msgs, op)
	case aiReset:
		d.attacked = false
		if _, err := d.sim.Do(map[string]any{"op": "reset"}, d.timeout); err != nil {
			return err
		}
		d.msgs = nil
		d.battle++
	case aiPick:
		if op.trio != nil {
			d.ownPick(*op.trio)
			return nil
		}
		d.counterPick(op.host, op.opp)
		if !d.person {
			battlebot.Remember(op.host, op.opp) // batch 155: for the next battle
		}
	case aiLook:
		d.looking.Store(false)
		lines, err := d.sim.Do(map[string]any{"op": "state", "verbose": true}, d.timeout)
		if err != nil {
			return err
		}
		d.mu.Lock()
		d.seen = lines
		d.mu.Unlock()
	case aiClose:
		op.then()
		d.close()
	case aiEnd:
		// Not "state": that plays on by itself when the side to move can do nothing.
		lines, err := d.sim.Do(map[string]any{"op": "choose", "side": botSide, "level": "easy"}, d.timeout)
		if err != nil {
			return err
		}
		winner := -1 // not over
		for _, l := range lines {
			if l.Str("type") != "end" || l.Str("reason") == "recording_end" { // that one: the other side is to move
				continue
			}
			if l.Str("reason") != "ko" {
				return nil // a draw
			}
			winner = l.Int("winner")
		}
		op.told(winner)
	case aiLevel:
		d.mu.Lock()
		d.level, d.name = battlebot.LevelIn(op.host, op.tier), battlebot.SeatNameIn(op.host, op.bot, op.tier, d.jp)
		d.mu.Unlock()
	case aiTeam:
		d.mu.Lock()
		d.team, d.extras = op.team, op.extras
		d.mu.Unlock()
		if err := d.buildTeam(); err != nil {
			return err
		}
		d.mu.Lock()
		d.due--
		d.mu.Unlock()
	case aiChoose:
		start := time.Now()
		ask := map[string]any{"op": "choose", "side": botSide, "level": d.level,
			"time_ms": thinkTime(d.timeout, int(aiFighting.Load())).Milliseconds()}
		five := d.five()
		if p := battlebot.Policy(d.level, five[:]...); p != "" {
			ask["policy"] = p // batch 208: the level's own way to play in this tier; it goes before "level"
		}
		if d.person {
			ask["verbose"] = true // what happened, for the page
		}
		lines, err := d.sim.Do(ask, d.timeout)
		if err != nil {
			return err
		}
		a, err := parseChoose(lines, botSide)
		// Batch 122: on a busy host even the AI's quick move can come too late, and it answers an error. The process is
		// fine and keeps no state between questions, so ask again, for an easy move with all the time there is.
		for try := 1; errors.Is(err, errAI) && try <= aiRetries; try++ {
			again := "easy"
			if (d.level == battlebot.SeerLevel || battlebot.LadderOf(d.level) > 1) && try == 1 {
				again = battlebot.DefaultLevel // batch 200, 203: an ffc_replay before 1.22 or 1.23 does not know these levels
			}
			logging.Warn("RELAY", "battle bot", err.Error()+"; asking again for level", again)
			d.askedAgain()
			d.mu.Lock()
			d.asked++
			d.mu.Unlock()
			if lines, err = d.sim.Do(map[string]any{"op": "choose", "side": botSide, "level": again,
				"time_ms": thinkTime(d.timeout, 1).Milliseconds()}, d.timeout); err != nil {
				return err
			}
			a, err = parseChoose(lines, botSide)
		}
		if err != nil {
			return err
		}
		if note := aiTrouble(lines); note != "" {
			logging.Warn("RELAY", "battle bot AI:", note)
		}
		if a.how == onlyEndTurn {
			logging.Info("RELAY", "battle bot AI: no command left, it ends its turn")
		}
		if d.person {
			a.lines = lines // the person chooses; the rules the bot keeps to are not theirs
		} else if a, err = d.keepClause(a, lines); err != nil {
			return err
		}
		a.seq = op.seq
		d.mu.Lock()
		d.answer, d.lastMs = a, int(time.Since(start).Milliseconds())
		if len(d.times) < 5000 {
			d.times = append(d.times, d.lastMs)
		}
		d.decision++
		d.mu.Unlock()
	}
	return nil
}

// endsTurn reports whether a's last message ends the bot's turn.
func (a *aiAnswer) endsTurn() bool {
	return len(a.wires) > 0 && binary.LittleEndian.Uint32(a.wires[len(a.wires)-1]) == idEndTurn
}

// played notes what the bot does now: m (when attack is set) or a's end of the turn.
func (d *aiDriver) played(a *aiAnswer, m battlebot.Move, attack bool) *aiAnswer {
	switch {
	case a.endsTurn():
		d.attacked = false
	case attack && (battlebot.Damaging(m) || battlebot.Charges(m)):
		d.attacked = true
	}
	return a
}

// attackFirst (batch 155): the AI wants to end a turn in which the bot has not attacked, although it could. The normal level's
// damaging attack is played instead, when it has one.
func (d *aiDriver) attackFirst(a *aiAnswer, lines []Line, opp map[int]bool, check func(battlebot.Move) string) (*aiAnswer, error) {
	conf := ffcmatch.GetConfig()
	if !d.attackRules.Load() || d.attacked || d.level == "normal" || !battlebot.CanDamage(battlebot.LegalMoves(lines, botSide), opp, conf.BattleBotClauseOff) {
		return d.played(a, battlebot.Move{}, false), nil
	}
	ls, err := d.sim.Do(map[string]any{"op": "choose", "side": botSide, "level": "normal", "time_ms": clauseThinkTime.Milliseconds()}, d.timeout)
	if err != nil {
		return nil, err
	}
	if b, err := parseChoose(ls, botSide); err == nil && len(b.wires) > 0 {
		if m, attack := battlebot.ChosenMove(ls); attack && battlebot.Damaging(m) && check(m) == "" {
			logging.Info("RELAY", "battle bot attacks before it ends its turn: attack", aurora.Cyan(m.Attack))
			b.stalled = a.stalled
			return d.played(b, m, true), nil
		}
	}
	return d.played(a, battlebot.Move{}, false), nil
}

// keepClause (batch 115) replaces an attack that would break the tournament's confusion clause, or (batch 117, 153) a boost
// wasted on a dying vivosaur or a cure with nothing to cure: by what a weaker level
// of the AI would do (it answers at once), else by the legal attack that spends most FP, else the bot ends its turn.
func (d *aiDriver) keepClause(a *aiAnswer, lines []Line) (*aiAnswer, error) {
	if len(a.wires) == 0 {
		return a, nil
	}
	m, isAttack := battlebot.ChosenMove(lines)
	opp, ok := battlebot.Opponents(lines, botSide)
	if !ok || !isAttack && !a.endsTurn() {
		return d.played(a, m, isAttack), nil
	}
	own, clauseOff := battlebot.OwnTeam(lines, botSide), ffcmatch.GetConfig().BattleBotClauseOff
	rule, statusRule := "keeps the confusion clause", false
	check := func(m battlebot.Move) (why string) {
		if !clauseOff {
			why = battlebot.ClauseBreach(m, opp)
		}
		if weak := battlebot.LadderOf(d.level); weak == 0 || weak == battlebot.LadderLevels { // batch 203: a weaker level may waste a move
			if why == "" {
				why = battlebot.WastedBoost(m, own)
			}
			if why == "" {
				why = battlebot.WastedCure(m, own)
			}
		}
		if why == "" && statusRule {
			why = battlebot.StatusOnly(m, opp)
		}
		return why
	}
	statusRule = d.attackRules.Load() && battlebot.CanDamage(battlebot.LegalMoves(lines, botSide), opp, clauseOff)
	if !isAttack {
		return d.attackFirst(a, lines, opp, check)
	}
	why := check(m)
	if why == "" {
		return d.played(a, m, true), nil
	}
	needDamage := false
	if clauseOff || battlebot.ClauseBreach(m, opp) == "" {
		rule = "skips a wasted move"
		if needDamage = statusRule && battlebot.StatusOnly(m, opp) != ""; needDamage {
			rule = "attacks instead of a status move"
		}
	}
	instead := func(what string) {
		d.mu.Lock()
		if len(d.replaced) < 200 {
			d.replaced = append(d.replaced, fmt.Sprintf("battle %d: attack %d (%s), %s", d.battle+1, m.Attack, why, what))
		}
		d.mu.Unlock()
		logging.Info("RELAY", "battle bot "+rule+": not attack", aurora.Cyan(m.Attack), "("+why+"),", what)
	}
	// Weaker levels answer at once. An attack of theirs that is allowed comes first, then an attack from the list, and only then a
	// rotation or an end turn of theirs: the AI wanted to spend FP here, so an empty turn is the last choice.
	var other *aiAnswer
	otherLevel := ""
	for _, level := range []string{"normal", "easy"} {
		if level == d.level {
			continue
		}
		ls, err := d.sim.Do(map[string]any{"op": "choose", "side": botSide, "level": level, "time_ms": clauseThinkTime.Milliseconds()}, d.timeout)
		if err != nil {
			return nil, err
		}
		b, err := parseChoose(ls, botSide)
		if err != nil || len(b.wires) == 0 {
			continue
		}
		b.stalled = a.stalled
		o, attack := battlebot.ChosenMove(ls)
		if attack && check(o) == "" && (!needDamage || battlebot.Damaging(o)) {
			instead("the " + level + " level's move instead: attack " + strconv.Itoa(o.Attack))
			return d.played(b, o, true), nil
		}
		if !attack && other == nil {
			other, otherLevel = b, level
		}
	}
	b := *a
	if o, found := battlebot.OtherMove(battlebot.LegalMoves(lines, botSide), opp); found && rule != "skips a wasted move" {
		instead("another attack instead: " + strconv.Itoa(o.Attack))
		b.wires = [][]byte{battlebot.AttackMessage(o)}
		d.played(&b, o, true)
	} else if other != nil {
		instead("no attack: the " + otherLevel + " level's move instead")
		return d.played(other, battlebot.Move{}, false), nil
	} else {
		instead("it ends its turn")
		b.wires = [][]byte{binary.LittleEndian.AppendUint32(nil, idEndTurn)}
		d.attacked = false
	}
	return &b, nil
}

// clauseThinkTime is the time_ms of that question; the weaker levels answer in about 0.1 s.
const clauseThinkTime = 500 * time.Millisecond

// thinkTime is the time_ms of a choose (ffc_replay 1.12; older versions ignore it): the search stops at half of it, and
// past all of it the AI answers with a quick move instead. It leaves room for that before timeout, when the bot gives
// up. With several bot matches at once each move gets less, since they take turns on the one AI slot.
func thinkTime(timeout time.Duration, matches int) time.Duration {
	t := timeout * 5 / 8
	if matches > 1 {
		t = min(t, crowdedThinkTime)
	}
	return max(t, 500*time.Millisecond) // the least it takes
}

const crowdedThinkTime = 2 * time.Second

// aiTrouble says when an answer was not the search's own choice ("" when it was).
func aiTrouble(lines []Line) string {
	for _, l := range lines {
		if l.Type() == "warning" {
			return "the search failed, a quick move instead: " + fmt.Sprint(map[string]any(l))
		}
		if l.Type() == "bot_done" && l.Str("how") == "fallback_end_turn" {
			return "no move found, it ends its turn"
		}
	}
	return ""
}

// errAI: the AI process answered, but with an error instead of a move.
var errAI = errors.New("AI error")

// aiRetries: how often a choose that ended in errAI is asked again before the bot gives up.
const aiRetries = 2

// onlyEndTurn is the how of an answer in which the AI named no command because none was left.
const onlyEndTurn = "only_end_turn"

// wireIDs are the messages a choose answer may tell the bot to send.
var wireIDs = map[uint32]int{idAction2: 0x1c, idAction: 0x18, idEndTurn: 0x04}

// parseChoose reads a choose answer for side.
func parseChoose(lines []Line, side int) (*aiAnswer, error) {
	a := &aiAnswer{waiting: -1, winner: -1}
	canOnlyPass := false
	for _, l := range lines {
		switch l.Type() {
		case "legal":
			cs, ok := l["commands"].([]any)
			pass, _ := l["pass"].(bool)
			canOnlyPass = ok && len(cs) == 0 && pass && l.Int("side") == side
		case "error":
			return nil, fmt.Errorf("%w: %s", errAI, l.Str("error"))
		case "wire":
			b, err := hex.DecodeString(l.Str("hex"))
			if err != nil || len(b) < 4 {
				return nil, errors.New("the AI's wire message is not hex")
			}
			id := binary.LittleEndian.Uint32(b)
			n, ok := wireIDs[id]
			if !ok || len(b) != n {
				return nil, fmt.Errorf("the AI wants to send %#x (%d bytes)", id, len(b))
			}
			if want, err := strconv.ParseUint(l.Str("id"), 0, 32); err != nil || uint32(want) != id {
				return nil, errors.New("the AI's wire id does not match its bytes")
			}
			a.wires = append(a.wires, b)
		case "end":
			switch r := l.Str("reason"); r {
			case "recording_end":
				a.end, a.waiting = "turn", l.Int("waiting_side")
			case "ko", "draw":
				a.end, a.winner = r, l.Int("winner")
			default:
				return nil, errors.New("the AI ended with " + r)
			}
		case "bot_done":
			a.how = l.Str("how")
			a.stalled, _ = l["stalled"].(bool) // on bot_done even when the AI made no decision; absent before 1.11
		}
	}
	switch {
	case len(a.wires) > 0 && a.end != "":
		return nil, errors.New("the AI answered both a command and an end")
	case len(a.wires) > 2:
		return nil, errors.New("the AI answered more than two messages")
	case len(a.wires) > 0:
		for i, w := range a.wires {
			id := binary.LittleEndian.Uint32(w)
			if id == idEndTurn && i != len(a.wires)-1 {
				return nil, errors.New("the AI ends its turn before its last message")
			}
		}
		return a, nil
	case a.end == "turn" && a.waiting == side && canOnlyPass:
		// Batch 128: side is to move, has no command left and the AI names none (ffc_replay 1.13 and 1.14, seen once in a test
		// battle after the last attack it could pay for). All it can do is end its turn.
		return &aiAnswer{wires: [][]byte{binary.LittleEndian.AppendUint32(nil, idEndTurn)}, waiting: -1, winner: -1,
			how: onlyEndTurn, stalled: a.stalled}, nil
	case a.end == "turn" && (a.waiting != 1-side):
		return nil, fmt.Errorf("the AI says side %d is to move but gives no command", a.waiting)
	case a.end == "":
		return nil, errors.New("the AI answered neither a command nor an end")
	}
	return a, nil
}

// Line is battlebot.Line (short name for this file).
type Line = battlebot.Line

func (d *aiDriver) queue(op aiOp) {
	select {
	case d.ops <- op:
	default:
		d.fail("the AI is too far behind")
	}
}

// simRotation: ffc_replay takes turns of 1-3 steps only. A console may turn 4 or 5 the long way round; the short way the
// other way round ends in the same position, and the cost word stays (batch 121).
func simRotation(body []byte) []byte {
	if len(body) != 28 || word(body, 0) != idAction2 || word(body, 0x0c) > 1 || word(body, 0x14) < 4 || word(body, 0x14) > 5 {
		return body
	}
	b := append([]byte(nil), body...)
	binary.LittleEndian.PutUint32(b[0x0c:], 1-word(body, 0x0c))
	binary.LittleEndian.PutUint32(b[0x14:], 6-word(body, 0x14))
	return b
}

// msg adds one game message (body from the id on) to the AI's battle log. side: 0 = host, 1 = bot.
func (d *aiDriver) msg(side int, body []byte) {
	d.queue(aiOp{kind: aiMsg, side: side, hex: hex.EncodeToString(simRotation(body))})
}

// newTeam makes the driver build another team, for the next battle; teamReady waits for it.
func (d *aiDriver) newTeam(team battlebot.Team, extras [2]battlebot.Extra) {
	d.mu.Lock()
	d.ready = false
	d.due++
	d.mu.Unlock()
	d.queue(aiOp{kind: aiTeam, team: team, extras: extras})
}

// whoWon tells the winning side of a battle that has just ended, once the AI has gone through it: -1 = no knockout, the battle was still
// going on. Not called after a draw, or if the AI cannot say.
func (d *aiDriver) whoWon(told func(winner int)) { d.queue(aiOp{kind: aiEnd, told: told}) }

// become gives the bot the level and the name host now meets in tier; newTeam follows. They are looked up in the queue, after the result of the last
// battle (whoWon), so that a rematch in the same connection never misses it.
func (d *aiDriver) become(host, bot uint32, tier string) {
	d.queue(aiOp{kind: aiLevel, host: host, bot: bot, tier: tier})
}

// levelNow is the level the bot plays at.
func (d *aiDriver) levelNow() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.level
}

func (d *aiDriver) reset() {
	d.mu.Lock()
	d.seq++ // an answer still coming for the last battle is dropped
	d.answer, d.askedAt, d.seen = nil, time.Time{}, nil
	d.mu.Unlock()
	d.queue(aiOp{kind: aiReset})
}

// choose asks for the bot's next command; the answer comes through take. Earlier unanswered asks are superseded.
func (d *aiDriver) choose() {
	d.mu.Lock()
	d.seq++
	seq := d.seq
	d.answer, d.seen = nil, nil
	d.askedAt = time.Now()
	d.mu.Unlock()
	d.queue(aiOp{kind: aiChoose, seq: seq})
}

// askedAgain starts the waiting time of the outstanding choose again.
func (d *aiDriver) askedAgain() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.askedAt.IsZero() {
		d.askedAt = time.Now()
	}
}

// pending reports whether a choose is outstanding, and since when.
func (d *aiDriver) pending() (bool, time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.askedAt.IsZero(), d.askedAt
}

// take returns the answer to the latest choose once it is there (once).
func (d *aiDriver) take() *aiAnswer {
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.answer
	if a == nil || a.seq != d.seq {
		return nil
	}
	d.answer, d.askedAt = nil, time.Time{}
	return a
}

// teamReady returns the lobby frame and the setup bodies once built; setupOK is false while a counter-pick for the
// current lobby is still being made.
func (d *aiDriver) teamReady() (lobby []byte, setup [][]byte, ok, setupOK bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ok = d.ready && d.due == 0
	return d.lobby, d.setup, ok, ok && !d.picking
}

// pick queues a counter-pick against the host's lobby preview rows. The setup is held until it is made.
func (d *aiDriver) pick(host uint32, opp [5]int) {
	d.mu.Lock()
	d.picking = true
	d.mu.Unlock()
	d.queue(aiOp{kind: aiPick, opp: opp, host: host})
}

// counterPick picks the bot's three of its five against the host's five (battlebot.CounterPick: the trio model's
// Nash mix, sampled) and rebuilds the setup for them. Any failure keeps the setup already built (the pool team's own
// three) and is only logged: a missing model never ends a match.
func (d *aiDriver) counterPick(host uint32, opp [5]int) {
	defer func() {
		d.mu.Lock()
		d.picking = false
		d.mu.Unlock()
	}()
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	if !battlebot.Adapts(host, opp, rng) { // batch 205
		d.setPickNote("the team's usual three: a low level does not always pick")
		return
	}
	mine := d.five()
	trio, note, err := battlebot.CounterPick(host, mine, opp, rng)
	if err != nil {
		d.setPickNote("kept the pool team's three: " + err.Error())
		return
	}
	trio = battlebot.Place(d.team.Order(trio)) // the best starter of the picked three goes into the attack zone (batches 114 and 205)
	d.mu.Lock()
	same := trio == d.picked
	d.mu.Unlock()
	if same {
		d.setPickNote(note)
		return
	}
	var kaseki [3]int
	for i, r := range trio {
		kaseki[i] = d.kasekiOf(r)
	}
	setup, _, err := d.teamRecords(trio, kaseki, uint32(time.Now().UnixNano())|1)
	if err != nil {
		d.setPickNote("kept the previous three: the AI did not build the picked team: " + err.Error())
		return
	}
	d.mu.Lock()
	d.setup, d.picked, d.pickNote = setup, trio, note
	d.mu.Unlock()
}

// ownPick builds the setup for the three the person chose, in their order.
func (d *aiDriver) ownPick(at [3]int) {
	five := d.five()
	var trio, kaseki [3]int
	for i, k := range at {
		trio[i] = five[k]
		kaseki[i] = d.kasekiOf(five[k])
	}
	setup, _, err := d.teamRecords(trio, kaseki, uint32(time.Now().UnixNano())|1)
	d.mu.Lock()
	if err == nil {
		d.setup, d.picked, d.pickNote = setup, trio, "the person's own three"
	}
	d.picking = false
	d.mu.Unlock()
	if err != nil {
		d.fail("the picked team was not built: " + err.Error())
	}
}

// holdPick keeps the setup back until pick or own.
func (d *aiDriver) holdPick() {
	d.mu.Lock()
	d.picking = true
	d.mu.Unlock()
}

// own queues the person's pick.
func (d *aiDriver) own(at [3]int) { d.queue(aiOp{kind: aiPick, trio: &at}) }

// look asks for the battle as it stands; the answer comes through sight.
func (d *aiDriver) look() {
	if !d.looking.Swap(true) {
		d.queue(aiOp{kind: aiLook})
	}
}

// sight returns the answer to the latest look (once), nil = none.
func (d *aiDriver) sight() []Line {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.seen
	d.seen = nil
	return l
}

func (d *aiDriver) setPickNote(n string) {
	d.mu.Lock()
	d.pickNote = n
	d.mu.Unlock()
}

// five is the bot's five lobby rows in lobby order (the pool team's three, then the bench).
func (d *aiDriver) five() [5]int {
	return [5]int{d.team.Rows[0], d.team.Rows[1], d.team.Rows[2], d.extras[0].Row, d.extras[1].Row}
}

func (d *aiDriver) kasekiOf(row int) int {
	for i, r := range d.team.Rows {
		if r == row {
			return d.team.Kaseki[i]
		}
	}
	for _, e := range d.extras {
		if e.Row == row {
			return e.Kaseki
		}
	}
	return 904
}

// lastPick returns the fielded three and how they were picked.
func (d *aiDriver) lastPick() ([3]int, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.picked, d.pickNote
}

// closedNow: the driver has been stopped.
func (d *aiDriver) closedNow() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// closeAfter closes it once it has done what is queued, three seconds from now at the latest (it may be thinking). then is called after the first.
func (d *aiDriver) closeAfter(then func()) {
	d.queue(aiOp{kind: aiClose, then: then})
	time.AfterFunc(3*time.Second, d.close)
}

// close stops the driver and kills the process.
func (d *aiDriver) close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	d.fight(false)
	sim := d.sim
	n, ms := d.decision, d.lastMs
	d.mu.Unlock()
	close(d.quit)
	if sim != nil {
		sim.Close()
	}
	logging.Info("RELAY", "battle bot AI stopped after", aurora.Cyan(n), "decisions (last", aurora.Cyan(ms), "ms)")
}
