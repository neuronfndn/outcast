package httpd

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/neuronfndn/outcast/internal/advisory"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/repo"
)

func (s *Server) advisoryRoutes(m *http.ServeMux) {
	page := func(h func(*reqCtx, *repo.Repo) error) http.HandlerFunc { return s.page(s.repo(repo.Read, h)) }
	post := func(h func(*reqCtx, *repo.Repo) error) http.HandlerFunc {
		return page(func(c *reqCtx, r *repo.Repo) error {
			if c.actor().Anonymous() {
				return c.redirect("/-/login")
			}
			if !s.limits.write.Allow(c.actor().UserID) {
				return fail.ErrBusy
			}
			return h(c, r)
		})
	}
	m.HandleFunc("GET /{owner}/{repo}/security", page(s.advisoryList))
	m.HandleFunc("GET /{owner}/{repo}/security/new", page(s.advisoryNew))
	m.HandleFunc("POST /{owner}/{repo}/security", post(s.advisoryReport))
	m.HandleFunc("GET /{owner}/{repo}/security/{id}", page(s.advisoryShow))
	m.HandleFunc("POST /{owner}/{repo}/security/{id}/{action}", post(s.advisoryAction))
}

func advisoryText(c *reqCtx) advisory.Text {
	v := c.r.PostFormValue
	return advisory.Text{Title: v("title"), Details: v("details"), Severity: v("severity"), CVE: v("cve"), Affected: v("affected"), Fixed: v("fixed"), IntroducedCommit: v("introduced_commit"), FixedCommit: v("fixed_commit")}
}

func (s *Server) advisoryList(c *reqCtx, r *repo.Repo) error {
	l, err := s.Advisories.List(c.ctx(), c.actor(), r)
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabSecurity, "Security · "+r.Path(), ui.AdvisoryList(r, l))
}

func (s *Server) advisoryNew(c *reqCtx, r *repo.Repo) error {
	if c.actor().Anonymous() {
		return c.redirect("/-/login")
	}
	return s.renderRepo(c, r, ui.TabSecurity, "Report a security problem", ui.AdvisoryNew(r))
}

func (s *Server) advisoryReport(c *reqCtx, r *repo.Repo) error {
	aid, err := s.Advisories.Report(c.ctx(), c.actor(), r, advisoryText(c), c.r.PostFormValue("credit") == "1")
	return c.then(err, "/"+r.Path()+"/security/"+aid)
}

func (s *Server) advisoryShow(c *reqCtx, r *repo.Repo) error {
	aid, asJSON := strings.CutSuffix(c.r.PathValue("id"), ".json")
	v, err := s.Advisories.Get(c.ctx(), c.actor(), r, aid)
	if err != nil {
		return err
	}
	if !asJSON {
		return s.renderRepo(c, r, ui.TabSecurity, v.Title, ui.AdvisoryShow(r, v, c.actor()))
	}
	o := v.OSV(s.Config.PublicURL+"/"+r.Path(), s.clone(r).HTTP)
	if o == nil {
		return fail.ErrNotFound
	}
	c.w.Header().Set("Content-Type", "application/json")
	c.w.Header().Set("Cache-Control", "no-store")
	e := json.NewEncoder(c.w)
	e.SetIndent("", "  ")
	e.Encode(o)
	return nil
}

func (s *Server) advisoryAction(c *reqCtx, r *repo.Repo) error {
	a, aid, v := c.actor(), c.r.PathValue("id"), c.r.PostFormValue
	back := "/" + r.Path() + "/security/"
	var err error
	switch c.r.PathValue("action") {
	case "comment":
		err = s.Advisories.Comment(c.ctx(), a, r, aid, v("body"))
	case "comment-delete":
		err = s.Advisories.DeleteComment(c.ctx(), a, r, aid, v("comment"))
	case "edit":
		err = s.Advisories.Edit(c.ctx(), a, r, aid, advisoryText(c))
	case "publish":
		err = s.Advisories.SetState(c.ctx(), a, r, aid, advisory.Published)
	case "withdraw":
		err = s.Advisories.SetState(c.ctx(), a, r, aid, advisory.Withdrawn)
	case "close":
		err = s.Advisories.SetState(c.ctx(), a, r, aid, advisory.Closed)
	case "reopen":
		err = s.Advisories.SetState(c.ctx(), a, r, aid, advisory.Open)
	case "fix":
		var fork string
		fork, err = s.Advisories.StartFix(c.ctx(), a, r, c.sess.User, aid)
		return c.then(err, "/"+fork)
	default:
		return fail.ErrNotFound
	}
	return c.then(err, back+aid)
}
