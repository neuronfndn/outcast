package httpd

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/neuronfndn/outcast/internal/advisory"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/inbox"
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
	m.HandleFunc("POST /{owner}/{repo}/security/{id}/dismiss", post(func(c *reqCtx, r *repo.Repo) error {
		return c.then(s.Advisories.Dismiss(c.ctx(), c.actor(), r, c.r.PathValue("id"), c.r.PostFormValue("on") != ""), "/"+r.Path()+"/security")
	}))
	m.HandleFunc("POST /{owner}/{repo}/security/{id}/{action}", post(s.advisoryAction))
}

// rating reads the severity fields of a form: answers, a vector, or a choice.
func rating(v func(string) string) (severity, cvss string, err error) {
	switch v("rate") {
	case "cvss":
		cvss, err = advisory.VectorOf(func(key string) string { return v("cvss_" + key) })
	case "vector":
		cvss = strings.TrimSpace(v("vector"))
	default:
		severity = v("severity")
	}
	return severity, cvss, err
}

// cvss scores what is chosen so far, for the script on the report forms.
func (s *Server) cvss(c *reqCtx) error {
	_, vector, err := rating(c.r.URL.Query().Get)
	text := ""
	if err == nil && vector != "" {
		var x advisory.Rating
		if x, err = advisory.Rate(vector); err == nil {
			text = ui.RatingText(x)
		}
	}
	if inv := fail.Invalid(""); errors.As(err, &inv) {
		text = inv.Error()
	} else if err != nil {
		return err
	}
	c.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, err = io.WriteString(c.w, text)
	return err
}

func advisoryText(c *reqCtx) (advisory.Text, error) {
	v := c.r.PostFormValue
	severity, cvss, err := rating(v)
	return advisory.Text{Title: v("title"), Details: v("details"), Severity: severity, CVSS: cvss, CVE: v("cve"), Products: products(c), IntroducedCommit: v("introduced_commit"), FixedCommit: v("fixed_commit")}, err
}

// products reads the rows of the form, which send four fields each.
func products(c *reqCtx) []advisory.Product {
	kinds := c.r.PostForm["ecosystem"]
	at := func(name string, i int) string {
		if l := c.r.PostForm[name]; i < len(l) {
			return l[i]
		}
		return ""
	}
	var out []advisory.Product
	for i := range kinds {
		out = append(out, advisory.Product{Ecosystem: kinds[i], Package: at("package", i), Affected: at("affected", i), Patched: at("patched", i)})
	}
	return out
}

func (s *Server) advisoryList(c *reqCtx, r *repo.Repo) error {
	l, err := s.Advisories.List(c.ctx(), c.actor(), r)
	if err != nil {
		return err
	}
	alerts, dismissed, err := s.Advisories.Alerts(c.ctx(), r)
	if err != nil {
		return err
	}
	for _, x := range alerts {
		if err := s.Inbox.Seen(c.ctx(), c.actor().UserID, r.ID, inbox.Alert, x.Alert.AdvisoryID); err != nil {
			return err
		}
	}
	return s.renderRepo(c, r, ui.TabSecurity, "Security · "+r.Path(), ui.AdvisoryList(r, l, alerts, dismissed, "/"+r.Path()))
}

func (s *Server) advisoryNew(c *reqCtx, r *repo.Repo) error {
	if c.actor().Anonymous() {
		return c.redirect("/-/login")
	}
	return s.renderRepo(c, r, ui.TabSecurity, "Report a security problem", ui.AdvisoryNew(r))
}

func (s *Server) advisoryReport(c *reqCtx, r *repo.Repo) error {
	t, err := advisoryText(c)
	if err != nil {
		return err
	}
	aid, err := s.Advisories.Report(c.ctx(), c.actor(), r, t, c.r.PostFormValue("credit") == "1")
	return c.then(err, "/"+r.Path()+"/security/"+aid)
}

func (s *Server) advisoryShow(c *reqCtx, r *repo.Repo) error {
	aid, asJSON := strings.CutSuffix(c.r.PathValue("id"), ".json")
	v, err := s.Advisories.Get(c.ctx(), c.actor(), r, aid)
	if err != nil {
		return err
	}
	if !asJSON {
		return s.renderRepo(c, r, ui.TabSecurity, v.Title, ui.AdvisoryShow(r, v, c.actor(), s.cloneOf(v.Fix).SSH, "/"+r.Path()))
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
	case "publish", "close", "reopen": // what is in the comment box goes along
		if strings.TrimSpace(v("body")) != "" {
			if err = s.Advisories.Comment(c.ctx(), a, r, aid, v("body")); err != nil {
				return err
			}
		}
	}
	switch c.r.PathValue("action") {
	case "comment":
		err = s.Advisories.Comment(c.ctx(), a, r, aid, v("body"))
	case "comment-delete":
		err = s.Advisories.DeleteComment(c.ctx(), a, r, aid, v("comment"))
	case "edit":
		var t advisory.Text
		if t, err = advisoryText(c); err == nil {
			err = s.Advisories.Edit(c.ctx(), a, r, aid, t)
		}
	case "publish":
		err = s.Advisories.SetState(c.ctx(), a, r, aid, advisory.Published)
	case "withdraw":
		err = s.Advisories.SetState(c.ctx(), a, r, aid, advisory.Withdrawn)
	case "close":
		err = s.Advisories.SetState(c.ctx(), a, r, aid, advisory.Closed)
	case "reopen":
		err = s.Advisories.SetState(c.ctx(), a, r, aid, advisory.Open)
	case "fix":
		_, err = s.Advisories.StartFix(c.ctx(), a, r, c.sess.User, aid)
	case "fix-merge":
		err = s.Advisories.MergeFix(c.ctx(), a, r, aid, v("head"))
	default:
		return fail.ErrNotFound
	}
	return c.then(err, back+aid)
}
