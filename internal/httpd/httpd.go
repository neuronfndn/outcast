// Package httpd serves the web UI and Git over HTTP.
//
// Everything that belongs to the Cast itself lives under /-/. Usernames cannot
// start with a hyphen, so those routes can never clash with /{owner}/{repo}.
package httpd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/admin"
	"github.com/neuronfndn/outcast/internal/advisory"
	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/casts"
	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/home"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/inbox"
	"github.com/neuronfndn/outcast/internal/org"
	"github.com/neuronfndn/outcast/internal/outport"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/ratelimit"
	"github.com/neuronfndn/outcast/internal/release"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/settings"
	"github.com/neuronfndn/outcast/internal/tangled"
	"github.com/neuronfndn/outcast/internal/webhook"
)

const (
	maxForm = 256 << 10
	pageIO  = 2 * time.Minute // for a visitor to take in a page
)

var formIO = time.Minute // for all of a form to arrive; tests make it shorter

type Deps struct {
	Log        *slog.Logger
	Config     *config.Config
	Accounts   *account.Service
	Admin      *admin.Service
	Settings   *settings.Store
	GitLimit   *ratelimit.Limiter // shared with SSH
	Repos      *repo.Manager
	Pulls      *pull.Service
	Advisories *advisory.Service
	Browse     *browse.Service
	Profiles   *profile.Service
	Orgs       *org.Service
	Home       *home.Service
	Outport    *outport.Service
	Releases   *release.Service
	Webhooks   *webhook.Service
	Inbox      *inbox.Service
	Casts      *casts.Service
	Atproto    *atproto.Service
	Tangled    *tangled.Service
	Health     func(ctx context.Context) ui.Health
}

type Server struct {
	Deps
	csrf   *http.CrossOriginProtection
	limits limits
}

// limits are per client address, except git, which is per user when known.
type limits struct {
	signup, login, recover, address, badToken *ratelimit.Limiter
	write                                     *ratelimit.Limiter // per user: every form they send
	mails                                     *ratelimit.Limiter // per user: to addresses they typed in
	device, token                             *ratelimit.Limiter // programs that sign in
	compare                                   *ratelimit.Limiter // pages that can start Git processes
	packs, uploads                            *ratelimit.Limiter // per user: pods, which are large
	files                                     *ratelimit.Limiter // per user: files of releases
	casts                                     *ratelimit.Limiter // per user: pages of other Casts
	connect                                   *ratelimit.Limiter // per user: servers of accounts they typed in
	api                                       *ratelimit.Limiter // per user: every request to the API
	apiOpen                                   *ratelimit.Limiter // the same, without a token
}

func newLimits() limits {
	return limits{
		signup:   ratelimit.New(40, 10*time.Second),
		login:    ratelimit.New(40, 2*time.Second),
		recover:  ratelimit.New(15, time.Minute),
		address:  ratelimit.New(3, 10*time.Minute), // mails to one address
		badToken: ratelimit.New(30, 5*time.Second),
		write:    ratelimit.New(60, 2*time.Second),
		mails:    ratelimit.New(10, 30*time.Minute),
		device:   ratelimit.New(20, 30*time.Second),
		token:    ratelimit.New(120, 500*time.Millisecond),
		compare:  ratelimit.New(120, 500*time.Millisecond),
		packs:    ratelimit.New(6, 10*time.Minute),
		uploads:  ratelimit.New(10, 5*time.Minute),
		files:    ratelimit.New(60, time.Minute),
		casts:    ratelimit.New(60, time.Second),
		connect:  ratelimit.New(10, time.Minute),
		api:      ratelimit.New(300, 200*time.Millisecond),
		apiOpen:  ratelimit.New(120, 500*time.Millisecond), // another Cast asks for all of its people
	}
}

func (s *Server) clientKey(r *http.Request) string {
	return ratelimit.Key(ratelimit.ClientAddr(r, s.Config.Proxies()))
}

func (s *Server) limit(l *ratelimit.Limiter, h handler) handler {
	return func(c *reqCtx) error {
		if !l.Allow(s.clientKey(c.r)) {
			return fail.ErrBusy
		}
		return h(c)
	}
}

func New(d Deps) (*Server, error) {
	s := &Server{Deps: d, csrf: http.NewCrossOriginProtection(), limits: newLimits()}
	return s, s.csrf.AddTrustedOrigin(d.Config.PublicURL)
}

// ctx is one request to a page.
type reqCtx struct {
	w    http.ResponseWriter
	r    *http.Request
	sess *account.Session // nil when signed out
	api  *caller          // for requests to the API, which have no session
}

func (c *reqCtx) ctx() context.Context { return c.r.Context() }

type handler func(c *reqCtx) error

func (s *Server) Handler() http.Handler {
	sys := http.NewServeMux()
	s.routes(sys)
	repos := http.NewServeMux()
	s.repoRoutes(repos)
	others := http.NewServeMux()
	s.castRoutes(others)
	onTangled := http.NewServeMux()
	s.tangledRoutes(onTangled)

	root := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/-/") || r.URL.Path == oauthMetadata {
			sys.ServeHTTP(w, r)
			return
		}
		if isTangled(r.URL.Path) {
			onTangled.ServeHTTP(w, r)
			return
		}
		if elsewhere(r.URL.Path) {
			others.ServeHTTP(w, r)
			return
		}
		repos.ServeHTTP(w, r)
	})
	return s.logged(secure(s.Config.Secure(), root))
}

func (s *Server) routes(m *http.ServeMux) {
	m.HandleFunc("GET /-/healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	m.HandleFunc("GET /-/static/{file...}", serveStatic)
	m.HandleFunc("/-/", s.page(func(*reqCtx) error { return fail.ErrNotFound }))

	m.HandleFunc("GET /-/setup/{code}", s.page(s.limit(s.limits.signup, s.signupPage("setup"))))
	m.HandleFunc("GET /-/invite/{code}", s.page(s.limit(s.limits.signup, s.signupPage("invite"))))
	m.HandleFunc("POST /-/signup/begin", s.api(s.limit(s.limits.signup, s.signupBegin)))
	m.HandleFunc("POST /-/signup/finish", s.api(s.limit(s.limits.signup, s.signupFinish)))
	m.HandleFunc("GET /-/login", s.page(s.loginPage))
	m.HandleFunc("POST /-/login/begin", s.api(s.limit(s.limits.login, s.loginBegin)))
	m.HandleFunc("POST /-/login/finish", s.api(s.limit(s.limits.login, s.loginFinish)))
	m.HandleFunc("GET /-/recover", s.page(s.recoverPage))
	m.HandleFunc("POST /-/recover/code", s.page(s.limit(s.limits.recover, s.recoverCode)))
	m.HandleFunc("POST /-/recover/email", s.page(s.limit(s.limits.recover, s.recoverEmail)))
	m.HandleFunc("GET /-/recover/{code}", s.page(s.recoverLinkPage))
	m.HandleFunc("POST /-/recover/{code}", s.page(s.limit(s.limits.recover, s.recoverLink)))

	// Recovery sessions may use only these.
	m.HandleFunc("POST /-/logout", s.recovering(s.logout))
	m.HandleFunc("GET /-/passkeys/new", s.recovering(s.newPasskeyPage))
	m.HandleFunc("POST /-/passkeys/begin", s.api(s.signedIn(s.passkeyBegin)))
	m.HandleFunc("POST /-/passkeys/finish", s.api(s.signedIn(s.passkeyFinish)))

	m.HandleFunc("GET "+oauthMetadata, s.oauthMetadata)
	m.HandleFunc("GET /-/oauth/authorize", s.page(s.authorizePage))
	m.HandleFunc("POST /-/oauth/authorize", s.user(s.authorize))
	m.HandleFunc("GET /-/oauth/done", s.page(s.oauthDone))
	m.HandleFunc("POST /-/oauth/device_authorization", s.oauth(s.limits.device, s.oauthDevice))
	m.HandleFunc("POST /-/oauth/token", s.oauth(s.limits.token, s.oauthToken))
	m.HandleFunc("POST /-/oauth/revoke", s.oauth(s.limits.token, s.oauthRevoke))
	m.HandleFunc("GET /-/oauth/me", s.oauth(s.limits.token, s.oauthMe))
	m.HandleFunc("GET /-/device", s.user(s.devicePage))
	m.HandleFunc("POST /-/device", s.user(s.deviceAsk))
	m.HandleFunc("POST /-/device/answer", s.user(s.deviceAnswer))

	m.HandleFunc("GET /-/reauth", s.user(s.reauthPage))
	m.HandleFunc("POST /-/reauth/begin", s.api(s.signedIn(s.reauthBegin)))
	m.HandleFunc("POST /-/reauth/finish", s.api(s.signedIn(s.reauthFinish)))
	m.HandleFunc("GET /-/settings", s.user(s.settingsPage))
	m.HandleFunc("POST /-/settings/profile", s.user(s.self(s.profileSave)))
	m.HandleFunc(avatarRoute, s.user(s.self(s.avatarSave)))
	m.HandleFunc("POST /-/settings/avatar/remove", s.user(s.self(s.avatarRemove)))
	m.HandleFunc("POST /-/vouch/{name}", s.user(s.vouch))
	m.HandleFunc("POST /-/follow/{name}", s.user(s.follow))
	m.HandleFunc("GET /-/following", s.user(s.following))
	m.HandleFunc("POST /-/guest-vouch/{name}", s.user(s.guestVouch))
	m.HandleFunc("POST /-/distrust/{name}", s.user(s.distrust))
	m.HandleFunc("POST /-/settings/showcase", s.user(s.self(s.showcaseAdd)))
	m.HandleFunc("POST /-/settings/showcase/{id}", s.user(s.self(s.showcaseChange)))

	m.HandleFunc("POST /-/orgs", s.user(s.orgCreate))
	m.HandleFunc("GET /-/orgs/{org}/settings", s.user(s.orgSettings))
	m.HandleFunc("POST /-/orgs/{org}/profile", s.user(s.self(s.profileSave)))
	m.HandleFunc(orgAvatarRoute, s.user(s.self(s.avatarSave)))
	m.HandleFunc("POST /-/orgs/{org}/avatar/remove", s.user(s.self(s.avatarRemove)))
	m.HandleFunc("POST /-/orgs/{org}/showcase", s.user(s.self(s.showcaseAdd)))
	m.HandleFunc("POST /-/orgs/{org}/showcase/{id}", s.user(s.self(s.showcaseChange)))
	m.HandleFunc("POST /-/orgs/{org}/{action}", s.user(s.orgAction))

	m.HandleFunc("POST /-/bots", s.user(s.botCreate))
	m.HandleFunc("GET /-/bots/{bot}/settings", s.user(s.botSettings))
	m.HandleFunc("POST /-/bots/{bot}/profile", s.user(s.self(s.profileSave)))
	m.HandleFunc(botAvatarRoute, s.user(s.self(s.avatarSave)))
	m.HandleFunc("POST /-/bots/{bot}/avatar/remove", s.user(s.self(s.avatarRemove)))
	m.HandleFunc("POST /-/bots/{bot}/delete", s.user(s.botDelete))

	m.HandleFunc("GET /-/cvss", s.page(s.cvss))
	m.HandleFunc("GET /-/avatars/{hash}", s.page(s.avatar))
	m.HandleFunc("GET /-/avatars/{host}/{hash}", s.user(func(c *reqCtx) error {
		if strings.HasPrefix(c.r.PathValue("host"), "did:") {
			return s.tangledPicture(c)
		}
		return s.castPicture(c)
	}))
	m.HandleFunc("GET /-/logo/{hash}", s.page(s.logo))
	m.HandleFunc("POST /-/report/{name}", s.user(s.reportUser))
	m.HandleFunc("POST /-/settings/passkeys/{id}/remove", s.user(s.passkeyRemove))
	m.HandleFunc("POST /-/settings/codes", s.user(s.codesNew))
	m.HandleFunc("POST /-/settings/keys", s.user(s.keyAdd))
	m.HandleFunc("POST /-/settings/keys/{id}/remove", s.user(s.keyRemove))
	m.HandleFunc("POST /-/settings/tokens", s.user(s.tokenAdd))
	m.HandleFunc("POST /-/settings/tokens/{id}/remove", s.user(s.tokenRemove))
	m.HandleFunc("POST /-/settings/machines/{id}/remove", s.user(s.machineRemove))
	m.HandleFunc("POST /-/settings/emails", s.user(s.emailAdd))
	m.HandleFunc("POST /-/settings/emails/{id}/remove", s.user(s.emailRemove))
	m.HandleFunc("GET /-/verify-email/{code}", s.user(s.verifyPage))
	m.HandleFunc("POST /-/verify-email/{code}", s.user(s.verify))
	m.HandleFunc("POST /-/settings/logout-others", s.user(s.logoutOthers))
	m.HandleFunc("POST /-/notices/{id}/dismiss", s.user(s.noticeDismiss))
	m.HandleFunc("GET /-/invites", s.user(s.invitesPage))
	m.HandleFunc("POST /-/invites", s.user(s.inviteCreate))
	m.HandleFunc("POST /-/invites/{id}/revoke", s.user(s.inviteRevoke))

	m.HandleFunc("GET /-/repos", s.user(s.allRepos))
	m.HandleFunc("GET /-/search", s.user(s.search))
	m.HandleFunc("GET /-/inbox", s.user(s.inboxPage))
	m.HandleFunc("POST /-/inbox/read", s.user(s.inboxRead))
	m.HandleFunc("GET "+atproto.MetadataPath, s.connectMetadata)
	m.HandleFunc("GET "+atproto.CallbackPath, s.user(s.connected))
	m.HandleFunc("GET /-/connect", s.user(s.connectPage))
	m.HandleFunc("POST /-/connect", s.user(s.connect))
	m.HandleFunc("POST /-/connect/finish", s.user(s.connectFinish))
	m.HandleFunc("POST /-/connect/remove", s.user(s.disconnect))
	m.HandleFunc("POST /-/connect/stop", s.user(s.connectStop))
	m.HandleFunc("GET /-/connect/picture/{cid}", s.user(s.connectPicture))
	m.HandleFunc("POST /-/settings/theme", s.user(func(c *reqCtx) error {
		return c.then(s.Profiles.SetTheme(c.ctx(), c.sess.User.ID, c.r.PostFormValue("theme")), "/-/settings#appearance")
	}))
	m.HandleFunc("POST /-/settings/inbox-mail", s.user(func(c *reqCtx) error {
		return c.then(s.Inbox.SetMail(c.ctx(), c.sess.User.ID, c.r.PostFormValue("on") != ""), "/-/settings#email")
	}))
	m.HandleFunc("GET /-/bookmarks", s.user(s.bookmarks))
	m.HandleFunc("GET /-/repos/new", s.user(s.repoNew))
	m.HandleFunc("POST /-/repos", s.user(s.repoCreate))
	m.HandleFunc("GET /-/repos/import", s.user(s.importNew))
	m.HandleFunc("POST /-/repos/import", s.user(s.importCreate))

	m.HandleFunc("GET /-/admin/repos", s.admin(s.adminRepos))
	m.HandleFunc("POST /-/admin/repos/{id}/{action}", s.admin(s.adminRepoAction))
	m.HandleFunc("GET /-/admin", s.staff(s.adminHealth))
	m.HandleFunc("GET /-/admin/reports", s.staff(s.adminReports))
	m.HandleFunc("POST /-/admin/reports/{id}/{action}", s.staff(s.adminReportAction))
	m.HandleFunc("GET /-/admin/staff", s.admin(s.adminStaff))
	m.HandleFunc("POST /-/admin/staff", s.admin(s.adminStaffAdd))
	m.HandleFunc("GET /-/admin/orgs", s.admin(s.adminAccounts("org", "Organizations")))
	m.HandleFunc("GET /-/admin/bots", s.admin(s.adminAccounts("bot", "Bots")))
	m.HandleFunc("GET /-/admin/users", s.admin(s.adminAccounts("person", "Users")))
	m.HandleFunc("GET /-/admin/users/{id}", s.admin(s.adminUser))
	m.HandleFunc("POST /-/admin/users/{id}/{action}", s.admin(s.adminUserAction))
	m.HandleFunc("GET /-/admin/invites", s.admin(s.adminInvites))
	m.HandleFunc("GET /-/admin/announcements", s.admin(s.adminAnnouncements))
	m.HandleFunc("POST /-/admin/announcements", s.admin(s.announce))
	m.HandleFunc("POST /-/admin/announcements/{id}/{action}", s.admin(s.announcementAction))
	s.outportRoutes(m)
	s.apiRoutes(m)
	m.HandleFunc("GET /-/admin/settings", s.admin(s.adminGeneral))
	m.HandleFunc("POST /-/admin/settings", s.admin(s.adminGeneralSave))
	m.HandleFunc("GET /-/admin/limits", s.admin(s.adminLimits))
	m.HandleFunc("POST /-/admin/limits", s.admin(s.adminLimitsSave))
	m.HandleFunc("GET /-/admin/features", s.admin(s.adminFeatures))
	m.HandleFunc("POST /-/admin/features", s.admin(s.adminFeaturesSave))
	m.HandleFunc("GET /-/admin/casts", s.admin(s.adminCasts))
	m.HandleFunc("POST /-/admin/casts/{action}", s.admin(s.adminCastsAction))
	m.HandleFunc("GET /-/admin/branding", s.admin(s.adminBranding))
	m.HandleFunc("POST /-/admin/branding", s.admin(s.adminBrandingSave))
	m.HandleFunc(logoRoute, s.admin(s.adminLogoSave))
	m.HandleFunc("POST /-/admin/branding/logo/remove", s.admin(s.adminLogoRemove))
	m.HandleFunc("GET /-/admin/jobs", s.admin(s.adminJobs))
	m.HandleFunc("POST /-/admin/jobs/{consumer}/{event}/{action}", s.admin(s.adminJobAction))
	m.HandleFunc("GET /-/admin/backups", s.admin(s.adminBackups))
	m.HandleFunc("POST /-/admin/backups", s.admin(s.adminBackupNow))
	m.HandleFunc("POST /-/admin/backups/settings", s.admin(s.adminBackupsSave))
	m.HandleFunc("GET /-/admin/updates", s.admin(s.adminUpdates))
	m.HandleFunc("POST /-/admin/updates/check", s.admin(s.adminUpdatesCheck))
	m.HandleFunc("POST /-/admin/updates/install", s.admin(s.adminUpdate))
	m.HandleFunc("POST /-/admin/updates/settings", s.admin(s.adminUpdatesSave))
	m.HandleFunc("GET /-/admin/audit", s.admin(s.adminAudit))
}

func (s *Server) cookieName(base string) string {
	if s.Config.Secure() {
		return "__Host-" + base // browsers then insist on Secure, Path=/ and no Domain
	}
	return base
}

func (s *Server) setCookie(w http.ResponseWriter, base, value string, life time.Duration) {
	c := &http.Cookie{Name: s.cookieName(base), Value: value, Path: "/", HttpOnly: true, Secure: s.Config.Secure(), SameSite: http.SameSiteLaxMode}
	if value == "" {
		c.MaxAge = -1
	} else {
		c.MaxAge = int(life.Seconds())
	}
	http.SetCookie(w, c)
}

func (s *Server) cookie(r *http.Request, base string) string {
	c, err := r.Cookie(s.cookieName(base))
	if err != nil {
		return ""
	}
	return c.Value
}

const (
	sessionCookie  = "outcast_session"
	ceremonyCookie = "outcast_ceremony"
)

func (s *Server) context(w http.ResponseWriter, r *http.Request) (*reqCtx, error) {
	c, err := s.visitor(w, r)
	if err != nil {
		return c, err
	}
	return c, readForm(c)
}

// visitor finds out who sent a request, without reading what they sent.
func (s *Server) visitor(w http.ResponseWriter, r *http.Request) (*reqCtx, error) {
	c := &reqCtx{w: w, r: r}
	if err := s.csrf.Check(r); err != nil {
		return c, fail.Invalid("This request came from another site, so it was refused.")
	}
	sess, err := s.Accounts.Session(r.Context(), s.cookie(r, sessionCookie))
	if err != nil && !errors.Is(err, fail.ErrNotFound) {
		return c, err
	}
	c.sess = sess
	return c, nil
}

// readForm takes in the whole body before anything acts on it. Whoever sends
// one slowly cannot hold a connection for long, and one that is cut off is
// never mistaken for a form with empty fields.
func readForm(c *reqCtx) error {
	if c.r.Body == nil || c.r.Body == http.NoBody {
		return nil
	}
	limit, big := int64(maxForm), fail.Invalidf("This is too much text. All of it together can be up to %d KB.", maxForm>>10)
	if p := c.r.Pattern; c.sess != nil && (p == avatarRoute || p == orgAvatarRoute || p == botAvatarRoute || p == logoRoute) {
		limit, big = limit+profile.MaxPicture, errBigPicture
	}
	rc := http.NewResponseController(c.w)
	rc.SetReadDeadline(time.Now().Add(formIO))
	b, err := io.ReadAll(http.MaxBytesReader(c.w, c.r.Body, limit))
	rc.SetReadDeadline(time.Time{})
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		return big
	} else if err != nil {
		return fail.Invalid("This did not arrive completely. Try again.")
	}
	c.r.Body = io.NopCloser(bytes.NewReader(b))
	return nil
}

// page wraps a handler that answers with HTML.
func (s *Server) page(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := s.context(w, r)
		if err == nil {
			err = h(c)
		}
		if err != nil {
			s.pageError(c, err)
		}
	}
}

func (s *Server) pageError(c *reqCtx, err error) {
	var inv fail.Invalid
	status, msg := http.StatusInternalServerError, "Something went wrong. The error was logged."
	switch {
	case errors.As(err, &inv):
		status, msg = http.StatusUnprocessableEntity, inv.Error()
	case errors.Is(err, fail.ErrNotFound):
		s.renderStatus(c, http.StatusNotFound, "Not found", ui.NotFound())
		return
	case errors.Is(err, fail.ErrForbidden):
		status, msg = http.StatusForbidden, "You do not have permission to do that."
	case errors.Is(err, fail.ErrBusy):
		c.w.Header().Set("Retry-After", "10")
		status, msg = http.StatusTooManyRequests, "Too many requests. Wait a moment and try again."
	case errors.Is(err, fail.ErrReauth):
		http.Redirect(c.w, c.r, "/-/reauth?next="+url.QueryEscape(refererPath(c.r)), http.StatusSeeOther)
		return
	default:
		s.Log.Error("request failed", "route", c.r.Pattern, "err", err)
	}
	s.renderStatus(c, status, "Problem", ui.Problem(msg))
}

// refererPath is the local page a form was sent from.
func refererPath(r *http.Request) string {
	u, err := url.Parse(r.Referer())
	if err != nil || u.Host != r.Host {
		return "/"
	}
	return safeNext(u.RequestURI())
}

// safeNext keeps redirects on this Cast.
func safeNext(p string) string {
	u, err := url.Parse(p)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n\t") {
		return "/"
	}
	return p
}

func (s *Server) recovering(h handler) http.HandlerFunc {
	return s.page(func(c *reqCtx) error {
		if c.sess == nil {
			to := "/-/login"
			if c.r.Method == http.MethodGet {
				to += "?next=" + url.QueryEscape(c.r.URL.RequestURI())
			}
			return c.redirect(to)
		}
		return h(c)
	})
}

// user wraps pages for signed-in users.
func (s *Server) user(h handler) http.HandlerFunc {
	return s.recovering(func(c *reqCtx) error {
		if c.sess.Recovery {
			http.Redirect(c.w, c.r, "/-/passkeys/new", http.StatusSeeOther)
			return nil
		}
		if c.r.Method == http.MethodPost && !s.limits.write.Allow(c.sess.User.ID) {
			return fail.ErrBusy
		}
		return h(c)
	})
}

// admin wraps admin pages. To anyone else they do not exist.
func (s *Server) admin(h handler) http.HandlerFunc {
	return s.page(func(c *reqCtx) error {
		if c.sess == nil || c.sess.Recovery || !c.sess.IsAdmin() {
			return fail.ErrNotFound
		}
		return h(c)
	})
}

// staff wraps the few pages that moderators see too.
func (s *Server) staff(h handler) http.HandlerFunc {
	return s.page(func(c *reqCtx) error {
		if c.sess == nil || c.sess.Recovery || !c.sess.IsStaff() {
			return fail.ErrNotFound
		}
		return h(c)
	})
}

func (s *Server) signedIn(h handler) handler {
	return func(c *reqCtx) error {
		if c.sess == nil {
			return fail.Invalid("Sign in first.")
		}
		if !s.limits.write.Allow(c.sess.User.ID) {
			return fail.ErrBusy
		}
		return h(c)
	}
}

// api wraps the JSON endpoints used by passkey scripts.
func (s *Server) api(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := s.context(w, r)
		if err == nil {
			if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
				err = fail.Invalid("Expected JSON.")
			} else {
				err = h(c)
			}
		}
		if err == nil {
			return
		}
		status, msg := http.StatusInternalServerError, "Something went wrong."
		var inv fail.Invalid
		switch {
		case errors.As(err, &inv):
			status, msg = http.StatusUnprocessableEntity, inv.Error()
		case errors.Is(err, fail.ErrNotFound):
			status, msg = http.StatusNotFound, "This link is no longer valid."
		case errors.Is(err, fail.ErrReauth):
			status, msg = http.StatusForbidden, "Confirm it is you first, then try again."
		case errors.Is(err, fail.ErrBusy):
			status, msg = http.StatusTooManyRequests, "Too many requests. Wait a moment and try again."
		default:
			s.Log.Error("request failed", "route", r.Pattern, "err", err)
		}
		writeJSON(w, status, map[string]string{"error": msg})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

func readJSON(c *reqCtx, v any) error {
	if err := json.NewDecoder(c.r.Body).Decode(v); err != nil {
		return fail.Invalid("The request could not be read.")
	}
	return nil
}

func (s *Server) render(c *reqCtx, title string, body templ.Component) error {
	return s.renderStatus(c, http.StatusOK, title, body)
}

func (s *Server) renderStatus(c *reqCtx, status int, title string, body templ.Component) error {
	return s.write(c, status, title, func(p ui.Page) templ.Component { return ui.Layout(p, body) })
}

func (s *Server) write(c *reqCtx, status int, title string, frame func(ui.Page) templ.Component) error {
	v := s.Settings.Get()
	p := ui.Page{Title: title, Cast: v.Name}
	if c.sess != nil && !c.sess.Recovery {
		p.Mail, p.Theme = s.Accounts.MailEnabled(), c.sess.User.Theme
		p.User, p.Avatar, p.Admin, p.Staff, p.Invite = c.sess.User.Username, c.sess.User.Avatar, c.sess.IsAdmin(), c.sess.IsStaff(), s.Accounts.CanInvite(c.sess)
		if n, err := s.Inbox.Unread(c.ctx(), c.sess.User.ID); err == nil { // a page is worth more than its bell
			p.Unread = n
			if far, err := s.Casts.Unread(c.ctx(), c.sess.User.ID); err == nil {
				p.Unread += far
			}
		} else if c.ctx().Err() == nil {
			s.Log.Warn("count what is unread", "err", err)
		}
	}
	var b bytes.Buffer // render first, so a failure can still become an error page
	if err := frame(p).Render(ui.WithSite(c.ctx(), p, v), &b); err != nil {
		if c.ctx().Err() == nil { // or the visitor left
			s.Log.Error("render", "title", title, "err", err)
		}
		http.Error(c.w, "Something went wrong.", http.StatusInternalServerError)
		return nil
	}
	c.w.Header().Set("Content-Type", "text/html; charset=utf-8")
	c.w.Header().Set("Cache-Control", "no-store")
	c.w.WriteHeader(status)
	c.w.Write(b.Bytes())
	return nil
}

// plainCookie reads a preference that page.js keeps. Nothing depends on it but looks.
func plainCookie(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

func (c *reqCtx) redirect(to string) error {
	http.Redirect(c.w, c.r, to, http.StatusSeeOther)
	return nil
}

func csp(style, form string) string {
	return "default-src 'none'; script-src 'self'; style-src " + style + "; img-src 'self'; font-src 'self'; connect-src 'self'; form-action " + form + "; frame-ancestors 'none'; base-uri 'none'"
}

// allowInlineStyles is for pages with the code viewer, which sets its colors
// that way. Scripts, images and connections stay limited to this Cast, so
// styles have nowhere to send data.
func (s *Server) allowInlineStyles(c *reqCtx) {
	c.w.Header().Set("Content-Security-Policy", csp("'self' 'unsafe-inline'", "'self'"))
}

func secure(https bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp("'self'", "'self'"))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if https {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

// begin gives the client a limited time to take in the answer. Git answers can
// be long, so those move the deadline with every write.
func (w *statusWriter) begin(status int) {
	if w.status == 0 {
		w.status = status
		http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(pageIO))
	}
}

func (w *statusWriter) WriteHeader(c int) {
	w.begin(c)
	w.ResponseWriter.WriteHeader(c)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.begin(http.StatusOK)
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// logged logs the route pattern, never the path: paths can hold secret links.
func (s *Server) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				s.Log.Error("panic", "route", r.Pattern, "err", p, "stack", string(debug.Stack()))
				if sw.status == 0 {
					http.Error(sw, "Something went wrong.", http.StatusInternalServerError)
				}
			}
			s.Log.Info("http", "method", r.Method, "route", r.Pattern, "status", sw.status, "bytes", sw.bytes, "ms", time.Since(start).Milliseconds())
		}()
		next.ServeHTTP(sw, r)
	})
}
