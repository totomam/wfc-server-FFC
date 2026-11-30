package gpcm

import (
	"encoding/binary"
	"net"
	"testing"
)

func ip4(t *testing.T, s string) uint32 {
	t.Helper()
	ip := net.ParseIP(s)
	if ip == nil {
		t.Fatalf("invalid test IP %q", s)
	}
	return binary.BigEndian.Uint32(ip.To4())
}

// A shared public IP alone doesn't mean two consoles are on the same LAN -
// large-scale/carrier-grade NAT puts many unrelated consoles behind one
// public address. These cover the actual decision: do the two self-reported
// local addresses look like they're really on the same LAN segment.
func TestLocalAddressesPlausiblySameLAN(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{"same /24, different hosts", "192.168.1.5", "192.168.1.42", true},
		{"identical address", "192.168.1.5", "192.168.1.5", true},
		{"different /24", "192.168.1.5", "192.168.2.5", false},
		{"different private ranges", "10.0.0.5", "192.168.1.5", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := localAddressesPlausiblySameLAN(ip4(t, tt.a), ip4(t, tt.b))
			if got != tt.want {
				t.Fatalf("localAddressesPlausiblySameLAN(%s, %s) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestLocalAddressesPlausiblySameLAN_ZeroNeverMatches(t *testing.T) {
	// Zero means "no local address was reported" (e.g. HasPrivateAddress was
	// false, or this leg already masked it). Two such sessions must never
	// be treated as same-LAN just because both happen to be zero.
	if localAddressesPlausiblySameLAN(0, 0) {
		t.Fatalf("two zero local addresses must not count as a match")
	}

	nonZero := ip4(t, "192.168.1.5")
	if localAddressesPlausiblySameLAN(0, nonZero) || localAddressesPlausiblySameLAN(nonZero, 0) {
		t.Fatalf("a zero local address must never match a real one")
	}
}
