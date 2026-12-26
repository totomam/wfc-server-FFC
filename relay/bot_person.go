package relay

import (
	"encoding/binary"
	"strings"
	"time"
	"unicode/utf16"

	"wwfc/battlebot"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 173, play in the browser (first stage): the bot's side of a match with a person in its place. The state machine in bot.go stays
// as it is and talks to the console; the AI process keeps the rules. Here its answers are shown to the person (battlebot.Person) and the
// person's choices become the plan the state machine sends. Every message is built from a choice the AI listed as legal.

const (
	personLevel   = "normal" // the AI's stand-in for a choice that did not come; it answers at once
	personBattles = 20
)

// label names the seat in the log.
func (b *botSession) label() string { return strings.ToLower(battlebot.SeatLabel(b.p.pidB)) }

// askThree: the console showed its five; the person picks their three. The setup waits for it (the console has no limit there).
func (b *botSession) askThree(body []byte) {
	b.opp, _ = battlebot.LobbyRows(body)
	b.ai.holdPick()
	b.picking = true
	b.person.AskThree(lobbyName(body), b.opp)
}

// lobbyName is the player name in a 0x100b4 body.
func lobbyName(body []byte) string {
	var u []uint16
	for i := 8; i+1 < 0x1a && i+1 < len(body); i += 2 {
		c := binary.LittleEndian.Uint16(body[i:])
		if c == 0 {
			break
		}
		if c >= 0x20 && c != 0x7f {
			u = append(u, c)
		}
	}
	return string(utf16.Decode(u))
}

// showAnswer puts the AI's answer on the page. On the person's turn its move is only an offer.
func (b *botSession) showAnswer(a *aiAnswer) {
	b.offer = nil
	switch {
	case len(a.wires) > 0 && len(a.wires) == 1 && binary.LittleEndian.Uint32(a.wires[0]) == idEndTurn && !canChoose(a.lines):
		b.person.ShowBattle(a.lines, false)
		b.person.SetNote(battlebot.NoteNoMove)
	case len(a.wires) > 0:
		b.offer = a
		b.person.ShowBattle(a.lines, true)
	case a.end == "turn":
		b.person.ShowBattle(a.lines, false)
	default:
		b.person.ShowBattle(a.lines, false)
		b.person.ShowResult(a.winner, "", b.canRematch())
	}
}

func canChoose(lines []Line) bool { return len(battlebot.LegalMoves(lines, botSide)) > 0 }

func (b *botSession) canRematch() bool { return b.battles < b.maxBattles && b.ai.failed() == "" }

// personTick takes the person's answers (under the lock).
func (b *botSession) personTick(out *[]outPacket, now time.Time) {
	if b.phase == bpClosing || b.finished {
		return
	}
	if b.person.Gone() && !(b.gaveUp && b.ai.closedNow()) {
		b.abort(out, "the person left the page")
		return
	}
	if lines := b.ai.sight(); lines != nil && b.phase == bpBattle && !b.botActs && b.again == nil { // else it is out of date
		b.showSight(lines)
	}
	c, missed := b.person.Take()
	if c == nil && missed == 0 {
		b.personPost(out, now) // the person may have answered before the console asked
		return
	}
	if missed >= battlebot.BrowserMissed && b.phase != bpPost {
		b.abort(out, "the person did not answer")
		return
	}
	switch {
	case b.picking:
		b.picking = false
		switch {
		case c != nil:
			b.ai.own(c.Trio)
		case b.opp != [5]int{}:
			b.person.SetNote("Time is up: the computer chose your three.")
			b.ai.pick(b.p.pidA, b.opp)
		default:
			b.person.SetNote("Time is up: your first three play.")
			b.ai.own([3]int{0, 1, 2})
		}
	case b.phase == bpBattle && b.offer != nil:
		if c == nil {
			b.person.SetNote("Time is up: the computer made this move for you.")
			b.plan = b.offer.wires
		} else {
			b.plan = choiceMessages(c)
		}
		b.offer = nil
	case b.again == nil:
		yes := c != nil && c.Yes
		b.again = &yes
		b.person.SetNote(map[bool]string{true: "Waiting for the other player.", false: "The battle is over."}[yes])
	}
	b.personPost(out, now)
}

// choiceMessages are the bodies for a choice in a turn.
func choiceMessages(c *battlebot.Choice) [][]byte {
	switch c.Kind {
	case "attack":
		return [][]byte{battlebot.AttackMessage(c.Move)}
	case "rotate":
		return [][]byte{battlebot.RotateMessage(botSide, c.Shift, c.Change)}
	case "give_up":
		return [][]byte{botGiveUp()[4:]} // the body, without the frame's header
	}
	return [][]byte{binary.LittleEndian.AppendUint32(nil, idEndTurn)}
}

// showSight shows the battle during the console's turn. It may already be over there.
func (b *botSession) showSight(lines []Line) {
	b.person.ShowBattle(lines, false)
	for _, l := range lines {
		if r := l.Str("reason"); l.Type() == "end" && (r == "ko" || r == "draw") {
			b.person.ShowResult(l.Int("winner"), "", b.canRematch())
		}
	}
}

// personGaveUp sends the person's give-up, at the moment a console would: when its command is open.
func (b *botSession) personGaveUp(out *[]outPacket, body []byte) {
	b.sendGame(out, frameBody(body))
	b.gaveUp = true
	b.endBattle(out, nil)
}

// showEnd: the battle is over for the console. body is its give-up, nil after a knockout or the person's own give-up.
func (b *botSession) showEnd(body []byte) {
	b.offer, b.hostPost = nil, false
	b.rematch = b.canRematch()
	switch {
	case b.gaveUp:
		b.again = nil
		b.person.ShowResult(0, "You gave up.", b.rematch)
	case len(body) >= 8:
		b.again = nil
		b.person.ShowResult(int(int32(binary.LittleEndian.Uint32(body[4:]))), "The other player gave up.", b.rematch)
	case b.again != nil || b.person.HasResult():
		// the page knows the result already, and the person may have answered
	case b.actorKnown && !b.botActs:
		b.person.ShowResult(0, "", b.rematch)
	default:
		b.person.ShowResult(-2, "", b.rematch)
	}
}

// personPost answers the console's wish for a rematch once the person has decided.
func (b *botSession) personPost(out *[]outPacket, now time.Time) {
	if !b.hostPost || b.phase != bpPost || b.again == nil {
		return
	}
	yes := *b.again && b.ai.failed() == ""
	b.hostPost, b.again, b.sentPost = false, nil, true
	b.sendGame(out, botPost(yes))
	if !yes {
		b.closeLater(now, "the person quit")
		return
	}
	b.backToLobby(out)
}

// showFinish: the console is gone. A battle that was still on has no result.
func (b *botSession) showFinish() {
	switch {
	case !b.connected:
	case b.phase == bpBattle && !b.person.HasResult():
		b.person.ShowResult(-2, "The other player left.", false)
	case b.phase == bpLobby, b.phase == bpPost && !b.gaveUp:
		b.person.SetNote("The other player left.")
	}
}

// showAbort tells the person why the server ended the battle.
func (b *botSession) showAbort(why string) {
	b.offer, b.picking, b.hostPost = nil, false, false
	note := "The connection to the DS had a problem. The battle is over."
	switch {
	case why == "the person did not answer":
		note = "You did not answer three times, so you gave up."
	case strings.HasPrefix(why, "AI:"):
		note = "The server had a problem. The battle is over."
	case strings.HasPrefix(why, "the battle reached"), why == "session time limit":
		note = "The battle took too long and was ended."
	}
	if b.phase == bpBattle && !b.gaveUp {
		b.person.ShowResult(0, note, false)
	} else {
		b.person.SetNote(note)
	}
	logging.Info("RELAY", b.label(), aurora.Cyan(b.p.pidB), "ended by the server")
}
