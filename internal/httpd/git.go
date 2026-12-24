package httpd

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	gitIO         = 2 * time.Minute // for one read or write; clones may take long
	maxFetchInput = 32 << 20        // wants and haves of one round
)

// gitActor identifies a Git client by an access token sent as the password. The
// username may name one of their bots. key is whose rate limit counts.
func (s *Server) gitActor(r *http.Request) (a repo.Actor, key string, err error) {
	key = s.clientKey(r)
	username, secret, ok := r.BasicAuth()
	if !ok {
		return a, key, nil
	}
	u, scope, err := s.Accounts.UserForToken(r.Context(), secret)
	if err != nil {
		return a, key, err
	}
	key = u.ID
	if u, err = s.Accounts.ActAs(r.Context(), u, username); err != nil {
		return a, key, err
	}
	return tokenActor(u, scope), key, nil
}

// tokenActor is a user with only what their token allows.
func tokenActor(u dbq.User, scope string) repo.Actor {
	return repo.Actor{UserID: u.ID, Username: u.Username, ReadOnly: scope != account.ScopeWrite && scope != account.ScopeMerge, Checks: scope == account.ScopeChecks}
}

// git wraps the Git endpoints. Anonymous clients get the same challenge for
// private and missing repos, so it does not reveal which one it was.
func (s *Server) git(service func(r *http.Request) string, h func(w http.ResponseWriter, r *http.Request, a repo.Actor, found *repo.Repo, svc repo.Service) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
		svc, ok := repo.ParseService(service(r))
		if !ok {
			http.Error(w, "This server needs a Git client with smart HTTP.", http.StatusForbidden)
			return
		}
		a, key, err := s.gitActor(r)
		if errors.Is(err, fail.ErrNotFound) {
			if !s.limits.badToken.Allow(s.clientKey(r)) {
				tooMany(w)
				return
			}
			challenge(w)
			return
		}
		if !s.GitLimit.Allow(key) {
			tooMany(w)
			return
		}
		var found *repo.Repo
		if err == nil {
			found, err = s.Repos.Find(r.Context(), a, r.PathValue("owner"), strings.TrimSuffix(r.PathValue("repo"), ".git"), svc.Need())
		}
		if a.Anonymous() && (errors.Is(err, fail.ErrNotFound) || errors.Is(err, fail.ErrForbidden)) {
			challenge(w)
			return
		}
		sw := &startWriter{ResponseWriter: w}
		if err == nil {
			err = h(sw, r, a, found, svc)
		}
		if err != nil {
			s.gitError(sw, r, err)
		}
	}
}

func tooMany(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "30")
	http.Error(w, "Too many requests. Wait a moment and try again.", http.StatusTooManyRequests)
}

func challenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="Outcast: use an access token as the password", charset="UTF-8"`)
	http.Error(w, "Sign in with an access token.", http.StatusUnauthorized)
}

// startWriter knows whether the response has begun.
type startWriter struct {
	http.ResponseWriter
	started bool
}

func (w *startWriter) WriteHeader(c int) { w.started = true; w.ResponseWriter.WriteHeader(c) }
func (w *startWriter) Write(b []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(b)
}
func (w *startWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) gitError(w *startWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // the client left
	}
	var inv fail.Invalid
	status, msg := http.StatusInternalServerError, "Something went wrong."
	switch {
	case errors.As(err, &inv):
		status, msg = http.StatusForbidden, inv.Error()
	case errors.Is(err, fail.ErrNotFound):
		status, msg = http.StatusNotFound, "Repo not found."
	case errors.Is(err, fail.ErrForbidden):
		status, msg = http.StatusForbidden, "You do not have write access to this repo."
	case errors.Is(err, fail.ErrBusy):
		w.Header().Set("Retry-After", "30")
		status, msg = http.StatusServiceUnavailable, "The server is busy, try again soon."
	default:
		s.Log.Warn("git over http", "route", r.Pattern, "err", err)
	}
	if w.started {
		panic(http.ErrAbortHandler) // cut the connection so the client sees a failure
	}
	w.Header().Del("Content-Type")
	http.Error(w, msg, status)
}

func (s *Server) gitRefs(w http.ResponseWriter, r *http.Request, _ repo.Actor, found *repo.Repo, svc repo.Service) error {
	w.Header().Set("Content-Type", "application/x-"+string(svc)+"-advertisement")
	var out bytes.Buffer
	if svc == repo.UploadPack {
		out.WriteString("001e# service=git-upload-pack\n0000")
	} else {
		out.WriteString("001f# service=git-receive-pack\n0000")
	}
	cw := &clientWriter{w: w, rc: http.NewResponseController(w), prefix: out.Bytes()}
	defer cw.done()
	return s.Repos.Advertise(r.Context(), found, svc, repo.Stream{Out: cw, Protocol: r.Header.Get("Git-Protocol")})
}

func (s *Server) gitService(w http.ResponseWriter, r *http.Request, a repo.Actor, found *repo.Repo, svc repo.Service) error {
	if r.Header.Get("Content-Type") != "application/x-"+string(svc)+"-request" {
		return fail.Invalid("Unexpected content type.")
	}
	rc := http.NewResponseController(w)
	rc.EnableFullDuplex() // Git may answer before it has read everything
	var in io.Reader = &clientReader{r: r.Body, rc: rc}
	switch r.Header.Get("Content-Encoding") {
	case "":
	case "gzip", "x-gzip":
		z, err := gzip.NewReader(in)
		if err != nil {
			return fail.Invalid("The request is not valid gzip.")
		}
		in = z
	default:
		return fail.Invalid("Unsupported content encoding.")
	}
	st := repo.Stream{Protocol: r.Header.Get("Git-Protocol"), Stateless: true}
	if svc == repo.UploadPack {
		br := bufio.NewReaderSize(io.LimitReader(in, maxFetchInput), 4096)
		// Protocol v2 names its command first; ls-refs does no packing.
		head, _ := br.Peek(len("0014command=ls-refs"))
		st.Light = bytes.HasSuffix(head, []byte("command=ls-refs"))
		in = br
	}
	st.In = in
	w.Header().Set("Content-Type", "application/x-"+string(svc)+"-result")
	cw := &clientWriter{w: w, rc: rc}
	defer cw.done()
	st.Out = cw
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	return s.Repos.Serve(ctx, a, found, svc, st)
}

// clientReader fails when the client sends nothing for a while.
type clientReader struct {
	r  io.Reader
	rc *http.ResponseController
}

func (c *clientReader) Read(b []byte) (int, error) {
	c.rc.SetReadDeadline(time.Now().Add(gitIO))
	n, err := c.r.Read(b)
	if err == io.EOF {
		c.rc.SetReadDeadline(time.Time{})
	}
	return n, err
}

// clientWriter fails when the client stops reading, and flushes progress.
type clientWriter struct {
	w      http.ResponseWriter
	rc     *http.ResponseController
	prefix []byte
}

func (c *clientWriter) Write(b []byte) (int, error) {
	c.rc.SetWriteDeadline(time.Now().Add(gitIO))
	if c.prefix != nil {
		if _, err := c.w.Write(c.prefix); err != nil {
			return 0, err
		}
		c.prefix = nil
	}
	n, err := c.w.Write(b)
	if err == nil {
		err = c.rc.Flush()
	}
	return n, err
}

func (c *clientWriter) done() { c.rc.SetWriteDeadline(time.Time{}) }
