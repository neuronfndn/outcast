package httpd

import (
	"cmp"
	"net"
	"net/http"
	"strings"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/starter"
)

func (s *Server) repoRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /{owner}/{repo}/info/refs", s.git(func(r *http.Request) string { return r.URL.Query().Get("service") }, s.gitRefs))
	for _, svc := range []repo.Service{repo.UploadPack, repo.ReceivePack} {
		m.HandleFunc("POST /{owner}/{repo}/"+string(svc), s.git(func(*http.Request) string { return string(svc) }, s.gitService))
	}
	m.HandleFunc("GET /{$}", s.page(s.home))
	m.HandleFunc("GET /{owner}", s.page(s.profilePage))
	m.HandleFunc("GET /{owner}/{repo}", s.gitPage(repo.Read, s.repoPage))
	m.HandleFunc("GET /{owner}/{repo}/tree/{rest...}", s.gitPage(repo.Read, s.repoPage))
	m.HandleFunc("GET /{owner}/{repo}/commits/{branch...}", s.gitPage(repo.Read, s.repoCommits))
	m.HandleFunc("GET /{owner}/{repo}/commit/{oid}", s.gitPage(repo.Read, s.repoCommit))
	m.HandleFunc("GET /{owner}/{repo}/search", s.gitPage(repo.Read, s.repoSearch))
	m.HandleFunc("GET /{owner}/{repo}/branches", s.gitPage(repo.Read, s.repoBranches))
	m.HandleFunc("GET /{owner}/{repo}/fork", s.page(s.repo(repo.Read, s.forkNew)))
	m.HandleFunc("POST /{owner}/{repo}/fork", s.page(s.repo(repo.Read, s.forkCreate)))
	m.HandleFunc("POST /{owner}/{repo}/bookmark", s.page(s.repo(repo.Read, s.bookmark)))
	m.HandleFunc("POST /{owner}/{repo}/watch", s.page(s.repo(repo.Read, s.watch)))
	m.HandleFunc("POST /{owner}/{repo}/report", s.page(s.repo(repo.Read, s.reportRepo)))
	m.HandleFunc("GET /{owner}/{repo}/settings", s.page(s.repo(repo.Own, s.repoSettings)))
	m.HandleFunc("POST /{owner}/{repo}/settings/{action}", s.page(s.repo(repo.Own, s.repoAction)))
	s.pullRoutes(m)
	s.releaseRoutes(m)
	s.advisoryRoutes(m)
	s.webhookRoutes(m)
	m.HandleFunc("/", s.page(func(*reqCtx) error { return fail.ErrNotFound }))
}

func (c *reqCtx) actor() repo.Actor {
	if c.api != nil {
		return c.api.Actor
	}
	if c.sess == nil || c.sess.Recovery {
		return repo.Actor{}
	}
	return repo.Actor{UserID: c.sess.User.ID, Username: c.sess.User.Username}
}

// repo resolves the repo in the path and checks access to it.
func (s *Server) repo(need repo.Access, h func(c *reqCtx, r *repo.Repo) error) handler {
	return func(c *reqCtx) error {
		r, err := s.Repos.Find(c.ctx(), c.actor(), c.r.PathValue("owner"), c.r.PathValue("repo"), need)
		if err != nil {
			return err
		}
		return h(c, r)
	}
}

func (s *Server) clone(r *repo.Repo) ui.CloneURLs { return s.cloneOf(r.Path()) }

// cloneOf has the addresses of a repo, given by its full name.
func (s *Server) cloneOf(path string) ui.CloneURLs {
	host := s.Config.Host()
	u := ui.CloneURLs{HTTP: s.Config.PublicURL + "/" + path + ".git"}
	if port := s.Config.SSHPort(); port == "22" {
		u.SSH = "git@" + host + ":" + path + ".git"
	} else {
		u.SSH = "ssh://git@" + net.JoinHostPort(host, port) + "/" + path + ".git"
	}
	return u
}

// allRepos leads to the list, which is a tab of the profile.
func (s *Server) allRepos(c *reqCtx) error {
	return c.redirect("/" + c.sess.User.Username + "?tab=repos")
}

func (s *Server) bookmarks(c *reqCtx) error {
	list, err := s.savedRepos(c, 2*repo.MaxBookmarks)
	if err != nil {
		return err
	}
	return s.render(c, "Bookmarks", ui.Bookmarks(list))
}

func (s *Server) bookmark(c *reqCtx, r *repo.Repo) error {
	if c.actor().Anonymous() {
		return c.redirect("/-/login")
	}
	if !s.limits.write.Allow(c.actor().UserID) {
		return fail.ErrBusy
	}
	back := refererPath(c.r)
	if back == "/" {
		back = "/" + r.Path()
	}
	return c.then(s.Repos.SetBookmark(c.ctx(), c.actor(), r, c.r.PostFormValue("on") == "1"), back)
}

func (s *Server) repoNew(c *reqCtx) error {
	owners, err := s.owners(c)
	if err != nil {
		return err
	}
	return s.render(c, "New repo", ui.RepoNew(owners, c.r.URL.Query().Get("owner")))
}

// owners are the names that the user can create repos under.
func (s *Server) owners(c *reqCtx) ([]string, error) {
	out := []string{c.sess.User.Username}
	orgs, err := s.Orgs.Of(c.ctx(), c.sess.User.ID)
	for _, o := range orgs {
		if o.AcceptedAt != nil && repo.Access(o.Role) == repo.Own {
			out = append(out, o.Username)
		}
	}
	return out, err
}

// newOwner is who a new repo will belong to.
func (s *Server) newOwner(c *reqCtx) (dbq.User, error) {
	name := c.r.PostFormValue("owner")
	if name == "" || name == c.sess.User.Username {
		return c.sess.User, nil
	}
	return s.Orgs.Owned(c.ctx(), c.sess.User.ID, name)
}

func (s *Server) repoCreate(c *reqCtx) error {
	owner, err := s.newOwner(c)
	if err != nil {
		return err
	}
	v := c.r.PostFormValue
	err = s.Repos.Create(c.ctx(), c.actor(), owner, repo.NewRepo{
		Name: v("name"), About: v("description"), Private: v("visibility") != "public", Host: s.Config.Host(),
		Start: starter.Options{README: v("readme") != "", Ignore: v("ignore"), License: v("license")},
	})
	return c.then(err, "/"+owner.Username+"/"+v("name"))
}

func (s *Server) importNew(c *reqCtx) error {
	if !s.Settings.Get().Imports {
		return fail.ErrNotFound
	}
	owners, err := s.owners(c)
	if err != nil {
		return err
	}
	return s.render(c, "Import a repo", ui.RepoImport(owners, c.r.URL.Query().Get("owner")))
}

func (s *Server) importCreate(c *reqCtx) error {
	owner, err := s.newOwner(c)
	if err != nil {
		return err
	}
	v := c.r.PostFormValue
	return c.then(s.Repos.Import(c.ctx(), c.sess.User.ID, owner, v("name"), v("visibility") != "public", v("address")), "/"+owner.Username+"/"+v("name"))
}

func (s *Server) forkNew(c *reqCtx, r *repo.Repo) error {
	if !s.Settings.Get().Forks {
		return fail.ErrNotFound
	}
	if c.actor().Anonymous() {
		return c.redirect("/-/login")
	}
	owners, err := s.owners(c)
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabCode, "Fork "+r.Path(), ui.RepoFork(r, owners))
}

func (s *Server) forkCreate(c *reqCtx, r *repo.Repo) error {
	if c.actor().Anonymous() {
		return c.redirect("/-/login")
	}
	owner, err := s.newOwner(c)
	if err != nil {
		return err
	}
	if !s.limits.write.Allow(c.sess.User.ID) {
		return fail.ErrBusy
	}
	v := c.r.PostFormValue
	return c.then(s.Repos.Fork(c.ctx(), c.actor(), r, owner, v("name"), v("visibility") != "public"), "/"+owner.Username+"/"+v("name"))
}

func (s *Server) repoPage(c *reqCtx, r *repo.Repo) error {
	v, err := s.Browse.Open(c.ctx(), r, strings.TrimSuffix(c.r.PathValue("rest"), "/"))
	if err != nil {
		return err
	}
	if len(v.Branches) == 0 {
		f, err := s.Repos.Fill(c.ctx(), r)
		if err != nil {
			return err
		}
		if f != nil {
			if f.State != "failed" {
				c.w.Header().Set("Refresh", "3")
			}
			return s.renderRepo(c, r, ui.TabCode, r.Path(), ui.RepoFilling(r, f))
		}
		return s.renderRepo(c, r, ui.TabCode, r.Path(), ui.RepoEmpty(r, s.clone(r)))
	}
	by, known, err := s.Pulls.Wrote(c.ctx(), r, v.Tip)
	if err != nil {
		return err
	}
	watched := false
	if a := c.actor(); !a.Anonymous() {
		if watched, err = s.Inbox.Watches(c.ctx(), a.UserID, r); err != nil {
			return err
		}
	}
	checks, err := s.Pulls.CheckStates(c.ctx(), r.ID, v.Tip.OID)
	if err != nil {
		return err
	}
	latest := ui.Latest{Commit: v.Tip, By: by, Known: known, Checks: checks[v.Tip.OID]}
	title := r.Path()
	if v.Path != "" {
		title = strings.ToValidUTF8(v.Path, "\uFFFD") + " · " + title
	}
	view := c.r.URL.Query().Get("view")
	if v.Line, err = count(c.r.URL.Query().Get("line")); err != nil {
		return err
	}
	if view == "blame" {
		lines, err := s.Browse.Blame(c.ctx(), r, v)
		if err != nil {
			return err
		}
		return s.renderNav(c, ui.RepoNav{Repo: r, Tab: ui.TabCode, Clone: s.clone(r), Fill: true, Branch: v.Branch.Name}, "Blame · "+title, ui.RepoCode(r, watched, v, latest, view, lines))
	}
	source := view == "code"
	if f := v.File; f != nil && f.Text != "" && (f.HTML == "" || source) {
		s.allowInlineStyles(c)
	}
	return s.renderNav(c, ui.RepoNav{Repo: r, Tab: ui.TabCode, Clone: s.clone(r), Fill: true, Branch: v.Branch.Name}, title, ui.RepoCode(r, watched, v, latest, view, nil))
}

func (s *Server) repoCommits(c *reqCtx, r *repo.Repo) error {
	page, err := count(c.r.URL.Query().Get("page"))
	if err != nil {
		return err
	}
	l, err := s.Browse.Log(c.ctx(), r, c.r.PathValue("branch"), page)
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabCode, r.Path()+" commits", ui.RepoCommits(r, l))
}

func (s *Server) repoCommit(c *reqCtx, r *repo.Repo) error {
	x, err := s.Browse.Commit(c.ctx(), r, c.r.PathValue("oid"))
	if err != nil {
		return err
	}
	checks, err := s.Pulls.ChecksOf(c.ctx(), r.ID, x.OID)
	if err != nil {
		return err
	}
	s.allowInlineStyles(c)
	return s.renderRepo(c, r, ui.TabCode, x.Subject()+" · "+r.Path(), ui.RepoCommit(r, x, nil, checks))
}

func (s *Server) repoBranches(c *reqCtx, r *repo.Repo) error {
	tips, total, err := s.Browse.Branches(c.ctx(), r)
	if err != nil {
		return err
	}
	rules, err := s.Repos.Rules(c.ctx(), r.ID)
	if err != nil {
		return err
	}
	open, err := s.Pulls.List(c.ctx(), r, pull.Filter{Open: true})
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabBranches, r.Path()+" branches", ui.RepoBranches(r, ui.BranchRows(tips, rules, open), total, !c.actor().Anonymous()))
}

func (s *Server) repoSearch(c *reqCtx, r *repo.Repo) error {
	q := c.r.URL.Query()
	f, err := s.Browse.Search(c.ctx(), r, q.Get("branch"), q.Get("q"))
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabCode, "Search · "+r.Path(), ui.RepoSearch(r, f))
}

// search finds repos and people. It is for people with an account, because who
// else has one is not for everyone to know.
func (s *Server) search(c *reqCtx) error {
	words, err := browse.Words(c.r.URL.Query().Get("q"))
	if err != nil {
		return err
	}
	if at := cmp.Or(s.Tangled.Find(words), s.Casts.Find(words)); at != "" {
		return c.redirect(at)
	}
	in := c.r.URL.Query().Get("in")
	res := ui.SearchView{Words: words, People: in == "people", Tangled: s.Tangled.On()}
	if in == "tangled" && res.Tangled {
		// Only when they ask for it, as this tells Tangled the words.
		res.InTangled = true
		if words != "" {
			if err := s.searchTangled(c, &res); err != nil {
				return err
			}
		}
	} else if words != "" {
		if res.Repos, res.Others, err = s.findRepos(c, words); err != nil {
			return err
		}
		if res.Users, err = s.Profiles.Search(c.ctx(), words); err != nil {
			return err
		}
	}
	return s.render(c, "Search", ui.Search(res))
}

// gitPage wraps repo pages that can start Git processes.
func (s *Server) gitPage(need repo.Access, h func(*reqCtx, *repo.Repo) error) http.HandlerFunc {
	return s.page(s.repo(need, func(c *reqCtx, r *repo.Repo) error {
		// After the access check, so that being limited reveals nothing.
		return s.limit(s.limits.compare, func(c *reqCtx) error { return h(c, r) })(c)
	}))
}

// renderRepo puts a page into the frame of its repo.
func (s *Server) renderRepo(c *reqCtx, r *repo.Repo, tab ui.Tab, title string, body templ.Component) error {
	return s.renderNav(c, ui.RepoNav{Repo: r, Tab: tab, Clone: s.clone(r)}, title, body)
}

func (s *Server) renderNav(c *reqCtx, n ui.RepoNav, title string, body templ.Component) error {
	names, err := s.Repos.Names(c.ctx(), c.actor(), n.Repo.ParentID)
	if err != nil {
		return err
	}
	n.Parent = names[n.Repo.ParentID]
	if n.Parent == "" {
		far, err := s.Repos.FarOf(c.ctx(), n.Repo)
		if err != nil {
			return err
		}
		if far != nil {
			n.Parent = far.Owner + "@" + far.Host + "/" + far.Name
		}
	}
	if n.Bookmarked, err = s.Repos.Bookmarked(c.ctx(), c.actor(), n.Repo); err != nil {
		return err
	}
	if n.Distrust, err = s.Profiles.Warning(c.ctx(), c.actor(), n.Repo.OwnerID); err != nil {
		return err
	}
	if n.Reports, err = s.Advisories.Waiting(c.ctx(), n.Repo); err != nil {
		return err
	}
	return s.write(c, http.StatusOK, title, func(p ui.Page) templ.Component { return ui.RepoShell(p, n, body) })
}

func (s *Server) repoSettings(c *reqCtx, r *repo.Repo) error {
	list, err := s.Repos.Collaborators(c.ctx(), r)
	if err != nil {
		return err
	}
	rules, err := s.Repos.Rules(c.ctx(), r.ID)
	if err != nil {
		return err
	}
	hooks, err := s.Webhooks.List(c.ctx(), r)
	if err != nil {
		return err
	}
	blocks, err := s.Casts.Blocks(c.ctx(), r.OwnerID)
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabSettings, r.Path()+" settings", ui.RepoSettings(r, list, rules, hooks, s.Settings.Get().Federated() && r.Private == 0, blocks))
}

func (s *Server) repoAction(c *reqCtx, r *repo.Repo) error {
	if !s.limits.write.Allow(c.actor().UserID) {
		return fail.ErrBusy
	}
	back := "/" + r.Path() + "/settings"
	v := c.r.PostFormValue
	switch c.r.PathValue("action") {
	case "rename":
		return c.then(s.Repos.Rename(c.ctx(), r, v("name")), "/"+r.Owner+"/"+v("name")+"/settings")
	case "description":
		return c.then(s.Repos.SetDescription(c.ctx(), r, v("description")), back)
	case "visibility":
		return c.then(s.Repos.SetPrivate(c.ctx(), r, v("visibility") != "public"), back)
	case "bots":
		return c.then(s.Repos.SetBotsMerge(c.ctx(), r, v("merge") != ""), back+"#bots")
	case "guests":
		return c.then(s.Repos.SetGuests(c.ctx(), r, v("on") != ""), back+"#casts")
	case "block-guest", "unblock-guest":
		return c.then(s.Casts.SetBlock(c.ctx(), r, v("who"), c.r.PathValue("action") == "block-guest"), back+"#casts")
	case "secrets":
		return c.then(s.Repos.SetSecrets(c.ctx(), r, v("secrets")), back+"#secrets")
	case "collaborators":
		return c.then(s.Repos.SetCollaborator(c.ctx(), r, v("username"), v("access") == "write"), back+"#collaborators")
	case "remove-collaborator":
		return c.then(s.Repos.RemoveCollaborator(c.ctx(), r, v("user_id")), back+"#collaborators")
	case "review-rule":
		n, err := count(v("approvals"))
		if err != nil {
			return fail.Invalid("Choose between 0 and 10 approvals.")
		}
		return c.then(s.Repos.SetRule(c.ctx(), r, v("branch"), n, v("checks")), back+"#branches")
	case "remove-review-rule":
		return c.then(s.Repos.RemoveRule(c.ctx(), r, v("branch")), back+"#branches")
	case "retry":
		return c.then(s.Repos.RetryFill(c.ctx(), r), "/"+r.Path())
	case "delete":
		if v("confirm") != r.Name {
			return fail.Invalid("Type the name of the repo to delete it.")
		}
		return c.then(s.Repos.Delete(c.ctx(), c.actor(), r), "/")
	}
	return fail.ErrNotFound
}

func (s *Server) adminRepos(c *reqCtx) error {
	f := adminFilter(c)
	list, err := s.Repos.AdminList(c.ctx(), f.Search, f.Only, c.r.URL.Query().Get("after"), pageSize)
	if err != nil {
		return err
	}
	if len(list) == pageSize && f.Only != "largest" { // the top is what matters there
		f.Next = list[len(list)-1].Repo.ID
	}
	return s.renderAdmin(c, "/repos", "Repos", ui.AdminRepos(list, f))
}

func (s *Server) adminRepoAction(c *reqCtx) error {
	var err error
	rid := c.r.PathValue("id")
	switch c.r.PathValue("action") {
	case "disable":
		err = s.Repos.SetDisabled(c.ctx(), c.sess, rid, true)
	case "enable":
		err = s.Repos.SetDisabled(c.ctx(), c.sess, rid, false)
	case "delete":
		err = s.Repos.AdminDelete(c.ctx(), c.sess, rid)
	default:
		return fail.ErrNotFound
	}
	return c.then(err, "/-/admin/repos")
}
