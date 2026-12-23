// Package netsafe keeps connections that others ask for away from the machine
// itself and the network around it.
package netsafe

import "net/netip"

// Ranges that are not the public internet, or that reach it through a
// translation which could lead back to a private address.
var special = func() (out []netip.Prefix) {
	for _, p := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20", "5f00::/16", "fec0::/10", "::/96",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// Public allows HTTPS to public addresses only.
func Public(a netip.AddrPort) bool {
	ip := a.Addr().Unmap()
	if a.Port() != 443 || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
