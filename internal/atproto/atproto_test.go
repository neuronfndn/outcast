package atproto

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func service(t *testing.T, networks ...string) *Service {
	t.Helper()
	var list []netip.Prefix
	for _, n := range networks {
		list = append(list, netip.MustParsePrefix(n))
	}
	self, _ := url.Parse("https://cast.example.com")
	s, err := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), self, list, filepath.Join(t.TempDir(), KeyFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestHandles(t *testing.T) {
	for h, want := range map[string]bool{
		"sam.bsky.social": true, "a.co": true, "xn--ls8h.la": true, "8.cn": true,
		"": false, "sam": false, "sam.": false, ".sam.com": false, "sam..com": false, "-a.com": false, "a-.com": false, "a.1": false, "127.0.0.1": false, "[::1]": false,
		"sam.test": false, "sam.local": false, "sam.internal": false, "localhost": false, "a.localhost": false, "sam.com:22": false, "sam.com/x": false, "u@sam.com": false, "sam.com?x": false, "a b.com": false,
		strings.Repeat("a", 64) + ".com": false, strings.Repeat("a.", 126) + "com": false,
	} {
		if got := validHandle(h); got != want {
			t.Errorf("validHandle(%q) = %v", h, got)
		}
	}
}

func TestIdentifiers(t *testing.T) {
	s := service(t)
	plc := "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	for did, want := range map[string]string{
		plc: Directory + "/" + plc, "did:web:sam.example.com": "https://sam.example.com/.well-known/did.json",
		"did:plc:../../x": "", "did:plc:EWVI7NXZYOUN6ZHXRHS64OIZ": "", plc + "/log": "", plc + "?x": "", "did:web:localhost%3A80": "", "did:web:127.0.0.1": "", "did:web:a.com:path": "", "did:key:z6Mk": "", "did:web:": "",
	} {
		if got := s.didURL(did); got != want {
			t.Errorf("didURL(%q) = %q", did, got)
		}
	}
}

func TestAddresses(t *testing.T) {
	s, near := service(t), service(t, "127.0.0.0/8")
	for a, want := range map[string]bool{
		"https://pds.example.com": true, "https://pds.example.com/": false, "https://pds.example.com/x": false, "https://pds.example.com?": false, "https://u:p@pds.example.com": false, "https://pds.example.com#x": false,
		"http://pds.example.com": false, "http://127.0.0.1:8080": false, "javascript:alert(1)": false, "//pds.example.com": false, "": false, "file:///etc/passwd": false,
	} {
		if got := s.address(a, true); got != want {
			t.Errorf("address(%q) = %v", a, got)
		}
	}
	if s.address("javascript:alert(1)", false) || s.address("https://a.com/x\"", false) || !s.address("https://a.com/x?y=1", false) {
		t.Error("an address of a page")
	}
	if !near.address("http://127.0.0.1:8080", true) || near.address("http://10.0.0.1", true) || near.address("http://pds.example.com", true) {
		t.Error("an address in the network of the Cast")
	}
}

// Nobody can make a Cast ask the machines around it.
func TestStaysOutside(t *testing.T) {
	asked := false
	inside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer inside.Close()
	s := service(t)
	for _, c := range []*http.Client{s.client, s.follow} {
		if _, _, err := s.get(context.Background(), c, inside.URL); err != errSilent {
			t.Error(err)
		}
	}
	if asked {
		t.Error("it was asked")
	}
}

func TestHandleInDNS(t *testing.T) {
	old := LookupTXT
	defer func() { LookupTXT = old }()
	a, b := "did:plc:ewvi7nxzyoun6zhxrhs64oiz", "did:plc:z72i7hdynmk6r22z27h6tvur"
	records := []string{}
	LookupTXT = func(_ context.Context, name string) ([]string, error) {
		if name != "_atproto.sam.example.com" {
			t.Error(name)
		}
		if len(records) == 0 {
			return nil, &net.DNSError{IsNotFound: true}
		}
		return records, nil
	}
	s := service(t)
	for _, c := range []struct {
		records []string
		did     string
		err     error
	}{
		{[]string{"v=spf1", "did=" + a}, a, nil},
		{[]string{"did=" + a, "did=" + a}, a, nil},
		{[]string{"did=" + a, "did=" + b}, "", errNone},
	} {
		records = c.records
		if did, err := s.did(context.Background(), "sam.example.com"); did != c.did || err != c.err {
			t.Errorf("%v: %q %v", c.records, did, err)
		}
	}
}
