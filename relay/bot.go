package relay

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/rand"
	"net"
	"strconv"
	"strings"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/logging"
	"wwfc/relay/gt2"
	"wwfc/relay/xplay"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 83: the battle bot (proof of concept). For a bot match the relay has one real console, the host (side 0,
// which connects to the relay as in every relayed match), and plays the guest (side 1) itself: instead of forwarding
// the host's messages to a second console, it hands them to this state machine, and the bot's own messages go back
// through the same GT2/DWC send path the relay uses for a forwarded message. No second console is ever dialled.
//
// Batch 84: the bot fields a random team of the pool (battlebot.PickTeam) and plays with the simulator's AI (serve
// mode, bot_ai.go): every setup and battle message from both sides goes into the AI's battle log, and on each of the
// bot's commands it sends exactly the bytes the AI chose. The AI also says whose turn it is. Message order, from the
// relay records of real friend battles and the decomp (artifact 1v2ZS7HnV1vgmh9Fr8iVkq):
//
//	DWC: host kind 2 -> bot kind 3 (u32: its half round trip in ms; a small value) -> host kind 4. Then both sides
//	     send the game keepalive 01 01 04 00 about every 533 ms (the DS drops a link after 20 s with nothing received).
//	lobby: 0x100b3 (+8 rank) -> 0x100b4 team -> 0x100b1 go. The bot answers each only after the host's (decomp: a
//	     0x100b4 or 0x100b1 sent too early is lost and the DS hangs).
//	start: host 0x100e6 + 0x100ba + 3x 0x100d1 -> bot 0x100ba + 3x 0x100d1 (fresh seed) -> 0x100b6 both.
//	each command: 0x100b9 from both (the bot answers the host's); then the side whose command it is sends 0x100e3(01)
//	     and an action (0x100c9 / 0x100d7) or 0x100e4 end turn; after an 0x100e4 the other side sends 0x100e3(00).
//	     Who moves first is decided in the consoles' lockstep sim; the bot asks its AI (which runs the same battle
//	     code) after both setups, and after each host 0x100e4. An AI answer of 0x100c9 + 0x100d7 is two commands:
//	     one message per 0x100b9.
//	end: 0x100e5. A give-up comes from the side that gives up only; a knockout from both (the bot echoes it).
//	after: 0x100b2 {side, u8 1 = rematch / 0 = quit}, each side once, and once more when both chose rematch; then
//	     back to 0x100b4. To quit the bot sends 0x100b2 0, then closes the GT2 connection.
//
// Anything unexpected ends the session cleanly (0x100e5 give-up during a battle, then quit; or a GT2 Close) rather
// than hang: also an AI that fails, is slow (battle_bot_decision_ms) or disagrees with the console about whose turn
// it is, and a bot turn with nothing happening for botStall. Results against the bot never count for ranked (battlebot.Listed; the record is marked).

// Bot timing. vars so tests can shrink them.
var (
	botKeepaliveEvery = 533 * time.Millisecond  // the game's own keepalive cadence (relay records)
	botKind3Ms        = uint32(16)              // the "half round trip" the bot reports in DWC kind 3
	botMenuDelay      = 700 * time.Millisecond  // bot's 0x100e3(01) after its command starts (the host's 0x100b9)
	botActDelay       = 1800 * time.Millisecond // bot's command at the earliest this long after the 0x100b9
	// The bot's turn, and the console has not asked for its next command for this long: give up. An attack or the effects
	// at the end of a turn play for up to 24 s in the relay records; a console that is gone falls silent (botSilence).
	botStall = 45 * time.Second
	// The battle is over for the AI. Consoles then say nothing until a player picks rematch (0x100b2) or leaves, up to 37 s
	// in the records and as long as the player likes. botOverNudge: the console asked for a command and is still waiting,
	// so it does not think the battle is over: end the turn, as the game itself would. botOverWait: close.
	botOverNudge   = 90 * time.Second
	botOverWait    = 10 * time.Minute
	botHostIdle    = 15 * time.Minute        // batch 145: the host's turn, and nothing but keepalives (also after its KO)
	botSetupWait   = 20 * time.Second        // the host's 0x100ba came, but not three 0x100d1
	botCloseDelay  = 1500 * time.Millisecond // after the bot's quit 0x100b2, before GT2 Close
	botCloseWait   = 3 * time.Second         // Close sent, Closed never came: drop the link
	botSilence     = 30 * time.Second        // nothing from the host for this long: end
	botConnectWait = 60 * time.Second        // registered, the host never connected: end
	botMaxSession  = 90 * time.Minute
)

// Message ids the bot reads or sends (US layout; the ids are the same in both regions).
const (
	idGo        = 0x100b1
	idPost      = 0x100b2
	idReady     = 0x100b3
	idTeam      = 0x100b4
	idSideReady = 0x100b6
	idTurnReady = 0x100b9
	idSetup     = 0x100ba
	idAction2   = 0x100c9
	idVivosaur  = 0x100d1
	idAction    = 0x100d7
	idMenu      = 0x100e3
	idEndTurn   = 0x100e4
	idEnd       = 0x100e5
	idScene     = 0x100e6
	botSide     = 1
	botRank     = 0x14 // 0x100b3 +8: rank 20, the cap (decomp)
)

type botPhase int

const (
	bpHandshake botPhase = iota // GT2 up, waiting for DWC kinds 2 and 4
	bpLobby                     // 0x100b3 / 0x100b4 / 0x100b1
	bpBattle                    // from the host's 0x100ba bundle to a 0x100e5 (give-up) or 0x100b2 (after a knockout)
	bpPost                      // 0x100b2 exchange
	bpClosing
)

type botSend struct {
	at    time.Time
	data  []byte // one DWC kind-1 message (whole frames)
	close bool   // send a GT2 Close instead
}

type botSession struct {
	r     *Relay
	p     *pair
	m     *battlebot.Match
	ds    *link
	rng   *rand.Rand
	phase botPhase

	connected   bool
	started     time.Time
	lastFromDS  time.Time
	lastGame    time.Time // the host's last game message that is not a keepalive (batch 145)
	kaOn        bool
	nextKA      time.Time
	queue       []botSend
	maxBattles  int
	battles     int
	hostActions int // batch 167: moves of the host's current turn
	endTurns    int // batch 87: 0x100e4s of this battle, both sides (two per round)

	// lobby (reset for each rematch; 0x100b3 only once per session)
	sentReady, sentTeam, sentGo, sentBundle, sentSideReady bool
	// AI (batch 84)
	ai                       *aiDriver
	team                     battlebot.Team
	extras                   [2]battlebot.Extra
	tier                     string // batch 204: the tier the host plays, with a level for each tier
	level                    string
	teamWanted, bundleWanted bool // the host is waiting for the bot's lobby team / setup, the AI is still building it
	aiDown                   bool // an AI failure has been acted on
	// battle
	actorKnown bool      // whose command it is, once known
	botActs    bool      // ... and it is the bot's
	hostSetup  int       // host 0x100d1 seen in this battle
	hostRows   [3]int    // the species of those (0x100d1)
	setupAt    time.Time // the host's 0x100ba of this battle
	rank       byte      // the rank in it: the lower of both players' (decomp); it sets the FP per turn
	plan       [][]byte  // AI-chosen messages still to send, one per bot command
	cmdOpen    bool      // the host's 0x100b9 opened a command that is (or may be) the bot's
	cmdAt      time.Time // ... when
	menuAt     time.Time // the bot opened its menu for that command
	menuSent   bool      // the bot's 0x100e3(01) for the open command
	lastMove   time.Time // last progress in a bot turn (stall guard)
	simOver    bool      // the AI says the battle is over (knockout / draw)
	simWinner  int       // ... and who won (side, -1 = draw)
	overAt     time.Time // ... since
	gaveUp     bool
	// after the battle
	rematch, sentPost, sentPost2 bool
	closeSentAt                  time.Time
	finished                     bool
	why                          string
	// batch 173: a person plays the seat from the browser (bot_person.go), nil = the bot
	person   *battlebot.Person
	offer    *aiAnswer // the AI's own choice for the open question, played if the person does not answer
	opp      [5]int    // the console's preview
	picking  bool      // the person chooses their three
	hostPost bool      // the console wants a rematch and waits for the person
	again    *bool     // the person's answer to a rematch
}

// ExpectBot registers a bot match: the host console (hostPid, at hostIP, region reg) will connect to the relay after
// NATNEG with this cookie, and the relay plays botPid against it. natneg calls this when it answers the host's INIT.
// It picks the match's team and starts its AI process; an error (no team, the process cap) registers nothing.
func (r *Relay) ExpectBot(cookie uint32, hostPid uint32, hostIP net.IP, reg xplay.Region, botPid uint32, m *battlebot.Match) error {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	var team battlebot.Team
	var extras [2]battlebot.Extra
	var err error
	person := m.Person()
	if person != nil {
		team, extras = person.Team()
	} else if team, extras, err = battlebot.PickTeamFor(hostPid, rng, m.Anyone); err != nil {
		return err
	}
	if battlebot.SimsRunning() >= ffcmatch.GetConfig().BattleBotLimit() {
		return battlebot.ErrSimFull
	}
	c := ffcmatch.GetConfig()
	p := &pair{pidA: hostPid, pidB: botPid, regA: reg, regB: xplay.US, created: time.Now(), cookie: cookie, hasCookie: true,
		ipA: append(net.IP(nil), hostIP...)}
	b := &botSession{r: r, p: p, m: m, rng: rng, started: time.Now(), maxBattles: c.BattleBotBattlesPerSession(),
		team: team, extras: extras, level: battlebot.LevelFor(hostPid), person: person}
	if person != nil {
		b.level, b.maxBattles = personLevel, personBattles
	}
	b.ai = newAIDriver(b.level, team, extras, battlebot.SeatNameFor(hostPid, botPid, reg == xplay.JP), c.BattleBotDecision(), reg == xplay.JP, person != nil)
	p.bot = b
	r.expect(p)
	r.mu.Lock()
	if p.rec != nil {
		p.rec.bot, p.rec.botLevel, p.rec.botTeam, p.rec.botMode = botPid, b.level, team.ID, m.Mode()
		p.rec.botRows, p.rec.botLobby, p.rec.botRoster = team.Rows[:], team.Lobby[:], team.Roster
		p.rec.botTeams, p.rec.botLevels = []string{team.ID}, []string{b.level}
		p.rec.browser = person != nil
	}
	r.mu.Unlock()
	logging.Notice("RELAY", b.label(), aurora.Cyan(botPid), "("+m.Mode()+", level", b.level+", team", team.ID+")",
		"expects host", aurora.Cyan(hostPid))
	return nil
}

// botPairFor finds the bot match whose host may connect from addr (a console whose connect string names the bot, or
// any id with no registered match). Under the lock.
func (r *Relay) botPairFor(addr *net.UDPAddr) *pair {
	for p := range r.active {
		if p.bot != nil && !p.bot.finished && r.mayClaim(p, p.pidA, addr) {
			return p
		}
	}
	return nil
}

// linkUp is called when the host's link is bound to the bot match (under the lock).
func (b *botSession) linkUp(l *link) {
	b.ds = l
	now := time.Now()
	b.lastFromDS, b.lastGame = now, now
	if b.p.rec != nil {
		b.p.rec.linkUp(1, now) // the bot's leg is "connected" as soon as the host is
		b.p.rec.bot = b.p.pidB
	}
}

// accepted is called once the host's GT2 handshake completes (under the lock).
func (b *botSession) accepted() {
	if b.connected {
		return
	}
	b.connected = true
	b.m.Connected()
	if b.person != nil {
		b.person.ShowLobby()
	}
	logging.Notice("RELAY", b.label(), aurora.Cyan(b.p.pidB), "connected with host", aurora.Cyan(b.p.pidA))
}

// receive takes one complete message from the host (under the lock).
func (b *botSession) receive(reliable bool, kind uint16, msg []byte, out *[]outPacket) {
	now := time.Now()
	b.lastFromDS = now
	if !reliable || b.finished || b.phase == bpClosing {
		return // the host's unreliable 0x83 CLIENT_AID_USAGE needs no answer (decomp)
	}
	switch kind {
	case 2: // the host's first DWC message: answer with our half round trip (resent by the DS every 6 s until answered)
		v := make([]byte, 4)
		binary.LittleEndian.PutUint32(v, botKind3Ms)
		b.sendKind(out, 3, v)
		return
	case 4: // the host's DWC go: the game layer starts
		if b.phase == bpHandshake {
			b.phase = bpLobby
		}
		if !b.kaOn {
			b.kaOn, b.nextKA = true, now.Add(botKeepaliveEvery/4)
		}
		return
	case 1:
	default:
		return
	}
	if b.phase == bpHandshake {
		b.phase = bpLobby // game data before kind 4 (not seen in records): carry on as if the handshake were done
		if !b.kaOn {
			b.kaOn, b.nextKA = true, now.Add(botKeepaliveEvery/4)
		}
	}
	reg := xplay.US
	if b.ds != nil {
		reg = b.ds.region
	}
	// Batch 111: from here on everything is US layout, as the bot's own messages are (sendMessage converts those for the
	// console): the bot and its AI read a Japanese console's teams like any other.
	msg, bad := transcodeAppPayload(msg, reliable, reg, xplay.US)
	if bad {
		b.abort(out, "malformed game message")
		return
	}
	for _, f := range gameFrames(msg) {
		if b.finished || b.phase == bpClosing {
			return
		}
		b.game(out, f.id, f.body, now)
	}
}

type gameFrame struct {
	id   uint32
	body []byte // from the id on
}

// gameFrames splits a kind-1 message into its game frames, skipping keepalives (type 1, no body) and non-app frames.
func gameFrames(msg []byte) []gameFrame {
	var fs []gameFrame
	for i := 0; i+4 <= len(msg); {
		n := int(binary.LittleEndian.Uint16(msg[i+2:]))
		if n < 4 || i+n > len(msg) {
			break
		}
		if msg[i] == frameKindApp && n >= 8 {
			body := msg[i+4 : i+n]
			fs = append(fs, gameFrame{id: binary.LittleEndian.Uint32(body), body: body})
		}
		i += n
	}
	return fs
}

// game handles one game message from the host.
func (b *botSession) game(out *[]outPacket, id uint32, body []byte, now time.Time) {
	if b.gaveUp && b.phase == bpPost && id != idPost && id != idEnd {
		return // batch 98: the host sent it before the bot's give-up arrived; the 0x100b2 exchange still follows
	}
	b.lastGame = now
	switch id {
	case idReady:
		if b.phase != bpLobby {
			return // batch 96: some consoles repeat it all through a battle (5 of 21 records); opponents ignore it
		}
		if !b.sentReady {
			b.sentReady = true
			b.sendGame(out, botMsg(idReady, botSide, botRank))
		}
	case idTeam:
		if b.phase != bpLobby {
			b.abort(out, "0x100b4 outside the lobby")
			return
		}
		if !b.sentTeam {
			b.sentTeam = true
			b.teamWanted = true
			// Batch 87: in a friend battle the bot fields its three against the host's five (preview only, never the
			// host's real setup). Battle with Anyone has no pick screen: the pool's strongest three, as listed.
			if b.person != nil {
				b.askThree(body)
			} else if opp, ok := battlebot.LobbyRows(body); ok {
				named := b.tierLevel(opp)  // batch 204
				changed := b.sameTier(opp) // batch 190
				if b.m.Anyone {
					changed = b.front(opp) || changed // batch 205
				}
				if !changed && named {
					b.ai.newTeam(b.team, b.extras) // the same team again: the lobby message has the name in it
				}
				if !b.m.Anyone {
					b.ai.pick(b.p.pidA, opp)
				}
			} else if !b.m.Anyone {
				b.ai.setPickNote("no counter-pick: the host's preview was not readable")
			}
			b.sendWanted(out)
		}
	case idGo:
		if b.phase != bpLobby || !b.sentTeam {
			b.abort(out, "0x100b1 before the teams")
			return
		}
		if !b.sentGo {
			b.sentGo = true
			b.sendGame(out, botMsg(idGo, botSide))
		}
	case idScene:
		// the host's scene start: nothing to answer
	case idVivosaur:
		if b.phase != bpBattle || b.hostSetup >= 3 {
			b.abort(out, "0x100d1 outside the battle setup")
			return
		}
		b.ai.msg(0, body)
		b.hostRows[b.hostSetup] = setupRow(body)
		b.hostSetup++
		if b.hostSetup == 3 {
			if b.person == nil && b.m.Anyone { // batch 184: for the next team; a friend battle has the preview
				battlebot.Saw(b.p.pidA, b.hostRows[:]...)
			}
			b.bundleWanted = true
			b.sendWanted(out)
		}
	case idSetup:
		if b.phase != bpLobby || !b.sentGo {
			b.abort(out, "0x100ba before both sides said go")
			return
		}
		b.startBattle(out, body)
	case idSideReady:
		if b.phase != bpBattle {
			b.abort(out, "0x100b6 outside a battle")
			return
		}
		if !b.sentSideReady {
			b.sentSideReady = true
			b.sendGame(out, botMsg(idSideReady, botSide))
		}
	case idTurnReady:
		if b.phase != bpBattle {
			b.abort(out, "0x100b9 outside a battle")
			return
		}
		b.sendGame(out, botMsg(idTurnReady, botSide)) // exactly one per command (decomp: a flag, not a counter)
		if !b.actorKnown || b.botActs {
			b.cmdOpen, b.cmdAt, b.menuSent = true, now, false // the bot's command (or not known yet)
		}
	case idMenu:
		if b.phase != bpBattle {
			return // commentary flag only (decomp); harmless anywhere
		}
		if len(body) > 4 && body[4] == 1 {
			if b.actorKnown && b.botActs {
				b.abort(out, "the host opened its menu during the bot's command")
				return
			}
			b.hostActs()
		}
	case idAction, idAction2:
		if b.phase != bpBattle {
			b.abort(out, "a battle action outside a battle")
			return
		}
		if b.actorKnown && b.botActs {
			b.abort(out, "the host acted during the bot's command")
			return
		}
		if b.hostActions++; b.hostActions > maxHostActions {
			b.abort(out, "too many moves in one turn")
			return
		}
		b.ai.msg(0, body)
		b.hostActs()
		if b.person != nil {
			b.ai.look()
		}
	case idEndTurn:
		if b.phase != bpBattle {
			b.abort(out, "0x100e4 outside a battle")
			return
		}
		if b.actorKnown && b.botActs {
			b.abort(out, "the host ended the bot's turn")
			return
		}
		b.hostActions = 0
		b.ai.msg(0, body)
		if b.roundLimit(out) {
			return
		}
		b.sendGame(out, botMsg(idMenu, 0)) // after an 0x100e4 the other side sends 0x100e3(00)
		b.actorKnown, b.botActs, b.plan, b.cmdOpen, b.lastMove = true, true, nil, false, now
		b.ai.choose()
	case idEnd:
		if b.phase != bpBattle {
			return // a second 0x100e5 after a knockout (both send one)
		}
		b.endBattle(out, body)
	case idPost:
		if b.phase == bpBattle {
			// Batch 96: a knockout. Consoles never announce one: the next message is this one, from a player who picked
			// rematch. The bot asks its AI only on its own turn, so it may not know yet.
			b.endBattle(out, nil)
		}
		b.post(out, body, now)
	default:
		noteGameID(id)
		b.abort(out, fmt.Sprintf("unexpected game message %#x", id))
	}
}

// maxHostActions is far above a real turn: FP allow a handful of moves (at most 10 in 220 battles until 2026-12-26).
const maxHostActions = 100

// roundLimit counts an end turn and gives up once the battle has run battle_bot_max_rounds full rounds (batch 87:
// the game has no turn limit, and in 3 of 30 local AI-vs-AI test battles both AIs only ended turns from round 51 on;
// real relayed battles so far: at most 24 turns). Reports whether it gave up.
func (b *botSession) roundLimit(out *[]outPacket) bool {
	b.endTurns++
	limit := ffcmatch.GetConfig().BattleBotRoundLimit()
	if limit <= 0 || b.endTurns < 2*limit {
		return false
	}
	b.abort(out, fmt.Sprintf("the battle reached %d rounds", limit))
	return true
}

// hostActs records that the current command is the host's.
func (b *botSession) hostActs() {
	b.actorKnown, b.botActs, b.cmdOpen = true, false, false
}

// setupRow is the species in a 0x100d1 body, the low byte of the word 16 bytes before its end (US +0x68, JP +0x58); 0 = not readable.
func setupRow(body []byte) int {
	if len(body) < 0x60 {
		return 0
	}
	return int(body[len(body)-16])
}

// startBattle takes the host's 0x100ba (the start of its setup) and resets the battle state. The bot answers with its
// own setup once the host's three 0x100d1 are in (sendWanted).
func (b *botSession) startBattle(out *[]outPacket, setup []byte) {
	b.phase = bpBattle
	b.battles++
	b.actorKnown, b.botActs, b.gaveUp, b.simOver = false, false, false, false
	b.plan, b.cmdOpen, b.hostSetup = nil, false, 0
	b.endTurns, b.hostActions = 0, 0
	b.sentSideReady = false
	b.setupAt, b.rank = time.Now(), botRank
	if len(setup) > 0x24 && setup[0x24] >= 1 {
		b.rank = min(setup[0x24], botRank)
	}
	if b.battles > 1 {
		b.ai.reset()
	}
	if b.person == nil {
		b.level = b.ai.levelNow() // batch 203: the team is built, so this battle's level is known
		if rc := b.p.rec; rc != nil && b.battles == 1 && len(rc.botLevels) == 1 {
			rc.botLevel, rc.botLevels[0] = b.level, b.level // batch 204: the host's tier may have changed it
		} else if rc != nil && len(rc.botLevels) < 64 {
			rc.botLevels = append(rc.botLevels, b.level)
		}
		attack := b.level != battlebot.SeerLevel && battlebot.LadderOf(b.level) == 0 && rand.Intn(100) < ffcmatch.GetConfig().BattleBotAttackRules
		b.ai.attackRules.Store(attack)
		b.ai.fight(true)
		if rc := b.p.rec; rc != nil && len(rc.botAttack) < 64 {
			rc.botAttack = append(rc.botAttack, attack)
		}
	}
	b.ai.msg(0, setup)
	logging.Info("RELAY", b.label(), aurora.Cyan(b.p.pidB), "battle", aurora.Cyan(b.battles), "with host", aurora.Cyan(b.p.pidA), "level", b.level, "tier", b.tier)
}

// sendWanted sends the lobby team and the battle setup the host is waiting for, once the AI has built them.
func (b *botSession) sendWanted(out *[]outPacket) {
	if !b.teamWanted && !b.bundleWanted {
		return
	}
	lobby, setup, ok, setupOK := b.ai.teamReady()
	if !ok {
		return
	}
	if b.teamWanted {
		b.teamWanted = false
		b.sendGame(out, lobby)
	}
	if b.bundleWanted && !b.sentBundle && setupOK {
		b.bundleWanted, b.sentBundle = false, true
		if b.person == nil {
			three, _ := b.ai.lastPick()
			battlebot.Fielded(b.p.pidA, three) // batch 194
		}
		if !b.m.Anyone {
			trio, note := b.ai.lastPick()
			if note != "" {
				logging.Info("RELAY", b.label(), aurora.Cyan(b.p.pidB), note)
			}
			if b.p.rec != nil && len(b.p.rec.botPicks) < 64 {
				b.p.rec.botPicks = append(b.p.rec.botPicks, note)
				if len(b.p.rec.botRows) >= 3 {
					copy(b.p.rec.botRows[:3], trio[:])
				}
			}
		}
		seed := b.rng.Uint32() | 1
		var msg []byte
		for i, body := range setup {
			body = append([]byte(nil), body...)
			if i == 0 {
				binary.LittleEndian.PutUint32(body[8:], seed) // a fresh battle seed every battle
				body[0x24] = b.rank
			}
			b.ai.msg(botSide, body)
			msg = append(msg, frameBody(body)...)
		}
		b.sendGame(out, msg)
		b.ai.choose() // who moves first, and the bot's first command if it is the bot
	}
}

// onAnswer takes the AI's answer to the latest choose.
func (b *botSession) onAnswer(out *[]outPacket, a *aiAnswer, now time.Time) {
	if b.person != nil {
		b.showAnswer(a)
	}
	if a.stalled && len(a.wires) > 0 && b.person == nil {
		// Batch 91 (builder): six bot turns in a row without an attack, although the AI forces one from the third on
		// whenever it can. Give up now instead of at battle_bot_max_rounds.
		b.abort(out, "the AI is stalled")
		return
	}
	switch {
	case len(a.wires) > 0:
		if b.actorKnown && !b.botActs {
			b.abort(out, "the AI wants to act during the host's command")
			return
		}
		b.actorKnown, b.botActs, b.lastMove, b.simOver = true, true, now, false
		if b.offer == nil { // a person has not chosen yet
			b.plan = a.wires
		}
	case a.end == "turn":
		if b.actorKnown && b.botActs {
			b.abort(out, "the AI and the console disagree about whose turn it is")
			return
		}
		b.actorKnown, b.botActs, b.cmdOpen, b.simOver = true, false, false, false
	default:
		// ko / draw: the consoles end the battle themselves. Batch 96: the bot answers their 0x100b9 and says nothing more,
		// as a console does after a knockout; tick has the rare case where the console still waits for a command.
		b.simOver, b.simWinner, b.plan, b.overAt = true, a.winner, nil, now
		logging.Info("RELAY", b.label(), aurora.Cyan(b.p.pidB), "AI says the battle is over:", a.end, "winner side", aurora.Cyan(a.winner))
	}
}

// botPauses are the waits before the bot opens its menu and before it acts (battle_bot_pause_ms, read live).
func botPauses() (menu, act time.Duration) {
	if act = ffcmatch.GetConfig().BattleBotPause(); act > 0 {
		return min(botMenuDelay, act*2/5), act
	}
	return botMenuDelay, botActDelay
}

// mayGoOn: another battle after this one. Batch 188: past the number of battles, by time, as long as a seat is free for somebody else.
func (b *botSession) mayGoOn(now time.Time) bool {
	if b.battles < b.maxBattles {
		return true
	}
	c := ffcmatch.GetConfig()
	return b.person == nil && now.Sub(b.started) < c.BattleBotSession() && battlebot.SimsRunning() < c.BattleBotLimit()
}

// botCommand runs the bot's open command: its menu, then the AI's next message.
func (b *botSession) botCommand(out *[]outPacket, now time.Time) {
	if !b.cmdOpen || !b.actorKnown || !b.botActs || (b.simOver && len(b.plan) == 0) {
		return
	}
	menu, act := botPauses()
	if !b.menuSent {
		if len(b.plan) == 0 || now.Before(b.cmdAt.Add(menu)) {
			return // batch 96: not before the AI has a command; its answer may be that the battle is over
		}
		b.menuSent, b.menuAt = true, now
		b.sendGame(out, botMsg(idMenu, 1))
	}
	if len(b.plan) == 0 || now.Before(b.cmdAt.Add(act)) || now.Before(b.menuAt.Add(act-menu)) {
		return
	}
	w := b.plan[0]
	b.plan = b.plan[1:]
	b.cmdOpen, b.lastMove = false, now
	if binary.LittleEndian.Uint32(w) == idEnd {
		b.personGaveUp(out, w)
		return
	}
	b.ai.msg(botSide, w)
	if binary.LittleEndian.Uint32(w) == idEndTurn {
		b.sendGame(out, append(frameBody(w), botMsg(idMenu, 0)...))
		b.botActs = false // the next command is the host's
		if b.person != nil {
			b.ai.look()
		}
		b.roundLimit(out)
		return
	}
	b.sendGame(out, frameBody(w))
	if len(b.plan) == 0 && !b.simOver {
		b.ai.choose() // the bot keeps the turn until it sends 0x100e4
	}
}

// endBattle handles the end of the battle: the host's 0x100e5 (it gave up; body +4 winning side), or nil after a
// knockout.
func (b *botSession) endBattle(out *[]outPacket, body []byte) {
	b.phase = bpPost
	b.ai.fight(false)
	b.queue = b.queue[:0]
	b.plan, b.cmdOpen = nil, false
	b.rematch = !b.gaveUp && b.mayGoOn(time.Now()) && b.ai.failed() == ""
	b.sentPost, b.sentPost2 = false, false
	if b.person != nil {
		b.showEnd(body)
	}
	logging.Info("RELAY", b.label(), aurora.Cyan(b.p.pidB), "battle", aurora.Cyan(b.battles), "over:", b.howItEnded(body))
	b.moveLevel(body, false)
}

// moveLevel (batch 203): the player's level follows the battle. A draw and a battle the bot ended for a fault move nothing. left: the
// player's console left or went silent in the middle of it, which is a loss, as in Ranked matches (else quitting would be a way up).
func (b *botSession) moveLevel(body []byte, left bool) {
	host, tier, level := b.p.pidA, b.tier, battlebot.LadderOf(b.level)
	if level == 0 || b.person != nil {
		return
	}
	if won, known := b.hostWon(body); known {
		battlebot.LadderResult(host, tier, level, won)
	} else if !b.gaveUp && !b.simOver {
		b.ai.whoWon(func(winner int) {
			if winner >= 0 || left {
				battlebot.LadderResult(host, tier, level, winner == 0)
			}
		})
	}
}

// hostWon reads the end of a battle as howItEnded does. known = false: a draw, the bot gave up for a reason of its own, or not known yet.
func (b *botSession) hostWon(body []byte) (won, known bool) {
	switch {
	case b.gaveUp:
		return false, false
	case len(body) >= 8:
		return binary.LittleEndian.Uint32(body[4:]) == 0, true
	case b.simOver:
		return b.simWinner == 0, b.simWinner >= 0
	}
	return false, false // a knockout the AI has not seen yet: poison can end a battle on the other side's turn too
}

// howItEnded describes the end of a battle for the log. body is the host's 0x100e5, nil after a knockout.
func (b *botSession) howItEnded(body []byte) string {
	switch {
	case len(body) >= 8:
		return "give-up, winner side " + strconv.Itoa(int(binary.LittleEndian.Uint32(body[4:])))
	case b.simOver && b.simWinner < 0:
		return "draw"
	case b.simOver:
		return "knockout, winner side " + strconv.Itoa(b.simWinner)
	case b.actorKnown && !b.botActs: // the AI is asked only on the bot's own turn, so it was not told
		return "knockout on the host's turn, winner side 0"
	}
	return "knockout"
}

// post handles the host's 0x100b2 (+4 side, +8 u8 1 = rematch, 0 = quit).
func (b *botSession) post(out *[]outPacket, body []byte, now time.Time) {
	if b.phase != bpPost {
		if b.phase == bpLobby && b.sentPost2 {
			return // the host's second 0x100b2, after the bot already went back to the lobby
		}
		b.abort(out, "0x100b2 outside the end of a battle")
		return
	}
	hostRematch := len(body) > 8 && body[8] == 1
	if b.person != nil && hostRematch && b.rematch && b.ai.failed() == "" {
		b.hostPost = true // the person decides (personTick)
		b.person.Hurry()
		return
	}
	if b.ai.failed() != "" {
		b.rematch = false
	}
	if !b.sentPost {
		b.sentPost = true
		b.sendGame(out, botPost(b.rematch))
	}
	switch {
	case !b.rematch:
		b.closeLater(now, "quit after "+fmt.Sprint(b.battles)+" battles")
	case !hostRematch:
		b.closeLater(now, "the host quit")
	case !b.sentPost2:
		b.backToLobby(out)
	}
}

// backToLobby: both chose rematch. Each side sends a second 0x100b2, then both go back to team selection.
func (b *botSession) backToLobby(out *[]outPacket) {
	b.sentPost2 = true
	b.sendGame(out, botPost(true))
	b.phase = bpLobby
	b.sentTeam, b.sentGo, b.sentBundle, b.sentSideReady = false, false, false, false
	b.nextTeam()
}

// nextTeam brings another team for the rematch (batch 105, owner: the bot rotates its teams). If none can be read it
// keeps the one it has.
func (b *botSession) nextTeam() {
	var team battlebot.Team
	var extras [2]battlebot.Extra
	var err error
	if b.person != nil {
		team, extras = b.person.Team()
		b.person.ShowLobby()
	} else {
		team, extras, err = battlebot.PickTeamFor(b.p.pidA, b.rng, b.m.Anyone)
	}
	if err != nil {
		logging.Warn("RELAY", b.label(), aurora.Cyan(b.p.pidB), "keeps its team:", err.Error())
		return
	}
	b.team, b.extras = team, extras
	if b.person == nil { // batch 203: the level may have moved, and the name with it
		b.ai.become(b.p.pidA, b.p.pidB, b.tier)
	}
	b.ai.newTeam(team, extras)
	if rc := b.p.rec; rc != nil {
		rc.botTeams = append(rc.botTeams, team.ID)
		rc.botRows, rc.botLobby, rc.botRoster = append([]int(nil), team.Rows[:]...), append([]int(nil), team.Lobby[:]...), team.Roster
	}
	logging.Info("RELAY", b.label(), aurora.Cyan(b.p.pidB), "brings team", team.ID, "for the rematch")
}

// tierLevel (batch 204) gives the bot the level and the name for the tier of five, which the host has just shown, where a player has a level
// for each tier. true: the lobby team has to be built after it.
func (b *botSession) tierLevel(five [5]int) bool {
	if !battlebot.TierLadder(b.p.pidA) || battlebot.LadderOf(b.level) == 0 {
		return false
	}
	b.tier = battlebot.TierOf(five[:]...)
	b.ai.become(b.p.pidA, b.p.pidB, b.tier)
	return true
}

// sameTier brings a team of the tier of five, which the host has just shown, if the one that is ready is of another.
func (b *botSession) sameTier(five [5]int) bool {
	team, extras, ok := battlebot.SameTier(b.p.pidA, five, b.team, b.rng)
	why := "the host's tier"
	if battlebot.Seer(b.p.pidA) { // batch 208
		team, extras, why, ok = battlebot.SeerTeamFor(five, b.team, b.m.Anyone)
	}
	if !ok {
		return false
	}
	logging.Info("RELAY", b.label(), aurora.Cyan(b.p.pidB), "brings team", team.ID, "instead of", b.team.ID+":", why)
	b.team, b.extras = team, extras
	b.ai.newTeam(team, extras)
	if rc := b.p.rec; rc != nil {
		if n := len(rc.botTeams); n > 0 {
			rc.botTeams = append(rc.botTeams[:n-1:n-1], team.ID)
		}
		if rc.botTeam != "" && len(rc.botTeams) == 1 {
			rc.botTeam = team.ID
		}
		rc.botRows, rc.botLobby, rc.botRoster = append([]int(nil), team.Rows[:]...), append([]int(nil), team.Lobby[:]...), team.Roster
	}
	return true
}

// front (batch 205, Battle with Anyone) puts the three that do best against five, which the host has just shown, in front.
func (b *botSession) front(five [5]int) bool {
	team, extras, note, ok := battlebot.Front(b.p.pidA, b.team, b.extras, five, b.rng)
	if !ok {
		return false
	}
	logging.Info("RELAY", b.label(), aurora.Cyan(b.p.pidB), "team", team.ID+":", note)
	b.team, b.extras = team, extras
	b.ai.newTeam(team, extras)
	if rc := b.p.rec; rc != nil {
		rc.botRows, rc.botLobby = append([]int(nil), team.Rows[:]...), append([]int(nil), team.Lobby[:]...)
	}
	return true
}

// closeLater ends the session with a GT2 Close after botCloseDelay.
func (b *botSession) closeLater(now time.Time, why string) {
	if b.phase == bpClosing {
		return
	}
	b.phase = bpClosing
	b.why = why
	b.queue = append(b.queue[:0], botSend{at: now.Add(botCloseDelay), close: true})
}

// botGiveUpClose: how long after a give-up the bot waits for the host's 0x100b2 (recorded: 14-42 s, the time a player
// spends on the result screen) before it closes anyway.
const botGiveUpClose = 75 * time.Second

// abort ends the session cleanly after something unexpected: during a battle the bot gives up first (and then quits
// when the host answers, or closes after a while); otherwise it closes.
func (b *botSession) abort(out *[]outPacket, why string) {
	if b.finished || b.phase == bpClosing {
		return
	}
	logging.Warn("RELAY", b.label(), aurora.Cyan(b.p.pidB), "ending the session:", why)
	now := time.Now()
	b.plan, b.cmdOpen = nil, false
	b.ai.close() // no more decisions: free the AI process now
	if b.person != nil {
		b.showAbort(why)
	}
	if b.phase == bpBattle && !b.gaveUp {
		b.gaveUp = true
		b.queue = b.queue[:0]
		b.sendGame(out, botGiveUp())
		b.phase = bpPost
		b.rematch = false
		b.why = why
		// If the host never answers with its 0x100b2, close anyway.
		b.queue = append(b.queue, botSend{at: now.Add(botGiveUpClose), close: true})
		return
	}
	b.closeLater(now, why)
}

// Why a match ended when it was the player's console that went away.
const (
	hostLeftWhy   = "the host left"
	hostSilentWhy = "the host went silent"
)

// tick runs the bot's timers (under the lock).
func (b *botSession) tick(out *[]outPacket, now time.Time) {
	if b.finished {
		return
	}
	if !b.connected {
		if now.Sub(b.p.created) > botConnectWait {
			b.finish("the host never connected")
		} else if b.m != nil && b.m.Ended() { // batch 145: its seat is free again, so its AI process ends too
			b.finish("the match ended before the host connected")
		}
		return
	}
	l := b.ds
	if l == nil || l.dead {
		b.finish(b.endWhy(hostLeftWhy))
		return
	}
	if !b.closeSentAt.IsZero() {
		if now.Sub(b.closeSentAt) > botCloseWait {
			l.closedWhy(out, "bot_close")
			b.finish(b.endWhy("closed"))
		}
		return
	}
	if now.Sub(b.lastFromDS) > botSilence {
		l.sendUnreliable(out, gt2.TypeClosed, nil)
		l.closedWhy(out, "host_silence") // "bot_silence" before batch 194: it is the player's console that went silent
		b.finish(hostSilentWhy)
		return
	}
	if now.Sub(b.started) > botMaxSession && b.phase != bpClosing && !b.gaveUp { // batch 145: a give-up has its own close
		b.abort(out, "session time limit")
	}
	if why := b.ai.failed(); why != "" && !b.aiDown && (b.phase == bpLobby || b.phase == bpBattle) {
		b.aiDown = true
		b.abort(out, "AI: "+why)
	}
	if b.phase == bpLobby || b.phase == bpBattle {
		b.sendWanted(out)
	}
	if b.person != nil {
		b.personTick(out, now)
	}
	if b.phase == bpBattle {
		if a := b.ai.take(); a != nil {
			b.onAnswer(out, a, now)
		}
	}
	if b.phase == bpBattle {
		if asked, at := b.ai.pending(); asked && now.Sub(at) > battlebot.AIQueueWait()+b.ai.timeout+2*time.Second {
			b.abort(out, "AI: no answer in time")
		}
	}
	if b.phase == bpBattle {
		b.botCommand(out, now)
		if b.actorKnown && b.botActs && !b.simOver && !b.cmdOpen && now.Sub(b.lastMove) > botStall {
			b.abort(out, "the bot's turn stalled")
		}
		if b.simOver && b.cmdOpen && b.botActs && now.Sub(b.overAt) > botOverNudge {
			b.cmdOpen, b.botActs = false, false
			b.sendGame(out, append(botMsg(idEndTurn), botMsg(idMenu, 0)...))
		}
		if b.simOver && now.Sub(b.overAt) > botOverWait {
			b.closeLater(now, "nobody went on after the battle")
		}
		if b.actorKnown && !b.botActs && !b.simOver && now.Sub(b.lastGame) > botHostIdle {
			b.closeLater(now, "the host did nothing for a long time")
		}
	}
	if idle := now.Sub(b.lastGame); (b.phase == bpLobby || b.phase == bpPost && (!b.gaveUp || b.person != nil)) && !b.lastGame.IsZero() && idle > botHostIdle {
		b.closeLater(now, "the host did nothing for a long time outside a battle")
	}
	if b.phase == bpBattle && b.hostSetup < 3 && now.Sub(b.setupAt) > botSetupWait {
		b.closeLater(now, "the host's setup never got complete")
	}
	kept := b.queue[:0]
	var due []botSend
	for _, s := range b.queue {
		if now.Before(s.at) {
			kept = append(kept, s)
		} else {
			due = append(due, s)
		}
	}
	b.queue = kept
	for _, s := range due {
		if s.close {
			b.closeSentAt = now
			l.enqueueReliable(out, gt2.TypeClose, nil)
			return
		}
		b.sendGame(out, s.data)
	}
	if b.kaOn && !now.Before(b.nextKA) {
		b.sendGame(out, keepaliveMsg)
		b.nextKA = now.Add(botKeepaliveEvery)
	}
}

func (b *botSession) endWhy(def string) string {
	if b.why != "" {
		return b.why
	}
	return def
}

// finish ends the bot side of the match and frees its seat (under the lock). The relay retires the pair as usual.
func (b *botSession) finish(why string) {
	if b.finished {
		return
	}
	b.finished = true
	b.queue = nil
	if b.person != nil {
		b.showFinish()
	}
	if b.ai != nil {
		if b.phase == bpBattle && b.ai.failed() == "" { // batch 203: after a knockout a player who does not want a rematch just leaves
			b.moveLevel(nil, b.actorKnown && (strings.HasPrefix(why, hostLeftWhy) || strings.HasPrefix(why, hostSilentWhy)))
			host := b.p.pidA
			b.ai.closeAfter(func() { battlebot.LevelShown(host) })
		} else {
			b.ai.close()
			battlebot.LevelShown(b.p.pidA)
		}
		if b.p.rec != nil {
			b.p.rec.botEnd, b.p.rec.botAI = why, b.ai.summary()
		}
	}
	b.m.End(why)
}

// sendGame sends one DWC kind-1 message (whole game frames) to the host.
func (b *botSession) sendGame(out *[]outPacket, data []byte) { b.sendKind(out, 1, data) }

func (b *botSession) sendKind(out *[]outPacket, kind uint16, data []byte) {
	l := b.ds
	if l == nil || l.dead || !l.accepted {
		return
	}
	now := time.Now()
	if rc := b.p.rec; rc != nil {
		rc.messageHeld(1, true, kind, data, now, 0) // the bot's messages are the record's leg 1
		rc.heard(1, now)
	}
	l.sendMessage(out, queuedMsg{reliable: true, kind: kind, src: xplay.US, data: append([]byte(nil), data...)})
}

// frameBody wraps a game body (from the id on) in the app frame header: [1][0][u16 len incl. header].
func frameBody(body []byte) []byte {
	out := []byte{frameKindApp, 0}
	out = binary.LittleEndian.AppendUint16(out, uint16(len(body)+4))
	return append(out, body...)
}

// botMsg builds a small game frame: the id then u32 words.
func botMsg(id uint32, words ...uint32) []byte {
	body := binary.LittleEndian.AppendUint32(nil, id)
	for _, w := range words {
		body = binary.LittleEndian.AppendUint32(body, w)
	}
	return frameBody(body)
}

// botPost is the bot's 0x100b2: its side, then a u8 1 = rematch / 0 = quit (the rest zero).
func botPost(rematch bool) []byte {
	v := uint32(0)
	if rematch {
		v = 1
	}
	return botMsg(idPost, botSide, v)
}

// botGiveUp is the bot's 0x100e5 give-up: the host's side (0) wins, +8 gave up = 1.
func botGiveUp() []byte { return botMsg(idEnd, 0, 1) }

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

var botTeamBytes = mustHex(botTeamHex)

// botTeam is the template 0x100b4 (its header is the base of every lobby team, buildLobbyTeam).
func botTeam() []byte { return append([]byte(nil), botTeamBytes...) }
