package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/repo"
)

// in returns the directory of a repo after checking every object ID that will
// become an argument, so none can be read as an option.
func (s *Store) in(rid string, oids ...string) (string, error) {
	for _, o := range oids {
		if !oidRE.MatchString(o) {
			return "", fmt.Errorf("invalid object id %q", o)
		}
	}
	return s.path(rid)
}

func (s *Store) WriteObjects(ctx context.Context, rid string, objs []gitobj.Object) error {
	dir, err := s.in(rid)
	if err != nil || len(objs) == 0 {
		return err
	}
	pack, err := gitobj.Pack(objs)
	if err != nil {
		return err
	}
	return s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Dir: dir, Stdin: bytes.NewReader(pack), Args: []string{"unpack-objects", "-q", "--strict"}})
}

func (s *Store) ReadObjects(ctx context.Context, rid string, oids []string, max int) ([]gitobj.Object, error) {
	dir, err := s.in(rid, oids...)
	if err != nil || len(oids) == 0 {
		return nil, err
	}
	out, err := s.run.Output(ctx, max, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Dir: dir, Stdin: strings.NewReader(strings.Join(oids, "\n") + "\n"), Args: []string{"cat-file", "--batch"}})
	if err != nil {
		return nil, err
	}
	objs := make([]gitobj.Object, 0, len(oids))
	for _, want := range oids {
		head, rest, _ := bytes.Cut(out, []byte("\n"))
		f := strings.Fields(string(head))
		if len(f) == 2 && f[0] == want && f[1] == "missing" {
			return nil, fmt.Errorf("%w: %s", repo.ErrMissing, want)
		}
		if len(f) != 3 || f[0] != want {
			return nil, fmt.Errorf("object %s: got %q", want, head)
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 0 || len(rest) < n+1 {
			return nil, errors.New("git cat-file: short output")
		}
		objs = append(objs, gitobj.Object{OID: want, Type: f[1], Data: rest[:n:n]})
		out = rest[n+1:]
	}
	return objs, nil
}

func (s *Store) RevList(ctx context.Context, rid string, q repo.RevQuery) ([]string, error) {
	oids := []string{q.To}
	args := []string{"rev-list", "--max-count=" + strconv.Itoa(q.Max), "--skip=" + strconv.Itoa(q.Skip)}
	if !q.ByDate {
		args = append(args, "--topo-order")
	}
	if q.FirstParent {
		args = append(args, "--first-parent")
	}
	args = append(args, q.To)
	if q.From != "" {
		oids, args = append(oids, q.From), append(args, "^"+q.From)
	}
	dir, err := s.in(rid, oids...)
	if err != nil {
		return nil, err
	}
	out, err := s.run.Output(ctx, 42*(q.Max+1), gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Args: args})
	return strings.Fields(string(out)), err
}

func (s *Store) MergeBase(ctx context.Context, rid, a, b string) (string, error) {
	dir, err := s.in(rid, a, b)
	if err != nil {
		return "", err
	}
	out, err := s.run.Output(ctx, 100, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Args: []string{"merge-base", a, b}})
	var ee *gitproc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return "", nil
	}
	return strings.TrimSpace(string(out)), err
}

func (s *Store) Diff(ctx context.Context, rid, from, to string, o repo.DiffOptions) ([]byte, error) {
	dir, err := s.in(rid, from, to)
	if err != nil {
		return nil, err
	}
	args := []string{"diff-tree", "-r", "-M", "--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/"}
	if o.Stat {
		args = append(args, "--name-status", "-z")
	} else {
		args = append(args, "-p", "--full-index", "-U"+strconv.Itoa(o.Context))
	}
	return s.run.Output(ctx, o.Max, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Args: append(args, from, to)})
}

func (s *Store) MergeTree(ctx context.Context, rid, base, ours, theirs string) (string, []string, error) {
	dir, err := s.in(rid, base, ours, theirs)
	if err != nil {
		return "", nil, err
	}
	out := &bytes.Buffer{}
	err = s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Stdout: out,
		Args: []string{"merge-tree", "--write-tree", "-z", "--name-only", "--no-messages", "--merge-base=" + base, ours, theirs}})
	var ee *gitproc.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.Code == 1) {
		return "", nil, err
	}
	parts := strings.Split(strings.TrimRight(out.String(), "\x00"), "\x00")
	if !oidRE.MatchString(parts[0]) {
		return "", nil, fmt.Errorf("git merge-tree: got %q", parts[0])
	}
	if ee == nil {
		return parts[0], nil, nil
	}
	conflicts := parts[1:]
	for i, c := range conflicts {
		conflicts[i] = strings.ToValidUTF8(c, "\uFFFD")
	}
	return parts[0], conflicts, nil
}
