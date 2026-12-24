package atproto

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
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
	did      string
	handle   string
	face     face
	state    string
	verifier string
	key      *ecdsa.PrivateKey // proves that every request comes from here
	nonce    string            // the provider wants its last one in the next proof
	started  time.Time
}

func newAttempt(p *provider, did, handle string) (*attempt, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &attempt{provider: p, did: did, handle: handle, state: id.Secret(), verifier: id.Secret(), key: key, started: time.Now()}, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// proof is a DPoP token (RFC 9449) for one request.
func (a *attempt) proof(method, at string) (string, error) {
	pub, err := a.key.PublicKey.Bytes() // 4, then x and y
	if err != nil {
		return "", err
	}
	claims := map[string]any{"jti": id.New(), "htm": method, "htu": at, "iat": time.Now().Unix()}
	if a.nonce != "" {
		claims["nonce"] = a.nonce
	}
	head, err := json.Marshal(map[string]any{"typ": "dpop+jwt", "alg": "ES256", "jwk": map[string]string{"kty": "EC", "crv": "P-256", "x": b64(pub[1:33]), "y": b64(pub[33:])}})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	text := b64(head) + "." + b64(body)
	sum := sha256.Sum256([]byte(text))
	r, v, err := ecdsa.Sign(rand.Reader, a.key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	v.FillBytes(sig[32:])
	return text + "." + b64(sig), nil
}

// answer is what a provider says to any request.
type answer struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
	RequestURI  string `json:"request_uri"`
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	Subject     string `json:"sub"`
	Scope       string `json:"scope"`
}

func (s *Service) post(ctx context.Context, a *attempt, at string, form url.Values) (*answer, error) {
	form.Set("client_id", s.clientID)
	bare, _, _ := strings.Cut(at, "?")
	for try := 0; ; try++ {
		proof, err := a.proof(http.MethodPost, bare)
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
		if n := res.Header.Get("DPoP-Nonce"); n != "" {
			a.nonce = n
		}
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
		s.log.Warn("an account provider refused", "issuer", a.provider.Issuer, "status", res.StatusCode, "error", short(v.Error), "description", short(v.Description))
		return nil, errNone
	}
}

func short(s string) string { return s[:min(len(s), 200)] }

// push tells the provider what is wanted, and returns the address where the
// person decides about it.
func (s *Service) push(ctx context.Context, a *attempt, hint string) (string, error) {
	challenge := sha256.Sum256([]byte(a.verifier))
	v, err := s.post(ctx, a, a.provider.Push, url.Values{
		"response_type": {"code"}, "redirect_uri": {s.callback}, "scope": {scope}, "state": {a.state}, "login_hint": {hint},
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

// redeem asks the provider who approved, and gives the access back at once.
func (s *Service) redeem(ctx context.Context, a *attempt, code string) (did string, err error) {
	v, err := s.post(ctx, a, a.provider.Token, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.callback}, "code_verifier": {a.verifier}})
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(v.TokenType, "DPoP") || !slices.Contains(strings.Fields(v.Scope), scope) {
		return "", errNone
	}
	if v.AccessToken != "" && s.address(a.provider.Revoke, false) {
		if _, err := s.post(ctx, a, a.provider.Revoke, url.Values{"token": {v.AccessToken}}); err != nil {
			s.log.Debug("give access back", "issuer", a.provider.Issuer, "err", err) // it ends by itself within half an hour
		}
	}
	return v.Subject, nil
}
