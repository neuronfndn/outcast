package httpd

import (
	"net/http"
	"net/url"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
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

func (s *Server) connect(c *reqCtx) error {
	if !s.limits.connect.Allow(c.sess.User.ID) {
		return fail.ErrBusy
	}
	to, err := s.Atproto.Begin(c.ctx(), c.sess.User.ID, c.r.PostFormValue("name"))
	if err != nil {
		return err
	}
	u, err := url.Parse(to)
	if err != nil {
		return err
	}
	// A form may not lead to another site, not even through a redirect, so a
	// page does.
	c.w.Header().Set("Refresh", "0; url="+to)
	return s.render(c, "Connect an account", ui.Leaving(u.Host, to))
}

func (s *Server) connected(c *reqCtx) error {
	return c.then(s.Atproto.Finish(c.ctx(), c.sess.User.ID, c.r.URL.Query().Get), "/-/settings#connected")
}

func (s *Server) disconnect(c *reqCtx) error {
	return c.then(s.Atproto.Disconnect(c.ctx(), c.sess.User.ID), "/-/settings#connected")
}
