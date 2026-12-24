package netsafe

import (
	"net/netip"
	"net/url"
)

// Near tells whether a host is on this machine or named by an address, and in
// one of the networks. Those have no certificates.
func Near(networks []netip.Prefix, host string) bool {
	u, err := url.Parse("http://" + host)
	if err != nil || u.Host != host || u.User != nil || host == "" {
		return false
	}
	name := u.Hostname()
	if name == "localhost" {
		name = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(name)
	if err != nil {
		return false
	}
	for _, n := range networks {
		if n.Contains(ip.Unmap()) {
			return true
		}
	}
	return false
}
