// Package fakesim is a stand-in for the simulator's serve mode (ffc_replay FFC_SERVE=1, the decomp's replay/BOT.md),
// for tests only: a test binary runs itself as the serve process (Command), so the battle bot's process handling
// (pipes, timeouts, kills) is tested for real without the 10 MB binary and its 54 MB pack.
//
// It speaks the protocol with fixed bytes: "team" answers the side's 0x100ba + three 0x100d1 (a real legal US team,
// the bot's batch 83 template, with the requested side, seed and name); "choose" follows the turn rule (a side keeps
// the turn until its 0x100e4; who starts alternates per battle, from FAKE_FIRST) and answers move + attack
// (0x100c9 + 0x100d7) for the first command of a turn, then end turn (0x100e4); after FAKE_KO_TURNS end turns the
// battle is a knockout; FAKE_KO_ATTACK=1: the first 0x100d7 is one. FAKE_MODE makes it misbehave: stalled, die_on_start, die_on_choose, hang_on_choose, garbage_on_choose,
// bad_wire. FAKE_BUSY=N: the first N "choose" of a process answer an error, as ffc_replay on a busy host. FAKE_V12 makes "team" answer like ffc_replay 1.2: also a fifth message, its own 0x100b4 lobby body.
// FAKE_LEGAL (batch 173): "choose" and "state" also answer the battle's state and the waiting side's legal commands.
// FAKE_KO_EASY=<side> (batch 201): "choose" at level easy (the question who won) says that side has won by knockout.
package fakesim

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"
)

// EnvKey marks the test binary run as the fake serve process.
const EnvKey = "FFC_FAKE_SERVE"

// Command returns how to start the fake: the test binary itself, running only the test that calls Main.
func Command(testName string, env ...string) (string, []string, []string) {
	return os.Args[0], []string{"-test.run=^" + testName + "$"}, append([]string{EnvKey + "=1", "PATH=/usr/bin:/bin"}, env...)
}

const (
	setupHex = "ba00010001000000792fa4b446464320426f7400000000a00100008801000001000000a014000000470000000101010000000000"
	viv0     = "d10001000401fe020100000003000000860c193244e60a027d01000044e60a027d01000044e60a027d01000044e60a027d01000054e60a0264000000880300004300650072006f0073000000000000000000000000000000000000000000000000006f00000000008ae8a308bc0200000000000000000000"
	viv1     = "d10001001403fe020100000004000000860c193244e60a027d01000044e60a020000000044e60a020000000044e60a020000000054e60a02640000008803000047006100750064007200790000000000000000000000000000000000000000000000650000000000" + "94e843094c0200000000000000000000"
	viv2     = "d10001001403fe020100000005000000860c193244e60a027d01000044e60a027d01000044e60a027d01000044e60a027d01000054e60a026400000088030000530061006c0074006f000000000000000000000000000000000000000000000000006700000000002de8d302b30200000000000000000000"
	moveHex  = "c9000100000000000000000001000000fbffffff0100000001000000"
	atkHex   = "d70001000000000000000000020000000100010004000000"
	endHex   = "e4000100"
)

type entry struct {
	side int
	id   uint32
}

// Main runs the fake when the test binary was started by Command; it never returns then.
func Main() {
	if os.Getenv(EnvKey) != "1" {
		return
	}
	mode := os.Getenv("FAKE_MODE")
	first, _ := strconv.Atoi(os.Getenv("FAKE_FIRST"))
	koTurns, err := strconv.Atoi(os.Getenv("FAKE_KO_TURNS"))
	if err != nil {
		koTurns = 1 << 30
	}
	if mode == "die_on_start" {
		os.Exit(3)
	}
	out := bufio.NewWriter(os.Stdout)
	emit := func(v any) {
		b, _ := json.Marshal(v)
		out.Write(append(b, '\n'))
	}
	emit(map[string]any{"type": "ready", "sim": "fake"})
	out.Flush()
	var log []entry
	battles := 0
	busy, _ := strconv.Atoi(os.Getenv("FAKE_BUSY"))
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	for in.Scan() {
		var req map[string]any
		if json.Unmarshal(in.Bytes(), &req) != nil {
			emit(map[string]any{"type": "error", "error": "bad json"})
			emit(map[string]any{"type": "done"})
			out.Flush()
			continue
		}
		op, _ := req["op"].(string)
		switch op {
		case "quit":
			out.Flush()
			os.Exit(0)
		case "reset":
			log = nil
			battles++
			emit(map[string]any{"type": "ok"})
		case "team":
			side := int(req["side"].(float64))
			name, _ := req["name"].(string)
			seed := uint32(1)
			if s, ok := req["seed"].(float64); ok {
				seed = uint32(s)
			}
			var msgs []map[string]string
			for i, h := range []string{setupHex, viv0, viv1, viv2} {
				b, _ := hex.DecodeString(h)
				if i == 0 {
					binary.LittleEndian.PutUint32(b[4:], uint32(side))
					binary.LittleEndian.PutUint32(b[8:], seed)
					for j := 0x0c; j < 0x17; j++ {
						b[j] = 0
					}
					copy(b[0x0c:0x17], name)
					msgs = append(msgs, map[string]string{"id": "0x100ba", "hex": hex.EncodeToString(b)})
				} else {
					binary.LittleEndian.PutUint32(b[8:], uint32(side))
					msgs = append(msgs, map[string]string{"id": "0x100d1", "hex": hex.EncodeToString(b)})
				}
			}
			if os.Getenv("FAKE_V12") != "" { // batch 87: ffc_replay 1.2 also answers its own 0x100b4 lobby body
				lb := make([]byte, 0x2d8)
				binary.LittleEndian.PutUint32(lb, 0x100b4)
				binary.LittleEndian.PutUint32(lb[4:], uint32(side))
				for j, c := range name {
					if j < 8 {
						binary.LittleEndian.PutUint16(lb[0x08+2*j:], uint16(c))
					}
				}
				binary.LittleEndian.PutUint32(lb[0x1c:], 0x00050000)
				lb[0xf0] = 0xab // a marker in bytes the bot does not write: its frame must be built on this body
				msgs = append(msgs, map[string]string{"id": "0x100b4", "hex": hex.EncodeToString(lb)})
			}
			emit(map[string]any{"type": "team", "side": side, "messages": msgs})
		case "msg":
			h, _ := req["hex"].(string)
			b, err := hex.DecodeString(h)
			if err != nil || len(b) < 4 {
				emit(map[string]any{"type": "error", "error": "msg needs hex"})
				break
			}
			log = append(log, entry{int(req["from"].(float64)), binary.LittleEndian.Uint32(b)})
			emit(map[string]any{"type": "ok"})
		case "choose":
			if w, err := strconv.Atoi(os.Getenv("FAKE_KO_EASY")); err == nil && req["level"] == "easy" {
				emit(map[string]any{"type": "end", "reason": "ko", "winner": w})
				break
			}
			// FAKE_ONCE=<file>: FAKE_MODE applies until the file exists; the process that misbehaves makes it.
			if once := os.Getenv("FAKE_ONCE"); once != "" && mode != "" {
				if _, err := os.Stat(once); err == nil {
					mode = ""
				} else {
					_ = os.WriteFile(once, nil, 0o600)
				}
			}
			switch mode {
			case "die_on_choose":
				os.Exit(4)
			case "hang_on_choose":
				out.Flush()
				time.Sleep(time.Hour)
			case "garbage_on_choose":
				out.WriteString("this is not json\n")
				out.Flush()
				continue
			}
			if busy > 0 {
				busy--
				emit(map[string]any{"type": "error", "error": "worker time limit"})
				break
			}
			side := int(req["side"].(float64))
			fakeLegal(emit, log, (first+battles)%2)
			setups, ends := 0, 0
			turn := (first + battles) % 2
			acted, attacks := 0, 0
			for _, e := range log {
				switch e.id {
				case 0x100ba:
					setups++
				case 0x100e4:
					ends++
					turn ^= 1
					acted = 0
				case 0x100c9, 0x100d7:
					acted++
					if e.id == 0x100d7 {
						attacks++
					}
				}
			}
			switch {
			case setups < 2:
				emit(map[string]any{"type": "error", "error": "need one 0x100ba from each of two consoles (sides 0 and 1)"})
			case ends >= koTurns, attacks > 0 && os.Getenv("FAKE_KO_ATTACK") != "":
				emit(map[string]any{"type": "end", "reason": "ko", "winner": 1})
			case turn != side:
				emit(map[string]any{"type": "end", "reason": "recording_end", "waiting_side": turn})
			case mode == "bad_wire":
				emit(map[string]any{"type": "wire", "id": "0x100b1", "hex": "b1000100"})
			case acted == 0:
				emit(map[string]any{"type": "choice", "kind": "attack", "ms": 0.1})
				emit(map[string]any{"type": "wire", "id": "0x100c9", "hex": side1(moveHex, side)})
				emit(map[string]any{"type": "wire", "id": "0x100d7", "hex": side1(atkHex, side)})
				emit(map[string]any{"type": "bot_done", "stalled": mode == "stalled"})
			default:
				emit(map[string]any{"type": "wire", "id": "0x100e4", "hex": endHex})
				emit(map[string]any{"type": "bot_done", "how": "auto_end_turn"})
			}
		case "state":
			fakeLegal(emit, log, (first+battles)%2)
			emit(map[string]any{"type": "end", "reason": "recording_end"})
		default:
			emit(map[string]any{"type": "error", "error": "unknown op"})
		}
		emit(map[string]any{"type": "done", "op": op, "exit": 0})
		out.Flush()
	}
	os.Exit(0)
}

// fakeLegal: three vivosaurs a side; the waiting side may use two attacks with each of its first two, also after one step of rotation.
func fakeLegal(emit func(any), log []entry, turn int) {
	if os.Getenv("FAKE_LEGAL") == "" {
		return
	}
	attacks := 0
	for _, e := range log {
		if e.id == 0x100e4 {
			turn ^= 1
		}
		if e.id == 0x100d7 {
			attacks++
			emit(map[string]any{"type": "command", "side": e.side, "actor": []int{e.side, 1}, "target": []int{1 - e.side, 2}, "skill_slot": 0})
			emit(map[string]any{"type": "hit", "attacker": []int{e.side, 1}, "target": []int{1 - e.side, 2}, "result": "hit", "damage": 25})
		}
	}
	var sides [2][]map[string]int
	for s := range sides {
		for slot := 1; slot <= 3; slot++ {
			sides[s] = append(sides[s], map[string]int{"slot": slot, "row": 90 + 10*s + slot, "lp": 500 - attacks, "max_lp": 500, "zone": slot - 1, "status": 0})
		}
	}
	emit(map[string]any{"type": "state", "deciding_side": turn, "state": map[string]any{"fp": []int{200, 200}, "vivosaurs": sides}})
	var cmds []map[string]any
	for actor := 1; actor <= 2; actor++ {
		for skill := 0; skill < 2; skill++ {
			for _, shift := range []int{-1, 0, 1} {
				left := 150 - 50*skill
				if shift != 0 {
					left -= 5
				}
				cmds = append(cmds, map[string]any{"actor": []int{turn, actor}, "target": []int{1 - turn, 2}, "skill_slot": skill, "attack_id": 10 + skill, "shift": shift, "fp_left": left})
			}
		}
	}
	emit(map[string]any{"type": "legal", "side": turn, "pass": true, "commands": cmds})
}

func side1(h string, side int) string {
	b, _ := hex.DecodeString(h)
	_ = side // the command bodies carry no side field the bot relies on
	return fmt.Sprintf("%x", b)
}
