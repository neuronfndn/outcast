package browse

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	maxNames      = 16 << 20 // of all files
	maxHits       = 256 << 10
	maxFileHits   = 50 // shown
	maxCodeFiles  = 50
	maxWords      = 200
	searchTimeout = 10 * time.Second
)

// Found is what a search in a repo turned up.
type Found struct {
	Branches []Branch // empty for a repo without commits
	Branch   Branch
	Words    string
	Files    []string // with the words in their name
	Code     []FileHits
	More     bool // there is more than this
	Slow     bool // the code was too much to look through in time
}

type FileHits struct {
	Path  string
	Lines []repo.GrepHit
}

// Words cleans up what someone searches for.
func Words(s string) (string, error) {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD")))
	if utf8.RuneCountInString(s) > maxWords {
		return "", fail.Invalidf("Search for up to %d characters.", maxWords)
	}
	return s, nil
}

// Search looks for words in the names of files and in their text, on one
// branch. An empty branch means the default one.
func (s *Service) Search(ctx context.Context, r *repo.Repo, branch, words string) (*Found, error) {
	words, err := Words(words)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	f := &Found{Words: words}
	if f.Branches, err = s.branches(ctx, r); err != nil || len(f.Branches) == 0 {
		return f, busy(err)
	}
	f.Branch = f.Branches[0]
	if branch != "" {
		i := slices.IndexFunc(f.Branches, func(b Branch) bool { return b.Name == branch })
		if i < 0 {
			return nil, fail.ErrNotFound
		}
		f.Branch = f.Branches[i]
	}
	if words == "" {
		return f, nil
	}
	if utf8.RuneCountInString(words) < 2 {
		return nil, fail.Invalid("Search for at least 2 characters.")
	}
	names, err := cache.Through(s.cache, r.ID+" files "+f.Branch.OID, func() ([]string, int, error) {
		list, err := s.store.Files(ctx, r.ID, f.Branch.OID, maxNames)
		size := 0
		for _, n := range list {
			size += len(n) + 16
		}
		return list, size, err
	})
	if errors.Is(err, repo.ErrTooLarge) {
		f.More = true
	} else if err != nil {
		return nil, busy(err)
	}
	f.names(names)
	type code struct {
		hits []repo.GrepHit
		more bool
	}
	found, err := cache.Through(s.cache, fmt.Sprintf("%s grep %s %q", r.ID, f.Branch.OID, words), func() (code, int, error) {
		ctx, cancel := context.WithTimeout(ctx, searchTimeout)
		defer cancel()
		hits, more, err := s.store.Grep(ctx, r.ID, f.Branch.OID, words, maxHits)
		size := 100
		for _, h := range hits {
			size += len(h.Path) + len(h.Text) + 50
		}
		return code{hits, more}, size, err
	})
	if errors.Is(err, context.DeadlineExceeded) {
		f.Slow = true
		return f, nil
	} else if err != nil {
		return nil, err
	}
	f.More = f.More || found.more
	for _, h := range found.hits {
		if n := len(f.Code); n == 0 || f.Code[n-1].Path != h.Path {
			if n == maxCodeFiles {
				f.More = true
				break
			}
			f.Code = append(f.Code, FileHits{Path: h.Path})
		}
		last := &f.Code[len(f.Code)-1]
		last.Lines = append(last.Lines, h)
	}
	return f, nil
}

// names picks the files that fit, those with the words in the last part of
// their path first.
func (f *Found) names(all []string) {
	low := strings.ToLower(f.Words)
	var rest []string
	for _, n := range all {
		switch l := strings.ToLower(n); {
		case strings.Contains(path.Base(l), low):
			f.Files = append(f.Files, n)
		case strings.Contains(l, low):
			rest = append(rest, n)
		}
	}
	if f.Files = append(f.Files, rest...); len(f.Files) > maxFileHits {
		f.Files, f.More = f.Files[:maxFileHits], true
	}
}
