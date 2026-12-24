package httpd

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/tangled"
)

// tangledRoutes shows what is on Tangled, at names like
// sam.example.com@tangled. They are apart from those of other Casts, which
// work in another way behind the same look.
func (s *Server) tangledRoutes(m *http.ServeMux) {
	at := func(route string, h func(*reqCtx, *tangled.Repo) error) {
		m.HandleFunc(route, s.guest(func(c *reqCtx) error {
			r, err := s.Tangled.Repo(c.ctx(), c.r.PathValue("owner"), c.r.PathValue("repo"))
			if err != nil {
				return err
			}
			return h(c, r)
		}))
	}
	m.HandleFunc("GET /{owner}", s.guest(s.tangledProfile))
	at("GET /{owner}/{repo}", s.tangledFiles)
	at("GET /{owner}/{repo}/tree/{rest...}", s.tangledFiles)
	at("GET /{owner}/{repo}/commits/{branch...}", s.tangledCommits)
	at("GET /{owner}/{repo}/commit/{oid}", s.tangledCommit)
	at("GET /{owner}/{repo}/branches", s.tangledBranches)
	at("GET /{owner}/{repo}/pulls", s.tangledPulls)
	at("GET /{owner}/{repo}/pulls/new", s.tangledPullNew)
	at("GET /{owner}/{repo}/fork", s.tangledForkNew)
	at("GET /{owner}/{repo}/pulls/{number}", s.tangledPull)
	at("GET /{owner}/{repo}/pulls/{number}/files", s.tangledPullFiles)
	at("GET /{owner}/{repo}/pulls/{number}/commits/{oid}", s.tangledPullCommit)
	for route, h := range map[string]func(*reqCtx, *tangled.Repo) error{
		"POST /{owner}/{repo}/pulls":                   s.tangledPullOpen,
		"POST /{owner}/{repo}/pulls/{number}/{action}": s.tangledPullAction,
		"POST /{owner}/{repo}/fork":                    s.tangledForkCreate,
	} {
		m.HandleFunc(route, s.user(func(c *reqCtx) error {
			r, err := s.Tangled.Repo(c.ctx(), c.r.PathValue("owner"), c.r.PathValue("repo"))
			if err != nil {
				return err
			}
			return h(c, r)
		}))
	}
	m.HandleFunc("POST /{owner}/{repo}/bookmark", s.user(func(c *reqCtx) error {
		owner, name := c.r.PathValue("owner"), c.r.PathValue("repo")
		back := refererPath(c.r)
		if back == "/" {
			back = "/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
		}
		return s.wrote(c, s.Tangled.SetStar(c.ctx(), c.sess.User.ID, owner, name, c.r.PostFormValue("on") == "1"), back)
	}))
	m.HandleFunc("/", s.page(func(*reqCtx) error { return fail.ErrNotFound }))
}

// isTangled tells whether a page is about someone on Tangled.
func isTangled(path string) bool {
	owner, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return tangled.Is(owner)
}

// wrote ends an action that writes to the linked account of the user. If they
// have not allowed that, or took it back, they are asked and come back.
func (s *Server) wrote(c *reqCtx, err error, back string) error {
	if errors.Is(err, atproto.ErrNoAccess) {
		return c.redirect("/-/connect?" + url.Values{"write": {"1"}, "back": {back}}.Encode())
	}
	return c.then(err, back)
}

// took is wrote for taking part in push requests, which takes more.
func (s *Server) took(c *reqCtx, err error, back string) error {
	if errors.Is(err, atproto.ErrNoAccess) {
		return c.redirect(ui.AskToTake(back))
	}
	return c.then(err, back)
}

func (s *Server) renderTangled(c *reqCtx, r *tangled.Repo, n ui.RepoNav, title string, body templ.Component) error {
	n.Repo, n.Clone, n.Home = r.Repo, ui.CloneURLs{HTTP: r.HTTP, SSH: r.SSH}, r.URL
	var err error
	if n.CanStar, err = s.Atproto.Allowed(c.ctx(), c.sess.User.ID); err != nil {
		return err
	}
	has, err := s.Tangled.Has(c.ctx(), c.sess.User.ID, r.ID)
	if err != nil {
		return err
	}
	n.Bookmarked, n.At = has[tangled.Star], c.r.URL.RequestURI()
	return s.write(c, http.StatusOK, title, func(p ui.Page) templ.Component { return ui.RepoShell(p, n, body) })
}

func (s *Server) tangledPicture(c *reqCtx) error {
	kind, data, err := s.Tangled.Picture(c.ctx(), c.r.PathValue("host"), c.r.PathValue("hash"))
	if err != nil {
		return err
	}
	return servePicture(c, profile.Picture{Type: kind, Data: data})
}

func (s *Server) tangledProfile(c *reqCtx) error {
	p, err := s.Tangled.Profile(c.ctx(), c.sess.User.ID, c.r.PathValue("owner"))
	if err != nil {
		return err
	}
	tab := ""
	if t := c.r.URL.Query().Get("tab"); t == "repos" || t == "vouches" {
		tab = t
	}
	return s.write(c, http.StatusOK, ui.Plain(p.Username), func(pg ui.Page) templ.Component {
		return ui.ProfileShell(pg, p, tab, profile.Choices{})
	})
}

func (s *Server) tangledFiles(c *reqCtx, r *tangled.Repo) error {
	v, err := s.Tangled.Files(c.ctx(), r, strings.TrimSuffix(c.r.PathValue("rest"), "/"))
	if err != nil {
		return err
	}
	nav := ui.RepoNav{Tab: ui.TabCode}
	if v.Branch.Name == "" {
		return s.renderTangled(c, r, nav, ui.Plain(r.Path()), ui.RepoEmpty(r.Repo, ui.CloneURLs{}))
	}
	title := ui.Plain(r.Path())
	if v.Path != "" {
		title = strings.ToValidUTF8(v.Path, "\uFFFD") + " · " + title
	}
	view := c.r.URL.Query().Get("view")
	if v.Line, err = count(c.r.URL.Query().Get("line")); err != nil {
		return err
	}
	if f := v.File; f != nil && f.Text != "" && (f.HTML == "" || view == "code") {
		s.allowInlineStyles(c)
	}
	var blame []browse.Blamed
	if view == "blame" {
		if blame, err = s.Tangled.Blame(c.ctx(), r, v); err != nil {
			return err
		}
	}
	nav.Fill, nav.Branch = true, v.Branch.Name
	latest := ui.Latest{Commit: v.Tip}
	latest.By.Name = v.Tip.AuthorName()
	return s.renderTangled(c, r, nav, title, ui.RepoCode(r.Repo, false, v, latest, view, blame))
}

func (s *Server) tangledCommits(c *reqCtx, r *tangled.Repo) error {
	page, err := count(c.r.URL.Query().Get("page"))
	if err != nil {
		return err
	}
	l, err := s.Tangled.Log(c.ctx(), r, c.r.PathValue("branch"), page)
	if err != nil {
		return err
	}
	more := l.More && l.Page == tangled.MaxPage
	l.More = l.More && !more
	body := ui.RepoCommits(r.Repo, l)
	if more {
		body = templ.Join(body, ui.CastMore(r.URL+"/commits/"+url.PathEscape(l.Branch.Name), r.Cast))
	}
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabCode}, "Commits · "+ui.Plain(r.Path()), body)
}

func (s *Server) tangledCommit(c *reqCtx, r *tangled.Repo) error {
	x, err := s.Tangled.Commit(c.ctx(), r, c.r.PathValue("oid"))
	if err != nil {
		return err
	}
	s.allowInlineStyles(c)
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabCode}, x.Subject()+" · "+ui.Plain(r.Path()), ui.RepoCommit(r.Repo, x, nil, nil))
}

func (s *Server) tangledBranches(c *reqCtx, r *tangled.Repo) error {
	tips, total, err := s.Tangled.Branches(c.ctx(), r)
	if err != nil {
		return err
	}
	rows := make([]ui.BranchRow, len(tips))
	for i, t := range tips {
		rows[i].Tip = t
	}
	body := ui.RepoBranches(r.Repo, rows, len(rows), false)
	if total > len(rows) {
		body = templ.Join(body, ui.CastMore(r.URL+"/branches", r.Cast))
	}
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabBranches}, "Branches · "+ui.Plain(r.Path()), body)
}

func (s *Server) tangledPullPage(c *reqCtx, r *tangled.Repo) (ui.PullPage, error) {
	a, err := s.Tangled.Actor(c.ctx(), c.sess.User.ID)
	return ui.PullPage{Repo: r.Repo, Actor: a, There: r.URL, NoMute: true, CanTake: s.Atproto.Available()}, err
}

func (s *Server) tangledPullAction(c *reqCtx, r *tangled.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	v, back, me := c.r.PostFormValue, pullURL(r.Repo, n), c.sess.User.ID
	switch c.r.PathValue("action") {
	case "viewed":
		return s.setViewed(c, r.Path(), n, back)
	case "mute":
		host, path := r.There()
		err = s.Casts.Mute(c.ctx(), me, host, path, n, v("on") != "")
	case "resend":
		err = s.Tangled.Resend(c.ctx(), me, r, n)
	case "comment":
		var at *pull.LineRef
		if v("reply_to") != "" {
			return fail.Invalid("Tangled has no replies in push requests.")
		}
		if v("rev") != "" {
			if at, err = lineRef(v); err != nil {
				return err
			}
			err = s.Tangled.Comment(c.ctx(), me, r, n, v("body"), at)
			return s.took(c, err, back+"/files?rev="+strconv.Itoa(at.Revision))
		}
		err = s.Tangled.Comment(c.ctx(), me, r, n, v("body"), nil)
	case "comment-edit":
		err = s.Tangled.EditComment(c.ctx(), me, r, n, v("comment"), v("body"))
	case "comment-delete":
		err = s.Tangled.DeleteComment(c.ctx(), me, r, n, v("comment"))
	case "edit":
		err = s.Tangled.Edit(c.ctx(), me, r, n, v("title"), v("body"))
	case "close", "reopen": // what is in the comment box goes along
		if strings.TrimSpace(v("body")) != "" {
			err = s.Tangled.Comment(c.ctx(), me, r, n, v("body"), nil)
		}
		if err == nil {
			err = s.Tangled.SetOpen(c.ctx(), me, r, n, c.r.PathValue("action") == "reopen")
		}
	default:
		return fail.ErrNotFound
	}
	return s.took(c, err, back)
}

func (s *Server) tangledPulls(c *reqCtx, r *tangled.Repo) error {
	q := c.r.URL.Query()
	open := q.Get("state") != "closed"
	list, older, err := s.Tangled.Pulls(c.ctx(), r, open, q.Get("cursor"))
	if err != nil {
		return err
	}
	pg, err := s.tangledPullPage(c, r)
	if err != nil {
		return err
	}
	pg.Older = older
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabPulls}, "Push requests · "+ui.Plain(r.Path()), ui.PullList(pg, list, open))
}

func (s *Server) tangledPull(c *reqCtx, r *tangled.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	v, err := s.Tangled.Pull(c.ctx(), r, n)
	if err != nil {
		return err
	}
	pg, err := s.tangledPullPage(c, r)
	if err != nil {
		return err
	}
	host, path := r.There()
	t, err := s.Casts.Thread(c.ctx(), c.sess.User.ID, host, path, n)
	if err != nil {
		return err
	}
	if t != nil {
		pg.NoMute, pg.Muted, pg.Unsent = pg.Actor.Anonymous(), t.Muted == 1, t.Problem
		if err := s.Tangled.Seen(c.ctx(), t, v); err != nil {
			return err
		}
	}
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabPulls}, v.Title+" · "+ui.Plain(r.Path()), ui.PullShow(pg, v))
}

func (s *Server) tangledPullNew(c *reqCtx, r *tangled.Repo) error {
	pg, err := s.tangledPullPage(c, r)
	if err != nil {
		return err
	}
	if pg.Actor.Anonymous() {
		return c.redirect(ui.AskToTake(c.r.URL.RequestURI()))
	}
	if !s.limits.compare.Allow(c.sess.User.ID) {
		return fail.ErrBusy
	}
	q := c.r.URL.Query()
	p, err := s.Tangled.Propose(c.ctx(), c.sess.User, r, q.Get("from"), q.Get("source"), q.Get("target"))
	if err != nil {
		return err
	}
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabPulls}, "New push request", ui.PullNew(pg, p))
}

func (s *Server) tangledPullOpen(c *reqCtx, r *tangled.Repo) error {
	v := c.r.PostFormValue
	n, err := s.Tangled.Open(c.ctx(), c.sess.User, r, v("from"), v("source"), v("target"), v("title"), v("body"))
	if err != nil {
		return s.took(c, err, "/"+url.PathEscape(r.Owner)+"/"+url.PathEscape(r.Name)+"/pulls/new")
	}
	return c.redirect(pullURL(r.Repo, n))
}

func (s *Server) tangledForkNew(c *reqCtx, r *tangled.Repo) error {
	if !s.Settings.Get().Forks {
		return fail.ErrNotFound
	}
	owners, err := s.owners(c)
	if err != nil {
		return err
	}
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabCode}, "Fork "+ui.Plain(r.Path()), ui.RepoFork(r.Repo, owners))
}

func (s *Server) tangledForkCreate(c *reqCtx, r *tangled.Repo) error {
	owner, err := s.newOwner(c)
	if err != nil {
		return err
	}
	name := c.r.PostFormValue("name")
	return c.then(s.Tangled.Fork(c.ctx(), c.actor(), r, owner, name), "/"+owner.Username+"/"+name)
}

func (s *Server) tangledPullFiles(c *reqCtx, r *tangled.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	rev, err := count(c.r.URL.Query().Get("rev"))
	if err != nil {
		return err
	}
	from, err := count(c.r.URL.Query().Get("from"))
	if err != nil {
		return err
	}
	if rev > 0 && from >= rev {
		return fail.Invalid("Compare a revision with an older one.")
	}
	ch, err := s.Tangled.PullFiles(c.ctx(), r, n, rev, from)
	if err != nil {
		return err
	}
	pg, err := s.tangledPullPage(c, r)
	if err != nil {
		return err
	}
	if err := s.ticks(c, &pg, r.Path(), ch); err != nil {
		return err
	}
	s.allowInlineStyles(c)
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabPulls}, ch.Title+" · "+ui.Plain(r.Path()), ui.PullFiles(pg, ch))
}

func (s *Server) tangledPullCommit(c *reqCtx, r *tangled.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	v, x, err := s.Tangled.PullCommit(c.ctx(), r, n, c.r.PathValue("oid"))
	if err != nil {
		return err
	}
	s.allowInlineStyles(c)
	return s.renderTangled(c, r, ui.RepoNav{Tab: ui.TabPulls}, x.Subject()+" · "+ui.Plain(r.Path()), ui.RepoCommit(r.Repo, x, v, nil))
}

// tangledStars are the repos that the user starred there.
func (s *Server) tangledStars(c *reqCtx) ([]ui.RepoRow, error) {
	list, err := s.Tangled.Marks(c.ctx(), c.sess.User.ID, tangled.Star)
	var out []ui.RepoRow
	for _, m := range list {
		if m.Name != "" {
			out = append(out, ui.RepoRow{Owner: tangled.Of(m), Repo: dbq.Repo{Name: m.Name, Description: m.About}, Cast: tangled.Label, At: m.CreatedAt})
		}
	}
	return out, err
}

func (s *Server) searchTangled(c *reqCtx, v *ui.SearchView) error {
	if !s.limits.casts.Allow(c.sess.User.ID) {
		return fail.ErrBusy
	}
	people, repos, err := s.Tangled.Search(c.ctx(), v.Words)
	var inv fail.Invalid
	if errors.As(err, &inv) {
		v.Problem = inv.Error()
	} else if err != nil {
		return err
	}
	v.There = people
	for _, r := range repos {
		v.Repos = append(v.Repos, ui.RepoRow{Owner: r.Owner, Repo: r.Repo, Cast: tangled.Label})
	}
	return nil
}
