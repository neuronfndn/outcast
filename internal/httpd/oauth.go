package httpd

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/ratelimit"
)

// Sign-in for programs, as in OAuth 2. The account package has the rules.

const (
	oauthMetadata = "/.well-known/oauth-authorization-server"
	devicePoll    = 5 * time.Second
	grantDevice   = "urn:ietf:params:oauth:grant-type:device_code"
)

func (s *Server) oauthMetadata(w http.ResponseWriter, r *http.Request) {
	base := s.Config.PublicURL
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         base,
		"authorization_endpoint":                         base + "/-/oauth/authorize",
		"token_endpoint":                                 base + "/-/oauth/token",
		"device_authorization_endpoint":                  base + "/-/oauth/device_authorization",
		"revocation_endpoint":                            base + "/-/oauth/revoke",
		"userinfo_endpoint":                              base + "/-/oauth/me",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token", grantDevice},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               []string{account.ScopeRead, account.ScopeWrite},
		"authorization_response_iss_parameter_supported": true,
	})
}

func machineRequest(get func(string) string) account.MachineRequest {
	return account.MachineRequest{Client: get("client_id"), Name: get("machine"), Scope: get("scope"), RedirectURI: get("redirect_uri"), Challenge: get("code_challenge")}
}

const errBadLogin = fail.Invalid("This sign-in link is not valid. Start again from the program that sent you here.")

// fresh sends people through a passkey check first, so that saying yes later
// takes one click.
func (s *Server) fresh(c *reqCtx, h handler) error {
	if !s.Accounts.Fresh(c.sess) {
		return c.redirect("/-/reauth?next=" + url.QueryEscape(c.r.URL.RequestURI()))
	}
	return h(c)
}

func (s *Server) authorizePage(c *reqCtx) error {
	// Look at the request before anyone signs in for nothing.
	get := c.r.URL.Query().Get
	r := machineRequest(get)
	if get("response_type") != "code" || get("code_challenge_method") != "S256" || len(get("state")) > 1000 || r.CheckBrowser() != nil {
		return errBadLogin
	}
	next := func(c *reqCtx) error {
		return s.fresh(c, func(c *reqCtx) error {
			s.allowRedirect(c, r)
			return s.render(c, "Sign in a machine", ui.Authorize(r, c.sess.User.Username, get("state")))
		})
	}
	if c.sess == nil {
		return c.redirect("/-/login?next=" + url.QueryEscape(c.r.URL.RequestURI()))
	}
	if c.sess.Recovery {
		return c.redirect("/-/passkeys/new")
	}
	return next(c)
}

// allowRedirect lets the form of a page end up at the program that asked.
// Browsers apply form-action to redirects too.
func (s *Server) allowRedirect(c *reqCtx, r account.MachineRequest) {
	u, err := url.Parse(r.RedirectURI)
	if err != nil {
		return
	}
	c.w.Header().Set("Content-Security-Policy", csp("'self'", "'self' http://"+u.Host))
}

func (s *Server) authorize(c *reqCtx) error {
	r := machineRequest(c.r.PostFormValue)
	if r.CheckBrowser() != nil {
		return errBadLogin
	}
	q := url.Values{"iss": {s.Config.PublicURL}}
	if st := c.r.PostFormValue("state"); st != "" {
		q.Set("state", st)
	}
	if c.r.PostFormValue("answer") == "allow" {
		code, err := s.Accounts.AllowBrowser(c.ctx(), c.sess, r)
		if err != nil {
			return err
		}
		q.Set("code", code)
	} else {
		q.Set("error", string(account.ErrDenied))
	}
	s.allowRedirect(c, r)
	return c.redirect(r.RedirectURI + "?" + q.Encode())
}

func (s *Server) oauthDone(c *reqCtx) error {
	return s.render(c, "Signed in", ui.MachineDone(true))
}

func (s *Server) devicePage(c *reqCtx) error {
	return s.fresh(c, func(c *reqCtx) error { return s.render(c, "Sign in another machine", ui.DeviceCode()) })
}

func (s *Server) deviceAsk(c *reqCtx) error {
	code := c.r.PostFormValue("code")
	r, err := s.Accounts.Device(c.ctx(), c.sess, code)
	if err != nil {
		return err
	}
	return s.render(c, "Sign in another machine", ui.DeviceAsk(r, c.sess.User.Username, account.CleanCode(code)))
}

func (s *Server) deviceAnswer(c *reqCtx) error {
	allow := c.r.PostFormValue("answer") == "allow"
	if err := s.Accounts.AnswerDevice(c.ctx(), c.sess, c.r.PostFormValue("code"), allow); err != nil {
		return err
	}
	title := "Refused"
	if allow {
		title = "Signed in"
	}
	return s.render(c, title, ui.MachineDone(allow))
}

// oauth wraps the endpoints that programs use. They take forms, answer with
// JSON, and never look at cookies.
func (s *Server) oauth(l *ratelimit.Limiter, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := &reqCtx{w: w, r: r}
		err := error(account.ErrSlowDown)
		if l.Allow(s.clientKey(r)) {
			if err = readForm(c); err == nil {
				err = h(c)
			}
		}
		if err == nil {
			return
		}
		status, code := http.StatusBadRequest, account.ErrInvalidRequest
		var inv fail.Invalid
		switch {
		case errors.As(err, &code), errors.As(err, &inv):
		case errors.Is(err, fail.ErrBusy):
			code = account.ErrSlowDown
		case errors.Is(err, fail.ErrNotFound):
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			status, code = http.StatusUnauthorized, "invalid_token"
		default:
			status, code = http.StatusInternalServerError, "server_error"
			s.Log.Error("request failed", "route", r.Pattern, "err", err)
		}
		writeJSON(w, status, map[string]string{"error": string(code)})
	}
}

func (s *Server) oauthDevice(c *reqCtx) error {
	r := machineRequest(c.r.PostFormValue)
	r.Address = ratelimit.ClientAddr(c.r, s.Config.Proxies()).String()
	secret, code, err := s.Accounts.BeginDevice(c.ctx(), r)
	if err != nil {
		return err
	}
	return writeJSON(c.w, http.StatusOK, map[string]any{
		"device_code": secret, "user_code": code[:4] + "-" + code[4:], "verification_uri": s.Config.PublicURL + "/-/device",
		"expires_in": int(account.DeviceLife.Seconds()), "interval": int(devicePoll.Seconds()),
	})
}

func (s *Server) oauthToken(c *reqCtx) error {
	v := c.r.PostFormValue
	var g account.Grant
	var err error
	switch v("grant_type") {
	case "authorization_code":
		g, err = s.Accounts.TradeCode(c.ctx(), v("client_id"), v("code"), v("redirect_uri"), v("code_verifier"))
	case grantDevice:
		g, err = s.Accounts.TradeDevice(c.ctx(), v("client_id"), v("device_code"))
	case "refresh_token":
		g, err = s.Accounts.Renew(c.ctx(), v("client_id"), v("refresh_token"))
	default:
		err = account.OAuthError("unsupported_grant_type")
	}
	if err != nil {
		return err
	}
	return writeJSON(c.w, http.StatusOK, map[string]any{
		"access_token": g.Access, "token_type": "Bearer", "expires_in": int(account.TokenLife.Seconds()),
		"refresh_token": g.Refresh, "scope": g.Scope, "username": g.Username,
	})
}

func (s *Server) oauthRevoke(c *reqCtx) error {
	if err := s.Accounts.EndMachine(c.ctx(), c.r.PostFormValue("token")); err != nil {
		return err
	}
	return writeJSON(c.w, http.StatusOK, map[string]string{})
}

func (s *Server) oauthMe(c *reqCtx) error {
	secret, _ := strings.CutPrefix(c.r.Header.Get("Authorization"), "Bearer ")
	u, m, err := s.Accounts.MachineForToken(c.ctx(), secret)
	if err != nil {
		return err
	}
	return writeJSON(c.w, http.StatusOK, map[string]string{"sub": u.ID, "username": u.Username, "machine": m.Name, "scope": m.Scope})
}
