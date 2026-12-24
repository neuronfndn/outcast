package httpd

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/inbox"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
)

func (s *Server) pullRoutes(m *http.ServeMux) {
	page := s.gitPage
	post := func(need repo.Access, h func(*reqCtx, *repo.Repo) error) http.HandlerFunc {
		return s.page(s.repo(need, func(c *reqCtx, r *repo.Repo) error {
			if c.actor().Anonymous() {
				return c.redirect("/-/login")
			}
			if !s.limits.write.Allow(c.actor().UserID) {
				return fail.ErrBusy
			}
			return h(c, r)
		}))
	}
	m.HandleFunc("GET /{owner}/{repo}/pulls", s.page(s.repo(repo.Read, s.pullList)))
	m.HandleFunc("GET /{owner}/{repo}/stacks", s.page(s.repo(repo.Read, s.stackList)))
	m.HandleFunc("GET /{owner}/{repo}/pulls/new", page(repo.Read, s.pullNew))
	m.HandleFunc("POST /{owner}/{repo}/pulls", post(repo.Read, s.pullOpen))
	m.HandleFunc("GET /{owner}/{repo}/pulls/{number}", page(repo.Read, s.pullShow))
	m.HandleFunc("GET /{owner}/{repo}/pulls/{number}/files", page(repo.Read, s.pullFiles))
	m.HandleFunc("GET /{owner}/{repo}/pulls/{number}/commits/{oid}", page(repo.Read, s.pullCommit))
	m.HandleFunc("POST /{owner}/{repo}/pulls/{number}/{action}", post(repo.Read, s.pullAction))
}

func (s *Server) pullPage(c *reqCtx, r *repo.Repo) ui.PullPage {
	return ui.PullPage{Repo: r, Actor: c.actor(), Hook: s.Config.PublicURL + "/-/static/commit-msg"}
}

func pullNumber(c *reqCtx) (int64, error) {
	n, err := strconv.ParseInt(c.r.PathValue("number"), 10, 64)
	if err != nil || n < 1 {
		return 0, fail.ErrNotFound
	}
	return n, nil
}

// count reads an optional number. Anything malformed does not exist.
func count(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fail.ErrNotFound
	}
	return n, nil
}

func (s *Server) pullList(c *reqCtx, r *repo.Repo) error {
	q := c.r.URL.Query()
	before, err := count(q.Get("before"))
	if err != nil {
		return err
	}
	f := pull.Filter{Viewer: c.actor().UserID, Open: q.Get("state") != "closed", Before: int64(before), Words: q.Get("q")}
	switch show := q.Get("show"); {
	case show == pull.ShowMine, f.Open && (show == pull.ShowAsked || show == pull.ShowApproved):
		f.Show = show
	}
	if len(f.Words) > 200 {
		return fail.Invalid("That is too long to look for.")
	}
	list, err := s.Pulls.List(c.ctx(), r, f)
	if err != nil {
		return err
	}
	pg := s.pullPage(c, r)
	if pg.Counts, err = s.Pulls.Counts(c.ctx(), r, f.Viewer); err != nil {
		return err
	}
	if pg.Default, _, err = s.Repos.DefaultBranch(c.ctx(), r.ID); err != nil {
		return err
	}
	pg.Filter = &f
	return s.renderRepo(c, r, ui.TabPulls, r.Path()+" push requests", ui.PullList(pg, list, f.Open))
}

func (s *Server) stackList(c *reqCtx, r *repo.Repo) error {
	list, err := s.Pulls.Stacks(c.ctx(), r)
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabStacks, r.Path()+" stacks", ui.StackList(r, list))
}

func (s *Server) pullNew(c *reqCtx, r *repo.Repo) error {
	if c.actor().Anonymous() {
		return c.redirect("/-/login")
	}
	q := c.r.URL.Query()
	p, err := s.Pulls.Propose(c.ctx(), c.actor(), r, q.Get("from"), q.Get("source"), q.Get("target"))
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabPulls, "New push request", ui.PullNew(s.pullPage(c, r), p))
}

func pullURL(r *repo.Repo, n int64) string {
	return "/" + r.Path() + "/pulls/" + strconv.FormatInt(n, 10)
}

func (s *Server) pullOpen(c *reqCtx, r *repo.Repo) error {
	v := c.r.PostFormValue
	var n int64
	var err error
	if v("stack") == "1" {
		n, err = s.Pulls.OpenStack(c.ctx(), c.actor(), r, v("from"), v("source"), v("target"))
	} else {
		n, err = s.Pulls.Open(c.ctx(), c.actor(), r, v("from"), v("source"), v("target"), v("title"), v("body"))
	}
	return c.then(err, pullURL(r, n))
}

func (s *Server) pullShow(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	v, err := s.Pulls.Get(c.ctx(), c.actor(), r, n)
	if err != nil {
		return err
	}
	pg := s.pullPage(c, r)
	if a := c.actor(); !a.Anonymous() {
		if err := s.Inbox.Seen(c.ctx(), a.UserID, r.ID, inbox.Pull, strconv.FormatInt(n, 10)); err != nil {
			return err
		}
		if pg.Muted, err = s.Inbox.Muted(c.ctx(), a.UserID, r.ID, inbox.Pull, strconv.FormatInt(n, 10)); err != nil {
			return err
		}
	}
	if pg.Ask = pull.CanAsk(pg.Actor, r, v.Pull); pg.Ask {
		if pg.Assign, pg.Review, err = s.Pulls.Candidates(c.ctx(), r, v.Pull); err != nil {
			return err
		}
	}
	return s.renderRepo(c, r, ui.TabPulls, "#"+strconv.FormatInt(n, 10)+" "+v.Title, ui.PullShow(pg, v))
}

func (s *Server) commitOf(c *reqCtx, r *repo.Repo, n int64) (*pull.View, *browse.Change, error) {
	v, err := s.Pulls.Get(c.ctx(), c.actor(), r, n)
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(v.Commits, func(x gitobj.Commit) bool { return x.OID == c.r.PathValue("oid") })
	if i < 0 {
		return nil, nil, fail.ErrNotFound
	}
	x, err := s.Browse.Change(c.ctx(), r, v.Commits[i])
	return v, x, err
}

// pullCommit shows a commit of a push request, which may be on no branch here.
func (s *Server) pullCommit(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	v, x, err := s.commitOf(c, r, n)
	if err != nil {
		return err
	}
	s.allowInlineStyles(c)
	checks, err := s.Pulls.ChecksOf(c.ctx(), r.ID, x.OID)
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabPulls, x.Subject()+" · #"+strconv.FormatInt(n, 10), ui.RepoCommit(r, x, v, checks))
}

func (s *Server) pullFiles(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	q := c.r.URL.Query()
	rev, err := count(q.Get("rev"))
	if err != nil {
		return err
	}
	from, err := count(q.Get("from"))
	if err != nil {
		return err
	}
	if rev > 0 && from >= rev { // easy to pick in the form
		return fail.Invalid("Compare a revision with an older one.")
	}
	ch, err := s.Pulls.Changes(c.ctx(), c.actor(), r, n, rev, from)
	if err != nil {
		return err
	}
	s.allowInlineStyles(c)
	pg := s.pullPage(c, r)
	if err := s.ticks(c, &pg, r.ID, ch); err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabPulls, "#"+strconv.FormatInt(n, 10)+" "+ch.Title, ui.PullFiles(pg, ch))
}

// ticks adds which files the viewer ticked off. What changed between two
// revisions has none, because its files stand for something else.
func (s *Server) ticks(c *reqCtx, pg *ui.PullPage, repo string, ch *pull.Changes) (err error) {
	if c.sess == nil || ch.From > 0 {
		return nil
	}
	pg.Viewed, err = s.Pulls.Viewed(c.ctx(), c.sess.User.ID, repo, ch.Number)
	return err
}

// setViewed also works for push requests elsewhere, which hear nothing of it.
func (s *Server) setViewed(c *reqCtx, repo string, n int64, back string) error {
	v := c.r.PostFormValue
	if strings.HasPrefix(v("back"), "/files?") {
		back = safeNext(back + v("back"))
	}
	return c.then(s.Pulls.SetViewed(c.ctx(), c.sess.User.ID, repo, n, v("path"), v("mark"), v("on") == "1"), back)
}

func (s *Server) pullAction(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	a, back, v := c.actor(), pullURL(r, n), c.r.PostFormValue
	switch c.r.PathValue("action") {
	case "mute":
		if _, err = s.Pulls.Get(c.ctx(), a, r, n); err == nil {
			err = s.Inbox.SetMuted(c.ctx(), a.UserID, r.ID, inbox.Pull, strconv.FormatInt(n, 10), v("on") != "")
		}
	case "viewed":
		if err = s.Pulls.Has(c.ctx(), r.ID, n); err != nil {
			return err
		}
		return s.setViewed(c, r.ID, n, back)
	case "comment":
		var at *pull.LineRef
		if v("rev") != "" {
			if at, err = lineRef(v); err != nil {
				return err
			}
			back += "/files?rev=" + strconv.Itoa(at.Revision)
		} else if strings.HasPrefix(v("back"), "/files?") {
			back = safeNext(back + v("back"))
		}
		err = s.Pulls.Comment(c.ctx(), a, r, n, v("body"), v("reply_to"), at)
	case "comment-edit":
		err = s.Pulls.EditComment(c.ctx(), a, r, n, v("comment"), v("body"))
	case "comment-report":
		return s.reportComment(c, r, n)
	case "comment-delete":
		err = s.Pulls.DeleteComment(c.ctx(), a, r, n, v("comment"))
	case "review":
		err = s.Pulls.Review(c.ctx(), a, r, n, v("verdict"), v("body"), v("head"))
	case "edit":
		err = s.Pulls.Edit(c.ctx(), a, r, n, v("title"), v("body"), v("target"))
	case "close", "reopen": // what is in the comment box goes along
		if strings.TrimSpace(v("body")) != "" {
			if err = s.Pulls.Comment(c.ctx(), a, r, n, v("body"), "", nil); err != nil {
				return err
			}
		}
		if c.r.PathValue("action") == "close" {
			err = s.Pulls.Close(c.ctx(), a, r, n)
		} else {
			err = s.Pulls.Reopen(c.ctx(), a, r, n)
		}
	case "assign", "request":
		if err = c.r.ParseForm(); err != nil {
			return fail.Invalid("The form could not be read.") // or everyone would be removed
		}
		if people := c.r.PostForm["person"]; c.r.PathValue("action") == "assign" {
			err = s.Pulls.Assign(c.ctx(), a, r, n, people)
		} else {
			err = s.Pulls.Request(c.ctx(), a, r, n, people)
		}
	case "merge":
		err = s.Pulls.Merge(c.ctx(), a, r, n, v("method"), v("head"), v("above") != "")
	case "restack":
		err = s.Pulls.Restack(c.ctx(), a, r, n, v("head"))
	default:
		return fail.ErrNotFound
	}
	return c.then(err, back)
}

func lineRef(v func(string) string) (*pull.LineRef, error) {
	rev, err1 := strconv.Atoi(v("rev"))
	start, err2 := strconv.Atoi(v("start"))
	end := start
	var err3 error
	if v("end") != "" {
		end, err3 = strconv.Atoi(v("end"))
	}
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, fail.Invalid("Choose the lines to comment on.")
	}
	at := &pull.LineRef{Revision: rev, Old: v("side") == "old", Path: v("new_path"), Start: start, End: end}
	if at.Old {
		at.Path = v("old_path")
	}
	return at, nil
}
