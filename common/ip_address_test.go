package common

import "testing"

// TestIPFormatToIntPanicsOnIPv6 documents the exact hazard behind the code audit of release 2dcfbc3, tier 1
// item 3: IPFormatToInt panics on anything but "a.b.c.d:port" or "a.b.c.d" (an IPv6 address splits on its own
// colons and fails the dotted-decimal parse). This function itself is NOT changed by that fix - the mitigation
// is at the listener level (qr2.StartServer, natneg.StartServer now bind "udp4" instead of "udp"; main.go's
// frontend servers now use "tcp4" instead of "tcp"), so a real IPv6 peer can never reach a socket this function
// then gets called on. This test exists to keep that reasoning honest: if IPFormatToInt is ever hardened to not
// panic, this test needs updating; until then, every caller still depends on never receiving IPv6 input.
func TestIPFormatToIntPanicsOnIPv6(t *testing.T) {
	for _, addr := range []string{"[::1]:12345", "::1", "[2001:db8::1]:80", "2001:db8::1"} {
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Errorf("expected IPFormatToInt(%q) to panic (it is not IPv6-safe - callers must never be reachable with IPv6 input)", addr)
				}
			}()
			IPFormatToInt(addr)
		}()
	}
}

// TestIPFormatToIntAcceptsIPv4 confirms the one input shape IPFormatToInt actually supports still works -
// regression coverage so a future change aimed at the IPv6 case above doesn't also break the IPv4 path every
// caller actually relies on.
func TestIPFormatToIntAcceptsIPv4(t *testing.T) {
	ip, port := IPFormatToInt("1.2.3.4:5678")
	if ip != 0x01020304 || port != 5678 {
		t.Fatalf("IPFormatToInt(\"1.2.3.4:5678\") = (%d, %d), want (%d, 5678)", ip, port, int32(0x01020304))
	}
}
