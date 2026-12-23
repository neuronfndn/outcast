package httpd

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/neuronfndn/outcast/internal/browse"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/inbox"
	"github.com/neuronfndn/outcast/internal/release"
	"github.com/neuronfndn/outcast/internal/repo"
)

func (s *Server) releaseRoutes(m *http.ServeMux) {
	post := func(h func(*reqCtx, *repo.Repo) error) http.HandlerFunc {
		return s.page(s.repo(repo.Write, func(c *reqCtx, r *repo.Repo) error {
			if !s.limits.write.Allow(c.actor().UserID) {
				return fail.ErrBusy
			}
			return h(c, r)
		}))
	}
	m.HandleFunc("GET /{owner}/{repo}/releases", s.gitPage(repo.Read, s.releaseList))
	m.HandleFunc("GET /{owner}/{repo}/releases/{tag...}", s.gitPage(repo.Read, s.releaseShow))
	m.HandleFunc("GET /{owner}/{repo}/tags", s.gitPage(repo.Read, s.tagList))
	m.HandleFunc("GET /{owner}/{repo}/release/new", s.gitPage(repo.Write, s.releaseNew))
	m.HandleFunc("GET /{owner}/{repo}/release/{id}", s.page(s.repo(repo.Read, func(c *reqCtx, r *repo.Repo) error {
		x, err := s.Releases.ByID(c.ctx(), r, c.r.PathValue("id"))
		if err != nil {
			return err
		}
		return c.redirect("/" + r.Path() + "/releases/" + browse.Escape(x.Tag))
	})))
	m.HandleFunc("GET /{owner}/{repo}/release/{id}/edit", s.gitPage(repo.Write, s.releaseEdit))
	m.HandleFunc("POST /{owner}/{repo}/release/new", post(s.releaseSave))
	m.HandleFunc("POST /{owner}/{repo}/release/{id}/edit", post(s.releaseSave))
	m.HandleFunc("POST /{owner}/{repo}/release/{id}/delete", post(func(c *reqCtx, r *repo.Repo) error {
		return c.then(s.Releases.Delete(c.ctx(), r, c.r.PathValue("id")), "/"+r.Path()+"/releases")
	}))
	m.HandleFunc("POST /{owner}/{repo}/release/{id}/files", s.releaseUpload)
	m.HandleFunc("POST /{owner}/{repo}/release/{id}/files/{file}/delete", post(func(c *reqCtx, r *repo.Repo) error {
		id := c.r.PathValue("id")
		return c.then(s.Releases.DeleteFile(c.ctx(), r, id, c.r.PathValue("file")), "/"+r.Path()+"/release/"+id+"/edit#files")
	}))
	m.HandleFunc("GET /{owner}/{repo}/release/{id}/files/{file}/{name}", s.page(s.repo(repo.Read, s.releaseFile)))
	m.HandleFunc("GET /{owner}/{repo}/archive/{kind}/{name...}", s.page(s.repo(repo.Read, s.archive)))
}

func (s *Server) releaseList(c *reqCtx, r *repo.Repo) error {
	o, err := s.Releases.Overview(c.ctx(), r)
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabCode, "Releases · "+r.Path(), ui.ReleaseList(r, o))
}

func (s *Server) tagList(c *reqCtx, r *repo.Repo) error {
	o, err := s.Releases.Overview(c.ctx(), r)
	if err != nil {
		return err
	}
	return s.renderRepo(c, r, ui.TabCode, "Tags · "+r.Path(), ui.TagList(r, o))
}

func (s *Server) releaseShow(c *reqCtx, r *repo.Repo) error {
	x, err := s.Releases.ByTag(c.ctx(), r, c.r.PathValue("tag"))
	if err != nil {
		return err
	}
	if a := c.actor(); !a.Anonymous() {
		if err := s.Inbox.Seen(c.ctx(), a.UserID, r.ID, inbox.Release, x.ID); err != nil {
			return err
		}
	}
	return s.renderRepo(c, r, ui.TabCode, x.Tag+" · "+r.Path(), ui.ReleaseShow(r, x))
}

func (s *Server) releaseNew(c *reqCtx, r *repo.Repo) error {
	return s.releaseForm(c, r, &release.Release{}, c.r.URL.Query().Get("tag"))
}

func (s *Server) releaseEdit(c *reqCtx, r *repo.Repo) error {
	x, err := s.Releases.ByID(c.ctx(), r, c.r.PathValue("id"))
	if err != nil {
		return err
	}
	return s.releaseForm(c, r, x, x.Tag)
}

func (s *Server) releaseForm(c *reqCtx, r *repo.Repo, x *release.Release, tag string) error {
	o, err := s.Releases.Overview(c.ctx(), r)
	if err != nil {
		return err
	}
	branches, _, err := s.Browse.Branches(c.ctx(), r)
	if err != nil {
		return err
	}
	x.Tag = tag
	title := "New release"
	if x.ID != "" {
		title = "Edit " + x.Tag
	}
	return s.renderRepo(c, r, ui.TabCode, title+" · "+r.Path(), ui.ReleaseForm(r, x, o, branches))
}

func (s *Server) releaseSave(c *reqCtx, r *repo.Repo) error {
	v := c.r.PostFormValue
	x, err := s.Releases.Save(c.ctx(), c.actor(), r, c.r.PathValue("id"), release.Input{
		Tag: v("tag"), Target: v("target"), Title: v("title"), Notes: v("notes"), Early: v("early") != "", Publish: v("publish") != "",
	})
	if err != nil {
		return err
	}
	if x.Draft() {
		return c.redirect("/" + r.Path() + "/release/" + x.ID + "/edit#files")
	}
	return c.redirect("/" + r.Path() + "/releases/" + browse.Escape(x.Tag))
}

// releaseUpload takes files of any size, so unlike other forms it is not read
// into memory first.
func (s *Server) releaseUpload(w http.ResponseWriter, r *http.Request) {
	c, err := s.visitor(w, r)
	if err == nil {
		err = s.repo(repo.Write, func(c *reqCtx, found *repo.Repo) error {
			if err := s.receiveFiles(c, found); err != nil {
				return err
			}
			return c.redirect("/" + found.Path() + "/release/" + r.PathValue("id") + "/edit#files")
		})(c)
	}
	if err != nil {
		s.pageError(c, err)
	}
}

func (s *Server) receiveFiles(c *reqCtx, r *repo.Repo) error {
	in := &watched{r: &clientReader{r: c.r.Body, rc: http.NewResponseController(c.w)}}
	c.r.Body = struct {
		io.Reader
		io.Closer
	}{in, c.r.Body}
	parts, err := c.r.MultipartReader()
	if err != nil {
		return fail.Invalid("Choose a file first.")
	}
	for got := 0; ; {
		p, err := parts.NextPart()
		if errors.Is(err, io.EOF) && got > 0 {
			return nil
		} else if errors.Is(err, io.EOF) {
			return fail.Invalid("Choose a file first.")
		} else if err != nil {
			return errCutOff
		}
		if p.FormName() != "file" || p.FileName() == "" {
			continue
		}
		if !s.limits.files.Allow(c.actor().UserID) {
			return fail.ErrBusy
		}
		// FileName leaves out folders.
		if err := s.Releases.AddFile(c.ctx(), r, c.r.PathValue("id"), p.FileName(), p); in.err != nil && err != nil {
			return errCutOff
		} else if err != nil {
			return err
		}
		got++
	}
}

const errCutOff = fail.Invalid("This did not arrive completely. Try again.")

// watched remembers whether reading failed.
type watched struct {
	r   io.Reader
	err error
}

func (w *watched) Read(b []byte) (int, error) {
	n, err := w.r.Read(b)
	if err != nil && err != io.EOF {
		w.err = err
	}
	return n, err
}

// patient gives a client time for every part of a large answer.
type patient struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func (p patient) Write(b []byte) (int, error) {
	p.rc.SetWriteDeadline(time.Now().Add(gitIO))
	return p.ResponseWriter.Write(b)
}

func attachment(name string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

// releaseFile never lets a browser show what someone attached, because it
// would run as a page of this Cast.
func (s *Server) releaseFile(c *reqCtx, r *repo.Repo) error {
	if !s.GitLimit.Allow(s.clientKey(c.r)) {
		return fail.ErrBusy
	}
	f, in, err := s.Releases.OpenFile(c.ctx(), r, c.r.PathValue("id"), c.r.PathValue("file"))
	if err != nil {
		return err
	}
	defer in.Close()
	h := c.w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", attachment(f.Name))
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", `"`+f.Sha256+`"`)
	rc := http.NewResponseController(c.w)
	defer rc.SetWriteDeadline(time.Time{})
	http.ServeContent(patient{c.w, rc}, c.r, "", time.Time{}, in)
	return nil
}

func (s *Server) archive(c *reqCtx, r *repo.Repo) error {
	if !s.GitLimit.Allow(s.clientKey(c.r)) {
		return fail.ErrBusy
	}
	src, err := s.Releases.Source(c.ctx(), r, c.r.PathValue("kind"), c.r.PathValue("name"))
	if err != nil {
		return err
	}
	h := c.w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", attachment(src.Name))
	h.Set("Cache-Control", "private, no-cache")
	if c.r.Method == http.MethodHead {
		return nil
	}
	sw := &startWriter{ResponseWriter: c.w}
	out := &clientWriter{w: sw, rc: http.NewResponseController(c.w)}
	defer out.done()
	if err = s.Releases.WriteSource(c.ctx(), src, out); err == nil {
		return nil
	}
	if sw.started {
		if c.ctx().Err() == nil {
			s.Log.Error("archive", "repo", r.ID, "err", err)
		}
		panic(http.ErrAbortHandler) // so that nobody takes it for the whole
	}
	h.Del("Content-Disposition")
	return err
}
