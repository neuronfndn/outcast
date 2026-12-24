package httpd

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/home"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/pull"
)

func (s *Server) home(c *reqCtx) error {
	if c.sess == nil {
		pub, err := s.Home.Public(c.ctx())
		if err != nil {
			return err
		}
		about := s.Settings.Get().About
		return s.write(c, http.StatusOK, "Welcome", func(p ui.Page) templ.Component { return ui.Front(p, about, pub) })
	}
	if c.sess.Recovery {
		return c.redirect("/-/passkeys/new")
	}
	notices, err := s.Accounts.Notices(c.ctx(), c.sess.User.ID)
	if err != nil {
		return err
	}
	keys, err := s.Accounts.Passkeys(c.ctx(), c.sess.User.ID)
	if err != nil {
		return err
	}
	h := ui.HomeView{Notices: notices, OnePasskey: len(keys) == 1, All: c.r.URL.Query().Get("all") == "1"}
	if c.sess.IsAdmin() {
		if r := s.Admin.Updates().Latest; r != nil {
			h.Update = r.Version
		}
	}
	if h.Active, err = s.Home.Active(c.ctx(), c.sess.User.ID); err != nil {
		return err
	}
	if h.Bookmarks, err = s.savedRepos(c, homeBookmarks); err != nil {
		return err
	}
	most := homeCards
	if h.All {
		most = allCards
	}
	// One more than fits tells whether there are more.
	if h.Cards, err = s.Pulls.Cards(c.ctx(), c.actor(), most+1, true); err != nil {
		return err
	}
	if len(h.Cards) > most {
		h.Cards, h.More = h.Cards[:most], !h.All
	}
	elsewhere, err := s.Casts.News(c.ctx(), c.sess.User.ID)
	if err != nil {
		return err
	}
	onTangled, err := s.Tangled.News(c.ctx(), c.sess.User.ID)
	if err != nil {
		return err
	}
	elsewhere = append(elsewhere, onTangled...)
	if h.Timeline, err = s.Home.Timeline(c.ctx(), c.sess.User.ID, elsewhere); err != nil {
		return err
	}
	waiting := 0
	for _, x := range h.Cards {
		if x.Why != pull.Opened {
			waiting++
		}
	}
	h.Greeting = home.Greeting(c.sess.User.Username, plainCookie(c.r, "tz"), waiting, time.Now())
	return s.write(c, http.StatusOK, "Home", func(p ui.Page) templ.Component { return ui.Home(p, h) })
}

const (
	homeCards     = 8
	homeBookmarks = 6
	allCards      = 100
)

func via(kind, code string) account.Via {
	if kind == "setup" {
		return account.ViaSetup(code)
	}
	return account.ViaInvite(code)
}

func (s *Server) signupPage(kind string) handler {
	return func(c *reqCtx) error {
		code := c.r.PathValue("code")
		if err := s.Accounts.CheckVia(c.ctx(), via(kind, code)); err != nil {
			return err
		}
		return s.render(c, "Create your account", ui.Signup(kind, code))
	}
}

func (s *Server) begin(c *reqCtx, opts any, ceremony string) error {
	s.setCookie(c.w, ceremonyCookie, ceremony, 5*time.Minute)
	return writeJSON(c.w, 200, opts)
}

func (s *Server) signupBegin(c *reqCtx) error {
	var in struct{ Kind, Code, Username string }
	if err := readJSON(c, &in); err != nil {
		return err
	}
	opts, cer, err := s.Accounts.BeginSignup(c.ctx(), via(in.Kind, in.Code), in.Username)
	if err != nil {
		return err
	}
	return s.begin(c, opts, cer)
}

type finish struct {
	Name       string
	Federation string // in the setup: on or empty
	Next       string
	Credential json.RawMessage
}

func (s *Server) signupFinish(c *reqCtx) error {
	var in finish
	if err := readJSON(c, &in); err != nil {
		return err
	}
	sess, codes, err := s.Accounts.FinishSignup(c.ctx(), s.cookie(c.r, ceremonyCookie), in.Credential, in.Federation == "on")
	if err != nil {
		return err
	}
	s.setCookie(c.w, ceremonyCookie, "", 0)
	s.setCookie(c.w, sessionCookie, sess, 30*24*time.Hour)
	return writeJSON(c.w, 200, map[string]any{"codes": codes})
}

func (s *Server) loginPage(c *reqCtx) error {
	next := safeNext(c.r.FormValue("next"))
	if c.sess != nil {
		return c.redirect(next)
	}
	return s.render(c, "Sign in", ui.Login(next))
}

func (s *Server) loginBegin(c *reqCtx) error {
	opts, cer, err := s.Accounts.BeginLogin(c.ctx())
	if err != nil {
		return err
	}
	return s.begin(c, opts, cer)
}

func (s *Server) loginFinish(c *reqCtx) error {
	var in finish
	if err := readJSON(c, &in); err != nil {
		return err
	}
	sess, err := s.Accounts.FinishLogin(c.ctx(), s.cookie(c.r, ceremonyCookie), in.Credential)
	if err != nil {
		return err
	}
	s.setCookie(c.w, ceremonyCookie, "", 0)
	s.setCookie(c.w, sessionCookie, sess, 30*24*time.Hour)
	return writeJSON(c.w, 200, map[string]string{"next": safeNext(in.Next)})
}

func (s *Server) logout(c *reqCtx) error {
	if err := s.Accounts.Logout(c.ctx(), c.sess); err != nil {
		return err
	}
	s.setCookie(c.w, sessionCookie, "", 0)
	return c.redirect("/")
}

func (s *Server) logoutOthers(c *reqCtx) error {
	if err := s.Accounts.LogoutOthers(c.ctx(), c.sess); err != nil {
		return err
	}
	return c.redirect("/-/settings")
}

func (s *Server) recoverPage(c *reqCtx) error {
	return s.render(c, "Recover your account", ui.Recover(s.Accounts.MailEnabled()))
}

func (s *Server) recoverCode(c *reqCtx) error {
	sess, err := s.Accounts.RecoverWithCode(c.ctx(), c.r.PostFormValue("username"), c.r.PostFormValue("code"))
	if err != nil {
		return err
	}
	s.setCookie(c.w, sessionCookie, sess, time.Hour)
	return c.redirect("/-/passkeys/new")
}

func (s *Server) recoverEmail(c *reqCtx) error {
	email := c.r.PostFormValue("email")
	// Beyond the limit nothing is sent, and the answer still does not say so.
	if s.limits.address.Allow(strings.ToLower(strings.TrimSpace(email))) || !s.Accounts.MailEnabled() {
		if err := s.Accounts.RecoverByEmail(c.ctx(), email); err != nil {
			return err
		}
	}
	return s.render(c, "Check your email", ui.Problem("If that address belongs to an account here, a recovery link is on its way."))
}

// Opening a recovery link does not use it up, so link previews cannot.
func (s *Server) recoverLinkPage(c *reqCtx) error {
	return s.render(c, "Recover your account", ui.RecoverLink(c.r.PathValue("code")))
}

func (s *Server) recoverLink(c *reqCtx) error {
	sess, err := s.Accounts.RecoverWithLink(c.ctx(), c.r.PathValue("code"))
	if err != nil {
		return err
	}
	s.setCookie(c.w, sessionCookie, sess, time.Hour)
	return c.redirect("/-/passkeys/new")
}

func (s *Server) newPasskeyPage(c *reqCtx) error {
	if !c.sess.Recovery && !s.Accounts.Fresh(c.sess) {
		return c.redirect("/-/reauth?next=/-/passkeys/new")
	}
	return s.render(c, "Add a passkey", ui.NewPasskey(c.sess.Recovery))
}

func (s *Server) passkeyBegin(c *reqCtx) error {
	opts, cer, err := s.Accounts.BeginAddPasskey(c.ctx(), c.sess)
	if err != nil {
		return err
	}
	return s.begin(c, opts, cer)
}

func (s *Server) passkeyFinish(c *reqCtx) error {
	var in finish
	if err := readJSON(c, &in); err != nil {
		return err
	}
	if err := s.Accounts.FinishAddPasskey(c.ctx(), c.sess, s.cookie(c.r, ceremonyCookie), in.Name, in.Credential); err != nil {
		return err
	}
	s.setCookie(c.w, ceremonyCookie, "", 0)
	if c.sess.Recovery { // the cookie was short-lived; the session no longer is
		s.setCookie(c.w, sessionCookie, s.cookie(c.r, sessionCookie), 30*24*time.Hour)
	}
	return writeJSON(c.w, 200, map[string]string{"next": "/-/settings"})
}

func (s *Server) reauthPage(c *reqCtx) error {
	return s.render(c, "Confirm it is you", ui.Reauth(safeNext(c.r.FormValue("next"))))
}

func (s *Server) reauthBegin(c *reqCtx) error {
	opts, cer, err := s.Accounts.BeginReauth(c.ctx(), c.sess)
	if err != nil {
		return err
	}
	return s.begin(c, opts, cer)
}

func (s *Server) reauthFinish(c *reqCtx) error {
	var in finish
	if err := readJSON(c, &in); err != nil {
		return err
	}
	if err := s.Accounts.FinishReauth(c.ctx(), c.sess, s.cookie(c.r, ceremonyCookie), in.Credential); err != nil {
		return err
	}
	s.setCookie(c.w, ceremonyCookie, "", 0)
	return writeJSON(c.w, 200, map[string]string{"next": safeNext(in.Next)})
}

func (s *Server) settingsPage(c *reqCtx) error {
	uid := c.sess.User.ID
	v := ui.Settings{User: c.sess.User, Mail: s.Accounts.MailEnabled(), Host: ui.HostOf(s.Config.PublicURL)}
	var err error
	if v.Passkeys, err = s.Accounts.Passkeys(c.ctx(), uid); err != nil {
		return err
	}
	if v.InboxMail, err = s.Inbox.WantsMail(c.ctx(), uid); err != nil {
		return err
	}
	if v.CodesLeft, err = s.Accounts.CodesLeft(c.ctx(), uid); err != nil {
		return err
	}
	if v.Keys, err = s.Accounts.SSHKeys(c.ctx(), uid); err != nil {
		return err
	}
	if v.Tokens, err = s.Accounts.Tokens(c.ctx(), uid); err != nil {
		return err
	}
	if v.Machines, err = s.Accounts.Machines(c.ctx(), uid); err != nil {
		return err
	}
	if v.Emails, err = s.Accounts.Emails(c.ctx(), uid); err != nil {
		return err
	}
	if v.Orgs, err = s.Orgs.Of(c.ctx(), uid); err != nil {
		return err
	}
	if v.Bots, err = s.Accounts.Bots(c.ctx(), uid); err != nil {
		return err
	}
	if v.Affiliations, err = s.Orgs.AffiliationsOf(c.ctx(), uid); err != nil {
		return err
	}
	if v.Connected, err = s.Atproto.Account(c.ctx(), uid); err != nil {
		return err
	}
	v.CanConnect, v.Tangled = s.Atproto.Available(), s.Tangled.On()
	if v.Allowed, err = s.Atproto.Allowed(c.ctx(), uid); err != nil {
		return err
	}
	if v.Takes, err = s.Atproto.Takes(c.ctx(), uid); err != nil {
		return err
	}
	return s.render(c, "Settings", ui.SettingsPage(v))
}

// then redirects to a page once an action succeeded.
func (c *reqCtx) then(err error, to string) error {
	if err != nil {
		return err
	}
	return c.redirect(to)
}

func (s *Server) passkeyRemove(c *reqCtx) error {
	return c.then(s.Accounts.RemovePasskey(c.ctx(), c.sess, c.r.PathValue("id")), "/-/settings#passkeys")
}

func (s *Server) codesNew(c *reqCtx) error {
	codes, err := s.Accounts.RegenerateCodes(c.ctx(), c.sess)
	if err != nil {
		return err
	}
	return s.render(c, "Recovery codes", ui.Codes(codes))
}

func (s *Server) keyAdd(c *reqCtx) error {
	return c.then(s.Accounts.AddSSHKey(c.ctx(), c.sess, c.r.PostFormValue("name"), c.r.PostFormValue("key")), "/-/settings#keys")
}

func (s *Server) keyRemove(c *reqCtx) error {
	return c.then(s.Accounts.RemoveSSHKey(c.ctx(), c.sess, c.r.PathValue("id")), "/-/settings#keys")
}

func (s *Server) tokenAdd(c *reqCtx) error {
	days, err := strconv.Atoi(c.r.PostFormValue("days"))
	if err != nil {
		return fail.Invalid("Enter the number of days the token should last.")
	}
	secret, err := s.Accounts.CreateToken(c.ctx(), c.sess, c.r.PostFormValue("name"), c.r.PostFormValue("scope"), days)
	if err != nil {
		return err
	}
	return s.render(c, "Access token", ui.Secret("Copy this token now. It will not be shown again. Use it as the password for Git over HTTPS.", secret, "/-/settings#tokens"))
}

func (s *Server) tokenRemove(c *reqCtx) error {
	return c.then(s.Accounts.RevokeToken(c.ctx(), c.sess, c.r.PathValue("id")), "/-/settings#tokens")
}

func (s *Server) machineRemove(c *reqCtx) error {
	return c.then(s.Accounts.RemoveMachine(c.ctx(), c.sess, c.r.PathValue("id")), "/-/settings#machines")
}

func (s *Server) emailAdd(c *reqCtx) error {
	email := c.r.PostFormValue("email")
	if !s.mayMail(c, email) {
		return fail.Invalid("Too many emails were sent lately. Try again later.")
	}
	return c.then(s.Accounts.AddEmail(c.ctx(), c.sess, email), "/-/settings#email")
}

// mayMail keeps people from using this Cast to flood someone else's inbox.
func (s *Server) mayMail(c *reqCtx, to string) bool {
	return (c.sess.IsAdmin() || s.limits.mails.Allow(c.sess.User.ID)) && s.limits.address.Allow(strings.ToLower(strings.TrimSpace(to)))
}

func (s *Server) emailRemove(c *reqCtx) error {
	return c.then(s.Accounts.RemoveEmail(c.ctx(), c.sess, c.r.PathValue("id")), "/-/settings#email")
}

func (s *Server) verifyPage(c *reqCtx) error {
	return s.render(c, "Confirm your email", ui.VerifyEmail(c.r.PathValue("code")))
}

func (s *Server) verify(c *reqCtx) error {
	return c.then(s.Accounts.VerifyEmail(c.ctx(), c.sess, c.r.PathValue("code")), "/-/settings")
}

func (s *Server) noticeDismiss(c *reqCtx) error {
	return c.then(s.Accounts.DismissNotice(c.ctx(), c.sess, c.r.PathValue("id")), "/")
}

func (s *Server) invitesPage(c *reqCtx) error {
	if !s.Accounts.CanInvite(c.sess) {
		return fail.ErrNotFound
	}
	list, err := s.Accounts.MyInvites(c.ctx(), c.sess)
	if err != nil {
		return err
	}
	return s.render(c, "Invites", ui.Invites(list, time.Now().Unix()))
}

func (s *Server) inviteCreate(c *reqCtx) error {
	email := c.r.PostFormValue("email")
	if email != "" && !s.mayMail(c, email) {
		return fail.Invalid("Too many emails were sent lately. Leave out the address and pass the link on yourself.")
	}
	link, err := s.Accounts.CreateInvite(c.ctx(), c.sess, c.r.PostFormValue("note"), email)
	if err != nil {
		return err
	}
	return s.render(c, "Invite link", ui.Secret("Share this link with the person you are inviting. It works once and will not be shown again.", link, refererPath(c.r)))
}

func (s *Server) inviteRevoke(c *reqCtx) error {
	return c.then(s.Accounts.RevokeInvite(c.ctx(), c.sess, c.r.PathValue("id")), refererPath(c.r))
}
