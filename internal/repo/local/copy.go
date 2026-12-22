package local

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/repo"
)

// alternates lets one Git process read the objects of another repo too.
func alternates(dir string) string {
	return "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoteConfig(filepath.Join(dir, "objects"))
}

func (s *Store) also(ctx context.Context) []string {
	if dir, err := s.path(repo.AlsoObjectsOf(ctx)); err == nil {
		return []string{alternates(dir)}
	}
	return nil
}

func (s *Store) Copy(ctx context.Context, from, to string, oids []string, max int64) (int64, error) {
	dir, err := s.in(to, oids...)
	if err != nil {
		return 0, err
	}
	src, err := s.path(from)
	if err != nil {
		return 0, err
	}
	have, err := s.Refs(ctx, to, "refs/")
	if err != nil {
		return 0, err
	}
	var in strings.Builder
	for _, o := range oids {
		in.WriteString(o + "\n")
	}
	// Whatever a ref needs is there for sure. Loose ends may be about to go.
	for _, r := range have {
		in.WriteString("^" + r.OID + "\n")
	}
	// The pack goes through a file, so that only one Git process runs at a time
	// and nothing is kept of one that is too large. Sweep knows the name.
	tmp, err := os.CreateTemp(dir, "trash-")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	out := &limited{w: tmp, left: max}
	err = s.run.Run(ctx, gitproc.Cmd{
		Repo: to, Class: gitproc.Heavy, Dir: dir, Env: []string{alternates(src)}, Stdin: strings.NewReader(in.String()), Stdout: out,
		Args: []string{"pack-objects", "--revs", "--stdout", "--delta-base-offset", "-q"},
	})
	if out.over {
		return 0, repo.ErrTooLarge
	} else if err != nil {
		return 0, err
	}
	var head [12]byte // "PACK", version, number of objects
	if _, err := tmp.ReadAt(head[:], 0); err != nil {
		return 0, err
	}
	if binary.BigEndian.Uint32(head[8:]) == 0 {
		return 0, nil
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	err = s.run.Run(ctx, gitproc.Cmd{Repo: to, Class: gitproc.Heavy, Dir: dir, Stdin: tmp, Stdout: io.Discard, Args: []string{"index-pack", "--stdin"}})
	return max - out.left, err
}

type limited struct {
	w    io.Writer
	left int64
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		l.over = true
		return 0, repo.ErrTooLarge
	}
	n, err := l.w.Write(p)
	l.left -= int64(n)
	return n, err
}

func (s *Store) SetHead(ctx context.Context, rid, branch string) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	return s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Dir: dir, Args: []string{"symbolic-ref", "HEAD", "refs/heads/" + branch}})
}
