package relay

import (
	"fmt"
	"net/netip"
	"sync"
	"time"
)

// The package-level relay instance. natneg starts it at boot when the feature is on and configured, and
// reads it when deciding whether to point a cross-region pair at the relay. Default() is nil when the
// feature is off, which is how every call site stays a no-op by default.

var (
	defaultMu   sync.Mutex
	defaultInst *Relay
)

// Start brings up the package-level relay on listenAddr, advertising publicEndpoint as the peer address
// natneg substitutes into NN_CONNECT. A second call while one is already running is a no-op.
func Start(listenAddr, publicEndpoint string) error {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultInst != nil {
		return nil
	}
	// natneg writes this address into CONNECT packets, so it must be a plain IPv4 address and port.
	if ap, err := netip.ParseAddrPort(publicEndpoint); err != nil || !ap.Addr().Is4() || ap.Port() == 0 {
		return fmt.Errorf("relay_public_endpoint %q is not an IPv4 address and port", publicEndpoint)
	}
	r := NewRelay(publicEndpoint)
	if err := r.Listen(listenAddr); err != nil {
		return err
	}
	defaultInst = r
	return nil
}

var pruneOnce sync.Once

// StartPruning keeps the 90 days of the match records also while nobody plays.
func StartPruning() {
	dir := RecordDir
	if dir == "" {
		return
	}
	pruneOnce.Do(func() {
		go func() {
			for {
				pruneRecords(dir, recDirMax, recMaxAge, time.Now())
				pruneRecords(dir+browserRecords, recDirMax, recMaxAge, time.Now())
				time.Sleep(24 * time.Hour)
			}
		}()
	})
}

// Default returns the running relay, or nil when the feature is off (nothing started).
func Default() *Relay {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	return defaultInst
}

// Shutdown stops the package-level relay if one is running.
func Shutdown() {
	defaultMu.Lock()
	r := defaultInst
	defaultInst = nil
	defaultMu.Unlock()
	if r != nil {
		r.Close()
	}
}
