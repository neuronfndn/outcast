package local

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/repo"
)

func (s *Store) Export(ctx context.Context, rid string, w io.Writer) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	return s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Heavy, Dir: dir, Stdout: w, Args: []string{"bundle", "create", "-q", "--version=2", "-", "--all"}})
}

const (
	maxBundleRefs = 200_000
	errBundle     = fail.Invalid("The code of this repo is damaged in the pod.")
)

// The same exceptions as for pushes, which old repos need.
const strict = "--strict=zeroPaddedFilemode=ignore,missingSpaceBeforeDate=ignore,badTimezone=ignore"

func (s *Store) Unbundle(ctx context.Context, rid string, r io.Reader, max int64) ([]repo.Ref, error) {
	dir, err := s.path(rid)
	if err != nil {
		return nil, err
	}
	// The head of a bundle is read here, so that Git gets only a pack.
	in := bufio.NewReaderSize(r, 8<<10)
	line := func() (string, error) {
		b, err := in.ReadSlice('\n')
		if err != nil {
			return "", errBundle
		}
		return string(b[:len(b)-1]), nil
	}
	if l, err := line(); err != nil || l != "# v2 git bundle" {
		return nil, errBundle
	}
	var refs []repo.Ref
	for {
		l, err := line()
		if err != nil {
			return nil, err
		}
		if l == "" {
			break
		}
		oid, name, ok := strings.Cut(l, " ")
		if !ok || !oidRE.MatchString(oid) || len(refs) == maxBundleRefs { // also when it needs commits from elsewhere
			return nil, errBundle
		}
		refs = append(refs, repo.Ref{Name: name, OID: oid})
	}
	err = s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Heavy, Dir: dir, Stdin: in, Stdout: io.Discard,
		Args: []string{"index-pack", "--stdin", strict, "--max-input-size=" + strconv.FormatInt(max, 10)}})
	var ee *gitproc.ExitError
	switch {
	case errors.As(err, &ee) && strings.Contains(ee.Stderr, "maximum allowed size"):
		return nil, repo.ErrTooLarge
	case errors.As(err, &ee):
		s.log.Info("bundle refused", "repo", rid, "err", err)
		return nil, errBundle
	case err != nil:
		return nil, err
	}
	// Git stops where the pack ends. Whoever checks the whole file wants it all.
	if _, err := io.Copy(io.Discard, in); err != nil {
		return nil, fmt.Errorf("%w (%w)", errBundle, err)
	}
	return refs, nil
}
