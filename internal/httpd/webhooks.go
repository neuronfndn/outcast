package httpd

import (
	"net/http"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/repo"
)

func (s *Server) webhookRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /{owner}/{repo}/settings/webhooks", s.page(s.repo(repo.Own, s.webhookAdd)))
	m.HandleFunc("GET /{owner}/{repo}/settings/webhooks/{id}", s.page(s.repo(repo.Own, s.webhookShow)))
	m.HandleFunc("GET /{owner}/{repo}/settings/webhooks/{id}/sent/{delivery}", s.page(s.repo(repo.Own, s.webhookSent)))
	m.HandleFunc("POST /{owner}/{repo}/settings/webhooks/{id}/{action}", s.page(s.repo(repo.Own, s.webhookAction)))
}

func (s *Server) webhookAdd(c *reqCtx, r *repo.Repo) error {
	if !s.limits.write.Allow(c.actor().UserID) {
		return fail.ErrBusy
	}
	wid, secret, err := s.Webhooks.Add(c.ctx(), r, c.r.PostFormValue("url"), c.r.PostForm["events"])
	if err != nil {
		return err
	}
	return s.render(c, "Webhook added", ui.Secret("Give this secret to the program at that address, so that it can check who is calling. It will not be shown again.", secret, "/"+r.Path()+"/settings/webhooks/"+wid))
}

func (s *Server) webhookShow(c *reqCtx, r *repo.Repo) error {
	h, sent, err := s.Webhooks.Get(c.ctx(), r, c.r.PathValue("id"))
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabSettings, h.Host()+" · "+r.Path(), ui.RepoWebhook(r, h, sent, s.Settings.Get().Webhooks))
}

func (s *Server) webhookSent(c *reqCtx, r *repo.Repo) error {
	h, _, err := s.Webhooks.Get(c.ctx(), r, c.r.PathValue("id"))
	if err != nil {
		return err
	}
	d, err := s.Webhooks.Delivery(c.ctx(), r, h.ID, c.r.PathValue("delivery"))
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabSettings, d.Type+" · "+r.Path(), ui.RepoWebhookSent(r, h, d, s.Settings.Get().Webhooks))
}

func (s *Server) webhookAction(c *reqCtx, r *repo.Repo) error {
	if !s.limits.write.Allow(c.actor().UserID) {
		return fail.ErrBusy
	}
	wid := c.r.PathValue("id")
	settings := "/" + r.Path() + "/settings"
	back := settings + "/webhooks/" + wid
	switch c.r.PathValue("action") {
	case "edit":
		return c.then(s.Webhooks.Edit(c.ctx(), r, wid, c.r.PostFormValue("url"), c.r.PostForm["events"]), back)
	case "secret":
		secret, err := s.Webhooks.NewSecret(c.ctx(), r, wid)
		if err != nil {
			return err
		}
		return s.render(c, "New secret", ui.Secret("The old secret no longer works. Copy this one now. It will not be shown again.", secret, back))
	case "test":
		return c.then(s.Webhooks.Test(c.ctx(), c.actor(), r, wid), back+"#sent")
	case "resend":
		return c.then(s.Webhooks.Resend(c.ctx(), r, wid, c.r.PostFormValue("delivery")), back+"#sent")
	case "pause":
		return c.then(s.Webhooks.SetPaused(c.ctx(), r, wid, true), back)
	case "resume":
		return c.then(s.Webhooks.SetPaused(c.ctx(), r, wid, false), back)
	case "remove":
		return c.then(s.Webhooks.Remove(c.ctx(), r, wid), settings+"#webhooks")
	}
	return fail.ErrNotFound
}
