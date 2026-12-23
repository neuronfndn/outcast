package netsafe

import (
	"net/netip"
	"testing"
)

func TestPublicAddresses(t *testing.T) {
	for a, want := range map[string]bool{
		"1.1.1.1:443": true, "[2606:4700::1111]:443": true, "1.1.1.1:22": false, "1.1.1.1:80": false,
		"127.0.0.1:443": false, "10.1.2.3:443": false, "172.16.0.1:443": false, "192.168.1.1:443": false, "169.254.169.254:443": false, "100.64.0.1:443": false,
		"0.0.0.0:443": false, "224.0.0.1:443": false, "255.255.255.255:443": false, "[::1]:443": false, "[::]:443": false, "[fd00::1]:443": false, "[fe80::1]:443": false,
		"[::ffff:127.0.0.1]:443": false, "[::ffff:10.0.0.1]:443": false, "[64:ff9b::7f00:1]:443": false, "[2002:7f00:1::]:443": false, "[::7f00:1]:443": false,
	} {
		if got := Public(netip.MustParseAddrPort(a)); got != want {
			t.Errorf("Public(%s) = %v", a, got)
		}
	}
}
