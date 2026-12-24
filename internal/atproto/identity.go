package atproto

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// These are only replaced by tests, before anything uses them.
var (
	// Directory knows the documents of did:plc identities.
	Directory = "https://plc.directory"
	LookupTXT = net.DefaultResolver.LookupTXT
)

const maxDocument = 256 << 10

var (
	handleRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	plcRE    = regexp.MustCompile(`^did:plc:[a-z2-7]{24}$`)

	// errNone means that there is nothing there, unlike a server that is silent.
	errNone = errors.New("does not exist")
)

// Names below these never belong to anyone on the internet.
var reserved = []string{"alt", "arpa", "example", "internal", "invalid", "local", "localhost", "onion", "test"}

func validHandle(h string) bool {
	return len(h) <= 253 && handleRE.MatchString(h) && !slices.Contains(reserved, h[strings.LastIndexByte(h, '.')+1:])
}

// document is the part of a DID document that matters here.
type document struct {
	ID          string   `json:"id"`
	AlsoKnownAs []string `json:"alsoKnownAs"`
	Service     []struct {
		ID       string          `json:"id"`
		Type     string          `json:"type"`
		Endpoint json.RawMessage `json:"serviceEndpoint"` // other services may have an object
	} `json:"service"`
}

// handle is what the document claims. Anyone can claim any name, so it counts
// only if the name leads back.
func (d *document) handle() string {
	for _, a := range d.AlsoKnownAs {
		if h, ok := strings.CutPrefix(a, "at://"); ok && validHandle(strings.ToLower(h)) {
			return strings.ToLower(h)
		}
	}
	return ""
}

// server is the one that hosts the account.
func (d *document) server() string {
	for _, v := range d.Service {
		if (v.ID == "#atproto_pds" || v.ID == d.ID+"#atproto_pds") && v.Type == "AtprotoPersonalDataServer" {
			var s string
			if json.Unmarshal(v.Endpoint, &s) != nil {
				return ""
			}
			return s
		}
	}
	return ""
}

// didURL is where the document of a DID is, or empty for ones that the AT
// Protocol does not use.
func (s *Service) didURL(did string) string {
	if plcRE.MatchString(did) {
		return Directory + "/" + did
	}
	if host, ok := strings.CutPrefix(did, "did:web:"); ok {
		if validHandle(host) {
			return "https://" + host + "/.well-known/did.json"
		}
	}
	return ""
}

func (s *Service) document(ctx context.Context, did string) (*document, error) {
	at := s.didURL(did)
	if at == "" {
		return nil, errNone
	}
	data, _, err := s.get(ctx, s.client, at)
	if err != nil {
		return nil, err
	}
	var d document
	if json.Unmarshal(data, &d) != nil || d.ID != did {
		return nil, errNone
	}
	return &d, nil
}

// did finds whom a handle belongs to: in the DNS, or else on its website.
func (s *Service) did(ctx context.Context, handle string) (string, error) {
	records, err := LookupTXT(ctx, "_atproto."+handle)
	var missing *net.DNSError
	dns := err == nil || errors.As(err, &missing) && missing.IsNotFound
	found := ""
	for _, r := range records {
		if did, ok := strings.CutPrefix(r, "did="); ok && s.didURL(did) != "" {
			if found != "" && found != did {
				return "", errNone // it cannot belong to two
			}
			found = did
		}
	}
	if found != "" {
		return found, nil
	}
	data, _, err := s.get(ctx, s.follow, "https://"+handle+"/.well-known/atproto-did")
	if errors.Is(err, errNone) && !dns {
		return "", errSilent // the DNS might have known
	} else if err != nil {
		return "", err
	}
	if did := strings.TrimSpace(string(data)); s.didURL(did) != "" {
		return did, nil
	}
	return "", errNone
}

// confirmed is the handle of a document if it leads back to it, or empty.
func (s *Service) confirmed(ctx context.Context, d *document) (string, error) {
	h := d.handle()
	if h == "" {
		return "", nil
	}
	did, err := s.did(ctx, h)
	if errors.Is(err, errNone) || err == nil && did != d.ID {
		return "", nil
	}
	return h, err
}

func (s *Service) get(ctx context.Context, c *http.Client, at string) (data []byte, kind string, err error) {
	return s.getUpTo(ctx, c, at, maxDocument)
}

func (s *Service) getUpTo(ctx context.Context, c *http.Client, at string, limit int) (data []byte, kind string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, "", errNone
	}
	req.Header.Set("User-Agent", "Outcast")
	req.Header.Set("Accept", "application/json, */*;q=0.5")
	res, err := c.Do(req)
	if err != nil {
		return nil, "", errSilent
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusOK:
	case res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
		return nil, "", errSilent
	default:
		return nil, "", errNone
	}
	data, err = read(res.Body, limit)
	return data, res.Header.Get("Content-Type"), err
}

func read(r io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, errSilent
	}
	return data, nil
}

// address checks one that a server named. Only an origin may have no path.
func (s *Service) address(raw string, origin bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || strings.ContainsAny(raw, " \"'<>\\#") {
		return false
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !s.near(u.Host)) {
		return false
	}
	return !origin || u.Path == "" && u.RawQuery == "" && !u.ForceQuery
}
