package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	hitsPerFile = 5
	maxHitText  = 300 // bytes
)

func (s *Store) Files(ctx context.Context, rid, commit string, max int) ([]string, error) {
	dir, err := s.in(rid, commit)
	if err != nil {
		return nil, err
	}
	out, err := s.run.Output(ctx, max, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Args: []string{"ls-tree", "-r", "-z", "--name-only", "--full-tree", commit}})
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// enough takes in a number of bytes and then stops the program that writes.
type enough struct {
	b    bytes.Buffer
	max  int
	stop func()
	full bool
}

func (w *enough) Write(p []byte) (int, error) {
	if left := w.max - w.b.Len(); len(p) >= left {
		w.b.Write(p[:left])
		w.full = true
		w.stop()
		w.max = w.b.Len()
		return len(p), nil
	}
	return w.b.Write(p)
}

func (s *Store) Grep(ctx context.Context, rid, commit, text string, max int) ([]repo.GrepHit, bool, error) {
	dir, err := s.in(rid, commit)
	if err != nil {
		return nil, false, err
	}
	// A line break would search for each line by itself.
	if text == "" || strings.ContainsAny(text, "\x00\n\r") {
		return nil, false, fmt.Errorf("invalid text to search for %q", text)
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &enough{max: max, stop: cancel}
	err = s.run.Run(run, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Stdout: out, Args: []string{
		"grep", "-I", "-F", "-i", "-n", "-z", "--no-color", "--no-textconv", "--full-name", "--threads=1", "--max-count=" + strconv.Itoa(hitsPerFile), "-e", text, commit, "--"}})
	var ee *gitproc.ExitError
	switch {
	case out.full && ctx.Err() == nil:
	case errors.As(err, &ee) && ee.Code == 1: // nothing found
	case err != nil:
		return nil, false, err
	}
	hits, err := parseGrep(out.b.String(), commit+":", out.full)
	return hits, out.full, err
}

// parseGrep reads "<commit>:<path>\0<line>\0<text>\n". If it was cut, so is the
// last entry.
func parseGrep(out, prefix string, cut bool) ([]repo.GrepHit, error) {
	var hits []repo.GrepHit
	for out != "" {
		file, rest, ok1 := strings.Cut(out, "\x00")
		num, rest, ok2 := strings.Cut(rest, "\x00")
		text, rest, ok3 := strings.Cut(rest, "\n")
		if cut && !(ok1 && ok2 && ok3) {
			break
		}
		n, err := strconv.Atoi(num)
		if !ok1 || !ok2 || err != nil || !strings.HasPrefix(file, prefix) {
			return nil, fmt.Errorf("git grep: got %.200q", out)
		}
		if len(text) > maxHitText {
			text = text[:maxHitText] + "…"
		}
		hits = append(hits, repo.GrepHit{Path: strings.TrimPrefix(file, prefix), Line: n, Text: strings.ToValidUTF8(strings.TrimSuffix(text, "\r"), "\uFFFD")})
		out = rest
	}
	return hits, nil
}
