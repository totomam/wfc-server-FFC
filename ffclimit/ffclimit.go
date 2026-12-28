// Package ffclimit: per-IP token buckets for the game protocols (ffc-decomp ROADMAP #69, protocol part; the public
// /api/ffc/* limit is api/ffc_limit.go). Limits are generous: several consoles behind one home NAT share an IP, and a
// two-console Battle with Anyone pair from one IP must never hit them (measured in s102-online, see the decomp
// docs/sessions/s102-online/protocol_limits.md). Over the limit: UDP packets are dropped, a TCP connection is
// closed, an HTTP request gets 503. Every limited event is counted; the first per IP per minute is logged.
package ffclimit

import (
	"container/list"
	"hash/fnv"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Rule: Burst tokens, refilled at PerSec.
type Rule struct {
	Name   string
	Burst  float64
	PerSec float64

	// IdleExpiry overrides the package-default 5-minute idle eviction (below) for this rule's own buckets. Zero
	// means use the default. Set this on a rule whose own cadence is slower than 5 minutes (e.g. "1 per 20
	// minutes", or a daily cap) - otherwise an abuser who exhausts a bucket and then waits out the default 5
	// minutes of inactivity gets it evicted and recreated full, for free, defeating the slower cadence entirely.
	IdleExpiry time.Duration

	// HideIPInLog (second review of 88fdb96): omit the ip from this rule's own "over the limit" log line. False
	// (log it) for every existing rule, so nothing already relying on that line changes. Set true on a rule whose
	// key is a player's IP where that line would otherwise be the one place this feature's "no player IPs in
	// logs" promise didn't hold.
	HideIPInLog bool

	// Quiet (batch 131): count the refusals but log nothing. For a rule that only thins out log lines, where going over
	// it is normal.
	Quiet bool
}

func (r Rule) idleExpiry() time.Duration {
	if r.IdleExpiry > 0 {
		return r.IdleExpiry
	}
	return idleExpiry
}

var (
	GPCMConnect = Rule{Name: "gpcm_connect", Burst: 20, PerSec: 1.0 / 3} // new GP connections per IP (20, then 1 per 3 s)
	GPCMPacket  = Rule{Name: "gpcm_packet", Burst: 200, PerSec: 20}      // GP TCP packets per IP
	GPCMLogin   = Rule{Name: "gpcm_login", Burst: 20, PerSec: 1.0 / 3}   // GP login commands per IP
	// Batch 134: one packet can hold many GP commands. A console sends one addbuddy per saved friend at login (55 at most
	// so far). Error events beyond the limit are logged but not stored.
	GPCMCommand    = Rule{Name: "gpcm_command", Burst: 600, PerSec: 20}
	GPCMErrorEvent = Rule{Name: "gpcm_error_event", Burst: 20, PerSec: 1.0 / 60, Quiet: true}
	PveEvent       = Rule{Name: "pve_event", Burst: 20, PerSec: 1.0 / 60, Quiet: true} // local PvE events per profile (sake)

	// New profiles per IP (batch 176); logins of existing ones are not counted.
	NewProfile = Rule{Name: "new_profile", Burst: 30, PerSec: 1.0 / 1800, IdleExpiry: 16 * time.Hour, HideIPInLog: true}

	SBPacket     = Rule{Name: "sb_packet", Burst: 120, PerSec: 10}             // server-browser packets per IP (a searcher asks every few s)
	GPSPPacket   = Rule{Name: "gpsp_packet", Burst: 60, PerSec: 5}             // GPSP (player search) packets per IP
	GStatsPacket = Rule{Name: "gstats_packet", Burst: 120, PerSec: 10}         // GameStats packets per IP
	QR2Packet    = Rule{Name: "qr2_packet", Burst: 600, PerSec: 100}           // QR2 UDP packets per IP (heartbeats, keepalives, match commands)
	NATNEG       = Rule{Name: "natneg_packet", Burst: 400, PerSec: 60}         // NATNEG UDP packets per IP
	NATNEGNew    = Rule{Name: "natneg_new", Burst: 40, PerSec: 1, Quiet: true} // new NATNEG sessions per IP (one per match attempt)
	SAKE         = Rule{Name: "sake_request", Burst: 120, PerSec: 10}          // SAKE HTTP requests per IP
	TLSHandshake = Rule{Name: "tls_handshake", Burst: 200, PerSec: 20}         // encrypted connections per IP; a DS makes about 10 for a login (batch 145)
	NASRequest   = Rule{Name: "nas_request", Burst: 120, PerSec: 10}           // NAS (ac / download / FFC actions) HTTP requests per IP

	RefusedConnLog = Rule{Name: "refused_conn_log", Burst: 3, PerSec: 1.0 / 60, Quiet: true} // log lines for refused connections per IP
	RelayWarnLog   = Rule{Name: "relay_warn_log", Burst: 10, PerSec: 1.0 / 60, Quiet: true}  // relay handshake warnings per IP

	// Log lines for the game's internet test per IP (nas/conntest.go); the test itself is always answered. A 3DS whose own
	// connection uses our DNS repeats the test by itself, so going over this is normal.
	ConnTestLog = Rule{Name: "conntest_log", Burst: 10, PerSec: 1.0 / 30, Quiet: true}

	// Self-service friend-code restore (api/ffc_restore_fc.go): a sensitive, abuse-prone action, so its own
	// deliberately tight limits - a few tries per IP, then one every 20 minutes; a separate, longer-horizon daily
	// cap per IP; and a modest server-wide trickle so a botnet of IPs can't hammer it either. "global" passed as
	// the ip argument keys one shared bucket. IdleExpiry is set well past each rule's own refill cadence - the
	// package default of 5 minutes would otherwise let an abuser reset either bucket for free just by going quiet
	// for 5 minutes between bursts.
	// FFCRestoreFC and FFCRestoreFCDaily are keyed by player IP (ipKey in api/ffc_restore_fc.go), so HideIPInLog
	// keeps that IP out of the "over the limit" log line too - FFCRestoreFCGlobal is keyed by the literal string
	// "global", not a player IP, so it's left logging as every other rule does.
	FFCRestoreFC       = Rule{Name: "ffc_restore_fc", Burst: 3, PerSec: 1.0 / 1200, IdleExpiry: 2 * time.Hour, HideIPInLog: true}
	FFCRestoreFCDaily  = Rule{Name: "ffc_restore_fc_daily", Burst: 5, PerSec: 5.0 / 86400, IdleExpiry: 25 * time.Hour, HideIPInLog: true}
	FFCRestoreFCGlobal = Rule{Name: "ffc_restore_fc_global", Burst: 20, PerSec: 1.0 / 60, IdleExpiry: 2 * time.Hour}

	// Player patch download page (api/ffc_patch.go): the page per IP, the file per IP (a few, then 6 an hour) and a
	// server-wide download trickle ("global" key) so the file can't be pulled in a loop for bandwidth.
	FFCPatchPage     = Rule{Name: "ffc_patch_page", Burst: 30, PerSec: 1.0 / 2, HideIPInLog: true}
	FFCPatchDownload = Rule{Name: "ffc_patch_download", Burst: 3, PerSec: 1.0 / 600, IdleExpiry: 2 * time.Hour, HideIPInLog: true}
	FFCPatchGlobal   = Rule{Name: "ffc_patch_global", Burst: 100, PerSec: 1.0 / 6, IdleExpiry: 2 * time.Hour}

	// VideoUpload: upload requests of replay videos per IP (batch 178): a video is about 20 pieces.
	VideoUpload = Rule{Name: "video_upload", Burst: 60, PerSec: 1, HideIPInLog: true}

	// longShards holds the buckets of the rules with their own IdleExpiry: there are few of them, and traffic of the game
	// protocols must not push them out before they expire (batch 167).
	longShards [shardCount]shard

	Disabled atomic.Bool // true = every Allow returns true (emergency switch, tests)
	Now      = time.Now
	maxKeys  = 50000
)

// idleExpiry: a bucket not used for this long is full again anyway, so it is dropped.
const idleExpiry = 5 * time.Minute

const shardCount = 64

type bucket struct {
	key    string
	tokens float64
	last   time.Time
	logged time.Time
	expiry time.Duration // this bucket's own idle expiry, fixed at creation from the rule that created it
	elem   *list.Element
}

// shard: one lock, one map and one list ordered by last use (front = oldest), so expiry and eviction are O(1)
// per call instead of a full-map scan under one global lock (NET-09).
type shard struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	lru     list.List
}

var (
	shards   [shardCount]shard
	countsMu sync.Mutex
	counts   = map[string]uint64{}
)

func init() {
	for i := range shards {
		shards[i].buckets = map[string]*bucket{}
		longShards[i].buckets = map[string]*bucket{}
	}
}

func shardOf(r Rule, key string) *shard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	if r.IdleExpiry > 0 {
		return &longShards[h.Sum32()%shardCount]
	}
	return &shards[h.Sum32()%shardCount]
}

// IPOf strips the port from "ip:port" (IPv4 or [IPv6]:port); other strings are returned unchanged.
func IPOf(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return strings.TrimSpace(addr)
}

// IPv6KeyBy64 folds addr (as IPOf returns it) down to its /64 network prefix if it's IPv6, unchanged otherwise.
// A single residential customer is commonly delegated a whole /64 (or wider) and can rotate the host part of it
// at will (SLAAC privacy addresses); keying a per-IP limit on the exact address would let that customer bypass it
// just by changing addresses within their own prefix. Used by rules for which that actually matters - not every
// existing rule's key, to avoid changing behavior nothing asked for.
func IPv6KeyBy64(addr string) string {
	ip := net.ParseIP(addr)
	if ip == nil || ip.To4() != nil {
		return addr
	}
	masked := ip.Mask(net.CIDRMask(64, 128))
	if masked == nil {
		return addr
	}
	return masked.String() + "/64"
}

// Allow takes one token from rule's bucket for ip. false = over the limit (caller drops / closes).
func Allow(r Rule, ip string) bool {
	if Disabled.Load() {
		return true
	}
	now := Now()
	if strings.Contains(ip, ":") {
		ip = IPv6KeyBy64(ip) // batch 169: one customer has a whole /64
	}
	key := r.Name + "|" + ip
	sh := shardOf(r, key)
	sh.mu.Lock()
	// Drop idle buckets from the old end (amortised O(1)). A shard's LRU list holds buckets from every rule that
	// happens to hash into it, so eviction uses each bucket's OWN expiry (fixed at its creation), never the
	// current call's rule - otherwise a rule with a long IdleExpiry would also, as a side effect, keep some
	// unrelated short-lived rule's stale buckets around past their own 5-minute default just by sharing a shard.
	for e := sh.lru.Front(); e != nil; e = sh.lru.Front() {
		old := e.Value.(*bucket)
		if now.Sub(old.last) <= old.expiry {
			break
		}
		sh.lru.Remove(e)
		delete(sh.buckets, old.key)
	}
	b, ok := sh.buckets[key]
	if !ok {
		// Full shard: evict the least recently used bucket. That bucket restarts full, which only ever lets more
		// through, never less.
		if len(sh.buckets) >= maxKeys/shardCount {
			if e := sh.lru.Front(); e != nil {
				sh.lru.Remove(e)
				delete(sh.buckets, e.Value.(*bucket).key)
			}
		}
		b = &bucket{key: key, tokens: r.Burst, last: now, expiry: r.idleExpiry()}
		b.elem = sh.lru.PushBack(b)
		sh.buckets[key] = b
	} else {
		sh.lru.MoveToBack(b.elem)
	}
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens += elapsed.Seconds() * r.PerSec
	}
	if b.tokens > r.Burst {
		b.tokens = r.Burst
	}
	if now.After(b.last) {
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		sh.mu.Unlock()
		return true
	}
	logIt := !r.Quiet && now.Sub(b.logged) > time.Minute
	if logIt {
		b.logged = now
	}
	sh.mu.Unlock()
	countsMu.Lock()
	counts[r.Name]++
	total := counts[r.Name]
	countsMu.Unlock()
	if logIt {
		if r.HideIPInLog {
			// Second independent review: "rule name and a count" instead of bare - total is this rule's running
			// refused-request count (Counts(), also on the admin dashboard), not anything that identifies a
			// player, so an operator still gets a sense of volume from this line alone.
			logging.Warn("LIMIT", aurora.Yellow(r.Name), "over the limit, total refused:", aurora.BrightCyan(total))
		} else {
			logging.Warn("LIMIT", aurora.Yellow(r.Name), "over the limit for", aurora.BrightCyan(ip))
		}
	}
	return false
}

// Keys returns how many buckets are kept (tests, dashboard).
func Keys() int {
	n := 0
	for i := range shards {
		for _, sh := range []*shard{&shards[i], &longShards[i]} {
			sh.mu.Lock()
			n += len(sh.buckets)
			sh.mu.Unlock()
		}
	}
	return n
}

// Counts returns how many events each rule has refused since start (for the admin dashboard / tests).
func Counts() map[string]uint64 {
	countsMu.Lock()
	defer countsMu.Unlock()
	out := make(map[string]uint64, len(counts))
	for k, v := range counts {
		out[k] = v
	}
	return out
}

// Reset clears all state (tests).
func Reset() {
	for i := range shards {
		for _, sh := range []*shard{&shards[i], &longShards[i]} {
			sh.mu.Lock()
			sh.buckets = map[string]*bucket{}
			sh.lru.Init()
			sh.mu.Unlock()
		}
	}
	countsMu.Lock()
	counts = map[string]uint64{}
	countsMu.Unlock()
}
