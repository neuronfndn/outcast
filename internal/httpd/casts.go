package httpd

import (
	"cmp"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/casts"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/settings"
)

// elsewhere tells whether a page is about someone on another Cast, whose name
// has an @ in it. Such pages have their own routes, so that nothing that works
// with the repos of this Cast ever sees them.
func elsewhere(path string) bool {
	owner, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return strings.Contains(owner, "@")
}

func (s *Server) castRoutes(m *http.ServeMux) {
	at := func(route string, h func(*reqCtx, *casts.Repo) error) {
		m.HandleFunc(route, s.guest(func(c *reqCtx) error {
			r, err := s.Casts.Repo(c.ctx(), c.r.PathValue("owner"), c.r.PathValue("repo"))
			if err != nil {
				return err
			}
			return h(c, r)
		}))
	}
	m.HandleFunc("GET /{owner}", s.guest(s.castProfile))
	at("GET /{owner}/{repo}", s.castFiles)
	at("GET /{owner}/{repo}/tree/{rest...}", s.castFiles)
	at("GET /{owner}/{repo}/commits/{branch...}", s.castCommits)
	at("GET /{owner}/{repo}/commit/{oid}", s.castCommit)
	at("GET /{owner}/{repo}/branches", s.castBranches)
	at("GET /{owner}/{repo}/pulls", s.castPulls)
	at("GET /{owner}/{repo}/pulls/{number}", s.castPull)
	at("GET /{owner}/{repo}/pulls/{number}/files", s.castPullFiles)
	at("GET /{owner}/{repo}/pulls/{number}/commits/{oid}", s.castPullCommit)
	at("GET /{owner}/{repo}/pulls/new", s.castPullNew)
	at("POST /{owner}/{repo}/pulls", s.castPullOpen)
	at("POST /{owner}/{repo}/pulls/{number}/{action}", s.castPullAction)
	at("GET /{owner}/{repo}/stacks", s.castStacks)
	at("GET /{owner}/{repo}/search", s.castSearch)
	at("GET /{owner}/{repo}/security", s.castSecurity)
	at("GET /{owner}/{repo}/security/{id}", s.castAdvisory)
	at("GET /{owner}/{repo}/fork", s.castForkNew)
	at("POST /{owner}/{repo}/fork", s.castForkCreate)
	at("GET /{owner}/{repo}/releases", s.castReleases)
	at("GET /{owner}/{repo}/releases/{tag...}", s.castRelease)
	m.HandleFunc("POST /{owner}/{repo}/bookmark", s.user(s.castBookmark))
	m.HandleFunc("POST /{owner}/{repo}/follow", s.user(func(c *reqCtx) error {
		return c.then(s.Casts.SetFollow(c.ctx(), c.sess.User.ID, c.r.PathValue("owner"), c.r.PathValue("repo"), c.r.PostFormValue("on") == "1"), refererPath(c.r))
	}))
	m.HandleFunc("/", s.page(func(*reqCtx) error { return fail.ErrNotFound }))
}

// guest wraps pages with what another Cast says. They are for people with an
// account only, and not for search engines, or anyone could use this Cast to
// show things in its name.
func (s *Server) guest(h handler) http.HandlerFunc {
	return s.user(func(c *reqCtx) error {
		c.w.Header().Set("X-Robots-Tag", "noindex")
		if !s.limits.casts.Allow(c.sess.User.ID) {
			return fail.ErrBusy
		}
		return h(c)
	})
}

func (s *Server) renderCast(c *reqCtx, r *casts.Repo, n ui.RepoNav, title string, body templ.Component) error {
	n.Repo, n.Clone, n.Home = r.Repo, ui.CloneURLs{HTTP: r.HTTP, SSH: r.SSH}, r.URL
	var err error
	if n.Bookmarked, err = s.Casts.Bookmarked(c.ctx(), c.sess.User.ID, r.Repo); err != nil {
		return err
	}
	return s.write(c, http.StatusOK, title, func(p ui.Page) templ.Component { return ui.RepoShell(p, n, body) })
}

func (s *Server) castPicture(c *reqCtx) error {
	kind, data, err := s.Casts.Picture(c.ctx(), c.r.PathValue("host"), c.r.PathValue("hash"))
	if err != nil {
		return err
	}
	return servePicture(c, profile.Picture{Type: kind, Data: data})
}

func (s *Server) castProfile(c *reqCtx) error {
	p, err := s.Casts.Profile(c.ctx(), c.sess.User.ID, c.r.PathValue("owner"))
	if err != nil {
		return err
	}
	tab := ""
	if t := c.r.URL.Query().Get("tab"); t == "repos" || t == "vouches" && p.Kind != "bot" {
		tab = t
	}
	return s.write(c, http.StatusOK, ui.Plain(p.Username), func(pg ui.Page) templ.Component {
		return ui.ProfileShell(pg, p, tab, profile.Choices{})
	})
}

func (s *Server) castFiles(c *reqCtx, r *casts.Repo) error {
	v, checks, err := s.Casts.Files(c.ctx(), r, strings.TrimSuffix(c.r.PathValue("rest"), "/"))
	if err != nil {
		return err
	}
	nav := ui.RepoNav{Tab: ui.TabCode}
	if v.Branch.Name == "" {
		return s.renderCast(c, r, nav, ui.Plain(r.Path()), ui.RepoEmpty(r.Repo, ui.CloneURLs{}))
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
		if blame, err = s.Casts.Blame(c.ctx(), r, v); err != nil {
			return err
		}
	}
	nav.Fill, nav.Branch = true, v.Branch.Name
	latest := ui.Latest{Commit: v.Tip, Checks: checks}
	latest.By.Name = v.Tip.AuthorName()
	followed, err := s.Casts.Followed(c.ctx(), c.sess.User.ID, r.Owner, r.Name)
	if err != nil {
		return err
	}
	return s.renderCast(c, r, nav, title, ui.RepoCode(r.Repo, followed, v, latest, view, blame))
}

func (s *Server) castSearch(c *reqCtx, r *casts.Repo) error {
	q := c.r.URL.Query()
	f, err := s.Casts.SearchCode(c.ctx(), r, q.Get("branch"), q.Get("q"))
	if err != nil {
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabCode}, "Search · "+ui.Plain(r.Path()), ui.RepoSearch(r.Repo, f))
}

func (s *Server) castSecurity(c *reqCtx, r *casts.Repo) error {
	l, err := s.Casts.Advisories(c.ctx(), r)
	if err != nil {
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabSecurity}, "Security · "+ui.Plain(r.Path()), ui.AdvisoryList(r.Repo, l, nil, nil, r.URL))
}

func (s *Server) castAdvisory(c *reqCtx, r *casts.Repo) error {
	v, err := s.Casts.Advisory(c.ctx(), r, c.r.PathValue("id"))
	if err != nil {
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabSecurity}, v.Title, ui.AdvisoryShow(r.Repo, v, repo.Actor{}, "", r.URL))
}

func (s *Server) castCommits(c *reqCtx, r *casts.Repo) error {
	page, err := count(c.r.URL.Query().Get("page"))
	if err != nil {
		return err
	}
	l, err := s.Casts.Log(c.ctx(), r, c.r.PathValue("branch"), page)
	if err != nil {
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabCode}, "Commits · "+ui.Plain(r.Path()), ui.RepoCommits(r.Repo, l))
}

func (s *Server) castCommit(c *reqCtx, r *casts.Repo) error {
	x, checks, err := s.Casts.Commit(c.ctx(), r, c.r.PathValue("oid"))
	if err != nil {
		return err
	}
	s.allowInlineStyles(c)
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabCode}, x.Subject()+" · "+ui.Plain(r.Path()), ui.RepoCommit(r.Repo, x, nil, checks))
}

func (s *Server) castBranches(c *reqCtx, r *casts.Repo) error {
	tips, protected, more, err := s.Casts.Branches(c.ctx(), r)
	if err != nil {
		return err
	}
	rows := make([]ui.BranchRow, len(tips))
	for i, t := range tips {
		rows[i].Tip = t
		if protected[t.Name] {
			rows[i].Rule = "a review or checks"
		}
	}
	body := ui.RepoBranches(r.Repo, rows, len(rows), false)
	if more {
		body = templ.Join(body, ui.CastMore(r.URL+"/branches", r.Cast))
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabBranches}, "Branches · "+ui.Plain(r.Path()), body)
}

func (s *Server) castPulls(c *reqCtx, r *casts.Repo) error {
	q := c.r.URL.Query()
	before, err := count(q.Get("before"))
	if err != nil {
		return err
	}
	open := q.Get("state") != "closed"
	list, err := s.Casts.Pulls(c.ctx(), r, open, before)
	if err != nil {
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabPulls}, "Push requests · "+ui.Plain(r.Path()), ui.PullList(s.castPullPage(c, r), list, open))
}

// castPullPage is for someone who takes part from here, if that Cast lets them.
func (s *Server) castPullPage(c *reqCtx, r *casts.Repo) ui.PullPage {
	pg := ui.PullPage{Repo: r.Repo, Hook: s.Config.PublicURL + "/-/static/commit-msg", There: r.URL, NoMute: true}
	if r.Guests {
		pg.Actor = s.Casts.Actor(c.sess.User)
	}
	return pg
}

func (s *Server) castPull(c *reqCtx, r *casts.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	v, err := s.Casts.Pull(c.ctx(), r, n)
	if err != nil {
		return err
	}
	pg := s.castPullPage(c, r)
	host, path := r.There()
	t, err := s.Casts.Thread(c.ctx(), c.sess.User.ID, host, path, n)
	if err != nil {
		return err
	}
	if t != nil {
		pg.NoMute, pg.Muted = false, t.Muted == 1
		if err := s.Casts.Seen(c.ctx(), c.sess.User.ID, host, path, n); err != nil {
			return err
		}
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabPulls}, v.Title+" · "+ui.Plain(r.Path()), ui.PullShow(pg, v))
}

func (s *Server) castPullFiles(c *reqCtx, r *casts.Repo) error {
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
	ch, err := s.Casts.PullFiles(c.ctx(), r, n, rev, from)
	if err != nil {
		return err
	}
	pg := s.castPullPage(c, r)
	if err := s.ticks(c, &pg, r.Path(), ch); err != nil {
		return err
	}
	s.allowInlineStyles(c)
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabPulls}, ch.Title+" · "+ui.Plain(r.Path()), ui.PullFiles(pg, ch))
}

func (s *Server) castPullCommit(c *reqCtx, r *casts.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	v, x, err := s.Casts.PullCommit(c.ctx(), r, n, c.r.PathValue("oid"))
	if err != nil {
		return err
	}
	s.allowInlineStyles(c)
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabPulls}, x.Subject()+" · "+ui.Plain(r.Path()), ui.RepoCommit(r.Repo, x, v, nil))
}

func (s *Server) castStacks(c *reqCtx, r *casts.Repo) error {
	list, err := s.Casts.Stacks(c.ctx(), r)
	if err != nil && !errors.Is(err, fail.ErrNotFound) { // older Casts do not tell
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabStacks}, "Stacks · "+ui.Plain(r.Path()), ui.StackList(r.Repo, list))
}

func (s *Server) castPullNew(c *reqCtx, r *casts.Repo) error {
	if !r.Guests {
		return fail.Invalidf("%s does not take part with other Casts.", ui.Plain(r.Path()))
	}
	if !s.limits.compare.Allow(c.sess.User.ID) {
		return fail.ErrBusy
	}
	q := c.r.URL.Query()
	p, err := s.Casts.Propose(c.ctx(), c.sess.User, r, q.Get("from"), q.Get("source"), q.Get("target"))
	if err != nil {
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabPulls}, "New push request", ui.PullNew(s.castPullPage(c, r), p))
}

func castPullURL(r *casts.Repo, n int64) string {
	return pullURL(r.Repo, n)
}

func (s *Server) castPullOpen(c *reqCtx, r *casts.Repo) error {
	v := c.r.PostFormValue
	n, err := s.Casts.Open(c.ctx(), c.sess.User, r, v("from"), v("source"), v("target"), v("title"), v("body"), v("stack") == "1")
	return c.then(err, castPullURL(r, n))
}

// castPullAction asks the other Cast to do something in the name of the user.
func (s *Server) castPullAction(c *reqCtx, r *casts.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	v, back, do := c.r.PostFormValue, castPullURL(r, n), c.r.PathValue("action")
	p := casts.PullNote{Number: n, Do: do, Body: v("body")}
	switch do {
	case "viewed":
		return s.setViewed(c, r.Path(), n, back)
	case "mute":
		host, path := r.There()
		return c.then(s.Casts.Mute(c.ctx(), c.sess.User.ID, host, path, n, v("on") != ""), back)
	case "comment":
		p.ReplyTo = v("reply_to")
		if v("rev") != "" {
			at, err := lineRef(v)
			if err != nil {
				return err
			}
			p.Revision, p.Path, p.Start, p.End, p.Side = at.Revision, at.Path, at.Start, at.End, map[bool]string{true: "old", false: "new"}[at.Old]
			back += "/files?rev=" + strconv.Itoa(at.Revision)
		} else if strings.HasPrefix(v("back"), "/files?") {
			back = safeNext(back + v("back"))
		}
	case "comment-edit":
		p.Comment = v("comment")
	case "comment-delete":
		p.Comment, p.Body = v("comment"), ""
	case "review":
		p.Verdict, p.Head = v("verdict"), v("head")
	case "edit":
		p.Title, p.Target = v("title"), v("target")
	case "close", "reopen": // what is in the comment box goes along
		if strings.TrimSpace(p.Body) != "" {
			if _, err := s.Casts.Act(c.ctx(), c.sess.User, r, casts.PullNote{Number: n, Do: "comment", Body: p.Body}); err != nil {
				return err
			}
			p.Body = ""
		}
	default:
		return fail.ErrNotFound
	}
	_, err = s.Casts.Act(c.ctx(), c.sess.User, r, p)
	return c.then(err, back)
}

func (s *Server) castForkNew(c *reqCtx, r *casts.Repo) error {
	if !s.Settings.Get().Forks {
		return fail.ErrNotFound
	}
	owners, err := s.owners(c)
	if err != nil {
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabCode}, "Fork "+ui.Plain(r.Path()), ui.RepoFork(r.Repo, owners))
}

func (s *Server) castForkCreate(c *reqCtx, r *casts.Repo) error {
	owner, err := s.newOwner(c)
	if err != nil {
		return err
	}
	name := c.r.PostFormValue("name")
	return c.then(s.Casts.Fork(c.ctx(), c.actor(), r, owner, name), "/"+owner.Username+"/"+name)
}

func (s *Server) castReleases(c *reqCtx, r *casts.Repo) error {
	list, err := s.Casts.Releases(c.ctx(), r)
	if err != nil {
		return err
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabCode}, "Releases · "+ui.Plain(r.Path()), ui.CastReleases(r, list))
}

func (s *Server) castRelease(c *reqCtx, r *casts.Repo) error {
	list, err := s.Casts.Releases(c.ctx(), r)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(x casts.Release) bool { return x.Tag == c.r.PathValue("tag") })
	if i < 0 {
		return fail.ErrNotFound
	}
	return s.renderCast(c, r, ui.RepoNav{Tab: ui.TabCode}, list[i].Tag+" · "+ui.Plain(r.Path()), ui.CastRelease(r, &list[i]))
}

// castBookmark can also take back one of a repo or Cast that is gone.
func (s *Server) castBookmark(c *reqCtx) error {
	owner, name := c.r.PathValue("owner"), c.r.PathValue("repo")
	back := refererPath(c.r)
	if back == "/" {
		back = "/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
	}
	if c.r.PostFormValue("on") != "1" {
		return c.then(s.Casts.SetBookmark(c.ctx(), c.sess.User.ID, &repo.Repo{Repo: dbq.Repo{Name: name}, Owner: owner}, false), back)
	}
	r, err := s.Casts.Repo(c.ctx(), owner, name)
	if err != nil {
		return err
	}
	return c.then(s.Casts.SetBookmark(c.ctx(), c.sess.User.ID, r.Repo, true), back)
}

// savedRepos are the bookmarks of the user, here and elsewhere, newest first.
func (s *Server) savedRepos(c *reqCtx, most int64) ([]ui.RepoRow, error) {
	here, err := s.Repos.Bookmarks(c.ctx(), c.sess.User.ID, most)
	if err != nil {
		return nil, err
	}
	there, err := s.Casts.Bookmarks(c.ctx(), c.sess.User.ID, most)
	if err != nil {
		return nil, err
	}
	out := make([]ui.RepoRow, 0, len(here)+len(there))
	for _, b := range here {
		out = append(out, ui.RepoRow{Owner: b.Owner, Repo: b.Repo, At: b.SavedAt})
	}
	stars, err := s.tangledStars(c)
	if err != nil {
		return nil, err
	}
	out = append(out, stars...)
	for _, b := range there {
		out = append(out, ui.RepoRow{Owner: b.Owner + "@" + b.Host, Repo: dbq.Repo{Name: b.Name, Description: b.Description}, Cast: b.Host, At: b.CreatedAt})
	}
	slices.SortStableFunc(out, func(a, b ui.RepoRow) int { return cmp.Compare(b.At, a.At) })
	return out[:min(int64(len(out)), most)], nil
}

// findRepos searches this Cast and the others that it knows. Among names that
// fit equally well, the repos of the user are first, then those they
// bookmarked or whose owner they vouch for, then the rest of this Cast.
func (s *Server) findRepos(c *reqCtx, words string) ([]ui.RepoRow, []dbq.SearchCastPeopleRow, error) {
	me := c.sess.User.ID
	here, err := s.Repos.Search(c.ctx(), c.actor(), words)
	if err != nil {
		return nil, nil, err
	}
	there, people, err := s.Casts.Search(c.ctx(), me, words)
	if err != nil {
		return nil, nil, err
	}
	type ranked struct {
		ui.RepoRow
		fit, far int64
	}
	var all []ranked
	for _, r := range here {
		far := int64(2)
		if r.Repo.OwnerID == me {
			far = 0
		} else if r.Close {
			far = 1
		}
		all = append(all, ranked{ui.RepoRow{Owner: r.Owner, Repo: r.Repo}, r.Fit, far})
	}
	for _, r := range there {
		far := int64(3)
		if r.Close {
			far = 1
		}
		all = append(all, ranked{ui.RepoRow{Owner: r.Owner + "@" + r.Host, Repo: dbq.Repo{Name: r.Name, Description: r.Description, CreatedAt: r.CreatedAt, PushedAt: r.PushedAt}, Cast: r.Host}, r.Fit, far})
	}
	slices.SortStableFunc(all, func(a, b ranked) int { return cmp.Or(cmp.Compare(a.fit, b.fit), cmp.Compare(a.far, b.far)) })
	out := make([]ui.RepoRow, len(all))
	for i, r := range all {
		out[i] = r.RepoRow
	}
	return out, people, nil
}

// apiNote takes notes from other Casts. They are signed, so they need no token.
func (s *Server) apiNote(c *reqCtx) error {
	sig, err := base64.StdEncoding.DecodeString(c.r.Header.Get(casts.SignatureHeader))
	if err != nil {
		return fail.Invalid("The signature cannot be read.")
	}
	b, err := io.ReadAll(io.LimitReader(c.r.Body, maxForm))
	if err != nil {
		return err
	}
	answer, err := s.Casts.Receive(c.ctx(), b, sig)
	if err != nil {
		return err
	}
	return ok(c, answer)
}

func (s *Server) apiNews(c *reqCtx) error {
	if !s.Settings.Get().Federated() {
		return fail.ErrNotFound
	}
	about := c.r.URL.Query()["about"]
	if len(about) > casts.MaxAbout {
		return fail.Invalidf("Ask about up to %d at a time.", casts.MaxAbout)
	}
	n, err := s.Casts.Tell(c.ctx(), s.site(), about)
	if err != nil {
		return err
	}
	return ok(c, n)
}

func (s *Server) adminCasts(c *reqCtx) error {
	list, err := s.Casts.List(c.ctx())
	if err != nil {
		return err
	}
	keys, err := s.Casts.NewKeys(c.ctx())
	if err != nil {
		return err
	}
	return s.renderAdmin(c, "/casts", "Other Casts", ui.AdminCasts(s.Settings.Get(), list, keys))
}

func (s *Server) adminCastsAction(c *reqCtx) error {
	v := c.r.PostFormValue
	const back = "/-/admin/casts"
	switch c.r.PathValue("action") {
	case "mode":
		now := s.Settings.Get()
		// Without a choice of its own it goes along with the other one.
		if on := v("tangled") != ""; now.Tangled != "" || on != now.OnTangled() {
			now.Tangled = map[bool]string{true: "on", false: "off"}[on]
		}
		if now.Federation = v("federation"); now.Federation == "" {
			now.Federation = settings.NoCasts
		}
		return c.then(s.Accounts.SaveSettings(c.ctx(), c.sess, now), back)
	case "add":
		return c.then(s.Casts.Set(c.ctx(), s.Accounts, c.sess, v("host"), v("state")), back+"#list")
	case "key":
		return c.then(s.Casts.AcceptKey(c.ctx(), s.Accounts, c.sess, v("host")), back)
	case "forget":
		return c.then(s.Casts.Forget(c.ctx(), s.Accounts, c.sess, v("host")), back+"#list")
	}
	return fail.ErrNotFound
}
