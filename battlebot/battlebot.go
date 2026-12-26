// Package battlebot is the bookkeeping for the server's battle bot (batch 83, proof of concept; batch 84: AI
// processes, sim.go, and the team pool, teams.go): which profile ids are bots, the cap on concurrent bot matches, and
// each match's progress from the bot's RESERVATION to the end of the session. It has no network code; gpcm (friends, status, RESERVATION / RESV_OK), qr2 (the NATNEG cookie),
// natneg (CONNECT pointing the console at the relay) and relay (the bot itself, relay/bot.go) drive it.
//
// The flow (FEASIBILITY.md, ops 2026-12-21): the player adds a bot's friend code; at its next login the DS sends
// addbuddy and gpcm makes the bot a mutual friend that is online. When the player hosts a friend battle (GP status
// 6), gpcm reserves a seat in the bot's name (RESERVATION over GP, as a guest's DS does); the DS answers RESV_OK;
// the server pushes a NATNEG cookie to the host's QR2 session as the guest's DS would; natneg answers the host's
// INIT with a CONNECT that points at the relay; the host connects to the relay with GT2 and the relay plays the
// guest side. Everything sent to the console is standard protocol; no code ever goes to a console.
//
// Switched by ffcmatch config (battle_bot, battle_bot_profiles, ...), off by default and read live.
package battlebot

import (
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Bot profile ids must come from a range no player can ever hold: since batch 14 no login, restore or profile
// update creates a profile at 999000000 or above, and 999100000..999199999 are the one-time /link challenge ids.
const (
	MinBotPID = 999000000
	MaxBotPID = 999099999
)

// ValidBotPID reports whether pid may be configured as a bot.
func ValidBotPID(pid uint32) bool { return pid >= MinBotPID && pid <= MaxBotPID }

// Name is the bot's default name in its status and in its team messages (at most 8 characters: the game's name
// fields). battle_bot_name overrides it (BotName). Never a player's name.
const Name = "FFC Bot"

// BotName is the effective bot name: battle_bot_name if it is printable ASCII (cut to 8 characters), else Name.
func BotName() string {
	n := ffcmatch.GetConfig().BattleBotName
	if n == "" {
		return Name
	}
	for _, r := range n {
		if r < 0x20 || r > 0x7e || r == '|' || r == '\\' || r == '=' || r == ':' {
			return Name // would break the GP status string or the game's name field
		}
	}
	if len(n) > 8 {
		n = n[:8]
	}
	return n
}

// BotNameFor: the bot's name for a console of this game version. The Japanese game holds 4 characters (batch 111).
func BotNameFor(jp bool) string {
	name := []rune(BotName())
	if jp && len(name) > 4 {
		name = name[:4]
	}
	return strings.TrimSpace(string(name))
}

// AI levels of the serve mode. "boss" exists in the simulator but is slow and no stronger than hard (owner,
// 2026-12-21): it is played as hard.
var levels = map[string]bool{"easy": true, "normal": true, "hard": true}

// DefaultLevel is the level when battle_bot_level is unset.
const DefaultLevel = "hard"

var levelWarned sync.Map // bad battle_bot_level values already logged

// Level is the effective battle_bot_level for every bot match.
func Level() string {
	return levelOf(ffcmatch.GetConfig().BattleBotLevel)
}

func levelOf(v string) string {
	if v == "" {
		return DefaultLevel
	}
	if levels[v] {
		return v
	}
	if _, seen := levelWarned.LoadOrStore(v, true); !seen {
		logging.Warn("BATTLEBOT", "battle_bot_level", v, "is not easy, normal or hard; playing hard")
	}
	return DefaultLevel
}

// Ready reports why the bot cannot play right now ("" = it can): the AI binary and its pack must exist and the team
// pool must load. Checked before the bot reserves a seat, so a missing file never strands a player.
func Ready() string {
	c := ffcmatch.GetConfig()
	if st, err := os.Stat(c.BattleBotSimPath()); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
		return "the AI binary is missing"
	}
	if st, err := os.Stat(c.BattleBotPackPath()); err != nil || st.IsDir() {
		return "the AI data pack is missing"
	}
	if _, err := Pool(); err != nil {
		return "the team pool does not load"
	}
	return ""
}

// AnyoneBot is the bot id that plays Battle with Anyone: the first valid id of battle_bot_profiles (0 if none).
func AnyoneBot() uint32 {
	for _, b := range ffcmatch.GetConfig().BattleBotProfiles {
		if ValidBotPID(b) {
			return b
		}
	}
	return 0
}

// Listed reports whether pid is in battle_bot_profiles (a valid bot id), whether or not the switch is on. Used to keep
// any result against a bot out of ranked even after the feature is switched off.
func Listed(pid uint32) bool {
	if !ValidBotPID(pid) {
		return false
	}
	for _, b := range ffcmatch.GetConfig().BattleBotProfiles {
		if b == pid {
			return true
		}
	}
	return false
}

// On reports whether the battle bot is switched on with at least one valid bot id.
func On() bool {
	c := ffcmatch.GetConfig()
	if !c.BattleBot {
		return false
	}
	for _, b := range c.BattleBotProfiles {
		if ValidBotPID(b) {
			return true
		}
	}
	return false
}

// IsBot reports whether pid is an active bot: the switch is on and pid is a listed, valid bot id.
func IsBot(pid uint32) bool { return ffcmatch.GetConfig().BattleBot && Listed(pid) }

// State is how far a bot match has got.
type State int

const (
	Reserving   State = iota // RESERVATION sent in the bot's name, waiting for RESV_OK
	Negotiating              // RESV_OK received, NATNEG cookie pushed, waiting for the console to connect
	Playing                  // the console is connected to the relay
	Ended
)

func (s State) String() string {
	switch s {
	case Reserving:
		return "reserving"
	case Negotiating:
		return "negotiating"
	case Playing:
		return "playing"
	}
	return "ended"
}

// Match is one bot session with one host console.
type Match struct {
	Host, Bot uint32
	Started   time.Time
	Anyone    bool // batch 84: a Battle with Anyone match (else a friend battle)

	state     State
	stateAt   time.Time
	cookie    uint32
	hostIP    net.IP
	resvCheck uint32
	why       string
	played    bool    // the console connected
	person    *Person // batch 173: who plays the seat from the browser, nil = the battle bot
}

var (
	ErrOff      = errors.New("battle bot is off or not a bot id")
	ErrBusy     = errors.New("host already has a bot match")
	ErrNotHost  = errors.New("host is not on battle_bot_hosts")
	ErrFull     = errors.New("all bot seats are taken")
	ErrCooldown = errors.New("host's last bot match ended moments ago")
)

// Timeouts for the stages before the console connects. vars so tests can shrink them.
var (
	ReserveTTL   = 45 * time.Second // RESV_OK never came (the bot resends RESERVATION every 3 s meanwhile)
	NegotiateTTL = 90 * time.Second // the console never connected to the relay after RESV_OK
	Cooldown     = 5 * time.Second  // after a match with a host ends (its console says "hosting" once more for up to 3 s)
	Now          = time.Now
)

var (
	mu       sync.Mutex
	byHost   = map[uint32]*Match{}
	byCookie = map[uint32]*Match{}
	lastEnd  = map[uint32]time.Time{}
)

// sweepLocked ends matches stuck before the console connected. Under mu.
func sweepLocked(now time.Time) {
	for _, m := range byHost {
		switch {
		case m.state == Reserving && now.Sub(m.stateAt) > ReserveTTL:
			endLocked(m, "no RESV_OK", now)
		case m.state == Negotiating && now.Sub(m.stateAt) > NegotiateTTL:
			endLocked(m, "console never connected", now)
		}
	}
	if len(lastEnd) > 4096 {
		for h, t := range lastEnd {
			if now.Sub(t) > Cooldown {
				delete(lastEnd, h)
			}
		}
	}
}

// Begin claims a bot seat for host. It fails when the bot is off or bot is not an active bot, when host already has
// a bot match (or just finished one), or when battle_bot_max matches are running.
func Begin(host, bot uint32) (*Match, error) { return begin(host, bot, false) }

// BeginAnyone is Begin for a Battle with Anyone searcher (batch 84).
func BeginAnyone(host, bot uint32) (*Match, error) { return begin(host, bot, true) }

// Mode is "anyone" or "friend".
func (m *Match) Mode() string {
	if m.person != nil {
		return "browser"
	}
	if m.Anyone {
		return "anyone"
	}
	return "friend"
}

func begin(host, bot uint32, anyone bool) (*Match, error) {
	browser := !anyone && IsBrowser(bot)
	if !browser && !IsBot(bot) || host == 0 || host == bot {
		return nil, ErrOff
	}
	if hosts := ffcmatch.GetConfig().BattleBotHosts; len(hosts) > 0 && !browser {
		allowed := false
		for _, h := range hosts {
			if h == host {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, ErrNotHost
		}
	}
	if ok, _ := AIReady(); !ok {
		return nil, ErrAINotReady // batch 90: a bot whose AI cannot start never takes a player's reservation
	}
	limit := ffcmatch.GetConfig().BattleBotLimit()
	now := Now()
	mu.Lock()
	defer mu.Unlock()
	sweepLocked(now)
	if byHost[host] != nil {
		return nil, ErrBusy
	}
	if t, ok := lastEnd[host]; ok && now.Sub(t) < Cooldown {
		return nil, ErrCooldown
	}
	var person *Person
	if browser {
		if person = PersonOf(bot); person == nil {
			return nil, ErrNoPerson
		}
	}
	if len(byHost) >= limit || browser && browserMemoryShort() {
		if person != nil {
			person.SetNote("The server is busy. Your battle starts when a place is free.")
		}
		return nil, ErrFull
	}
	if person != nil && !person.begin() {
		return nil, ErrNoPerson // that person plays someone else now
	}
	m := &Match{Host: host, Bot: bot, Started: now, state: Reserving, stateAt: now, Anyone: anyone, person: person}
	byHost[host] = m
	logging.Notice("BATTLEBOT", seatWord(bot), aurora.Cyan(bot), "reserving a seat with host", aurora.Cyan(host), "("+m.Mode()+") - active", aurora.Cyan(len(byHost)))
	return m, nil
}

// ByHost returns host's live bot match, or nil.
func ByHost(host uint32) *Match {
	mu.Lock()
	defer mu.Unlock()
	sweepLocked(Now())
	return byHost[host]
}

// ByCookie returns the bot match negotiating with this NATNEG cookie, or nil.
func ByCookie(cookie uint32) *Match {
	mu.Lock()
	defer mu.Unlock()
	sweepLocked(Now())
	m := byCookie[cookie]
	if m == nil || m.state != Negotiating {
		return nil
	}
	return m
}

// PlayingHosts is how many players are connected to the bot now.
func PlayingHosts() (n int) {
	mu.Lock()
	defer mu.Unlock()
	for _, m := range byHost {
		if m.state == Playing {
			n++
		}
	}
	return n
}

// PlayingWithBot are the players connected to the bot now.
func PlayingWithBot() map[uint32]bool {
	mu.Lock()
	defer mu.Unlock()
	out := map[uint32]bool{}
	for host, m := range byHost {
		if m.state == Playing {
			out[host] = true
		}
	}
	return out
}

// Active is the number of bot matches not yet ended.
func Active() int {
	mu.Lock()
	defer mu.Unlock()
	sweepLocked(Now())
	return len(byHost)
}

// Person is who plays the seat from the browser (nil: the battle bot).
func (m *Match) Person() *Person { return m.person }

// State returns the match's stage.
func (m *Match) State() State {
	mu.Lock()
	defer mu.Unlock()
	return m.state
}

// Ended reports whether the match is over.
func (m *Match) Ended() bool { return m.State() == Ended }

// Played reports whether the console ever connected.
func (m *Match) Played() bool {
	mu.Lock()
	defer mu.Unlock()
	return m.played
}

// Why is the reason the match ended ("" while live).
func (m *Match) Why() string {
	mu.Lock()
	defer mu.Unlock()
	return m.why
}

// SetResvCheck remembers the check value sent in the bot's RESERVATION (the same one on every resend).
func (m *Match) SetResvCheck(v uint32) {
	mu.Lock()
	m.resvCheck = v
	mu.Unlock()
}

// ResvCheck is the check value of the bot's RESERVATION.
func (m *Match) ResvCheck() uint32 {
	mu.Lock()
	defer mu.Unlock()
	return m.resvCheck
}

// Negotiate moves a reserving match on once the host answered RESV_OK: cookie is the NATNEG cookie the server pushes
// to the host, hostIP the host's public IP (only that console may use the cookie). Returns false if the match is not
// reserving any more, or the cookie is already taken.
func (m *Match) Negotiate(cookie uint32, hostIP net.IP) bool {
	mu.Lock()
	defer mu.Unlock()
	if m.state != Reserving || byCookie[cookie] != nil {
		return false
	}
	m.state, m.stateAt, m.cookie, m.hostIP = Negotiating, Now(), cookie, append(net.IP(nil), hostIP...)
	byCookie[cookie] = m
	return true
}

// HostIP is the host's public IP recorded at RESV_OK.
func (m *Match) HostIP() net.IP {
	mu.Lock()
	defer mu.Unlock()
	return m.hostIP
}

// Cookie is the NATNEG cookie of the match (0 before RESV_OK).
func (m *Match) Cookie() uint32 {
	mu.Lock()
	defer mu.Unlock()
	return m.cookie
}

// anyoneHook is told when a Battle with Anyone match against the bot starts and ends (batch 147; called under mu).
var anyoneHook func(host, bot uint32, playing bool)

// SetAnyoneHook installs it (gpcm, at start). f must not call back into this package.
func SetAnyoneHook(f func(host, bot uint32, playing bool)) {
	mu.Lock()
	anyoneHook = f
	mu.Unlock()
}

// Connected marks the console connected to the relay. The match then lives until the relay ends it.
func (m *Match) Connected() {
	mu.Lock()
	defer mu.Unlock()
	if m.state == Negotiating || m.state == Reserving {
		m.state, m.stateAt, m.played = Playing, Now(), true
		if m.Anyone && anyoneHook != nil {
			anyoneHook(m.Host, m.Bot, true)
		}
		if m.cookie != 0 && byCookie[m.cookie] == m {
			delete(byCookie, m.cookie) // the cookie has done its job
		}
	}
}

// End finishes the match and frees its seat. Safe to call more than once.
func (m *Match) End(why string) {
	mu.Lock()
	defer mu.Unlock()
	endLocked(m, why, Now())
}

func endLocked(m *Match, why string, now time.Time) {
	if m.state == Ended {
		return
	}
	was := m.state
	m.state, m.stateAt, m.why = Ended, now, why
	if m.Anyone && was == Playing && anyoneHook != nil {
		anyoneHook(m.Host, m.Bot, false)
	}
	if m.person != nil {
		note := "" // the one the relay left
		if was != Playing {
			note = "The DS did not connect. It can try again."
		}
		m.person.matchOver(note)
	}
	if byHost[m.Host] == m {
		delete(byHost, m.Host)
		lastEnd[m.Host] = now
	}
	if m.cookie != 0 && byCookie[m.cookie] == m {
		delete(byCookie, m.cookie)
	}
	logging.Notice("BATTLEBOT", seatWord(m.Bot), aurora.Cyan(m.Bot), m.Mode(), "match with host", aurora.Cyan(m.Host), "ended while", was.String()+":", why,
		"after", now.Sub(m.Started).Round(time.Second).String())
}

// ResetForTest clears every match (tests only).
func ResetForTest() {
	SelfTestStateForTest(true)
	ResetRoomsForTest()
	mu.Lock()
	byHost, byCookie, lastEnd = map[uint32]*Match{}, map[uint32]*Match{}, map[uint32]time.Time{}
	mu.Unlock()
}
