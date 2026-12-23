package local

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/repo"
)

// filesDir is inside each repo, next to what Git keeps there, so that the
// files share its size, backups and end.
const filesDir = "files"

func (s *Store) filePath(rid, fid string) (string, error) {
	dir, err := s.path(rid)
	if err != nil {
		return "", err
	}
	if !id.Valid(fid) {
		return "", fmt.Errorf("invalid file id %q", fid)
	}
	return filepath.Join(dir, filesDir, fid), nil
}

func (s *Store) SaveFile(ctx context.Context, rid, fid string, r io.Reader, max int64) (size int64, sum string, err error) {
	to, err := s.filePath(rid, fid)
	if err != nil {
		return 0, "", err
	}
	// Sweep knows the name, should the server stop halfway.
	tmp, err := os.CreateTemp(filepath.Dir(filepath.Dir(to)), "trash-")
	if err != nil {
		return 0, "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	size, err = io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, max+1))
	switch {
	case err != nil:
		return 0, "", err
	case size > max:
		return 0, "", repo.ErrTooLarge
	case ctx.Err() != nil:
		return 0, "", ctx.Err()
	}
	if err := tmp.Sync(); err != nil {
		return 0, "", err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return 0, "", err
	}
	return size, hex.EncodeToString(h.Sum(nil)), os.Rename(tmp.Name(), to)
}

func (s *Store) OpenFile(_ context.Context, rid, fid string) (io.ReadSeekCloser, error) {
	p, err := s.filePath(rid, fid)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fail.ErrNotFound
	} else if err != nil {
		return nil, err
	}
	return f, nil
}

func (s *Store) DeleteFile(_ context.Context, rid, fid string) error {
	p, err := s.filePath(rid, fid)
	if err != nil {
		return err
	}
	if err := os.Remove(p); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) Tags(ctx context.Context, rid string) ([]repo.Tag, error) {
	dir, err := s.path(rid)
	if err != nil {
		return nil, err
	}
	out, err := s.run.Output(ctx, maxRefList, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Dir: dir, Args: []string{
		"for-each-ref", "--sort=-creatordate", "--format=%(refname)%00%(objecttype)%00%(objectname)%00%(*objecttype)%00%(*objectname)%00%(creatordate:unix)", "refs/tags/"}})
	if err != nil {
		return nil, err
	}
	var tags []repo.Tag
	for line := range strings.Lines(string(out)) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), "\x00")
		if len(f) != 6 {
			return nil, fmt.Errorf("git for-each-ref: got %.200q", line)
		}
		t := repo.Tag{Name: strings.TrimPrefix(f[0], "refs/tags/"), OID: f[2]}
		t.At, _ = strconv.ParseInt(f[5], 10, 64) // there may be no date
		if f[1] == "commit" {
			t.Commit = f[2]
		} else if f[3] == "commit" {
			t.Commit = f[4]
		}
		tags = append(tags, t)
	}
	return tags, nil
}

func (s *Store) Archive(ctx context.Context, rid, commit, format, folder string, w io.Writer) error {
	dir, err := s.in(rid, commit)
	if err != nil {
		return err
	}
	if format != "zip" && format != "tar.gz" {
		return fmt.Errorf("invalid archive format %q", format)
	}
	return s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Heavy, Dir: dir, Stdout: w,
		Args: []string{"archive", "--format=" + format, "--prefix=" + strings.Trim(folder, "/") + "/", commit}})
}
