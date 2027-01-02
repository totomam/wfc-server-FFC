package relay

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"wwfc/ffcplay"
	"wwfc/logging"
	"wwfc/relay/xplay"
)

// Batch 75: the relay records every relayed (cross-region) match. Per match it measures each leg's network
// round trip (relay <-> console), retransmits and duplicates (loss), and the relay's own processing time, and
// keeps a log of every message each console sent, as raw bytes in the sender's own layout, for later decoding
// (team, vivosaurs, turn-by-turn actions). When the match ends the record is written as one gzipped JSON-lines
// file under RecordDir and a one-line summary goes to the log. Profile ids only: no addresses are stored
// (recordable takes them out of the match commands).

// browserRecords is added to RecordDir for battles of a person in the browser (batch 173). Everything that reads the match records
// (results, statistics, exports) takes them from RecordDir, so these are in none of it.
const browserRecords = "-browser"

// RecordDir is where match records are written, relative to the working directory (/opt/wfc). Empty disables
// writing (the summary is still logged). A var so tests can point it at a temp dir.
var RecordDir = "logs/relay"

// Caps keep one match (or a hostile peer on the public port) from using unbounded memory or disk.
var (
	recMaxBytes      = 4 << 20 // raw message bytes kept per match (held raw, hex only when written); beyond this only counts
	recMaxSamples    = 20000   // timing samples kept per series
	recDirMax        = int64(2 << 30)
	recMaxAge        = 90 * 24 * time.Hour
	dsAckDelay       = 100 * time.Millisecond // the DS's ack delay (decomp, gti2SendAck), taken off the typical RTT
	recMaxEvents     = 100000                 // batch 78: events kept per match, whatever their size
	recEventOverhead = 64                     // bytes counted per event on top of its payload // records hold names, nicknames and full battle logs: deleted after 90 days
)

type legStats struct {
	rttMs       []float64 // relay -> console -> relay, from acks of messages sent once (Karn: resent ones are skipped)
	retransmits int       // reliable messages the relay had to resend to this console
	twice       int       // batch 188: messages sent a second time unasked (relay_send_twice)
	dupIn       int       // reliable messages from this console that arrived again (it resent: our ack or its send was lost)
	futureIn    int       // reliable messages from this console held because they arrived ahead of a gap (each once, batch 81)
	gaps        int       // distinct gaps in this console's stream (batch 81)
	nacksIn     int       // Nacks the console sent (batch 81)
	nacksOut    int       // Nacks the relay sent the console (batch 81)
	nackAt      []float64 // when the relay sent them
	pingMs      []float64 // round trips of the relay's own Ping (batch 81): no delayed-ack wait in them
	pingAt      []float64
	keepalives  []float64 // times of the game's 4-byte keepalive message, kept compactly (batch 81)
	msgsIn      int
	bytesIn     int
	connected   time.Time
	// Batch 76: timelines (ms since start), so lag spikes and drops can be placed in the battle.
	rttAt        []float64 // when each rttMs sample was taken
	resentSilent int       // resends to a console that had already gone silent (batch 104), not in retransmits
	nackInAt     []float64 // batch 115: when the console asked for a resend
	resentAt     []float64 // when the relay resent a message to this console
	firstMsg     time.Time // first game message from this console
	lastMsg      time.Time // last message from this console
	lastHeard    time.Time // last datagram of any kind (keepalives too): who went silent first
}

// recEvent is one message a console sent, as the relay received it (before transcoding).
type recEvent struct {
	T    float64 `json:"t"`    // ms since the match was registered
	From int     `json:"from"` // 0 = player A, 1 = player B
	Rel  bool    `json:"rel"`  // reliable (DWC) or unreliable
	Kind uint16  `json:"kind"` // DWC kind: 1 game data, 2-4 DWC matching
	Hex  string  `json:"hex"`
	// HoldMs (batch 81): how long the message waited at the relay for an earlier lost one; T is when it was passed on.
	HoldMs float64 `json:"hold_ms,omitempty"`
	raw    []byte  // held raw in memory; Hex is filled only when the record is written
}

type recorder struct {
	start      time.Time
	pids       [2]uint32
	regs       [2]xplay.Region
	legs       [2]legStats
	procUs     []float64 // datagram arrival -> forwarded message handed to the peer, microseconds
	events     []recEvent
	bytes      int
	dropped    int // messages not kept because of recMaxBytes
	connected  bool
	done       bool
	cookie     uint32 // natneg session cookie (batch 81)
	endWhy     string // close | closed | idle | stopped_acking | shutdown (batch 81)
	endLeg     int    // the leg whose console ended it (-1 none)
	endAt      time.Time
	dialLeg    int // the leg the relay dialled (the console that waited), -1 if none
	dialAt     time.Time
	sameRegion bool   // batch 76: relayed only to be recorded (relay_all)
	bot        uint32 // batch 83: leg 1 is this battle bot (the relay played it); never ranked
	botLevel   string // batch 84: its AI level, pool team id and mode (friend / anyone)
	botTeam    string
	botTeams   []string // batch 105: the team of each battle
	botLevels  []string // batch 203: the level of each battle
	botEnd     string   // batch 158: why the bot's side ended
	botAI      *BotAI   // batch 158: how its AI did
	botAttack  []bool   // batch 155: whether each battle keeps the attack rules
	botMode    string
	botRows    []int    // the fielded three, then the lobby five (no names, no player)
	botPicks   []string // batch 87: one line per battle: the counter-pick and its mix, or why the pool three were kept
	botLobby   []int
	botRoster  int
	browser    bool         // batch 173: a person in the browser played the seat
	checks     *matchChecks // batch 92: the match's message checks
	last       time.Time    // last message from either console: the match's end (eviction comes later)
}

func newRecorder(p *pair) *recorder {
	return &recorder{start: p.created, pids: [2]uint32{p.pidA, p.pidB}, regs: [2]xplay.Region{p.regA, p.regB}, endLeg: -1, dialLeg: -1, checks: &p.checks}
}

func addSample(s *[]float64, v float64) {
	if len(*s) < recMaxSamples {
		*s = append(*s, v)
	}
}

func (rc *recorder) linkUp(idx int, now time.Time) {
	if rc == nil || idx < 0 || idx > 1 {
		return
	}
	rc.connected = true
	rc.last = now
	if rc.legs[idx].connected.IsZero() {
		rc.legs[idx].connected = now
	}
}

func (rc *recorder) message(idx int, reliable bool, kind uint16, msg []byte, now time.Time) {
	rc.messageHeld(idx, reliable, kind, msg, now, 0)
}

// keepaliveMsg is the game's own keepalive (kind 1, type 1, length 4, no id), about 90% of all messages. Batch 81
// keeps its times in a compact per-leg list instead of a full event each.
var keepaliveMsg = []byte{0x01, 0x01, 0x04, 0x00}

// messageHeld records a message; hold is how long it waited at the relay for an earlier lost one (batch 81).
func (rc *recorder) messageHeld(idx int, reliable bool, kind uint16, msg []byte, now time.Time, hold time.Duration) {
	if rc == nil || idx < 0 || idx > 1 {
		return
	}
	if kind == 1 && bytes.Equal(msg, keepaliveMsg) {
		rc.last = now
		g := &rc.legs[idx]
		if g.firstMsg.IsZero() {
			g.firstMsg = now
		}
		g.lastMsg = now
		g.msgsIn++
		g.bytesIn += len(msg)
		if len(g.keepalives) < recMaxSamples*5 {
			g.keepalives = append(g.keepalives, rc.ms(now))
		}
		return
	}
	rc.last = now
	g := &rc.legs[idx]
	if g.firstMsg.IsZero() {
		g.firstMsg = now
	}
	g.lastMsg = now
	rc.legs[idx].msgsIn++
	rc.legs[idx].bytesIn += len(msg)
	// Batch 78: each event also costs its own bookkeeping, so empty or tiny messages cannot grow memory unbounded.
	cost := len(msg) + recEventOverhead
	if rc.bytes+cost > recMaxBytes || len(rc.events) >= recMaxEvents {
		rc.dropped++
		return
	}
	rc.bytes += cost
	ev := recEvent{T: float64(now.Sub(rc.start).Microseconds()) / 1000, From: idx, Rel: reliable, Kind: kind, raw: msg}
	if hold > 0 {
		ev.HoldMs = float64(hold.Microseconds()) / 1000
	}
	rc.events = append(rc.events, ev)
}

// ms is t as milliseconds since the match was registered (0 when t is unset).
func (rc *recorder) ms(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Sub(rc.start).Microseconds()) / 1000
}

func (rc *recorder) rtt(idx int, v float64, now time.Time) {
	if rc == nil || idx < 0 || idx > 1 {
		return
	}
	if len(rc.legs[idx].rttMs) < recMaxSamples {
		rc.legs[idx].rttMs = append(rc.legs[idx].rttMs, v)
		rc.legs[idx].rttAt = append(rc.legs[idx].rttAt, rc.ms(now))
	}
}

// silentAfter: a console not heard for this long has gone (it sends a keepalive about every half second).
const silentAfter = 5 * time.Second

func (rc *recorder) resent(idx int, now time.Time) {
	if rc == nil || idx < 0 || idx > 1 {
		return
	}
	if h := rc.legs[idx].lastHeard; !h.IsZero() && now.Sub(h) > silentAfter {
		rc.legs[idx].resentSilent++ // the console has gone: not a sign of a bad connection
		return
	}
	rc.legs[idx].retransmits++
	if len(rc.legs[idx].resentAt) < recMaxSamples {
		rc.legs[idx].resentAt = append(rc.legs[idx].resentAt, rc.ms(now))
	}
}

// sentTwice counts a message sent a second time unasked.
func (rc *recorder) sentTwice(idx int) {
	if rc != nil && idx >= 0 && idx <= 1 {
		rc.legs[idx].twice++
	}
}

// nackIn notes that the console asked for a resend.
func (rc *recorder) nackIn(idx int, now time.Time) {
	if rc == nil || idx < 0 || idx > 1 {
		return
	}
	g := &rc.legs[idx]
	g.nacksIn++
	if len(g.nackInAt) < recMaxSamples {
		g.nackInAt = append(g.nackInAt, rc.ms(now))
	}
}

func (rc *recorder) nackOut(idx int, now time.Time) {
	if rc == nil || idx < 0 || idx > 1 {
		return
	}
	rc.legs[idx].nacksOut++
	if len(rc.legs[idx].nackAt) < recMaxSamples {
		rc.legs[idx].nackAt = append(rc.legs[idx].nackAt, rc.ms(now))
	}
}

func (rc *recorder) ping(idx int, ms float64, now time.Time) {
	if rc == nil || idx < 0 || idx > 1 {
		return
	}
	if len(rc.legs[idx].pingMs) < recMaxSamples {
		rc.legs[idx].pingMs = append(rc.legs[idx].pingMs, ms)
		rc.legs[idx].pingAt = append(rc.legs[idx].pingAt, rc.ms(now))
	}
}

func (rc *recorder) heard(idx int, now time.Time) {
	if rc != nil && idx >= 0 && idx <= 1 {
		rc.legs[idx].lastHeard = now
	}
}

func pct(s []float64, p float64) float64 {
	if len(s) == 0 {
		return 0
	}
	c := append([]float64(nil), s...)
	sort.Float64s(c)
	i := int(p * float64(len(c)-1))
	return c[i]
}

func minOf(s []float64) float64 {
	if len(s) == 0 {
		return 0
	}
	m := s[0]
	for _, v := range s {
		if v < m {
			m = v
		}
	}
	return m
}

// LegSummary is one console's side of a relayed match.
type LegSummary struct {
	PID         uint32  `json:"pid"`
	Region      string  `json:"region"`
	RTTSamples  int     `json:"rtt_samples"`
	RTTMinMs    float64 `json:"rtt_min_ms"`
	RTTP50Ms    float64 `json:"rtt_p50_ms"`
	RTTP95Ms    float64 `json:"rtt_p95_ms"`
	RTTMaxMs    float64 `json:"rtt_max_ms"`
	RTTP50NetMs float64 `json:"rtt_p50_net_ms"` // batch 80: p50 less the DS's delayed ack (never below the minimum)
	// Batch 81.
	PingSamples       int     `json:"ping_samples"` // the relay's own Ping round trips (true RTT, no delayed ack)
	PingMinMs         float64 `json:"ping_min_ms"`
	PingP50Ms         float64 `json:"ping_p50_ms"`
	PingP95Ms         float64 `json:"ping_p95_ms"`
	Gaps              int     `json:"gaps"`      // distinct gaps (losses on the way in)
	NacksIn           int     `json:"nacks_in"`  // the console asked for a resend
	NacksOut          int     `json:"nacks_out"` // the relay asked the console for a resend
	Keepalives        int     `json:"keepalives"`
	Role              string  `json:"role"`                         // connected (called the relay) or dialed (the relay called it)
	DialMs            float64 `json:"dial_ms"`                      // when the relay dialled it (dialed role only)
	RetransmitsSilent int     `json:"retransmits_silent,omitempty"` // resent after the console went silent (batch 104)
	SentTwice         int     `json:"sent_twice,omitempty"`         // batch 188: a second copy sent unasked, not in retransmits
	Retransmits       int     `json:"retransmits"`
	DuplicatesIn      int     `json:"duplicates_in"`
	GapsIn            int     `json:"gaps_in"`
	MessagesIn        int     `json:"messages_in"`
	BytesIn           int     `json:"bytes_in"`
	ConnectedMs       float64 `json:"connected_ms"`  // console finished the handshake (ms since the match was registered)
	FirstMsgMs        float64 `json:"first_msg_ms"`  // first message
	LastMsgMs         float64 `json:"last_msg_ms"`   // last message
	LastHeardMs       float64 `json:"last_heard_ms"` // last datagram of any kind
}

// Summary is the header line of a match record (and the basis of the log line).
type Summary struct {
	Start      time.Time      `json:"start"`
	DurationS  float64        `json:"duration_s"`
	Legs       [2]LegSummary  `json:"legs"`
	ProcP50Us  float64        `json:"relay_proc_p50_us"`
	ProcP99Us  float64        `json:"relay_proc_p99_us"`
	ProcMaxUs  float64        `json:"relay_proc_max_us"`
	OneWayMs   float64        `json:"relayed_one_way_typical_ms"`        // (p50 A + p50 B)/2 + relay p50: console -> relay -> console
	OneWayMin  float64        `json:"relayed_one_way_best_ms"`           // same from the minimum RTTs
	SameRegion bool           `json:"same_region"`                       // relayed only for recording (relay_all)
	FirstGone  int            `json:"first_silent_leg"`                  // the leg whose console went silent first (-1 unknown); see end_leg
	Cookie     uint32         `json:"natneg_cookie"`                     // batch 81: joins the natneg log lines for this match
	Browser    bool           `json:"browser_play,omitempty"`            // batch 173: leg 1 is a person in the browser; the battle_bot fields describe the seat
	BattleBot  uint32         `json:"battle_bot,omitempty"`              // batch 83: leg 1 is this bot profile, played by the server
	Ranked     *bool          `json:"ranked,omitempty"`                  // batch 83: false for a bot match (never counts for ranked)
	BotLevel   string         `json:"battle_bot_level,omitempty"`        // batch 84: the bot's AI level
	BotTeam    string         `json:"battle_bot_team,omitempty"`         // batch 84: the bot's pool team id
	BotMode    string         `json:"battle_bot_mode,omitempty"`         // batch 84: friend | anyone
	BotLevels  []string       `json:"battle_bot_levels,omitempty"`       // batch 203: the AI level of each battle
	BotTeams   []string       `json:"battle_bot_teams,omitempty"`        // batch 105: the team of each battle (a rematch brings another)
	BotAttack  []bool         `json:"battle_bot_attack_rules,omitempty"` // batch 155: each battle: with the attack rules (a trial)
	BotRows    []int          `json:"battle_bot_rows,omitempty"`         // batch 84: the bot's fielded vivosaur rows
	BotLobby   []int          `json:"battle_bot_lobby,omitempty"`        // batch 84: the five rows of its lobby preview
	BotRoster  int            `json:"battle_bot_roster,omitempty"`       // batch 84: the pool entry's roster number
	CheckHits  map[string]int `json:"check_hits,omitempty"`              // batch 92: message checks broken: "leg<i> <rule> <id>" -> times
	BotPicks   []string       `json:"battle_bot_picks,omitempty"`        // batch 87: each battle's counter-pick (friend battles)
	BotEnd     string         `json:"battle_bot_end,omitempty"`          // batch 158: why the bot's side ended (end_reason is the console's answer to that)
	BotAI      *BotAI         `json:"battle_bot_ai,omitempty"`           // batch 158
	EndReason  string         `json:"end_reason"`                        // batch 81: close | closed | idle | stopped_acking | shutdown | left (batch 187: login closed and silent)
	EndLeg     int            `json:"end_leg"`                           // batch 81: the leg whose console ended it (-1 none)
	EndMs      float64        `json:"end_ms"`
	Vanished   uint32         `json:"vanished_pid,omitempty"` // batch 198: the profile whose console vanished (vanished()); left out = none or not known
	Events     int            `json:"events"`
	Dropped    int            `json:"events_not_kept"`
	RecordFile string         `json:"-"`
}

// BotAI is how the bot's AI did in one session.
type BotAI struct {
	Decisions  int      `json:"decisions"`
	MedianMs   int      `json:"median_ms"`
	MaxMs      int      `json:"max_ms"`
	AskedAgain int      `json:"asked_again,omitempty"` // it answered an error
	Restarted  string   `json:"restarted,omitempty"`   // why its process was replaced
	Replaced   []string `json:"replaced,omitempty"`    // moves the server did not play: battle, attack, why, what instead
}

func regionName(r xplay.Region) string {
	if r == xplay.JP {
		return "JP"
	}
	return "US"
}

func (rc *recorder) summary(end time.Time) Summary {
	s := Summary{Start: rc.start.UTC(), DurationS: end.Sub(rc.start).Seconds(), Events: len(rc.events), Dropped: rc.dropped,
		ProcP50Us: pct(rc.procUs, .5), ProcP99Us: pct(rc.procUs, .99), ProcMaxUs: pct(rc.procUs, 1)}
	for i := 0; i < 2; i++ {
		g := rc.legs[i]
		s.Legs[i] = LegSummary{PID: rc.pids[i], Region: regionName(rc.regs[i]), RTTSamples: len(g.rttMs),
			RTTMinMs: minOf(g.rttMs), RTTP50Ms: pct(g.rttMs, .5), RTTP95Ms: pct(g.rttMs, .95), RTTMaxMs: pct(g.rttMs, 1),
			Retransmits: g.retransmits, RetransmitsSilent: g.resentSilent, SentTwice: g.twice, DuplicatesIn: g.dupIn, GapsIn: g.futureIn, MessagesIn: g.msgsIn, BytesIn: g.bytesIn,
			ConnectedMs: rc.ms(g.connected), FirstMsgMs: rc.ms(g.firstMsg), LastMsgMs: rc.ms(g.lastMsg), LastHeardMs: rc.ms(g.lastHeard),
			PingSamples: len(g.pingMs), PingMinMs: minOf(g.pingMs), PingP50Ms: pct(g.pingMs, .5), PingP95Ms: pct(g.pingMs, .95),
			Gaps: g.gaps, NacksIn: g.nacksIn, NacksOut: g.nacksOut, Keepalives: len(g.keepalives), Role: "connected"}
		if rc.dialLeg == i {
			s.Legs[i].Role, s.Legs[i].DialMs = "dialed", rc.ms(rc.dialAt)
		}
	}
	s.SameRegion = rc.sameRegion
	if rc.checks != nil && len(rc.checks.hits) > 0 {
		s.CheckHits = maps.Clone(rc.checks.hits) // the file is written off the relay lock
	}
	if rc.bot != 0 {
		no := false
		s.BattleBot, s.Ranked, s.Browser = rc.bot, &no, rc.browser
		s.BotLevel, s.BotTeam, s.BotMode = rc.botLevel, rc.botTeam, rc.botMode
		s.BotRows, s.BotLobby, s.BotRoster, s.BotPicks, s.BotTeams = rc.botRows, rc.botLobby, rc.botRoster, rc.botPicks, rc.botTeams
		s.BotLevels = rc.botLevels
		s.BotAttack, s.BotEnd, s.BotAI = rc.botAttack, rc.botEnd, rc.botAI
		s.Legs[1].Role = "bot"
	}
	s.Cookie, s.EndReason, s.EndLeg, s.EndMs = rc.cookie, rc.endWhy, rc.endLeg, rc.ms(rc.endAt)
	s.FirstGone = -1
	if a, b := rc.legs[0].lastHeard, rc.legs[1].lastHeard; !a.IsZero() && !b.IsZero() && !a.Equal(b) {
		s.FirstGone = 0
		if b.Before(a) {
			s.FirstGone = 1
		}
	}
	// Batch 80: the DS acks a reliable message dsAckDelay after it arrives (gti2SendAck, decomp), so an ack-timed
	// round trip includes that wait. The typical figure uses p50 less that delay, never below the measured minimum;
	// the raw p50 stays in the legs.
	for i := range s.Legs {
		net := s.Legs[i].RTTP50Ms - float64(dsAckDelay.Milliseconds())
		if net < s.Legs[i].RTTMinMs {
			net = s.Legs[i].RTTMinMs
		}
		s.Legs[i].RTTP50NetMs = net
	}
	s.OneWayMs = (s.Legs[0].RTTP50NetMs+s.Legs[1].RTTP50NetMs)/2 + s.ProcP50Us/1000
	if s.Legs[0].PingSamples > 0 && s.Legs[1].PingSamples > 0 {
		// Batch 81: the relay's own Ping is the true round trip; prefer it when both legs have samples.
		s.OneWayMs = (s.Legs[0].PingP50Ms+s.Legs[1].PingP50Ms)/2 + s.ProcP50Us/1000
	}
	s.OneWayMin = (s.Legs[0].RTTMinMs+s.Legs[1].RTTMinMs)/2 + s.ProcP50Us/1000
	s.Vanished = s.vanished()
	return s
}

func (s Summary) logLine() string {
	return fmt.Sprintf("relayed match %d(%s) vs %d(%s) %.0fs: one-way typical %.1fms best %.1fms | leg A rtt min/p50net/p95 %.1f/%.1f/%.1fms resent %d | leg B %.1f/%.1f/%.1fms resent %d | relay p50 %.0fus p99 %.0fus | %d msgs",
		s.Legs[0].PID, s.Legs[0].Region, s.Legs[1].PID, s.Legs[1].Region, s.DurationS, s.OneWayMs, s.OneWayMin,
		s.Legs[0].RTTMinMs, s.Legs[0].RTTP50NetMs, s.Legs[0].RTTP95Ms, s.Legs[0].Retransmits,
		s.Legs[1].RTTMinMs, s.Legs[1].RTTP50NetMs, s.Legs[1].RTTP95Ms, s.Legs[1].Retransmits,
		s.ProcP50Us, s.ProcP99Us, s.Events) + s.botNote()
}

// botNote marks a battle bot match in the log line (batch 83).
func (s Summary) botNote() string {
	if s.BattleBot == 0 {
		return ""
	}
	if s.Browser {
		return fmt.Sprintf(" | browser battle, seat %d team %s (not ranked)", s.BattleBot, s.BotTeam)
	}
	return fmt.Sprintf(" | battle bot %d %s level %s team %s (not ranked)", s.BattleBot, s.BotMode, s.BotLevel, s.BotTeam)
}

// finish logs the summary and writes the record. Called once, off the relay lock (the recorder is no longer
// reachable from the relay by then).
func (rc *recorder) finish(end time.Time) {
	if rc == nil || !rc.connected {
		return
	}
	if !rc.last.IsZero() && rc.last.Before(end) {
		end = rc.last
	}
	s := rc.summary(end)
	logging.Notice("RELAY", s.logLine())
	if RecordDir == "" {
		return
	}
	dir := RecordDir
	if rc.browser {
		dir += browserRecords
	}
	if err := writeRecord(dir, s, rc.events, rc.timelines()); err != nil {
		logging.Error("RELAY", "writing match record:", err)
		return
	}
	// Batch 89: the battle record (ffc_battles.record_file) names the file, found by the session's NATNEG cookie. A
	// battle bot match has no battle record.
	if rc.bot == 0 {
		recordWritten(rc.cookie, rc.pids[0], rc.pids[1], recordName(s), s.Vanished)
	}
}

// recordWritten is ffcplay.RecordWritten (a test replaces it).
var recordWritten = ffcplay.RecordWritten

// vanishedAfter: a console that was last heard this long before the other one vanished. In a normal end both are heard until about
// the same moment (0.6 s apart at most in the records); a console that was switched off or lost its Wi-Fi was silent for 7 to 20 s.
const vanishedAfter = 5 * time.Second

// vanished is the profile whose console vanished, 0 = none or not known (batch 150).
func (s *Summary) vanished() uint32 {
	if s.EndReason == "left" && s.EndLeg >= 0 && s.EndLeg < len(s.Legs) {
		return s.Legs[s.EndLeg].PID // batch 187: known, and too soon for the figures below
	}
	a, b := s.Legs[0], s.Legs[1]
	if a.LastHeardMs <= 0 || b.LastHeardMs <= 0 {
		return 0
	}
	switch d := time.Duration((b.LastHeardMs - a.LastHeardMs) * float64(time.Millisecond)); {
	case d >= vanishedAfter:
		return a.PID
	case d <= -vanishedAfter:
		return b.PID
	}
	return 0
}

// recordName is the file name of a match record: the UTC start time and the two profile ids (no addresses).
func recordName(s Summary) string {
	return fmt.Sprintf("%s_%d_%d.jsonl.gz", s.Start.Format("20060102-150405"), s.Legs[0].PID, s.Legs[1].PID)
}

// timeline is one per-leg series written after the events: {"leg":0,"series":"rtt_ms","points":[[t,v],...]}.
type timeline struct {
	Leg    int          `json:"leg"`
	Series string       `json:"series"`
	Points [][2]float64 `json:"points,omitempty"`
	Times  []float64    `json:"times,omitempty"` // batch 81: event times only (keepalives, nacks)
}

func (rc *recorder) timelines() []timeline {
	var out []timeline
	for i := 0; i < 2; i++ {
		g := rc.legs[i]
		rt := timeline{Leg: i, Series: "rtt_ms"}
		for k := range g.rttMs {
			rt.Points = append(rt.Points, [2]float64{g.rttAt[k], g.rttMs[k]})
		}
		rs := timeline{Leg: i, Series: "resent"}
		for _, t := range g.resentAt {
			rs.Points = append(rs.Points, [2]float64{t, 1})
		}
		out = append(out, rt, rs)
		// Batch 81 series.
		pg := timeline{Leg: i, Series: "ping_ms"}
		for k := range g.pingMs {
			pg.Points = append(pg.Points, [2]float64{g.pingAt[k], g.pingMs[k]})
		}
		out = append(out, pg,
			timeline{Leg: i, Series: "nack_in", Times: g.nackInAt},
			timeline{Leg: i, Series: "nack_out", Times: g.nackAt},
			timeline{Leg: i, Series: "keepalive", Times: g.keepalives})
	}
	return out
}

func writeRecord(dir string, s Summary, events []recEvent, tls []timeline) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	name := recordName(s)
	tmp := filepath.Join(dir, "."+name+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(f)
	bw := bufio.NewWriter(zw)
	enc := json.NewEncoder(bw)
	err = enc.Encode(struct {
		Summary Summary `json:"summary"`
	}{s})
	for i := 0; err == nil && i < len(events); i++ {
		e := events[i]
		e.Hex, e.raw = hex.EncodeToString(e.raw), nil
		err = enc.Encode(e)
	}
	for i := 0; err == nil && i < len(tls); i++ {
		err = enc.Encode(tls[i])
	}
	if err == nil {
		err = bw.Flush()
	}
	if e := zw.Close(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	pruneRecords(dir, recDirMax, recMaxAge, time.Now())
	return nil
}

// pruneRecords deletes records older than maxAge, then the oldest while the directory is over max bytes.
func pruneRecords(dir string, max int64, maxAge time.Duration, now time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fi struct {
		name string
		size int64
	}
	var fs []fi
	var total int64
	for _, e := range ents {
		tmp := strings.HasSuffix(e.Name(), ".tmp") // left by a crash while writing
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl.gz") && !tmp {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if tmp {
			if now.Sub(info.ModTime()) > 24*time.Hour {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
			continue
		}
		if now.Sub(info.ModTime()) > maxAge {
			_ = os.Remove(filepath.Join(dir, e.Name()))
			continue
		}
		fs = append(fs, fi{e.Name(), info.Size()})
		total += info.Size()
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].name < fs[j].name }) // names start with the UTC time
	for i := 0; total > max && i < len(fs); i++ {
		if os.Remove(filepath.Join(dir, fs[i].name)) == nil {
			total -= fs[i].size
		}
	}
}
