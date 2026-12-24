package e2e

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/id"
)

// The part of the provider that lets a Cast write to an account.

const wideScope = "atproto repo:org.tangled.graph.follow repo:org.tangled.graph.vouch repo:org.tangled.feed.star"

const widestScope = wideScope + " repo:org.tangled.graph.attestation repo:org.tangled.repo.declaration" +
	" rpc:com.atproto.repo.createRecord?aud=* rpc:com.atproto.repo.putRecord?aud=* rpc:com.atproto.repo.deleteRecord?aud=*" +
	" rpc:org.tangled.repo.createRepo?aud=* rpc:org.tangled.repo.deleteRepo?aud=* rpc:org.tangled.review.submitPatch?aud=* rpc:org.tangled.git.receivePack?aud=*"

// pass is a token for another server.
type pass struct {
	did, aud, method string
	until            time.Time
}

// passes are shared by all, as other servers check them.
var passes sync.Map

// grant is what someone allowed.
type grant struct {
	sub, key, scope string
	access, refresh string // the ones that work
	over            bool
}

func (p *provider) give(w http.ResponseWriter, g *grant) {
	p.made++
	g.access, g.refresh = "access-"+strconv.Itoa(p.made)+id.New(), "refresh-"+strconv.Itoa(p.made)+id.New()
	p.grants[g.access], p.grants[g.refresh] = g, g
	p.json(w, 200, map[string]any{"access_token": g.access, "refresh_token": g.refresh, "token_type": "DPoP", "expires_in": 300, "scope": g.scope, "sub": g.sub})
}

// refresh ends everything if an old token comes, as that looks like theft.
func (p *provider) refresh(w http.ResponseWriter, token, key string) {
	g := p.grants[token]
	if g == nil || g.over || g.refresh != token || g.key != key {
		if g != nil {
			g.over = true
		}
		p.json(w, 400, map[string]any{"error": "invalid_grant"})
		return
	}
	p.give(w, g)
}

func (p *provider) live() (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for token, g := range p.grants {
		if !g.over && g.access == token {
			n++
		}
	}
	return n
}

// end is what happens when people take access back at their provider. It also
// makes access tokens run out, if that is all.
func (p *provider) end(all bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, g := range p.grants {
		g.over = g.over || all
		g.access = "none"
	}
}

func readJWT(token string) (head, claims map[string]any, text string, sig []byte) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, nil, "", nil
	}
	raw := func(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }
	json.Unmarshal(raw(parts[0]), &head)
	json.Unmarshal(raw(parts[1]), &claims)
	return head, claims, parts[0] + "." + parts[1], raw(parts[2])
}

// knows checks that a request is from the Cast that it names, with the keys
// that this Cast publishes.
func (p *provider) knows(f url.Values) bool {
	head, claims, text, sig := readJWT(f.Get("client_assertion"))
	meta := p.client(f.Get("client_id"))
	if meta == nil || len(sig) != 64 || f.Get("client_assertion_type") != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" || head["alg"] != "ES256" ||
		claims["iss"] != f.Get("client_id") || claims["sub"] != f.Get("client_id") || claims["aud"] != p.URL || claims["jti"] == nil || p.proofs[claims["jti"].(string)] {
		return false
	}
	p.proofs[claims["jti"].(string)] = true
	for _, k := range meta["jwks"].(map[string]any)["keys"].([]any) {
		k := k.(map[string]any)
		if k["d"] != nil || k["kid"] != head["kid"] {
			continue
		}
		x, _ := base64.RawURLEncoding.DecodeString(k["x"].(string))
		y, _ := base64.RawURLEncoding.DecodeString(k["y"].(string))
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		sum := sha256.Sum256([]byte(text))
		return err == nil && ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	}
	return false
}

func (p *provider) put(did, collection, key, value string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := did + " " + collection
	if p.records[at] == nil {
		p.records[at] = map[string]json.RawMessage{}
	}
	p.records[at][key] = json.RawMessage(value)
}

func (p *provider) has(did, collection string) map[string]json.RawMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]json.RawMessage{}
	for k, v := range p.records[did+" "+collection] {
		out[k] = v
	}
	return out
}

// accounts has the records of accounts, which everyone can read and only their
// owners can write.
func (p *provider) accounts(m *http.ServeMux) {
	m.HandleFunc("GET /xrpc/com.atproto.repo.listRecords", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		list := []any{}
		for k, v := range p.has(q.Get("repo"), q.Get("collection")) {
			list = append(list, map[string]any{"uri": "at://" + q.Get("repo") + "/" + q.Get("collection") + "/" + k, "cid": cid("e"), "value": v})
		}
		p.json(w, 200, map[string]any{"records": list})
	})
	nonce := "s1"
	write := func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.broken {
			w.WriteHeader(502)
			return
		}
		w.Header().Set("DPoP-Nonce", nonce)
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "DPoP ")
		key, sent, ok := p.proof(r)
		_, claims, _, _ := readJWT(r.Header.Get("DPoP"))
		sum := sha256.Sum256([]byte(token))
		g := p.grants[token]
		switch {
		case ok && sent != nonce:
			w.Header().Set("WWW-Authenticate", `DPoP error="use_dpop_nonce"`)
			p.json(w, 401, map[string]any{"error": "use_dpop_nonce"})
			return
		case !ok || g == nil || g.over || g.access != token || g.key != key || claims["ath"] != base64.RawURLEncoding.EncodeToString(sum[:]):
			w.Header().Set("WWW-Authenticate", `DPoP error="invalid_token"`)
			p.json(w, 401, map[string]any{"error": "invalid_token"})
			return
		}
		nonce += "x"
		if r.Method == http.MethodGet {
			q := r.URL.Query()
			until, _ := strconv.ParseInt(q.Get("exp"), 10, 64)
			if !strings.Contains(g.scope+" ", " rpc:"+q.Get("lxm")+"?aud=* ") || until < time.Now().Unix()+60 || until > time.Now().Unix()+3600 {
				p.json(w, 403, map[string]any{"error": "ScopeMissingError"})
				return
			}
			token := "h." + id.New() + ".s"
			passes.Store(token, pass{g.sub, q.Get("aud"), q.Get("lxm"), time.Unix(until, 0)})
			p.json(w, 200, map[string]any{"token": token})
			return
		}
		var in struct {
			Repo, Collection, Rkey string
			Record                 json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Repo != g.sub || !strings.Contains(g.scope+" ", "repo:"+in.Collection+" ") {
			p.json(w, 403, map[string]any{"error": "ScopeMissingError"})
			return
		}
		at := in.Repo + " " + in.Collection
		if p.records[at] == nil {
			p.records[at] = map[string]json.RawMessage{}
		}
		p.writes++
		switch r.PathValue("method") {
		case "com.atproto.repo.createRecord":
			in.Rkey = "3k" + strconv.Itoa(p.writes)
			p.records[at][in.Rkey] = in.Record
		case "com.atproto.repo.putRecord":
			p.records[at][in.Rkey] = in.Record
		case "com.atproto.repo.deleteRecord":
			delete(p.records[at], in.Rkey)
		}
		p.json(w, 200, map[string]any{"uri": "at://" + in.Repo + "/" + in.Collection + "/" + in.Rkey, "cid": cid("e")})
	}
	m.HandleFunc("POST /xrpc/{method}", write)
	m.HandleFunc("GET /xrpc/com.atproto.server.getServiceAuth", write)
}
