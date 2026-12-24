package netsafe

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"syscall"
)

// ErrAddress means that a connection would leave the public internet.
var ErrAddress = errors.New("not on the public internet")

// Transport only connects where reach allows it. That is checked on the
// connection itself, so a name cannot change its address after the check.
func Transport(reach func(netip.AddrPort) bool, base *http.Transport) *http.Transport {
	d := net.Dialer{ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || !reach(a) {
			return ErrAddress
		}
		return nil
	}}
	t := &http.Transport{}
	if base != nil {
		t = base.Clone()
	}
	t.Proxy, t.DialContext, t.DisableKeepAlives, t.MaxResponseHeaderBytes = nil, d.DialContext, true, 16<<10
	return t
}

// Stay is a redirect policy: an answer that leads elsewhere is the answer.
func Stay(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Within allows what Public does, and any port of these networks.
func Within(networks []netip.Prefix) func(netip.AddrPort) bool {
	return func(a netip.AddrPort) bool {
		ip := a.Addr().Unmap()
		for _, p := range networks {
			if p.Contains(ip) {
				return true
			}
		}
		return Public(a)
	}
}
