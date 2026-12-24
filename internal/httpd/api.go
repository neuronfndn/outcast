package httpd

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/release"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/version"
	"github.com/neuronfndn/outcast/internal/wire"
)

// The JSON API. It never looks at cookies, so no other site can use the
// sign-in of a visitor, and it goes through the same services as the pages.
// docs/api.md describes it.

const apiBase = "/-/api/v1"

// caller is who uses the API, with what the token may do.
type caller struct {
	repo.Actor
	Scope string
	Bot   bool
}

// Kinds of requests, by what the token has to allow.
type apiNeed int

const (
	toRead   apiNeed = iota
	toReport         // checks
	toWrite
	toDecide // approve and merge
)

const (
	errScopeWrite  = fail.Invalid("This token can only read. Make one that can write.")
	errScopeDecide = fail.Invalid("This token cannot approve or merge. Make one that can, or do it on the website.")
)

func (a caller) may(need apiNeed) error {
	switch {
	case need == toRead:
	case a.Anonymous():
		return errNoToken
	case need == toReport && a.Checks:
	case a.ReadOnly:
		return errScopeWrite
	case need == toDecide && a.Scope != account.ScopeMerge:
		return errScopeDecide
	}
	return nil
}

var errNoToken = errors.New("no valid access token")

func (s *Server) apiRoutes(m *http.ServeMux) {
	at := func(method, path string, need apiNeed, h handler) {
		m.HandleFunc(method+" "+apiBase+path, s.rest(need, h))
	}
	in := func(method, path string, need apiNeed, access repo.Access, h func(c *reqCtx, r *repo.Repo) error) {
		at(method, "/repos/{owner}/{repo}"+path, need, s.repo(access, h))
	}
	at("GET", "/user", toRead, s.apiUser)
	at("GET", "/repos", toRead, s.apiRepos)
	at("GET", "/cast", toRead, s.apiCast)
	at("GET", "/directory", toRead, s.apiDirectory)
	at("GET", "/users/{name}", toRead, s.apiProfile)
	at("GET", "/news", toRead, s.apiNews)
	at("POST", "/notes", toRead, s.apiNote)
	in("GET", "", toRead, repo.Read, s.apiRepo)
	in("GET", "/branches", toRead, repo.Read, s.apiBranches)
	in("GET", "/files", toRead, repo.Read, s.apiFiles)
	in("GET", "/files/{rest...}", toRead, repo.Read, s.apiFiles)
	in("GET", "/commits", toRead, repo.Read, s.apiCommits)
	in("GET", "/commits/{oid}", toRead, repo.Read, s.apiCommit)
	in("GET", "/commits/{oid}/checks", toRead, repo.Read, s.apiChecks)
	in("POST", "/commits/{oid}/checks", toReport, repo.Read, s.apiCheckSet) // the service wants write access
	in("GET", "/pulls", toRead, repo.Read, s.apiPulls)
	in("POST", "/pulls", toWrite, repo.Read, s.apiPullOpen)
	in("GET", "/pulls/{number}", toRead, repo.Read, s.apiPull)
	in("PATCH", "/pulls/{number}", toWrite, repo.Read, s.apiPullEdit)
	in("GET", "/pulls/{number}/files", toRead, repo.Read, s.apiPullFiles)
	in("GET", "/pulls/{number}/commits/{oid}", toRead, repo.Read, s.apiPullCommit)
	in("GET", "/stacks", toRead, repo.Read, s.apiStacks)
	in("GET", "/blame/{rest...}", toRead, repo.Read, s.costly(s.apiBlame))
	in("GET", "/search", toRead, repo.Read, s.costly(s.apiSearch))
	in("GET", "/advisories", toRead, repo.Read, s.apiAdvisories)
	in("GET", "/advisories/{id}", toRead, repo.Read, s.apiAdvisory)
	in("POST", "/pulls/{number}/comments", toWrite, repo.Read, s.apiComment)
	in("POST", "/pulls/{number}/reviews", toWrite, repo.Read, s.apiReview)
	in("POST", "/pulls/{number}/merge", toDecide, repo.Write, s.apiMerge)
	in("GET", "/releases", toRead, repo.Read, s.apiReleases)
	in("POST", "/releases", toWrite, repo.Write, s.apiReleaseNew)
	in("GET", "/releases/{id}", toRead, repo.Read, s.apiRelease)
	in("GET", "/releases/{id}/files/{file}/{name}", toRead, repo.Read, s.releaseFile)
	m.HandleFunc("POST "+apiBase+"/repos/{owner}/{repo}/releases/{id}/files", s.restRaw(toWrite, s.repo(repo.Write, s.apiReleaseFile)))
	m.HandleFunc(apiBase+"/", s.rest(toRead, func(*reqCtx) error { return fail.ErrNotFound }))
}

// rest wraps a handler of the API and reads what was sent.
func (s *Server) rest(need apiNeed, h handler) http.HandlerFunc {
	return s.restRaw(need, func(c *reqCtx) error {
		if err := readForm(c); err != nil {
			return err
		}
		return h(c)
	})
}

// restRaw leaves the body to h.
func (s *Server) restRaw(need apiNeed, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sw := &startWriter{ResponseWriter: w}
		c := &reqCtx{w: sw, r: r}
		err := s.identify(c)
		if err == nil {
			err = c.api.may(need)
		}
		if err == nil {
			err = h(c)
		}
		if err == nil {
			return
		}
		if sw.started {
			panic(http.ErrAbortHandler) // cut it off, so that nobody takes half for all
		}
		s.apiError(c, err)
	}
}

func (s *Server) apiError(c *reqCtx, err error) {
	var inv fail.Invalid
	status, msg := http.StatusInternalServerError, "Something went wrong."
	switch {
	case errors.Is(err, errNoToken):
		c.w.Header().Set("WWW-Authenticate", `Bearer realm="Outcast"`)
		status, msg = http.StatusUnauthorized, "Send a valid access token."
	case errors.Is(err, errScopeWrite), errors.Is(err, errScopeDecide):
		status, msg = http.StatusForbidden, err.Error()
	case errors.As(err, &inv):
		status, msg = http.StatusUnprocessableEntity, inv.Error()
	case errors.Is(err, fail.ErrNotFound):
		status, msg = http.StatusNotFound, "Not found."
	case errors.Is(err, fail.ErrForbidden):
		status, msg = http.StatusForbidden, "You do not have permission to do that."
	case errors.Is(err, fail.ErrBusy):
		c.w.Header().Set("Retry-After", "10")
		status, msg = http.StatusTooManyRequests, "Too many requests. Wait a moment and try again."
	default:
		if c.ctx().Err() != nil {
			return // the client left
		}
		s.Log.Error("api request failed", "route", c.r.Pattern, "err", err)
	}
	for _, h := range []string{"Content-Disposition", "ETag"} {
		c.w.Header().Del(h)
	}
	writeJSON(c.w, status, map[string]string{"error": msg})
}

// identify finds out whose token this is. With Basic, the username can name
// one of their bots, as in Git.
func (s *Server) identify(c *reqCtx) error {
	c.api = &caller{}
	name, secret, ok := c.r.BasicAuth()
	if auth := c.r.Header.Get("Authorization"); !ok && auth != "" {
		kind, rest, _ := strings.Cut(auth, " ")
		if !strings.EqualFold(kind, "Bearer") {
			return errNoToken
		}
		secret = strings.TrimSpace(rest)
	} else if auth == "" {
		if !s.limits.apiOpen.Allow(s.clientKey(c.r)) {
			return fail.ErrBusy
		}
		return nil
	}
	u, scope, err := s.Accounts.UserForToken(c.ctx(), secret)
	if errors.Is(err, fail.ErrNotFound) {
		if !s.limits.badToken.Allow(s.clientKey(c.r)) {
			return fail.ErrBusy
		}
		return errNoToken
	} else if err != nil {
		return err
	}
	// The limits are those of the person, also for what their bots do.
	if !s.limits.api.Allow(u.ID) || c.r.Method != http.MethodGet && c.r.Method != http.MethodHead && !s.limits.write.Allow(u.ID) {
		return fail.ErrBusy
	}
	owner := u.ID
	if u, err = s.Accounts.ActAs(c.ctx(), u, name); err != nil {
		return err
	}
	c.api = &caller{Actor: tokenActor(u, scope), Scope: scope, Bot: u.ID != owner}
	return nil
}

// body reads the JSON of a request. A field that means nothing here is a
// mistake that its sender wants to hear about.
func body[T any](c *reqCtx) (v T, err error) {
	d := json.NewDecoder(c.r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return v, fail.Invalidf("The field %s does not exist.", field)
		}
		return v, fail.Invalid("Send a JSON object as the docs show.")
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return v, fail.Invalid("Send one JSON object.")
	}
	return v, nil
}

func (s *Server) site() wire.Site { return wire.Site(s.Config.PublicURL) }

func ok(c *reqCtx, v any) error { return writeJSON(c.w, http.StatusOK, v) }

func (s *Server) apiUser(c *reqCtx) error {
	if c.api.Anonymous() {
		return errNoToken
	}
	return ok(c, map[string]any{"username": c.api.Username, "bot": c.api.Bot, "scope": c.api.Scope})
}

func (s *Server) apiRepos(c *reqCtx) error {
	if c.api.Anonymous() {
		return errNoToken
	}
	rows, err := s.Repos.ListFor(c.ctx(), c.api.UserID)
	if err != nil {
		return err
	}
	out := []wire.Repo{}
	for _, r := range rows {
		out = append(out, s.site().Repo(r.Repo, r.Owner))
	}
	return ok(c, map[string]any{"repos": out})
}

// apiCast tells other Casts, and anyone else, what this is.
func (s *Server) apiCast(c *reqCtx) error {
	return ok(c, wire.Cast{Name: s.Settings.Get().Name, URL: s.Config.PublicURL, Version: version.String()})
}

const directoryPage = 500

// apiDirectory lists what everyone may see, so that other Casts can search it.
// It has nothing that visitors without an account cannot find out.
func (s *Server) apiDirectory(c *reqCtx) error {
	if !s.Settings.Get().Federated() {
		return fail.ErrNotFound
	}
	page, err := count(c.r.URL.Query().Get("page"))
	if err != nil {
		return err
	}
	rows, err := s.Casts.Directory(c.ctx(), directoryPage+1, (max(page, 1)-1)*directoryPage)
	if err != nil {
		return err
	}
	out := wire.Directory{Repos: []wire.Repo{}, People: []wire.Owner{}, More: len(rows) > directoryPage}
	seen := map[string]bool{}
	for _, r := range rows[:min(len(rows), directoryPage)] {
		out.Repos = append(out.Repos, s.site().Repo(r.Repo, r.Owner))
		if !seen[r.Owner] {
			seen[r.Owner] = true
			out.People = append(out.People, wire.Owner{Username: r.Owner, Kind: r.OwnerKind, Bio: r.OwnerBio})
		}
	}
	return ok(c, out)
}

func (s *Server) apiProfile(c *reqCtx) error {
	p, err := s.Profiles.Find(c.ctx(), c.actor(), c.r.PathValue("name"))
	if err != nil {
		return err
	}
	out := wire.User{
		Owner: wire.Owner{Username: p.Username, Kind: p.Kind, Bio: p.Bio}, RunBy: p.BotOf, Pronouns: p.Pronouns, Location: p.Location,
		Links: []string{}, Vouches: p.Vouches, URL: s.Config.PublicURL + "/" + p.Username, CreatedAt: wire.Time(p.CreatedAt), Repos: []wire.Repo{},
	}
	if p.Avatar != "" {
		out.Avatar = s.Config.PublicURL + "/-/avatars/" + p.Avatar
	}
	for _, l := range profile.Links(p.User) {
		out.Links = append(out.Links, l.URL)
	}
	for _, r := range p.Repos {
		out.Repos = append(out.Repos, s.site().Repo(r, p.Username))
	}
	return ok(c, out)
}

func (s *Server) apiRepo(c *reqCtx, r *repo.Repo) error {
	branch, _, err := s.Repos.DefaultBranch(c.ctx(), r.ID)
	if err != nil {
		return err
	}
	u := s.clone(r)
	return ok(c, wire.FullRepo{Repo: s.site().Repo(r.Repo, r.Owner), DefaultBranch: branch, Access: map[repo.Access]string{repo.Read: "read", repo.Write: "write", repo.Own: "own"}[r.Access], Guests: s.Casts.TakesGuests(r), CloneHTTP: u.HTTP, CloneSSH: u.SSH})
}

func (s *Server) apiBranches(c *reqCtx, r *repo.Repo) error {
	tips, total, err := s.Browse.Branches(c.ctx(), r)
	if err != nil {
		return err
	}
	rules, err := s.Repos.Rules(c.ctx(), r.ID)
	if err != nil {
		return err
	}
	out := wire.Branches{Branches: []wire.Branch{}, More: total > len(tips)}
	for _, t := range tips {
		b := wire.Branch{Name: t.Name, Commit: t.Branch.OID, Default: t.Default, Protected: repo.Guarded(rules, t.Name)}
		if t.Commit.OID != "" {
			x := s.commitJSON(r, t.Commit)
			b.Latest = &x
		}
		out.Branches = append(out.Branches, b)
	}
	return ok(c, out)
}

var kinds = map[browse.Kind]string{browse.File: "file", browse.Folder: "folder", browse.Link: "link", browse.Submodule: "submodule"}

func contentJSON(f *browse.Content) wire.Content {
	out := wire.Content{Size: &f.Size, Binary: f.Binary, TooLarge: f.TooLarge}
	if !f.Binary && !f.TooLarge {
		out.Text = &f.Text
	}
	return out
}

func (s *Server) apiFiles(c *reqCtx, r *repo.Repo) error {
	v, err := s.Browse.Open(c.ctx(), r, c.r.PathValue("rest"))
	if err != nil {
		return err
	}
	out := wire.Files{Branch: v.Branch.Name, Commit: v.Branch.OID, Path: v.Path, Kind: "folder"}
	if f := v.File; !v.Folder && v.Path != "" && f != nil {
		out.Kind, out.Content = kinds[f.Kind], contentJSON(f)
	} else {
		list := []wire.Entry{}
		for _, e := range v.Entries {
			if e.Hidden == 0 {
				list = append(list, wire.Entry{Name: e.Name, Path: e.Path, Kind: kinds[e.Kind]})
			}
		}
		out.Entries = &list
	}
	if c.r.URL.Query().Get("around") == "" || v.Branch.Name == "" {
		return ok(c, out)
	}
	checks, err := s.Pulls.CheckStates(c.ctx(), r.ID, v.Tip.OID)
	if err != nil {
		return err
	}
	tip := s.commitJSON(r, v.Tip)
	out.Around = &wire.Around{Branches: []string{}, Tree: []wire.Entry{}, Latest: &tip, Checks: checks[v.Tip.OID]}
	for _, b := range v.Branches[:min(len(v.Branches), 100)] {
		out.Around.Branches = append(out.Around.Branches, b.Name)
	}
	for _, e := range v.Rows {
		out.Around.Tree = append(out.Around.Tree, wire.Entry{Name: e.Name, Path: e.Path, Kind: kinds[e.Kind], Depth: e.Depth, Open: e.Open, More: e.Hidden})
	}
	if v.Folder && v.File != nil {
		out.Around.Readme = &wire.Readme{Path: v.File.Path, Content: contentJSON(v.File)}
	}
	return ok(c, out)
}

func (s *Server) commitJSON(r *repo.Repo, x gitobj.Commit) wire.Commit {
	out := wire.Commit{ID: x.OID, Message: strings.ToValidUTF8(x.Message, "\uFFFD"), Author: strings.ToValidUTF8(x.AuthorName(), "\uFFFD"), Parents: []string{}, URL: s.Config.PublicURL + "/" + r.Path() + "/commit/" + x.OID}
	for _, h := range x.Headers {
		if h.Key == "parent" {
			out.Parents = append(out.Parents, h.Value)
		}
	}
	if t := x.When(); !t.IsZero() {
		at := wire.Time(t.Unix())
		out.CreatedAt = &at
	}
	return out
}

func (s *Server) apiCommits(c *reqCtx, r *repo.Repo) error {
	q := c.r.URL.Query()
	page, err := count(q.Get("page"))
	if err != nil {
		return err
	}
	branch := q.Get("branch")
	if branch == "" {
		if branch, _, err = s.Repos.DefaultBranch(c.ctx(), r.ID); err != nil {
			return err
		} else if branch == "" {
			return ok(c, map[string]any{"commits": []wire.Commit{}, "more": false})
		}
	}
	l, err := s.Browse.Log(c.ctx(), r, branch, page)
	if err != nil {
		return err
	}
	out := []wire.Commit{}
	for _, x := range l.Commits {
		out = append(out, s.commitJSON(r, x))
	}
	return ok(c, map[string]any{"commits": out, "more": l.More})
}

func (s *Server) apiCommit(c *reqCtx, r *repo.Repo) error {
	x, err := s.Browse.Commit(c.ctx(), r, c.r.PathValue("oid"))
	if err != nil {
		return err
	}
	return ok(c, wire.FullCommit{Commit: s.commitJSON(r, x.Commit), Files: wire.NewFiles(x.Files), TooLarge: x.TooLarge})
}

func (s *Server) apiChecks(c *reqCtx, r *repo.Repo) error {
	oid := c.r.PathValue("oid")
	if err := s.Browse.Visible(c.ctx(), r, oid); err != nil {
		return err
	}
	list, err := s.Pulls.ChecksOf(c.ctx(), r.ID, oid)
	if err != nil {
		return err
	}
	return ok(c, map[string]any{"checks": wire.NewChecks(list)})
}

func (s *Server) apiCheckSet(c *reqCtx, r *repo.Repo) error {
	in, err := body[struct {
		Name    string `json:"name"`
		State   string `json:"state"`
		Summary string `json:"summary"`
		URL     string `json:"url"`
	}](c)
	if err != nil {
		return err
	}
	x, err := s.Pulls.SetCheck(c.ctx(), c.actor(), r, c.r.PathValue("oid"), pull.Report{Name: in.Name, State: in.State, Summary: in.Summary, URL: in.URL})
	if err != nil {
		return err
	}
	return ok(c, wire.NewCheck(*x))
}

func (s *Server) apiPulls(c *reqCtx, r *repo.Repo) error {
	q := c.r.URL.Query()
	before, err := count(q.Get("before"))
	if err != nil {
		return err
	}
	state := q.Get("state")
	if state != "" && state != "open" && state != "closed" {
		return fail.Invalid("The state is open or closed. Closed ones include those that were merged.")
	}
	list, err := s.Pulls.List(c.ctx(), r, pull.Filter{Open: state != "closed", Before: int64(before)})
	if err != nil {
		return err
	}
	out := wire.Pulls{Pulls: []wire.ListedPull{}, More: len(list) == pull.ListSize}
	for _, p := range list {
		out.Pulls = append(out.Pulls, wire.ListedPull{Number: p.Number, Title: p.Title, State: p.State, Author: p.AuthorName, Target: p.Target, Source: p.Source, Head: p.Head, Checks: p.Checks, Review: p.Review, Comments: p.Comments, StackPlace: p.StackPlace, StackSize: p.StackSize, URL: s.Config.PublicURL + pullURL(r, p.Number), UpdatedAt: wire.Time(p.UpdatedAt)})
	}
	return ok(c, out)
}

// sendPull answers with all of a push request.
func (s *Server) sendPull(c *reqCtx, r *repo.Repo, n int64, status int) error {
	v, err := s.Pulls.Get(c.ctx(), c.actor(), r, n)
	if err != nil {
		return err
	}
	name := func(id string) string { return v.People[id].Full() }
	out := wire.FullPull{
		Pull: s.site().Pull(r.Path(), v.Pull, v.Fork, name), Mergeable: v.State == pull.Open && v.Mergeable && len(v.Missing) == 0,
		Conflicts: append([]string{}, v.Conflicts...), Missing: append([]string{}, v.Missing...), Stack: []int64{},
		Commits: []wire.Commit{}, Checks: wire.NewChecks(v.Checks), Reviews: []wire.Review{}, Comments: []wire.Comment{},
	}
	for _, x := range v.Stack {
		out.Stack = append(out.Stack, x.Number)
	}
	for _, x := range v.Commits {
		out.Commits = append(out.Commits, s.commitJSON(r, x))
	}
	for i := range v.Items {
		switch it := &v.Items[i]; it.Type {
		case "comment":
			out.Comments = append(out.Comments, s.site().Comment(r.Path(), n, it, name))
		case "review":
			out.Reviews = append(out.Reviews, wire.NewReview(it, name))
		}
	}
	if c.r.URL.Query().Get("view") != "" {
		out.View = wire.NewPullView(v)
	}
	return writeJSON(c.w, status, out)
}

func (s *Server) apiPull(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	return s.sendPull(c, r, n, http.StatusOK)
}

func (s *Server) apiPullOpen(c *reqCtx, r *repo.Repo) error {
	in, err := body[struct {
		Source string `json:"source"`
		Target string `json:"target"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		Fork   string `json:"fork"`
		Stack  bool   `json:"stack"`
	}](c)
	if err != nil {
		return err
	}
	var n int64
	if in.Stack {
		n, err = s.Pulls.OpenStack(c.ctx(), c.actor(), r, in.Fork, in.Source, in.Target)
	} else {
		n, err = s.Pulls.Open(c.ctx(), c.actor(), r, in.Fork, in.Source, in.Target, in.Title, in.Body)
	}
	if err != nil {
		return err
	}
	return s.sendPull(c, r, n, http.StatusCreated)
}

func (s *Server) apiPullEdit(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	in, err := body[struct {
		Title  *string `json:"title"`
		Body   *string `json:"body"`
		Target *string `json:"target"`
		State  *string `json:"state"`
	}](c)
	if err != nil {
		return err
	}
	if in.State != nil && *in.State != "open" && *in.State != "closed" {
		return fail.Invalid("The state can be set to open or closed.")
	}
	p, err := s.Pulls.Brief(c.ctx(), r.ID, n)
	if err != nil {
		return err
	}
	if in.Title != nil || in.Body != nil || in.Target != nil {
		title, text, target := p.Title, p.Body, ""
		if in.Title != nil {
			title = *in.Title
		}
		if in.Body != nil {
			text = *in.Body
		}
		if in.Target != nil {
			target = *in.Target
		}
		if err := s.Pulls.Edit(c.ctx(), c.actor(), r, n, title, text, target); err != nil {
			return err
		}
	}
	if in.State != nil && (*in.State == "open") != (p.State == pull.Open) {
		if *in.State == "open" {
			err = s.Pulls.Reopen(c.ctx(), c.actor(), r, n)
		} else {
			err = s.Pulls.Close(c.ctx(), c.actor(), r, n)
		}
		if err != nil {
			return err
		}
	}
	return s.sendPull(c, r, n, http.StatusOK)
}

func (s *Server) apiPullFiles(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	rev, err := count(c.r.URL.Query().Get("revision"))
	if err != nil {
		return err
	}
	from, err := count(c.r.URL.Query().Get("from"))
	if err != nil {
		return err
	}
	ch, err := s.Pulls.Changes(c.ctx(), c.actor(), r, n, rev, from)
	if err != nil {
		return err
	}
	out := wire.NewPullFiles(ch)
	if c.r.URL.Query().Get("view") == "" {
		out.Threads = nil
	}
	return ok(c, out)
}

func (s *Server) apiPullCommit(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	_, x, err := s.commitOf(c, r, n)
	if err != nil {
		return err
	}
	return ok(c, wire.FullCommit{Commit: s.commitJSON(r, x.Commit), Files: wire.NewFiles(x.Files), TooLarge: x.TooLarge})
}

func (s *Server) apiStacks(c *reqCtx, r *repo.Repo) error {
	list, err := s.Pulls.Stacks(c.ctx(), r)
	if err != nil {
		return err
	}
	return ok(c, wire.NewStacks(list))
}

// costly limits what can keep Git busy, after the access check.
func (s *Server) costly(h func(*reqCtx, *repo.Repo) error) func(*reqCtx, *repo.Repo) error {
	return func(c *reqCtx, r *repo.Repo) error {
		return s.limit(s.limits.compare, func(c *reqCtx) error { return h(c, r) })(c)
	}
}

func (s *Server) apiBlame(c *reqCtx, r *repo.Repo) error {
	v, err := s.Browse.Open(c.ctx(), r, c.r.PathValue("rest"))
	if err != nil {
		return err
	}
	list, err := s.Browse.Blame(c.ctx(), r, v)
	if err != nil {
		return err
	}
	return ok(c, wire.NewBlame(list))
}

func (s *Server) apiSearch(c *reqCtx, r *repo.Repo) error {
	q := c.r.URL.Query()
	f, err := s.Browse.Search(c.ctx(), r, q.Get("branch"), q.Get("q"))
	if err != nil {
		return err
	}
	return ok(c, wire.NewFound(f))
}

// apiAdvisories has only what is public, whoever asks.
func (s *Server) apiAdvisories(c *reqCtx, r *repo.Repo) error {
	l, err := s.Advisories.List(c.ctx(), repo.Actor{}, r)
	if err != nil {
		return err
	}
	out := wire.Advisories{Advisories: []wire.Advisory{}}
	for _, x := range l.Published {
		a := wire.NewAdvisory(x)
		a.Details = ""
		out.Advisories = append(out.Advisories, a)
	}
	return ok(c, out)
}

func (s *Server) apiAdvisory(c *reqCtx, r *repo.Repo) error {
	seen := *r
	seen.Access = repo.Read // even for people who can see private ones
	v, err := s.Advisories.Get(c.ctx(), repo.Actor{}, &seen, c.r.PathValue("id"))
	if err != nil {
		return err
	}
	out := wire.NewAdvisory(v.Advisory)
	out.Details = v.Details
	if v.ReporterID != "" {
		out.Reporter = v.Person(v.ReporterID).Full()
	}
	return ok(c, out)
}

// latest finds what the caller just added to a push request.
func (s *Server) latest(c *reqCtx, r *repo.Repo, n int64, typ string) (*pull.Item, func(string) string, error) {
	b, err := s.Pulls.Brief(c.ctx(), r.ID, n)
	if err != nil {
		return nil, nil, err
	}
	for i := range slices.Backward(b.Items) {
		if it := &b.Items[i]; it.Type == typ && it.Actor == c.api.UserID {
			return it, func(id string) string { return b.People[id] }, nil
		}
	}
	return nil, nil, fail.ErrNotFound
}

func (s *Server) apiComment(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	in, err := body[struct {
		Body     string `json:"body"`
		ReplyTo  string `json:"reply_to"`
		Revision int    `json:"revision"`
		Path     string `json:"path"`
		Side     string `json:"side"`
		Start    int    `json:"start"`
		End      int    `json:"end"`
	}](c)
	if err != nil {
		return err
	}
	var at *pull.LineRef
	if in.Path != "" {
		if in.Side != "" && in.Side != "old" && in.Side != "new" {
			return fail.Invalid("The side is old or new.")
		}
		at = &pull.LineRef{Revision: in.Revision, Path: in.Path, Old: in.Side == "old", Start: in.Start, End: max(in.End, in.Start)}
	}
	if err := s.Pulls.Comment(c.ctx(), c.actor(), r, n, in.Body, in.ReplyTo, at); err != nil {
		return err
	}
	it, name, err := s.latest(c, r, n, "comment")
	if err != nil {
		return err
	}
	return writeJSON(c.w, http.StatusCreated, s.site().Comment(r.Path(), n, it, name))
}

func (s *Server) apiReview(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	in, err := body[struct {
		Verdict string `json:"verdict"`
		Body    string `json:"body"`
		Head    string `json:"head"`
	}](c)
	if err != nil {
		return err
	}
	if in.Verdict != pull.RequestChanges {
		if err := c.api.may(toDecide); err != nil {
			return err
		}
	}
	if err := s.Pulls.Review(c.ctx(), c.actor(), r, n, in.Verdict, in.Body, in.Head); err != nil {
		return err
	}
	it, name, err := s.latest(c, r, n, "review")
	if err != nil {
		return err
	}
	return writeJSON(c.w, http.StatusCreated, wire.NewReview(it, name))
}

func (s *Server) apiMerge(c *reqCtx, r *repo.Repo) error {
	n, err := pullNumber(c)
	if err != nil {
		return err
	}
	in, err := body[struct {
		Method string `json:"method"`
		Head   string `json:"head"`
		Above  bool   `json:"above"`
	}](c)
	if err != nil {
		return err
	}
	if err := s.Pulls.Merge(c.ctx(), c.actor(), r, n, in.Method, in.Head, in.Above); err != nil {
		return err
	}
	return s.sendPull(c, r, n, http.StatusOK)
}

func (s *Server) apiReleases(c *reqCtx, r *repo.Repo) error {
	o, err := s.Releases.Overview(c.ctx(), r)
	if err != nil {
		return err
	}
	out := []wire.Release{}
	for i := range o.Releases {
		out = append(out, s.site().Release(r.Path(), &o.Releases[i]))
	}
	return ok(c, map[string]any{"releases": out})
}

func (s *Server) apiRelease(c *reqCtx, r *repo.Repo) error {
	x, err := s.Releases.ByID(c.ctx(), r, c.r.PathValue("id"))
	if err != nil {
		return err
	}
	return ok(c, s.site().Release(r.Path(), x))
}

func (s *Server) apiReleaseNew(c *reqCtx, r *repo.Repo) error {
	in, err := body[struct {
		Tag    string `json:"tag"`
		Target string `json:"target"`
		Title  string `json:"title"`
		Notes  string `json:"notes"`
		Early  bool   `json:"early"`
		Draft  bool   `json:"draft"`
	}](c)
	if err != nil {
		return err
	}
	x, err := s.Releases.Save(c.ctx(), c.actor(), r, "", release.Input{Tag: in.Tag, Target: in.Target, Title: in.Title, Notes: in.Notes, Early: in.Early, Publish: !in.Draft})
	if err != nil {
		return err
	}
	return writeJSON(c.w, http.StatusCreated, s.site().Release(r.Path(), x))
}

// apiReleaseFile takes the file itself as the body.
func (s *Server) apiReleaseFile(c *reqCtx, r *repo.Repo) error {
	if !s.limits.files.Allow(c.api.UserID) {
		return fail.ErrBusy
	}
	in := &watched{r: &clientReader{r: c.r.Body, rc: http.NewResponseController(c.w)}}
	err := s.Releases.AddFile(c.ctx(), r, c.r.PathValue("id"), c.r.URL.Query().Get("name"), in)
	if err != nil && in.err != nil {
		return errCutOff
	} else if err != nil {
		return err
	}
	x, err := s.Releases.ByID(c.ctx(), r, c.r.PathValue("id"))
	if err != nil {
		return err
	}
	return writeJSON(c.w, http.StatusCreated, s.site().Release(r.Path(), x))
}
