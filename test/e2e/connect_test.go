package e2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/id"
)

// network plays the parts of the AT Protocol that all providers share: the
// directory and the DNS.
var network struct {
	sync.Mutex
	docs  map[string]string // by DID
	names map[string]string // handles to DIDs
}

func startNetwork() (stop func()) {
	network.docs, network.names = map[string]string{}, map[string]string{}
	directory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		network.Lock()
		defer network.Unlock()
		doc, ok := network.docs[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(doc))
	}))
	atproto.Directory = directory.URL
	atproto.LookupTXT = func(_ context.Context, name string) ([]string, error) {
		network.Lock()
		defer network.Unlock()
		if did := network.names[strings.TrimPrefix(name, "_atproto.")]; did != "" {
			return []string{"did=" + did}, nil
		}
		return []string{"nothing here"}, nil
	}
	return directory.Close
}

func newDID() string {
	return "did:plc:" + id.New()[:24]
}

func name(handle, did string) {
	network.Lock()
	defer network.Unlock()
	network.names[handle] = did
}

func document(did, handle, server string) {
	b, _ := json.Marshal(map[string]any{"id": did, "alsoKnownAs": []string{"at://" + handle}, "service": []any{
		map[string]any{"id": "#other", "type": "Other", "serviceEndpoint": map[string]string{"a": "b"}},
		map[string]any{"id": "#atproto_pds", "type": "AtprotoPersonalDataServer", "serviceEndpoint": server},
	}})
	network.Lock()
	defer network.Unlock()
	network.docs[did] = string(b)
}

// provider is an account server that is strict about everything.
type provider struct {
	t *testing.T
	*httptest.Server
	mu      sync.Mutex
	pushed  map[string]url.Values // by request_uri
	codes   map[string]url.Values
	keys    map[string]string // the key of each request
	proofs  map[string]bool
	nonce   string
	revoked []string
	account string // who approves; the one that was asked for if empty
	scope   string
	meta    map[string]any // replaces parts of the metadata
}

func startProvider(t *testing.T) *provider {
	p := &provider{t: t, pushed: map[string]url.Values{}, codes: map[string]url.Values{}, keys: map[string]string{}, proofs: map[string]bool{}, nonce: "n1", scope: "atproto", meta: map[string]any{}}
	m := http.NewServeMux()
	m.HandleFunc("GET /.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		p.json(w, 200, map[string]any{"authorization_servers": []string{p.URL}})
	})
	m.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		v := map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize?theme=sea", "token_endpoint": p.URL + "/token", "pushed_authorization_request_endpoint": p.URL + "/par", "revocation_endpoint": p.URL + "/revoke",
			"scopes_supported": []string{"atproto"}, "code_challenge_methods_supported": []string{"S256"}, "dpop_signing_alg_values_supported": []string{"ES256"},
			"authorization_response_iss_parameter_supported": true, "client_id_metadata_document_supported": true, "require_pushed_authorization_requests": true,
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		for k, x := range p.meta {
			v[k] = x
		}
		p.json(w, 200, v)
	})
	m.HandleFunc("POST /par", p.form(func(w http.ResponseWriter, f url.Values, key string) {
		meta := p.client(f.Get("client_id"))
		if meta == nil || f.Get("redirect_uri") != meta["redirect_uris"].([]any)[0] || f.Get("scope") != "atproto" || f.Get("response_type") != "code" || f.Get("code_challenge_method") != "S256" || len(f.Get("code_challenge")) != 43 || len(f.Get("state")) < 32 {
			p.json(w, 400, map[string]any{"error": "invalid_request", "error_description": f.Encode()})
			return
		}
		uri := "urn:ietf:params:oauth:request_uri:" + id.New()
		p.pushed[uri], p.keys[f.Get("state")] = f, key
		p.json(w, 201, map[string]any{"request_uri": uri, "expires_in": 300})
	}))
	m.HandleFunc("POST /token", p.form(func(w http.ResponseWriter, f url.Values, key string) {
		asked := p.codes[f.Get("code")]
		delete(p.codes, f.Get("code"))
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if asked == nil || f.Get("grant_type") != "authorization_code" || f.Get("client_id") != asked.Get("client_id") || f.Get("redirect_uri") != asked.Get("redirect_uri") || asked.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) || p.keys[asked.Get("state")] != key {
			p.json(w, 400, map[string]any{"error": "invalid_grant"})
			return
		}
		p.json(w, 200, map[string]any{"access_token": "secret-access", "token_type": "DPoP", "expires_in": 300, "scope": p.scope, "sub": asked.Get("sub")})
	}))
	m.HandleFunc("POST /revoke", p.form(func(w http.ResponseWriter, f url.Values, _ string) {
		p.revoked = append(p.revoked, f.Get("token"))
		p.json(w, 200, map[string]any{})
	}))
	p.Server = httptest.NewServer(m)
	t.Cleanup(p.Close)
	return p
}

func (p *provider) json(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// client reads what a Cast says about itself, like a real provider does.
func (p *provider) client(id string) (v map[string]any) {
	res, err := http.Get(id)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") || json.NewDecoder(res.Body).Decode(&v) != nil ||
		v["client_id"] != id || v["dpop_bound_access_tokens"] != true || v["scope"] != "atproto" || v["token_endpoint_auth_method"] != "none" {
		return nil
	}
	return v
}

func (p *provider) form(h func(http.ResponseWriter, url.Values, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		w.Header().Set("DPoP-Nonce", p.nonce)
		key, nonce, ok := p.proof(r)
		if !ok {
			p.json(w, 400, map[string]any{"error": "invalid_dpop_proof"})
			return
		}
		if nonce != p.nonce {
			p.json(w, 400, map[string]any{"error": "use_dpop_nonce"})
			return
		}
		r.ParseForm()
		h(w, r.PostForm, key)
		p.nonce += "x" // so every request has to follow
	}
}

func (p *provider) proof(r *http.Request) (key, nonce string, ok bool) {
	parts := strings.Split(r.Header.Get("DPoP"), ".")
	if len(parts) != 3 {
		return "", "", false
	}
	raw := func(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }
	var head struct {
		Typ, Alg string
		JWK      struct{ Kty, Crv, X, Y, D string }
	}
	var claims struct {
		JTI, HTM, HTU, Nonce string
		IAT                  int64
	}
	sig := raw(parts[2])
	if json.Unmarshal(raw(parts[0]), &head) != nil || json.Unmarshal(raw(parts[1]), &claims) != nil || len(sig) != 64 {
		return "", "", false
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, raw(head.JWK.X)...), raw(head.JWK.Y)...))
	if err != nil {
		return "", "", false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	good := ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) &&
		head.Typ == "dpop+jwt" && head.Alg == "ES256" && head.JWK.D == "" && claims.HTM == r.Method && claims.HTU == p.URL+r.URL.Path && claims.JTI != "" && !p.proofs[claims.JTI] && claims.IAT > 0
	p.proofs[claims.JTI] = true
	return head.JWK.X, claims.Nonce, good
}

// approve is what someone does on the pages of the provider. It returns where
// their browser goes next, on the Cast.
func (p *provider) approve(to string) string {
	p.t.Helper()
	u, err := url.Parse(to)
	if err != nil || !strings.HasPrefix(to, p.URL+"/authorize?") || u.Query().Get("theme") != "sea" {
		p.t.Fatalf("sent to %q", to)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	asked := p.pushed[u.Query().Get("request_uri")]
	if asked == nil || asked.Get("client_id") != u.Query().Get("client_id") {
		p.t.Fatalf("nothing was asked for at %q", to)
	}
	sub := p.account
	if sub == "" {
		if sub = asked.Get("login_hint"); !strings.HasPrefix(sub, "did:") {
			network.Lock()
			sub = network.names[sub]
			network.Unlock()
		}
	}
	asked.Set("sub", sub)
	code := id.New()
	p.codes[code] = asked
	return atproto.CallbackPath + "?" + url.Values{"iss": {p.URL}, "state": {asked.Get("state")}, "code": {code}}.Encode()
}

var continueRE = regexp.MustCompile(`<a class="btn btn-active" href="([^"]+)">Continue</a>`)

// leave starts to connect an account and returns where the page leads.
func (b *browser) leave(name string) string {
	b.t.Helper()
	page := b.post("/-/settings/connected", "name", name).want(b.t, 200, "Taking you to")
	m := continueRE.FindStringSubmatch(page.body)
	if m == nil {
		b.t.Fatal("the page leads nowhere")
	}
	return html.UnescapeString(m[1])
}

// with changes one part of an address.
func with(path, key, value string) string {
	u, _ := url.Parse(path)
	q := u.Query()
	q.Set(key, value)
	return u.Path + "?" + q.Encode()
}

func TestConnectAccount(t *testing.T) {
	c, p := startCast(t, nearby), startProvider(t)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob")
	amy.newRepo("kelp", "public")
	did := newDID()
	name("amy.wave.social", did)
	document(did, "amy.wave.social", p.URL)

	amy.get("/-/settings").want(t, 200, "Connected account")
	amy.post("/-/settings/connected/remove").want(t, 200) // nothing to do

	// The whole way, with the name written like people do.
	back := p.approve(amy.leave(" @Amy.Wave.social "))
	amy.get(back).want(t, 200, "@amy.wave.social", "Disconnect")
	c.browser().get("/amy").want(t, 200, "@amy.wave.social", "https://bsky.app/profile/"+did, "proved to be theirs")
	if len(p.revoked) != 1 || p.revoked[0] != "secret-access" {
		t.Errorf("access was not given back: %v", p.revoked)
	}
	amy.get(back).want(t, 422, "did not start here") // only once
	amy.post("/-/settings/connected", "name", did).want(t, 422, "Disconnect it first")

	// An account belongs to one person here.
	bob.get(p.approve(bob.leave(did))).want(t, 422, "already connected to someone")
	lacks(t, "the page of someone else", amy.get("/bob").want(t, 200), "amy.wave.social")

	// Disconnecting frees it.
	lacks(t, "the settings", amy.post("/-/settings/connected/remove").want(t, 200), "@amy.wave.social")
	lacks(t, "the profile", amy.get("/amy").want(t, 200), "amy.wave.social")
	bob.get(p.approve(bob.leave(did))).want(t, 200, "@amy.wave.social")

	// So does deleting its person.
	root.post("/-/admin/users/"+root.userID("bob")+"/delete").want(t, 200)
	if n := c.row("SELECT COUNT(*) FROM atproto_accounts"); n != "0" {
		t.Error("the account outlived its person")
	}
}

func TestConnectAccountAttacks(t *testing.T) {
	c, p, evil := startCast(t, nearby), startProvider(t), startProvider(t)
	root := c.admin()
	amy, eve := root.invite("amy"), root.invite("eve")
	victim, own := newDID(), newDID()
	name("amy.reef.social", victim)
	document(victim, "amy.reef.social", p.URL)
	name("eve.reef.social", own)
	document(own, "eve.reef.social", evil.URL)
	none := func(what string) {
		t.Helper()
		if n := c.row("SELECT COUNT(*) FROM atproto_accounts"); n != "0" {
			t.Fatalf("%s connected an account", what)
		}
	}

	// A provider that Eve runs cannot speak for the account of someone else.
	evil.account = victim
	eve.get(evil.approve(eve.leave("eve.reef.social"))).want(t, 422, "another account")
	none("a lying provider")
	evil.account = ""

	// Amy opens a link of Eve, which would connect the account of Eve to her.
	back := evil.approve(eve.leave("eve.reef.social"))
	amy.get(back).want(t, 422, "did not start here")
	c.browser().get(back)
	none("a link of someone else")

	// Answers that were changed on the way.
	eve.get(with(back, "state", "x")).want(t, 422, "did not start here")
	eve.get(with(back, "iss", p.URL)).want(t, 422, "did not start here")
	eve.get(back).want(t, 422, "did not start here") // the wrong issuer ended it
	eve.get(with(evil.approve(eve.leave(own)), "code", "guess")).want(t, 422, "did not confirm")
	eve.get(with(evil.approve(eve.leave(own)), "error", "access_denied")).want(t, 422, "You did not approve")
	eve.get(with(evil.approve(eve.leave(own)), "error", "<script>")).want(t, 422, "did not allow it")
	evil.scope = "other"
	eve.get(evil.approve(eve.leave(own))).want(t, 422, "did not confirm")
	evil.scope = "atproto"
	none("a changed answer")
}

// Names and servers that make no sense, or try to lead a Cast elsewhere.
func TestConnectAccountRefusals(t *testing.T) {
	c, p := startCast(t, nearby), startProvider(t)
	root := c.admin()
	amy := root.invite("amy")
	try := func(name, want string) {
		t.Helper()
		amy.post("/-/settings/connected", "name", name).want(t, 422, want)
	}
	try("amy", "not the name of an account")
	try("localhost:8080", "not the name of an account")
	try("did:plc:../../x", "no such account")
	try(newDID(), "no such account")

	// A document can claim any name, but the name has to agree.
	did := newDID()
	name("other.cove.social", did)
	document(did, "famous.cove.social", p.URL)
	try("other.cove.social", "another name")

	name("in.cove.social", did)
	amy = root.invite("ann") // nobody can try more than a few at once
	for _, server := range []string{"http://10.0.0.1", "http://169.254.169.254", "http://localhost.evil.com", "javascript:alert(1)", p.URL + "/x", ""} {
		document(did, "in.cove.social", server)
		try("in.cove.social", "cannot connect it")
	}

	document(did, "in.cove.social", p.URL)
	amy = root.invite("abe")
	for k, v := range map[string]any{
		"issuer": "https://bsky.social", "authorization_endpoint": "javascript:alert(1)", "token_endpoint": "http://10.0.0.1/", "scopes_supported": []string{},
		"authorization_response_iss_parameter_supported": false,
	} {
		p.mu.Lock()
		p.meta = map[string]any{k: v}
		p.mu.Unlock()
		try("in.cove.social", "cannot connect it")
	}
	for range 5 {
		amy.post("/-/settings/connected", "name", "x")
	}
	amy.post("/-/settings/connected", "name", "x").want(t, 429)
}

func TestConnectedNameChanges(t *testing.T) {
	c, p := startCast(t, nearby), startProvider(t)
	amy := c.admin().invite("amy")
	did := newDID()
	name("amy.tide.social", did)
	document(did, "amy.tide.social", p.URL)
	amy.get(p.approve(amy.leave("amy.tide.social"))).want(t, 200, "@amy.tide.social")

	// Someone else gets the name.
	name("amy.tide.social", newDID())
	stale := func() {
		c.exec("UPDATE atproto_accounts SET checked_at = checked_at - 100000")
		c.stop()
		c.start() // it looks when it starts
	}
	stale()
	c.eventually("the name to go", func() bool { return !strings.Contains(amy.get("/amy").body, "amy.tide.social") })
	amy.get("/-/settings").want(t, 200, did, "does not lead back")

	name("amy.new.social", did)
	document(did, "amy.new.social", p.URL)
	stale()
	c.eventually("the new name", func() bool { return strings.Contains(amy.get("/amy").body, "@amy.new.social") })
}

// Without an address on the internet, no provider could reach this Cast.
func TestConnectNeedsAddress(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy")
	lacks(t, "the settings", amy.get("/-/settings").want(t, 200), "Connected account")
	amy.post("/-/settings/connected", "name", "amy.bsky.social").want(t, 404)
	c.browser().get(atproto.MetadataPath).want(t, 404)
}
