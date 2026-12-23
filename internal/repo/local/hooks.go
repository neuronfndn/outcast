package local

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/hook"
	"github.com/neuronfndn/outcast/internal/repo"
)

// push is a receive-pack in progress, found by the token its hooks present.
type push struct {
	repo.Push
	ctx context.Context
	dir string
}

// maxSocketPath is the smallest limit among supported systems (macOS), less
// the terminator.
const maxSocketPath = 103

func (s *Store) listen(dir string) error {
	if len(filepath.Join(dir, "hook.sock")) > maxSocketPath {
		tmp, err := os.MkdirTemp("/tmp", "cast-")
		if err != nil {
			return err
		}
		dir, s.socketTmp = tmp, tmp
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	s.socket = filepath.Join(dir, "hook.sock")
	// Left over from a crash. The database lock already stops a second server
	// from writing, but refuse to steal a live socket all the same.
	if c, err := net.Dial("unix", s.socket); err == nil {
		c.Close()
		return errors.New("another Outcast server is using this data directory")
	}
	if err := os.Remove(s.socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", s.socket)
	if err != nil {
		return err
	}
	s.ln = ln
	go func() {
		for {
			c, err := ln.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			} else if err != nil {
				s.log.Error("hook socket", "err", err)
				time.Sleep(100 * time.Millisecond)
				continue
			}
			go s.answer(c)
		}
	}()
	return nil
}

func (s *Store) Close() error {
	err := s.ln.Close()
	if s.socketTmp != "" {
		os.RemoveAll(s.socketTmp)
	}
	return err
}

func (s *Store) answer(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	var req hook.Request
	if err := json.NewDecoder(io.LimitReader(c, 2*hook.MaxRequest)).Decode(&req); err != nil {
		s.log.Warn("bad hook request", "err", err)
		return
	}
	var res hook.Response
	var err error
	if res.Note, err = s.hook(req); err != nil {
		var inv fail.Invalid
		if errors.As(err, &inv) {
			res.Error = inv.Error()
		} else {
			s.log.Error("git hook", "hook", req.Hook, "err", err)
			res.Error = "Something went wrong on the server."
		}
	}
	json.NewEncoder(c).Encode(res)
}

func (s *Store) hook(req hook.Request) (note string, err error) {
	s.mu.Lock()
	p := s.pushes[req.Token]
	s.mu.Unlock()
	if p == nil {
		return "", errors.New("unknown hook token")
	}
	updates := make([]repo.RefUpdate, len(req.Updates))
	for i, u := range req.Updates {
		updates[i] = repo.RefUpdate{Ref: u.Ref, Old: u.Old, New: u.New}
	}
	if req.Hook == hook.Post {
		// Refs have moved, so record that even if the client is gone.
		return p.After(context.WithoutCancel(p.ctx), updates, req.Options)
	}
	var incoming int64
	if req.Quarantine != "" {
		if !strings.HasPrefix(filepath.Clean(req.Quarantine), p.dir+string(filepath.Separator)) {
			return "", errors.New("quarantine outside the repo")
		}
		if incoming, err = dirSize(p.ctx, req.Quarantine); err != nil {
			return "", err
		}
	}
	return p.Before(p.ctx, updates, repo.Incoming{Bytes: incoming, Options: req.Options, Patch: func(ctx context.Context, oids []string, w io.Writer) error {
		var env []string
		if req.Quarantine != "" {
			env = []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoteConfig(filepath.Clean(req.Quarantine))}
		}
		return s.run.Run(ctx, gitproc.Cmd{Repo: p.ID, Class: gitproc.Page, Dir: p.dir, Env: env, Stdout: w, Stdin: strings.NewReader(strings.Join(oids, "\n") + "\n"),
			Args: []string{"-c", "core.quotePath=false", "log", "-p", "-U0", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-notes", "--no-show-signature",
				"--src-prefix=a/", "--dst-prefix=b/", "--format=%x01%H", "--stdin", "--not", "--all"}})
	}})
}
