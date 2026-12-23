package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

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
	// Git refuses a pack that has an object twice, such as the same text in two
	// changes.
	seen, once := make(map[string]bool, len(objs)), make([]gitobj.Object, 0, len(objs))
	for _, o := range objs {
		if !seen[o.OID] {
			seen[o.OID] = true
			once = append(once, o)
		}
	}
	pack, err := gitobj.Pack(once)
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
	out, err := s.run.Output(ctx, max, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Dir: dir, Env: s.also(ctx), Stdin: strings.NewReader(strings.Join(oids, "\n") + "\n"), Args: []string{"cat-file", "--batch"}})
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

func (s *Store) ReadFiles(ctx context.Context, rid, commit string, paths []string, max int) (map[string][]byte, error) {
	dir, err := s.in(rid, commit)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	var in strings.Builder
	for _, p := range paths {
		if p == "" || strings.ContainsAny(p, "\n\x00") {
			return nil, fmt.Errorf("invalid path %q", p)
		}
		in.WriteString(commit + ":" + p + "\n")
	}
	out, err := s.run.Output(ctx, max, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Dir: dir, Stdin: strings.NewReader(in.String()), Args: []string{"cat-file", "--batch"}})
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, p := range paths {
		head, rest, _ := bytes.Cut(out, []byte("\n"))
		if string(head) == commit+":"+p+" missing" {
			out = rest
			continue
		}
		f := strings.Fields(string(head))
		if len(f) != 3 {
			return nil, fmt.Errorf("file %q: got %q", p, head)
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 0 || len(rest) < n+1 {
			return nil, errors.New("git cat-file: short output")
		}
		if f[1] == "blob" {
			files[p] = rest[:n:n]
		}
		out = rest[n+1:]
	}
	return files, nil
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
	out, err := s.run.Output(ctx, 42*(q.Max+1), gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Env: s.also(ctx), Args: args})
	return strings.Fields(string(out)), err
}

func (s *Store) MergeBase(ctx context.Context, rid, a, b string) (string, error) {
	dir, err := s.in(rid, a, b)
	if err != nil {
		return "", err
	}
	out, err := s.run.Output(ctx, 100, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Env: s.also(ctx), Args: []string{"merge-base", a, b}})
	var ee *gitproc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return "", nil
	}
	return strings.TrimSpace(string(out)), err
}

func (s *Store) Published(ctx context.Context, rid, commit string) (bool, error) {
	dir, err := s.in(rid, commit)
	if err != nil {
		return false, err
	}
	out, err := s.run.Output(ctx, 100, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir,
		Args: []string{"rev-list", "--max-count=1", commit, "--not", "--branches", "--tags"}})
	return err == nil && len(out) == 0, err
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

func (s *Store) Blame(ctx context.Context, rid, commit, path string, max int) ([]repo.BlameHunk, error) {
	dir, err := s.in(rid, commit)
	if err != nil {
		return nil, err
	}
	if path == "" || strings.ContainsRune(path, 0) {
		return nil, fmt.Errorf("invalid path %q", path)
	}
	out, err := s.run.Output(ctx, max, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Env: []string{"GIT_LITERAL_PATHSPECS=1"},
		Args: []string{"blame", "--incremental", commit, "--", path}})
	if err != nil {
		return nil, err
	}
	return parseBlame(string(out))
}

// parseBlame reads entries that start with "<commit> <old line> <line> <count>"
// and end with a filename. Only a commit's first entry describes it.
func parseBlame(out string) ([]repo.BlameHunk, error) {
	var hunks []repo.BlameHunk
	about := map[string]repo.BlameHunk{}
	var h repo.BlameHunk
	for line := range strings.Lines(out) {
		k, v, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if h.OID == "" {
			f := strings.Fields(v)
			if !oidRE.MatchString(k) || len(f) != 3 {
				return nil, fmt.Errorf("git blame: got %q", line)
			}
			h = about[k]
			var err1, err2 error
			h.OID = k
			h.Start, err1 = strconv.Atoi(f[1])
			h.Lines, err2 = strconv.Atoi(f[2])
			if err := errors.Join(err1, err2); err != nil {
				return nil, err
			}
			continue
		}
		switch k {
		case "author":
			h.Author = strings.ToValidUTF8(v, "\uFFFD")
		case "summary":
			h.Subject = strings.ToValidUTF8(v, "\uFFFD")
		case "committer-time":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n < 1<<37 {
				h.When = time.Unix(n, 0)
			}
		case "filename":
			about[h.OID] = h
			hunks, h = append(hunks, h), repo.BlameHunk{}
		}
	}
	slices.SortFunc(hunks, func(a, b repo.BlameHunk) int { return a.Start - b.Start })
	return hunks, nil
}

const maxConflicts = 256 << 10 // of names; whoever made more has seen enough

// start keeps the first bytes and drops the rest, so that Git can finish.
type start struct {
	b   []byte
	max int
}

func (w *start) Write(p []byte) (int, error) {
	w.b = append(w.b, p[:min(len(p), w.max-len(w.b))]...)
	return len(p), nil
}

func (s *Store) MergeTree(ctx context.Context, rid, base, ours, theirs string) (string, []string, error) {
	dir, err := s.in(rid, base, ours, theirs)
	if err != nil {
		return "", nil, err
	}
	out := &start{max: maxConflicts}
	err = s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Page, Dir: dir, Stdout: out,
		Args: []string{"merge-tree", "--write-tree", "-z", "--name-only", "--no-messages", "--merge-base=" + base, ours, theirs}})
	var ee *gitproc.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.Code == 1) {
		return "", nil, err
	}
	list := string(out.b)
	if len(list) == out.max { // the last name may be cut
		list = list[:strings.LastIndexByte(list, 0)+1]
	}
	parts := strings.Split(strings.TrimRight(list, "\x00"), "\x00")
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
