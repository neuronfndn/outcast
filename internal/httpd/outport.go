package httpd

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/outport"
	"github.com/neuronfndn/outcast/internal/pod"
)

func (s *Server) outportRoutes(m *http.ServeMux) {
	m.HandleFunc("GET "+outport.KeyPath, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, outport.KeyAnswer{Key: s.Outport.Key()})
	})
	m.HandleFunc("GET /-/outport/pod", s.podFetch)
	m.HandleFunc("GET /-/outport", s.user(s.outportPage))
	m.HandleFunc("POST /-/outport/pack", s.user(s.podDownload))
	m.HandleFunc("POST /-/outport/upload", s.podUpload)
	m.HandleFunc("POST /-/outport/land", s.user(s.podLand))
	m.HandleFunc("POST /-/outport/discard", s.user(s.podDiscard))
}

// podDownload sends a pod to a browser. It holds everything someone has, so a
// session that was left open is not enough.
func (s *Server) podDownload(c *reqCtx) error {
	if !s.Accounts.Fresh(c.sess) {
		return fail.ErrReauth
	}
	if !s.limits.packs.Allow(c.sess.User.ID) {
		return fail.ErrBusy
	}
	p, err := s.Outport.Prepare(c.ctx(), c.sess.User)
	if err != nil {
		return err
	}
	w := &startWriter{ResponseWriter: c.w}
	return s.sendPod(w, c.r, c.sess.User, p)
}

// podFetch sends one to the outcast program, unless nothing has changed since
// the last.
func (s *Server) podFetch(w http.ResponseWriter, r *http.Request) {
	sw := &startWriter{ResponseWriter: w}
	err := func() error {
		secret, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		u, _, err := s.Accounts.MachineForToken(r.Context(), secret)
		if err != nil {
			if errors.Is(err, fail.ErrNotFound) && !s.limits.badToken.Allow(s.clientKey(r)) {
				return fail.ErrBusy
			}
			return err
		}
		p, err := s.Outport.Prepare(r.Context(), u)
		if err != nil {
			return err
		}
		tag := `"` + p.Mark + `"`
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
		if !s.limits.packs.Allow(u.ID) {
			return fail.ErrBusy
		}
		w.Header().Set("ETag", tag)
		return s.sendPod(sw, r, u, p)
	}()
	if err == nil {
		return
	}
	w.Header().Del("ETag")
	var inv fail.Invalid
	switch {
	case errors.Is(err, fail.ErrNotFound):
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
	case errors.Is(err, fail.ErrBusy):
		w.Header().Set("Retry-After", "600")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "busy, try again later"})
	case errors.As(err, &inv):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": inv.Error()})
	default:
		s.Log.Error("pack pod", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "something went wrong on the Cast"})
	}
}

func (s *Server) sendPod(w *startWriter, r *http.Request, u dbq.User, p *outport.Parcel) error {
	name := strings.NewReplacer(":", "-", "[", "", "]", "").Replace(pod.HostOf(s.Config.PublicURL)) + "-" + u.Username + ".pod"
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	out := &clientWriter{w: w, rc: http.NewResponseController(w.ResponseWriter)}
	defer out.done()
	err := p.Pack(r.Context(), out)
	if err == nil {
		return nil
	}
	if w.started {
		if r.Context().Err() == nil {
			s.Log.Error("pack pod", "err", err)
		}
		panic(http.ErrAbortHandler) // cut the connection, so that nobody takes it for a whole pod
	}
	for _, h := range []string{"Content-Type", "Content-Disposition"} {
		w.Header().Del(h)
	}
	return err
}

func (s *Server) outportPage(c *reqCtx) error {
	a, err := s.Outport.Waiting(c.ctx(), c.sess.User.ID)
	if err != nil {
		return err
	}
	if a == nil {
		return s.render(c, "Land a pod", ui.OutportUpload())
	}
	defer a.Close()
	owners, err := s.owners(c)
	if err != nil {
		return err
	}
	return s.render(c, "Land a pod", ui.OutportChoose(a, owners, outport.Marks(&a.File.Pod)))
}

// podUpload takes a file of any size, so unlike other forms it is not read
// into memory first.
func (s *Server) podUpload(w http.ResponseWriter, r *http.Request) {
	c, err := s.visitor(w, r)
	if err == nil && (c.sess == nil || c.sess.Recovery) {
		c.redirect("/-/login?next=" + url.QueryEscape("/-/outport"))
		return
	}
	if err == nil {
		err = s.receivePod(c)
	}
	if err != nil {
		s.pageError(c, err)
		return
	}
	c.redirect("/-/outport")
}

func (s *Server) receivePod(c *reqCtx) error {
	const errNoFile = fail.Invalid("Choose the .pod file first.")
	if !s.limits.uploads.Allow(c.sess.User.ID) {
		return fail.ErrBusy
	}
	c.r.Body = struct {
		io.Reader
		io.Closer
	}{&clientReader{r: c.r.Body, rc: http.NewResponseController(c.w)}, c.r.Body}
	parts, err := c.r.MultipartReader()
	if err != nil {
		return errNoFile
	}
	for range 10 {
		p, err := parts.NextPart()
		if err != nil {
			return errNoFile
		}
		if p.FormName() == "pod" && p.FileName() != "" {
			return s.Outport.Receive(c.ctx(), c.sess.User.ID, p)
		}
	}
	return errNoFile
}

func (s *Server) podLand(c *reqCtx) error {
	on := func(name string) bool { return c.r.PostFormValue(name) != "" }
	ch := outport.Choice{Profile: on("profile"), Picture: on("picture"), Links: on("links"), Showcase: on("showcase"), Keys: on("keys")}
	owners := map[string]dbq.User{"": c.sess.User, c.sess.User.Username: c.sess.User}
	chosen := c.r.PostForm["repo"]
	slices.Sort(chosen)
	for _, v := range slices.Compact(chosen) {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fail.ErrNotFound
		}
		name := c.r.PostFormValue("owner-" + v)
		o, ok := owners[name]
		if !ok {
			if o, err = s.Orgs.Owned(c.ctx(), c.sess.User.ID, name); err != nil {
				return err
			}
			owners[name] = o
		}
		ch.Repos = append(ch.Repos, outport.RepoChoice{
			Index: n, Owner: o, Name: strings.TrimSpace(c.r.PostFormValue("name-" + v)),
			Private: c.r.PostFormValue("access-"+v) != "public",
		})
	}
	slices.SortFunc(ch.Repos, func(a, b outport.RepoChoice) int { return a.Index - b.Index })
	if len(ch.Repos) == 0 && !ch.Profile && !ch.Picture && !ch.Links && !ch.Showcase && !ch.Keys {
		return fail.Invalid("Choose at least one thing.")
	}
	done, err := s.Outport.Land(c.ctx(), c.sess, ch)
	if err != nil {
		return err
	}
	return s.render(c, "Landed", ui.OutportLanded(done))
}

func (s *Server) podDiscard(c *reqCtx) error {
	if err := s.Outport.Discard(c.ctx(), c.sess.User.ID); err != nil {
		return err
	}
	return c.redirect("/-/outport")
}
