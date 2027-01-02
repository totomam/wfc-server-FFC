// Package ffcmatch: server-side matchmaking tuning for Fossil Fighters Champions "Battle with Anyone"
// (ffc-decomp ROADMAP #34; design note docs/sessions/s102-online/matchmaking_tuning.md in the decomp repo).
//
// How FFC matches: every searcher hosts a QR2 session (custom key "Rank" = the best of its 3 saved teams'
// rank values, ov007 0x021b10a8) and repeatedly asks the server browser for "dwc_mver = .. and dwc_pid != <me>
// and .. dwc_mtype = 0 ..". The client scores every returned host with 9999 - |myRank - hostRank| (ov007
// 0x021b112c) and reserves the best one. So the client already prefers the closest Rank; the only server lever
// is WHICH hosts it returns. This package removes hosts from that list for a short while:
//   - Rank window: |Rank - myRank| <= RankWindow + RankWidenPerSec * seconds searching.
//   - Region: during RegionSec, only hosts whose game code ends in the same region letter (VDEE/VDEP/VDEJ).
//   - Rematch: during RematchSec, not the opponent of my last match (if it was < RematchMemory ago).
//
// After OpenAfterSec every rule is off, so nobody waits longer than stock past that point (an empty list just makes
// the client query again a few seconds later). Friend battles (other match types) and self lookups are untouched.
// Settings: defaults below, overridable by ffc_match.json in the server working dir (re-read when it changes).
package ffcmatch

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"

	"wwfc/logging"
)

const GameName = "dental2ds"

type Config struct {
	Enabled         bool    `json:"enabled"`
	RankWindow      int     `json:"rank_window"`        // initial allowed |Rank difference|
	RankWidenPerSec float64 `json:"rank_widen_per_sec"` // window growth per second of searching
	RegionSec       int     `json:"region_sec"`         // same-region-only time; 0 = off
	RematchSec      int     `json:"rematch_sec"`        // avoid-last-opponent time; 0 = off
	RematchMemory   int     `json:"rematch_memory_sec"` // how long a match counts as "last" (seconds)
	OpenAfterSec    int     `json:"open_after_sec"`     // every rule off after this many seconds
	DefaultRank     int     `json:"default_rank"`       // host without a Rank key (the client also uses 10)
	// WidenHostState: evaluate the first query's "dwc_hoststate = 2" as "hoststate 0 or 2", so a joiner also
	// finds players that are still waiting (hoststate 0) on its first query instead of its second (s213).
	// Off unless the key is set to true; independent of Enabled (which only switches the rank/region/rematch rules).
	WidenHostState bool `json:"widen_hoststate"`
	// HoldEmptyMs: an empty Battle with Anyone answer is held up to this long while the server waits for a
	// compatible host to register (0 = answer at once, stock). See serverbrowser/ffc_hold.go for the cap.
	// Off (0) unless the key is set; independent of Enabled. Suggested value: SuggestedHoldEmptyMs.
	HoldEmptyMs int `json:"hold_empty_ms"`
	// HoldMaxConcurrent: at most this many Battle with Anyone answers are held at the same time; beyond it an
	// empty answer is sent at once (stock). Missing key or <= 0 = DefaultHoldMaxConcurrent.
	HoldMaxConcurrent int `json:"hold_max_concurrent"`

	// Friend match (dental2ds) settings. Each is off (0 = stock) unless its own key is set; independent of Enabled.
	//
	// SelfLookupWaitMs: a "dwc_pid = X" lookup that finds nothing re-checks for up to this long instead of
	// answering an empty list at once (an empty answer costs the DS 12 s). Suggested 150.
	SelfLookupWaitMs int `json:"self_lookup_wait_ms"`
	// SelfLookupAuthWaitMs: the host's own lookup is answered only once its QR2 session has answered the QR2
	// challenge (the DS then knows its own public address and recognises its entry), waiting at most this long
	// (max 2000). Suggested 1000.
	SelfLookupAuthWaitMs int `json:"self_lookup_auth_wait_ms"`
	// FriendResvHoldMs: a guest's RESERVATION is held until the host's self-lookup has been answered, at most this
	// long (clamped to 2000: the guest resends every 3 s). Suggested 2000.
	FriendResvHoldMs int `json:"friend_resv_hold_ms"`

	// Same-home NATNEG (natneg/same_home.go). Both off unless set; independent of Enabled.
	// NatnegSameHomeShadow: log the pairs that would get each other's local address, and how the real (public)
	// attempt ended, without changing anything.
	NatnegSameHomeShadow bool `json:"natneg_same_home_shadow"`
	// NatnegSameHomeLocal: send such a pair each other's local address in CONNECT, once per pair of profiles;
	// every later attempt for that pair uses the public address.
	NatnegSameHomeLocal bool `json:"natneg_same_home_local"`

	// RelayCrossRegion (batch 67, owner 2026-12-18): when a match pairs two different FFC regions (US VDEE and JP
	// VDEJ), broker it through the server as a relay so the two stock consoles can play without either one being
	// patched, and transcode the team packet between the two layouts (package relay). Same-region matches relay only with
	// RelayAll. This flag only gates WHICH matches relay; it delivers no code to any console.
	RelayCrossRegion bool `json:"relay_cross_region"`

	// RelayListenAddr / RelayPublicEndpoint (batch 68): where the cross-region relay binds (host:port, e.g.
	// ":27903") and the public IPv4 "a.b.c.d:port" natneg hands both consoles as the peer address. The relay
	// starts when both are set; RelayCrossRegion and RelayAll decide which matches use it.
	RelayListenAddr     string `json:"relay_listen_addr"`
	RelayPublicEndpoint string `json:"relay_public_endpoint"`

	// RelayTestProfiles (batch 68): when non-empty, only matches where BOTH profile ids are in this list are
	// relayed, so a cross-region pair can be tried on specific consoles before a global rollout. Empty = every
	// cross-region pair relays. Read live, so it (and relay_cross_region) can be changed with no restart.
	RelayTestProfiles []uint32 `json:"relay_test_profiles"`

	// RelayAll (batch 76, owner 2026-12-19: "run everyone through the relay and collect as much data as
	// possible"): also relay same-region FFC matches (US-US, JP-JP), so every battle is measured and recorded.
	// Needs relay_cross_region on too (that stays the master switch: off = nothing relays). Same-region relayed
	// traffic is forwarded untouched. Read live. The relay's own safety switch turns it off by itself for 30
	// minutes after 3 relayed matches in a row fail to connect (relay.SameRegionAllowed).
	RelayAll bool `json:"relay_all"`

	// RelayAllPercent (batch 77, owner 2026-12-19: "route half through the relay and half not to do A B
	// testing"): with relay_all on, the share (1-99) of same-region battles that relay; the rest go direct as the
	// control group. Each battle is assigned at random and the arm is logged ("A/B same-region arm=...") so
	// relayed and direct battles can be compared. 0 or 100+ = every same-region battle relays. Read live.
	RelayAllPercent int `json:"relay_all_percent"`

	// RelayFallback (batch 92): when a same-region pair whose relayed match failed may play direct (relay/fallback.go),
	// and when failures may pause same-region relaying (relay.SameRegionAllowed):
	//   "any"    (default, batch 79) any failure, a console's own report included;
	//   "server" only when the relay heard nothing from either console of that match;
	//   "off"    never: no pair goes direct and nothing pauses the relay.
	// Read live.
	RelayFallback string `json:"relay_fallback"`

	// RelayValueRulesOff (batch 121): the relay only logs game messages with values the game doesn't have, instead of
	// ending the match (relay/msgcheck.go, valueRules). Read live.
	RelayValueRulesOff bool `json:"relay_value_rules_off"`

	// RelaySendTwice (batch 188): the relay sends each game message (not the keepalives) a second time a moment later: "weak" = to
	// consoles whose connection lost something in the last two minutes, "all" = to every console. "" = never. Read live.
	RelaySendTwice string `json:"relay_send_twice"`

	// RelayLeftOff (batch 187): don't end a match when a player's login has closed and the console is silent; the other console then
	// waits its own 20 s (relay/left.go). Read live.
	RelayLeftOff bool `json:"relay_left_off"`

	// NNCookieGroupOnly (batch 132): how NATNEG cookies are matched to a match group (qr2/message.go). Read live.
	NNCookieGroupOnly bool `json:"nn_cookie_group_only"`

	// Battle bot (batch 83, proof of concept, package battlebot): a player who adds a bot profile's friend code and
	// hosts a friend battle gets the server as the opponent. The server joins as the guest through the relay; since
	// batch 84 it fields a random pool team and plays with the ffc_replay AI (serve mode). Off unless battle_bot is true AND
	// battle_bot_profiles lists at least one id; it also needs the relay running (relay_listen_addr and
	// relay_public_endpoint). Read live. Battles against a bot never count for ranked.
	BattleBot         bool     `json:"battle_bot"`
	BattleBotProfiles []uint32 `json:"battle_bot_profiles"` // bot profile ids (999000000..999099999: no player can hold one)
	// BattleBotUSOnly (batch 111): the bot plays both versions of the game (the relay converts its messages for a
	// Japanese console); true = only the US one again.
	BattleBotUSOnly bool `json:"battle_bot_us_only"`
	// BattleBotClauseOff (batch 115): true = the bot no longer keeps the tournament's confusion clause (battlebot/clause.go).
	BattleBotClauseOff bool `json:"battle_bot_confusion_clause_off"`
	// BattleBotAttackRules (batch 155, a trial): in this percentage of its battles the bot attacks instead of using a status move
	// without damage against several opponents, and before it ends a turn without an attack. 0 = never, 100 = always.
	BattleBotAttackRules int `json:"battle_bot_attack_rules_pct"`
	// BattleBotAvoid (batch 160): species (row numbers) the bot fields in friend battles only when its other choices are clearly worse.
	BattleBotAvoid []int `json:"battle_bot_avoid"`
	// BattleBotRememberDays (batch 155): in friend battles the bot chooses its team by the five the player showed last time, if that
	// was at most this many days ago. 0 = off: it goes through all teams.
	BattleBotRememberDays int `json:"battle_bot_remember_days"`
	// BattleBotStrongTeams (batch 155): the file with stronger teams (ffc-assets replay/bot_sets5.json) for players whose last five
	// had two or more S or A tier vivosaurs; needs battle_bot_remember_days. "" = off.
	BattleBotStrongTeams string `json:"battle_bot_strong_teams"`
	// BattleBotTierTeams (batch 184): the file with teams for each tier limit (ffc-assets replay/bot_sets5.json, "limit_F" to
	// "limit_S+"). The bot then brings a team of the tier the player used last (needs battle_bot_remember_days), and B tier teams to
	// players it does not know in Battle with Anyone. "" = off. It goes before battle_bot_strong_teams.
	BattleBotTierTeams string `json:"battle_bot_tier_teams"`
	// BattleBotAISocket (batch 159): the unix socket of the AI's own service (deploy/ffc-bot-ai.socket). "" = the server starts
	// battle_bot_sim itself. The service names its own program and data file.
	BattleBotAISocket string `json:"battle_bot_ai_socket"`
	// BattleBotMax: at most this many bot matches at once (reserving, connecting or playing). <= 0 = 3.
	BattleBotMax int `json:"battle_bot_max"`
	// BattleBotJoinDelayMs: how long after a player starts hosting a friend battle the bot reserves a seat. <= 0 =
	// 2000 (batch 84; was 8000). The bot also never joins while another (human) mutual friend of the host is online.
	BattleBotJoinDelayMs int `json:"battle_bot_join_delay_ms"`
	// BattleBotBattles: battles per session; after that many the bot answers "quit" instead of "rematch". <= 0 = 3.
	BattleBotBattles int `json:"battle_bot_battles"`
	// BattleBotMinutes (batch 188): after battle_bot_battles battles the bot still agrees to a rematch while the session is younger than
	// this and a seat is free for somebody else. 0 = the number of battles alone decides. At most 60: the bot gives up at 90 minutes.
	BattleBotMinutes int `json:"battle_bot_minutes"`
	// BattleBotNicknames, BattleBotNicknamesJP (batch 189): the names the bot's vivosaurs get at random, for US and Japanese consoles (at most
	// 16 and 8 characters are shown). Empty = the lists in relay/bot_names.go.
	BattleBotNicknames   []string `json:"battle_bot_nicknames"`
	BattleBotNicknamesJP []string `json:"battle_bot_nicknames_jp"`
	// BattleBotPlainColours (batch 191): no random colours for the bot's vivosaurs.
	BattleBotPlainColours bool `json:"battle_bot_plain_colours"`
	// BattleBotSameVivosaur (batch 194): the bot fields the same vivosaur against the same player at most this many battles in a row.
	// 0 or below = no limit (batch 205; 0 was 2 before).
	BattleBotSameVivosaur int `json:"battle_bot_same_vivosaur_max"`
	// BattleBotPauseMs (batch 188): the bot sends a command at the earliest this long after the console asked for it. 0 = 1800; 500 to 5000.
	BattleBotPauseMs int `json:"battle_bot_pause_ms"`

	// Batch 84: real AI moves, a random team from a pool, Battle with Anyone. Every key read live.
	// BattleBotSim / BattleBotPack: the ffc_replay binary run in serve mode (one process per bot match) and its data
	// pack. "" = DefaultBattleBotSim / DefaultBattleBotPack.
	BattleBotSim  string `json:"battle_bot_sim"`
	BattleBotPack string `json:"battle_bot_pack"`
	// BattleBotTeams: team pool files (bot_teams.json format: any number of named lists of {"rows":[a,b,c],
	// "kaseki":[...]} plus optional "roster_rows"/"roster_kaseki" (all five); every list counts). Empty =
	// [DefaultBattleBotTeams], the 150 tournament teams. BattleBotTeamLists: only these list names (empty = all lists).
	BattleBotTeams     []string `json:"battle_bot_teams"`
	BattleBotTeamLists []string `json:"battle_bot_team_lists"`
	// BattleBotName: the bot's name (status, team messages); ASCII, at most 8 characters. "" = "FFC Bot".
	BattleBotName string `json:"battle_bot_name"`
	// BattleBotLevel: the AI level for every bot match: easy, normal or hard. "" = hard; "boss" is treated as hard.
	BattleBotLevel string `json:"battle_bot_level"`
	// BattleBotHosts (batch 84 v2, builder review): when non-empty, the bot joins only these host profile ids (friend
	// battles and Battle with Anyone), for a scoped live test. Empty = any eligible host.
	BattleBotHosts []uint32 `json:"battle_bot_hosts"`
	// BattleBotSeerHosts (batch 200, a test): only against these host profile ids the bot plays as the "seer" (battlebot/seer.go): the AI
	// knows the battle's coming random numbers and always brings the same S+ team. Empty = nobody. Needs ffc_replay 1.22.
	BattleBotSeerHosts []uint32 `json:"battle_bot_seer_hosts"`
	// BattleBotPractice (batch 208): against these host profile ids the bot brings only the teams of this file, whatever tier they play; its
	// level follows them as usual (battlebot/practice.go).
	BattleBotPractice map[uint32]string `json:"battle_bot_practice_teams"`
	// BattleBotLadder (batch 203): the bot's strength follows the player over 20 levels (battlebot/ladder.go): one up after three wins in a row
	// against it, one down after three losses in a row. Needs battle_bot_remember_days and ffc_replay 1.23. It goes before battle_bot_level.
	BattleBotLadder bool `json:"battle_bot_ladder"`
	// BattleBotLadderStart: the level of a player without one, 1 to 20. 0 = 10.
	BattleBotLadderStart int `json:"battle_bot_ladder_start"`
	// BattleBotLadderRow (batch 204): so many wins or losses in a row move a level, 1 to 10. 0 = 3.
	BattleBotLadderRow int `json:"battle_bot_ladder_row"`
	// BattleBotLadderHosts: only these host profile ids, for a test. Empty = everybody.
	BattleBotLadderHosts []uint32 `json:"battle_bot_ladder_hosts"`
	// BattleBotLadderNames: the bot's 20 names, level 1 first (ASCII, at most 8 characters each). Empty = "Bot Lv1" to "Bot Lv20".
	BattleBotLadderNames []string `json:"battle_bot_ladder_names"`
	// BattleBotLadderTiers (batch 204): a level of its own for each tier a player plays, with the tier in the bot's name ("S+ Lv12"), which the
	// bot knows once the player has shown a team. Off = one level for all tiers.
	BattleBotLadderTiers bool `json:"battle_bot_ladder_tiers"`
	// BattleBotDecisionMs: the longest the AI may take for one answer before the bot gives up; the AI itself is told
	// to answer in 5/8 of it (relay/bot_ai.go thinkTime). <= 0 = 8000.
	BattleBotDecisionMs int `json:"battle_bot_decision_ms"`
	// BattleBotMemMB: address-space limit (RLIMIT_AS) of each AI process in MB. 0 = 512; < 0 = no limit.
	BattleBotMemMB int `json:"battle_bot_mem_mb"`
	// BattleBotAnyone: the bot also joins a lone Battle with Anyone searcher (as the guest). Off unless true.
	BattleBotAnyone bool `json:"battle_bot_anyone"`

	// PlazaSeparate (batch 143): the US and the Japanese game each see only their own Team Plaza teams, as before the shared
	// one (sake/ffc_plaza_shared.go). Read live.
	PlazaSeparate bool `json:"plaza_separate"`
	// PlazaFill (batch 164): a Team Plaza search that finds fewer teams than this gets others added up to this many. 0 = 24, the
	// most the game asks for; fewer make the answer shorter (2.2 KB a team), which helps weak connections. Read live.
	PlazaFill int `json:"plaza_fill"`
	// BattleBotAnyoneTop (batch 87): in Battle with Anyone the bot fields one of the pool's this-many strongest teams
	// (win_pct_vs_field). 0 = all of them, in turn (owner 2026-12-22; it was the strongest one only).
	BattleBotAnyoneTop int `json:"battle_bot_anyone_top"`
	// BattleBotCounterPick (batch 87): the trio model the bot counter-picks with in friend battles
	// (ffc-assets replay/counterpick/trio_model.npz). "" = DefaultBattleBotCounterPick, "off" = never counter-pick
	// (the pool team's own three).
	BattleBotCounterPick string `json:"battle_bot_counterpick"`
	// BattleBotCounterPickMix: sample the model's Nash mix instead of always fielding the single best counter
	// (owner default: the best counter every time).
	BattleBotCounterPickMix bool `json:"battle_bot_counterpick_mix"`
	// BattleBotCounterPickWorst (batch 154): look only at the worst case, as before, and not at which three people usually field.
	BattleBotCounterPickWorst bool `json:"battle_bot_counterpick_worst"`
	// BattleBotMaxRounds: the bot gives up after this many full rounds of one battle (both sides ended a turn).
	// 0 = DefaultBattleBotMaxRounds, -1 = no limit.
	BattleBotMaxRounds int `json:"battle_bot_max_rounds"`
	// BattleBotAnyoneWaitMs: how long a player must have been searching before the bot joins (0 = at once). The
	// bot never joins while another searcher is visible.
	BattleBotAnyoneWaitMs int `json:"battle_bot_anyone_wait_ms"`
	// BrowserPlay (batch 173, first stage): a person on the page /ffc/play plays the server's seat in a friend battle
	// (battlebot/browser.go). Off unless true, with a key of 16 or more characters and at least one profile.
	BrowserPlay bool `json:"browser_play"`
	// BrowserPlayProfiles: one room each; ids from the battle bot's range that are not in battle_bot_profiles.
	BrowserPlayProfiles []uint32 `json:"browser_play_profiles"`
	// BrowserPlayKey: a long random word that must be in the page's link (?key=...).
	BrowserPlayKey string `json:"browser_play_key"`

	// Replay videos (batch 178, package replayvideo). A player asks for a video of a battle; the operator hands the job to a
	// machine that makes it and uploads it here; it is kept for a while.
	ReplayVideos          bool `json:"replay_videos"`
	ReplayVideoJP         bool `json:"replay_video_jp"`          // also battles with a player on the Japanese version
	ReplayVideoHours      int  `json:"replay_video_hours"`       // how long a video is kept
	ReplayVideoMaxMB      int  `json:"replay_video_max_mb"`      // all videos together; the oldest go first
	ReplayVideoFileMB     int  `json:"replay_video_file_mb"`     // one file
	ReplayVideoPerDay     int  `json:"replay_video_per_day"`     // new videos in a server day, all players together
	ReplayVideoPerPlayer  int  `json:"replay_video_per_player"`  // new videos for one player in 24 hours
	ReplayVideoWaiting    int  `json:"replay_video_waiting"`     // videos that are not ready yet, all players together
	ReplayVideoLeaseHours int  `json:"replay_video_lease_hours"` // a job without news for this long goes back to the queue
	// Downloads: how many at once (all, and for one address) and how fast all of them together.
	ReplayVideoDownloads     int `json:"replay_video_downloads"`
	ReplayVideoDownloadsEach int `json:"replay_video_downloads_each"`
	ReplayVideoKBPerSec      int `json:"replay_video_kb_per_sec"`
}

// Battle bot defaults (used when a key is missing or <= 0).
const (
	DefaultBattleBotMax         = 3
	DefaultBattleBotJoinDelayMs = 2000
	DefaultBattleBotBattles     = 3
	DefaultBattleBotSim         = "/opt/ffc-replay/ffc_replay117"        // 1.17; 1.15 is the oldest that should run (FFC.md)
	DefaultBattleBotPack        = "/opt/ffc-replay/ffc_replay_usa.pack2" // the sparse, mapped pack (1.2+)
	DefaultBattleBotTeams       = "/opt/ffc-replay/repo/replay/tournament_teams_150.json"
	DefaultBattleBotDecisionMs  = 8000
	DefaultBattleBotMaxRounds   = 50
	DefaultBattleBotCounterPick = "/opt/ffc-replay/repo/replay/counterpick/trio_model.npz"
	DefaultBattleBotMemMB       = 512
)

// Values of relay_fallback.
const (
	RelayFallbackAny    = "any"
	RelayFallbackServer = "server"
	RelayFallbackOff    = "off"
)

// RelayFallbackMode is the effective relay_fallback (anything unknown = "any", the batch 79 behaviour).
func (c Config) RelayFallbackMode() string {
	switch c.RelayFallback {
	case RelayFallbackServer, RelayFallbackOff:
		return c.RelayFallback
	}
	return RelayFallbackAny
}

// BattleBotAnyoneTopN is the effective battle_bot_anyone_top (0 = every team).
func (c Config) BattleBotAnyoneTopN() int {
	if c.BattleBotAnyoneTop <= 0 {
		return 0
	}
	return c.BattleBotAnyoneTop
}

// BattleBotRoundLimit is the effective battle_bot_max_rounds (0 = no limit).
func (c Config) BattleBotRoundLimit() int {
	switch {
	case c.BattleBotMaxRounds == 0:
		return DefaultBattleBotMaxRounds
	case c.BattleBotMaxRounds < 0:
		return 0
	}
	return c.BattleBotMaxRounds
}

// BattleBotSameMax is the effective battle_bot_same_vivosaur_max (0 or below = no limit; batch 205, owner: off unless set, it was 2).
func (c Config) BattleBotSameMax() int {
	return min(c.BattleBotSameVivosaur, 20)
}

// BattleBotCounterPickPath is the effective battle_bot_counterpick ("" when off).
func (c Config) BattleBotCounterPickPath() string {
	switch c.BattleBotCounterPick {
	case "":
		return DefaultBattleBotCounterPick
	case "off":
		return ""
	}
	return c.BattleBotCounterPick
}

// BattleBotSimPath is the effective battle_bot_sim.
func (c Config) BattleBotSimPath() string {
	if c.BattleBotSim == "" {
		return DefaultBattleBotSim
	}
	return c.BattleBotSim
}

// BattleBotPackPath is the effective battle_bot_pack.
func (c Config) BattleBotPackPath() string {
	if c.BattleBotPack == "" {
		return DefaultBattleBotPack
	}
	return c.BattleBotPack
}

// BattleBotTeamFiles is the effective battle_bot_teams.
func (c Config) BattleBotTeamFiles() []string {
	if len(c.BattleBotTeams) == 0 {
		return []string{DefaultBattleBotTeams}
	}
	return c.BattleBotTeams
}

// BattleBotDecision is the effective battle_bot_decision_ms.
func (c Config) BattleBotDecision() time.Duration {
	if c.BattleBotDecisionMs <= 0 {
		return DefaultBattleBotDecisionMs * time.Millisecond
	}
	return time.Duration(c.BattleBotDecisionMs) * time.Millisecond
}

// BattleBotMemBytes is the effective battle_bot_mem_mb in bytes (0 = no limit).
func (c Config) BattleBotMemBytes() uint64 {
	switch {
	case c.BattleBotMemMB < 0:
		return 0
	case c.BattleBotMemMB == 0:
		return DefaultBattleBotMemMB << 20
	}
	return uint64(c.BattleBotMemMB) << 20
}

// BattleBotAnyoneWait is battle_bot_anyone_wait_ms (0 = join at once).
func (c Config) BattleBotAnyoneWait() time.Duration {
	if c.BattleBotAnyoneWaitMs <= 0 {
		return 0
	}
	return time.Duration(c.BattleBotAnyoneWaitMs) * time.Millisecond
}

// BattleBotLimit is the effective battle_bot_max.
func (c Config) BattleBotLimit() int {
	if c.BattleBotMax <= 0 {
		return DefaultBattleBotMax
	}
	return c.BattleBotMax
}

// BattleBotJoinDelay is the effective battle_bot_join_delay_ms.
func (c Config) BattleBotJoinDelay() time.Duration {
	if c.BattleBotJoinDelayMs <= 0 {
		return DefaultBattleBotJoinDelayMs * time.Millisecond
	}
	return time.Duration(c.BattleBotJoinDelayMs) * time.Millisecond
}

// BattleBotBattlesPerSession is the effective battle_bot_battles.
func (c Config) BattleBotBattlesPerSession() int {
	if c.BattleBotBattles <= 0 {
		return DefaultBattleBotBattles
	}
	return c.BattleBotBattles
}

// BattleBotSession is the effective battle_bot_minutes (0 = no time rule).
func (c Config) BattleBotSession() time.Duration {
	return time.Duration(max(0, min(c.BattleBotMinutes, 60))) * time.Minute
}

// BattleBotPause is the effective battle_bot_pause_ms (0 = the default pause).
func (c Config) BattleBotPause() time.Duration {
	if c.BattleBotPauseMs <= 0 {
		return 0
	}
	return time.Duration(max(500, min(c.BattleBotPauseMs, 5000))) * time.Millisecond
}

// RelayAllShare is the percentage of same-region battles to relay when relay_all is on (100 when unset).
func (c Config) RelayAllShare() int {
	if c.RelayAllPercent <= 0 || c.RelayAllPercent >= 100 {
		return 100
	}
	return c.RelayAllPercent
}

// Suggested on-values for the friend-match keys (FFC.md).
const (
	SuggestedSelfLookupWaitMs = 150
	SuggestedFriendResvHoldMs = 2000
)

// FriendKeysOn reports whether any friend-match key is set (all off = the stock self-lookup path).
func (c Config) FriendKeysOn() bool {
	return c.SelfLookupWaitMs > 0 || c.SelfLookupAuthWaitMs > 0 || c.FriendResvHoldMs > 0
}

// DefaultHoldMaxConcurrent bounds held answers (each is one waiting goroutine plus a session-list scan every
// 250 ms). FFC peaks at a few dozen simultaneous searchers, so 64 never limits normal play.
const DefaultHoldMaxConcurrent = 64

// HoldLimit returns the effective hold_max_concurrent.
func (c Config) HoldLimit() int {
	if c.HoldMaxConcurrent <= 0 {
		return DefaultHoldMaxConcurrent
	}
	return c.HoldMaxConcurrent
}

var Default = Config{
	Enabled: true, RankWindow: 2, RankWidenPerSec: 0.5, RegionSec: 20, RematchSec: 30, RematchMemory: 600,
	OpenAfterSec: 60, DefaultRank: 10,
	ReplayVideoHours: 72, ReplayVideoMaxMB: 1500, ReplayVideoFileMB: 120, ReplayVideoPerDay: 3, ReplayVideoPerPlayer: 2, ReplayVideoWaiting: 10, ReplayVideoLeaseHours: 3,
	ReplayVideoDownloads: 8, ReplayVideoDownloadsEach: 4, ReplayVideoKBPerSec: 3000,
	// WidenHostState, HoldEmptyMs and the friend-match keys stay off by default: a missing key (or a missing ffc_match.json) never turns
	// them on, so a deploy keeps whatever the live file says (ops review S1).
}

// SuggestedHoldEmptyMs is the hold_empty_ms value recommended in FFC.md: twice the client's 4 s re-query gap and
// well under its 30 s list timeout (see serverbrowser/ffc_hold.go).
const SuggestedHoldEmptyMs = 8000

// ConfigPath is read relative to the server working dir (like tournaments.json, seasons.tsv).
var ConfigPath = "ffc_match.json"

var (
	mu        sync.Mutex
	searchers = map[string]*searcher{} // dwc_pid -> search state
	lastMatch = map[string]matchNote{} // dwc_pid -> last opponent
	cfg       = Default
	cfgMtime  time.Time
	cfgCheck  time.Time
	cfgBad    time.Time // modification time of the last file that could not be read
	cfgGone   bool      // the file was there and is missing now (logged once)
	cfgKnown  bool      // cfg came from the file, not from the defaults
	Now       = time.Now
)

type searcher struct{ first, last time.Time }
type matchNote struct {
	other string
	at    time.Time
}

// SearchGap: a searcher not seen for this long starts a new search (its timer resets).
const SearchGap = 30 * time.Second

var (
	reSearcher = regexp.MustCompile(`dwc_pid != (\d{1,10})`)
	reAnybody  = regexp.MustCompile(`dwc_mtype = 0\b`)
)

var reHostState2 = regexp.MustCompile(`\bdwc_hoststate\s*=\s*2\b`)

// WidenHostState rewrites a Battle with Anyone filter's "dwc_hoststate = 2" term to "(dwc_hoststate = 0 or
// dwc_hoststate = 2)" when the setting is on. Live logs: the joiner's first query (hoststate 2 only) finds nobody
// and its second one, a median 4.2 s later, finds a waiting player in hoststate 0. Other filters are returned as is.
func WidenHostState(filter string) string {
	if _, ok := SearcherPid(filter); !ok || !GetConfig().WidenHostState {
		return filter
	}
	return reHostState2.ReplaceAllLiteralString(filter, "(dwc_hoststate = 0 or dwc_hoststate = 2)")
}

// SearcherPid returns the searching profile id when the filter is a Battle with Anyone query.
func SearcherPid(filter string) (string, bool) {
	if !reAnybody.MatchString(filter) {
		return "", false
	}
	m := reSearcher.FindStringSubmatch(filter)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// GetConfig returns the active settings (file override re-read at most every 5 s).
func GetConfig() Config {
	mu.Lock()
	defer mu.Unlock()
	return loadConfigLocked()
}

// logConfigError reports a settings file that is not valid (a test replaces it).
var logConfigError = func(err error) {
	logging.Error("FFCMATCH", ConfigPath, "has a mistake, so the previous settings stay (the defaults after a restart):", err)
}

// ConfigKnown reports whether the settings came from the file. false = the defaults, because it is missing or was never readable:
// a switch that is off then does not mean that somebody switched it off.
func ConfigKnown() bool {
	mu.Lock()
	defer mu.Unlock()
	loadConfigLocked()
	return cfgKnown
}

func loadConfigLocked() Config {
	now := Now()
	if now.Sub(cfgCheck) < 5*time.Second {
		return cfg
	}
	cfgCheck = now
	st, err := os.Stat(ConfigPath)
	if err != nil {
		if !cfgMtime.IsZero() { // batch 154: gone after it was read (an editor replacing it): the settings that work stay
			if !cfgGone {
				cfgGone = true
				logConfigError(err)
			}
			return cfg
		}
		cfg = Default
		return cfg
	}
	cfgGone = false
	if st.ModTime().Equal(cfgMtime) {
		return cfg
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return cfg
	}
	c := Default
	if err := json.Unmarshal(data, &c); err != nil {
		if !st.ModTime().Equal(cfgBad) { // once per change of the file
			cfgBad = st.ModTime()
			logConfigError(err)
		}
		return cfg // keep the previous settings on a bad file
	}
	cfg, cfgMtime, cfgKnown = c, st.ModTime(), true
	return cfg
}

// SetConfigForTest replaces the settings (tests only).
func SetConfigForTest(c Config) {
	mu.Lock()
	cfg, cfgCheck, cfgKnown = c, Now().Add(time.Hour), true
	mu.Unlock()
}

// SearchElapsed is how long pid has been searching in Battle with Anyone (its first query of the current search,
// as Apply saw it); ok=false when it is not searching.
func SearchElapsed(pid string) (time.Duration, bool) {
	now := Now()
	mu.Lock()
	defer mu.Unlock()
	s := searchers[pid]
	if s == nil || now.Sub(s.last) > SearchGap {
		return 0, false
	}
	return now.Sub(s.first), true
}

// NoteMatch records that a and b were just matched (QR2 group join).
func NoteMatch(a, b string) {
	if a == "" || b == "" || a == b {
		return
	}
	now := Now()
	mu.Lock()
	lastMatch[a] = matchNote{b, now}
	lastMatch[b] = matchNote{a, now}
	delete(searchers, a)
	delete(searchers, b)
	if len(lastMatch) > 20000 {
		for k, v := range lastMatch {
			if now.Sub(v.at) > time.Hour {
				delete(lastMatch, k)
			}
		}
	}
	mu.Unlock()
}

func rankOf(s map[string]string, def int) int {
	if v, err := strconv.Atoi(s["Rank"]); err == nil {
		return v
	}
	return def
}

func regionOf(gameCode string) byte {
	if len(gameCode) != 4 {
		return 0
	}
	return gameCode[3]
}

// Apply filters the already-matched host list for one searcher query. self = the searcher's own QR2 session data
// (nil if unknown: no rank rule); gameCode(pid) gives a profile's login game code ("" if unknown).
// Returns the hosts to send and how long the searcher has been searching.
func Apply(searcherPid string, self map[string]string, hosts []map[string]string, gameCode func(pid string) string) ([]map[string]string, time.Duration) {
	now := Now()
	mu.Lock()
	c := loadConfigLocked()
	s := searchers[searcherPid]
	if s == nil || now.Sub(s.last) > SearchGap {
		s = &searcher{first: now}
		searchers[searcherPid] = s
		if len(searchers) > 20000 {
			for k, v := range searchers {
				if now.Sub(v.last) > SearchGap {
					delete(searchers, k)
				}
			}
		}
	}
	s.last = now
	elapsed := now.Sub(s.first)
	last, hasLast := lastMatch[searcherPid]
	mu.Unlock()

	if !c.Enabled || elapsed >= time.Duration(c.OpenAfterSec)*time.Second || len(hosts) == 0 {
		return hosts, elapsed
	}

	// The searcher's own Rank: its own QR2 session (every searcher also hosts); absent -> no rank rule.
	myRank, haveRank := 0, self != nil
	if haveRank {
		myRank = rankOf(self, c.DefaultRank)
	}
	return filterHosts(c, elapsed, searcherPid, hosts, gameCode, haveRank, myRank, hasLast && now.Sub(last.at) < time.Duration(c.RematchMemory)*time.Second, last.other), elapsed
}

func filterHosts(c Config, elapsed time.Duration, me string, hosts []map[string]string, gameCode func(string) string,
	haveRank bool, myRank int, recent bool, lastOther string) []map[string]string {
	sec := elapsed.Seconds()
	window := float64(c.RankWindow) + c.RankWidenPerSec*sec
	myRegion := byte(0)
	if gameCode != nil && sec < float64(c.RegionSec) {
		myRegion = regionOf(gameCode(me))
	}
	avoid := recent && sec < float64(c.RematchSec)
	var out []map[string]string
	for _, h := range hosts {
		pid := h["dwc_pid"]
		if haveRank {
			d := rankOf(h, c.DefaultRank) - myRank
			if d < 0 {
				d = -d
			}
			if float64(d) > window {
				continue
			}
		}
		if myRegion != 0 {
			if r := regionOf(gameCode(pid)); r != 0 && r != myRegion {
				continue
			}
		}
		if avoid && pid == lastOther {
			continue
		}
		out = append(out, h)
	}
	return out
}

// SetUnreadableForTest uses the defaults as if the settings file could not be read.
func SetUnreadableForTest() {
	mu.Lock()
	cfg, cfgCheck, cfgKnown = Default, Now().Add(time.Hour), false
	mu.Unlock()
}
