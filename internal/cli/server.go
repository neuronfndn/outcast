package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	clientID   = "outcast"
	scopeRead  = "repo:read"
	scopeWrite = "repo:write"
	// spare is how much life a token must have left. A push asks for one at
	// the start and uses it until the end.
	spare = 5 * time.Minute
)

var errSignedOut = errors.New("this machine is signed out")

var hostRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

// address turns what people type into the address of a Cast.
func address(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !strings.Contains(s, "://") {
		if host, _, _ := strings.Cut(s, ":"); isLocal(host) {
			s = "http://" + s
		} else {
			s = "https://" + s
		}
	}
	u, err := url.Parse(s)
	if err != nil || !hostRE.MatchString(u.Host) || u.User != nil {
		return "", fmt.Errorf("%q is not the address of a Cast. It looks like cast.example.com", clean(s))
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !isLocal(u.Hostname())) {
		return "", errors.New("a Cast needs an https address, or others on the network could read your sign-in")
	}
	host := u.Host
	if u.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	}
	return u.Scheme + "://" + host, nil
}

func isLocal(host string) bool { return host == "localhost" || strings.HasSuffix(host, ".localhost") }

// short is an address as people type it.
func short(u string) string { return strings.TrimPrefix(u, "https://") }

var client = &http.Client{
	Timeout: 30 * time.Second,
	// Secrets go to the Cast and nowhere else.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type oauthError string

func (e oauthError) Error() string { return "the Cast said no: " + clean(string(e)) }

func call(ctx context.Context, method, to, bearer string, form url.Values, v any) error {
	req, err := http.NewRequestWithContext(ctx, method, to, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "outcast")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address, which people know
		}
		return fmt.Errorf("could not reach it: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return fmt.Errorf("could not reach it: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return oauthError(e.Error)
		}
		return fmt.Errorf("it answered %s", clean(res.Status))
	}
	if err := json.Unmarshal(body, v); err != nil {
		return errors.New("its answer made no sense")
	}
	return nil
}

type endpoints struct {
	Issuer    string `json:"issuer"`
	Authorize string `json:"authorization_endpoint"`
	Token     string `json:"token_endpoint"`
	Device    string `json:"device_authorization_endpoint"`
	Revoke    string `json:"revocation_endpoint"`
	Me        string `json:"userinfo_endpoint"`
}

// discover asks a Cast where to sign in. Everything must be on the Cast.
func discover(ctx context.Context, base string) (endpoints, error) {
	var e endpoints
	if err := call(ctx, http.MethodGet, base+"/.well-known/oauth-authorization-server", "", nil, &e); err != nil {
		return e, fmt.Errorf("%s does not look like a Cast: %w", short(base), err)
	}
	if e.Issuer != base {
		return e, fmt.Errorf("this Cast says that its address is %s. Use that one", clean(e.Issuer))
	}
	for _, u := range []string{e.Authorize, e.Token, e.Device, e.Revoke, e.Me} {
		if !strings.HasPrefix(u, base+"/") {
			return e, fmt.Errorf("%s does not support this program", short(base))
		}
	}
	return e, nil
}

type tokens struct {
	Access   string `json:"access_token"`
	Refresh  string `json:"refresh_token"`
	Expires  int    `json:"expires_in"`
	Username string `json:"username"`
}

func (t tokens) secrets() secrets {
	return secrets{Refresh: t.Refresh, Access: t.Access, Expires: time.Now().Add(time.Duration(t.Expires) * time.Second).UTC()}
}

func trade(ctx context.Context, e endpoints, kv ...string) (tokens, error) {
	form := url.Values{"client_id": {clientID}}
	for i := 0; i < len(kv); i += 2 {
		form.Set(kv[i], kv[i+1])
	}
	var t tokens
	err := call(ctx, http.MethodPost, e.Token, "", form, &t)
	if err == nil && (t.Access == "" || t.Refresh == "" || strings.ContainsAny(t.Access, "\r\n\x00")) {
		err = errors.New("its answer made no sense")
	}
	return t, err
}

// access returns a token that works for a while, renewing it if needed.
func (p *program) access(ctx context.Context, c cast) (secrets, error) {
	unlock, err := p.store.lock()
	if err != nil {
		return secrets{}, err
	}
	defer unlock()
	x, err := p.store.secrets(c)
	if errors.Is(err, fs.ErrNotExist) || err == nil && x.Refresh == "" {
		return x, errSignedOut
	} else if err != nil {
		return x, err
	}
	if x.Access != "" && time.Until(x.Expires) > spare {
		return x, nil
	}
	e, err := discover(ctx, c.URL)
	if err != nil {
		return x, err
	}
	t, err := trade(ctx, e, "grant_type", "refresh_token", "refresh_token", x.Refresh)
	if errors.Is(err, oauthError("invalid_grant")) {
		return x, errors.Join(errSignedOut, p.store.save(c, secrets{}))
	} else if err != nil {
		return x, err
	}
	x = t.secrets()
	return x, p.store.save(c, x)
}

type me struct {
	Username string `json:"username"`
	Machine  string `json:"machine"`
	Scope    string `json:"scope"`
}

func (p *program) whoami(ctx context.Context, c cast) (me, error) {
	var m me
	x, err := p.access(ctx, c)
	if err != nil {
		return m, err
	}
	err = call(ctx, http.MethodGet, c.URL+"/-/oauth/me", x.Access, nil, &m)
	if errors.Is(err, oauthError("invalid_token")) {
		err = errSignedOut
	}
	return m, err
}
