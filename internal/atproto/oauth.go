package atproto

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/id"
)

// scope only proves whose account it is. It gives access to nothing in it.
const scope = "atproto"

// provider is where people sign in to their account. Several servers can share
// one.
type provider struct {
	Issuer      string   `json:"issuer"`
	Authorize   string   `json:"authorization_endpoint"`
	Token       string   `json:"token_endpoint"`
	Push        string   `json:"pushed_authorization_request_endpoint"`
	Revoke      string   `json:"revocation_endpoint"`
	Scopes      []string `json:"scopes_supported"`
	Challenges  []string `json:"code_challenge_methods_supported"`
	Proofs      []string `json:"dpop_signing_alg_values_supported"`
	NamesIssuer bool     `json:"authorization_response_iss_parameter_supported"`
	Documents   bool     `json:"client_id_metadata_document_supported"`
}

// provider finds the one of an account server. Each says who the other is, so
// that no other provider can speak for the account.
func (s *Service) provider(ctx context.Context, server string) (*provider, error) {
	if server = strings.TrimSuffix(server, "/"); !s.address(server, true) {
		return nil, errNone
	}
	var there struct {
		Providers []string `json:"authorization_servers"`
	}
	if err := s.metadata(ctx, server+"/.well-known/oauth-protected-resource", &there); err != nil {
		return nil, err
	}
	if len(there.Providers) != 1 || !s.address(there.Providers[0], true) {
		return nil, errNone
	}
	p := &provider{}
	if err := s.metadata(ctx, there.Providers[0]+"/.well-known/oauth-authorization-server", p); err != nil {
		return nil, err
	}
	if p.Issuer != there.Providers[0] || !s.address(p.Authorize, false) || !s.address(p.Token, false) || !s.address(p.Push, false) ||
		!slices.Contains(p.Scopes, scope) || !slices.Contains(p.Challenges, "S256") || !slices.Contains(p.Proofs, "ES256") || !p.NamesIssuer || !p.Documents {
		return nil, errNone
	}
	return p, nil
}

func (s *Service) metadata(ctx context.Context, at string, v any) error {
	data, kind, err := s.get(ctx, s.client, at)
	if err != nil {
		return err
	}
	if t, _, err := mime.ParseMediaType(kind); err != nil || t != "application/json" || json.Unmarshal(data, v) != nil {
		return errNone
	}
	return nil
}

// attempt is one that waits for its person to come back from the provider. It
// is only kept in memory.
type attempt struct {
	provider *provider
	server   string // that hosts the account
	did      string
	handle   string
	face     face
	state    string
	verifier string
	*prover
	started time.Time

	want Want
}

// scope is what an attempt asks for.
func (a *attempt) scope() string {
	if a.want.Take {
		return widest
	} else if a.want.Write {
		return wide
	}
	return scope
}

// prover signs requests, so that tokens are of no use to anyone else.
type prover struct {
	key   *ecdsa.PrivateKey
	nonce string // the other side wants its last one in the next proof
}

func (p *prover) hear(res *http.Response) {
	if n := res.Header.Get("DPoP-Nonce"); n != "" {
		p.nonce = n
	}
}

func newAttempt(p *provider, server, did, handle string) (*attempt, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &attempt{provider: p, server: server, did: did, handle: handle, state: id.Secret(), verifier: id.Secret(), prover: &prover{key: key}, started: time.Now()}, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// proof is a DPoP token (RFC 9449) for one request.
func (p *prover) proof(method, at string, more map[string]any) (string, error) {
	jwk, err := publicJWK(p.key)
	if err != nil {
		return "", err
	}
	claims := map[string]any{"jti": id.New(), "htm": method, "htu": at, "iat": time.Now().Unix()}
	if p.nonce != "" {
		claims["nonce"] = p.nonce
	}
	maps.Copy(claims, more)
	return token(p.key, map[string]any{"typ": "dpop+jwt", "alg": "ES256", "jwk": jwk}, claims)
}

// answer is what a provider says to any request.
type answer struct {
	Error        string `json:"error"`
	Description  string `json:"error_description"`
	RequestURI   string `json:"request_uri"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	TokenType    string `json:"token_type"`
	Subject      string `json:"sub"`
	Scope        string `json:"scope"`
}

func (s *Service) post(ctx context.Context, p *prover, issuer, at string, form url.Values) (*answer, error) {
	form.Set("client_id", s.clientID)
	form.Set("client_assertion_type", "urn:ietf:params:oauth:client-assertion-type:jwt-bearer")
	bare, _, _ := strings.Cut(at, "?")
	for try := 0; ; try++ {
		who, err := s.keys.assertion(s.clientID, issuer) // good for one request
		if err != nil {
			return nil, err
		}
		form.Set("client_assertion", who)
		proof, err := p.proof(http.MethodPost, bare, nil)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, at, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, errNone
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "Outcast")
		req.Header.Set("DPoP", proof)
		res, err := s.client.Do(req)
		if err != nil {
			return nil, errSilent
		}
		data, err := read(res.Body, maxDocument)
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		p.hear(res)
		var v answer
		bad := json.Unmarshal(data, &v) != nil
		switch {
		case res.StatusCode == http.StatusOK || res.StatusCode == http.StatusCreated:
			if bad {
				return nil, errNone
			}
			return &v, nil
		case v.Error == "use_dpop_nonce" && try == 0:
			continue
		case res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
			return nil, errSilent
		}
		s.log.Warn("an account provider refused", "issuer", issuer, "status", res.StatusCode, "error", short(v.Error), "description", short(v.Description))
		return nil, errNone
	}
}

func short(s string) string { return s[:min(len(s), 200)] }

// push tells the provider what is wanted, and returns the address where the
// person decides about it.
func (s *Service) push(ctx context.Context, a *attempt, hint string) (string, error) {
	challenge := sha256.Sum256([]byte(a.verifier))
	v, err := s.post(ctx, a.prover, a.provider.Issuer, a.provider.Push, url.Values{
		"response_type": {"code"}, "redirect_uri": {s.callback}, "scope": {a.scope()}, "state": {a.state}, "login_hint": {hint},
		"code_challenge": {b64(challenge[:])}, "code_challenge_method": {"S256"},
	})
	if err != nil {
		return "", err
	}
	u, err := url.Parse(a.provider.Authorize)
	if err != nil || v.RequestURI == "" {
		return "", errNone
	}
	q := u.Query()
	q.Set("client_id", s.clientID)
	q.Set("request_uri", v.RequestURI)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// redeem asks the provider who approved. The access is nil and given back at
// once, unless they allowed this Cast to write.
func (s *Service) redeem(ctx context.Context, a *attempt, code string) (did string, got *access, err error) {
	v, err := s.post(ctx, a.prover, a.provider.Issuer, a.provider.Token, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.callback}, "code_verifier": {a.verifier}})
	if err != nil {
		return "", nil, err
	}
	if !strings.EqualFold(v.TokenType, "DPoP") || !slices.Contains(strings.Fields(v.Scope), scope) {
		return "", nil, errNone
	}
	if a.want.Write && v.Subject == a.did && covers(v.Scope, a.scope()) {
		key, err := a.key.Bytes()
		if err != nil {
			return "", nil, err
		}
		got = &access{Key: key, Server: a.server, Issuer: a.provider.Issuer, Token: a.provider.Token, Revoke: a.provider.Revoke, Take: a.want.Take}
		if got.take(v) {
			return v.Subject, got, nil
		}
	}
	s.giveBack(ctx, a.prover, a.provider.Issuer, a.provider.Revoke, cmp.Or(v.RefreshToken, v.AccessToken))
	return v.Subject, nil, nil
}
