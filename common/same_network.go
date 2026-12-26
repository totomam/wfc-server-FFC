package common

import "net"

// SameNetwork: two addresses (without port) are in the same IPv4 /24 or IPv6 /64. false when one is not an address.
func SameNetwork(a, b string) bool {
	ia, ib := net.ParseIP(a), net.ParseIP(b)
	if ia == nil || ib == nil {
		return false
	}
	if a4, b4 := ia.To4(), ib.To4(); a4 != nil || b4 != nil {
		return a4 != nil && b4 != nil && a4.Mask(net.CIDRMask(24, 32)).Equal(b4.Mask(net.CIDRMask(24, 32)))
	}
	return ia.Mask(net.CIDRMask(64, 128)).Equal(ib.Mask(net.CIDRMask(64, 128)))
}
