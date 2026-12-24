package httpd

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/profile"
)

// connectMetadata is what account providers read before they trust this Cast
// with an answer.
func (s *Server) connectMetadata(w http.ResponseWriter, _ *http.Request) {
	if !s.Atproto.Available() {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, s.Atproto.Metadata(s.Settings.Get().Name))
}

func (s *Server) renderConnect(c *reqCtx, status int, title string, body templ.Component) error {
	return s.write(c, status, title, func(p ui.Page) templ.Component {
		p.Dark = true
		return ui.Connect(p, body)
	})
}

const connectTitle = "Link your account"

// wants reads what someone wants besides linking, from an address or a form.
func (s *Server) wants(get func(string) string) atproto.Want {
	w := atproto.Want{Write: get("write") == "1" && s.Tangled.On()}
	w.Take = w.Write && get("take") == "1"
	if back := safeNext(get("back")); back != "/" {
		w.Back = back
	}
	return w
}

// connectStep shows the step that is next for someone. A problem is about the
// last one.
func (s *Server) connectStep(c *reqCtx, status int, name, problem string, want atproto.Want) error {
	a, err := s.Atproto.Account(c.ctx(), c.sess.User.ID)
	if err != nil {
		return err
	}
	if a == nil {
		if !s.Atproto.Available() {
			return fail.ErrNotFound
		}
		return s.renderConnect(c, status, connectTitle, ui.ConnectForm(name, problem, want))
	}
	allowed, err := s.Atproto.Allowed(c.ctx(), c.sess.User.ID)
	if err != nil {
		return err
	}
	if want.Take && allowed {
		if allowed, err = s.Atproto.Takes(c.ctx(), c.sess.User.ID); err != nil {
			return err
		}
	}
	if want.Write && !allowed && s.Atproto.Available() || problem != "" {
		return s.renderConnect(c, status, "Use Tangled from here", ui.ConnectAllow(a, problem, want))
	}
	return s.renderConnect(c, status, "Accounts linked", ui.Connected(a, want.Back))
}

// connectProblem lets someone try again, right where they are.
func (s *Server) connectProblem(c *reqCtx, name string, want atproto.Want, err error) error {
	var inv fail.Invalid
	switch {
	case errors.As(err, &inv):
		return s.connectStep(c, http.StatusUnprocessableEntity, name, inv.Error(), want)
	case errors.Is(err, fail.ErrBusy):
		c.w.Header().Set("Retry-After", "10")
		return s.connectStep(c, http.StatusTooManyRequests, name, "Too many tries. Wait a moment and try again.", want)
	}
	return err
}

func (s *Server) connectPage(c *reqCtx) error {
	return s.connectStep(c, http.StatusOK, "", "", s.wants(c.r.URL.Query().Get))
}

func (s *Server) connect(c *reqCtx) error {
	name, want := c.r.PostFormValue("name"), s.wants(c.r.PostFormValue)
	if !s.limits.connect.Allow(c.sess.User.ID) {
		return s.connectProblem(c, name, want, fail.ErrBusy)
	}
	to, err := s.Atproto.Begin(c.ctx(), c.sess.User.ID, name, want)
	if err != nil {
		return s.connectProblem(c, name, want, err)
	}
	u, err := url.Parse(to)
	if err != nil {
		return err
	}
	// A form may not lead to another site, not even through a redirect, so a
	// page does.
	c.w.Header().Set("Refresh", "0; url="+to)
	return s.renderConnect(c, http.StatusOK, connectTitle, ui.ConnectLeaving(u.Host, to))
}

// connected is where a provider sends people back to. The rest takes a few
// seconds, so this page shows first and then asks for it.
func (s *Server) connected(c *reqCtx) error {
	get := c.r.URL.Query().Get
	a := s.Atproto.Waiting(c.sess.User.ID, get("state"))
	if a == nil || get("error") != "" || get("code") == "" {
		return s.finish(c, get)
	}
	return s.renderConnect(c, http.StatusOK, "Linking accounts", ui.Connecting(a, ui.ConnectAnswer{State: get("state"), Issuer: get("iss"), Code: get("code")}))
}

func (s *Server) connectFinish(c *reqCtx) error { return s.finish(c, c.r.PostFormValue) }

func (s *Server) finish(c *reqCtx, get func(string) string) error {
	want, err := s.Atproto.Finish(c.ctx(), c.sess.User.ID, get)
	if err != nil {
		return s.connectProblem(c, "", want, err)
	}
	if want.Write {
		if err := s.Tangled.SyncUser(c.ctx(), c.sess.User.ID); err != nil {
			s.Log.Debug("copy marks after linking", "err", err) // it happens later then
		}
	}
	to := "/-/connect"
	if want.Back != "" {
		to += "?" + url.Values{"back": {want.Back}}.Encode()
	}
	return c.redirect(to)
}

func (s *Server) connectPicture(c *reqCtx) error {
	kind, data, err := s.Atproto.Picture(c.ctx(), c.sess.User.ID, c.r.PathValue("cid"))
	if err != nil {
		return err
	}
	return servePicture(c, profile.Picture{Type: kind, Data: data})
}

func (s *Server) disconnect(c *reqCtx) error {
	return c.then(s.Atproto.Disconnect(c.ctx(), c.sess.User.ID), "/-/settings#atproto")
}

// connectStop keeps an account linked, but gives back the right to write to it.
func (s *Server) connectStop(c *reqCtx) error {
	return c.then(s.Atproto.Stop(c.ctx(), c.sess.User.ID), "/-/settings#atproto")
}
