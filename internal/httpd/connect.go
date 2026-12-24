package httpd

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/a-h/templ"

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

// connectProblem lets someone try again, right where they are.
func (s *Server) connectProblem(c *reqCtx, name string, err error) error {
	var inv fail.Invalid
	switch {
	case errors.As(err, &inv):
		return s.renderConnect(c, http.StatusUnprocessableEntity, connectTitle, ui.ConnectForm(name, inv.Error()))
	case errors.Is(err, fail.ErrBusy):
		c.w.Header().Set("Retry-After", "10")
		return s.renderConnect(c, http.StatusTooManyRequests, connectTitle, ui.ConnectForm(name, "Too many tries. Wait a moment and try again."))
	}
	return err
}

func (s *Server) connectPage(c *reqCtx) error {
	a, err := s.Atproto.Account(c.ctx(), c.sess.User.ID)
	switch {
	case err != nil:
		return err
	case a != nil:
		return s.renderConnect(c, http.StatusOK, "Accounts linked", ui.Connected(a))
	case !s.Atproto.Available():
		return fail.ErrNotFound
	}
	return s.renderConnect(c, http.StatusOK, connectTitle, ui.ConnectForm("", ""))
}

func (s *Server) connect(c *reqCtx) error {
	name := c.r.PostFormValue("name")
	if !s.limits.connect.Allow(c.sess.User.ID) {
		return s.connectProblem(c, name, fail.ErrBusy)
	}
	to, err := s.Atproto.Begin(c.ctx(), c.sess.User.ID, name)
	if err != nil {
		return s.connectProblem(c, name, err)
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
	if err := s.Atproto.Finish(c.ctx(), c.sess.User.ID, get); err != nil {
		return s.connectProblem(c, "", err)
	}
	return c.redirect("/-/connect")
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
