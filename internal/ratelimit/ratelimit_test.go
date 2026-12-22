package ratelimit

import (
	"net/http"
	"net/netip"
	"strconv"
	"testing"
	"time"
)

func TestAllow(t *testing.T) {
	l := New(3, time.Hour)
	for i := range 3 {
		if !l.Allow("a") {
			t.Fatalf("refused call %d", i)
		}
	}
	if l.Allow("a") || !l.Allow("b") {
		t.Error("limits are not per key")
	}
	for i := range maxKeys + 10 {
		l.Allow(strconv.Itoa(i))
	}
	if len(l.keys) > maxKeys {
		t.Errorf("%d keys", len(l.keys))
	}
}

func TestClientAddr(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8")}
	for _, c := range []struct{ remote, xff, want string }{
		{"203.0.113.9:1", "1.1.1.1", "203.0.113.9"}, // not a proxy: header ignored
		{"127.0.0.1:1", "", "127.0.0.1"},
		{"127.0.0.1:1", "198.51.100.7", "198.51.100.7"},
		{"127.0.0.1:1", "6.6.6.6, 198.51.100.7, 10.0.0.2", "198.51.100.7"}, // spoofed prefix ignored
		{"127.0.0.1:1", "junk", "127.0.0.1"},
		{"[::ffff:127.0.0.1]:1", "2001:db8::1", "2001:db8::1"},
	} {
		r := &http.Request{RemoteAddr: c.remote, Header: http.Header{}}
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := ClientAddr(r, trusted).String(); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
	if Key(netip.MustParseAddr("2001:db8::1")) != Key(netip.MustParseAddr("2001:db8::ffff:2")) {
		t.Error("a /64 should share a key")
	}
}
