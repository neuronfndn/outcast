package outport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/neuronfndn/outcast/internal/netsafe"
)

func TestAsk(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	answer := func(w http.ResponseWriter, _ *http.Request) { json.NewEncoder(w).Encode(KeyAnswer{key}) }
	var h http.HandlerFunc
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h(w, r) }))
	defer srv.Close()
	s := &Service{reach: func(netip.AddrPort) bool { return true }, tls: srv.Client().Transport.(*http.Transport)}
	h = answer
	if got, err := s.ask(t.Context(), srv.URL); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("%x, %v", got, err)
	}
	for name, bad := range map[string]http.HandlerFunc{
		"a redirect": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != KeyPath {
				answer(w, r)
				return
			}
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		},
		"an endless answer": func(w http.ResponseWriter, _ *http.Request) {
			w.Write([]byte(`{"key":"` + strings.Repeat("A", 1<<20) + `"}`))
		},
		"no key": func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("{}")) },
		"a page": func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) },
	} {
		h = bad
		if _, err := s.ask(t.Context(), srv.URL); err == nil {
			t.Errorf("took %s", name)
		}
	}
	h = func(http.ResponseWriter, *http.Request) { t.Error("reached this computer") }
	s.reach = netsafe.Public
	if _, err := s.ask(t.Context(), srv.URL); err == nil {
		t.Error("asked an address that is not public")
	}
}
