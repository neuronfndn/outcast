package profile

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/gitobj"
	"github.com/neuronfndn/outcast/internal/repo"
)

const (
	heads       = "refs/heads/"
	maxBranches = 20   // looked at in one push
	maxCommits  = 1000 // looked at in one branch
	chunk       = 200
	maxChunk    = 4 << 20
	maxNames    = 8 << 20
	keepMonths  = 12
	workTimeout = 2 * time.Minute

	emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
)

// Follower counts pushed commits and notices what language a repo is in.
func (s *Service) Follower() events.Consumer { return follower{s} }

type follower struct{ s *Service }

func (follower) Name() string { return "profile-push" }

func (f follower) Handle(ctx context.Context, e events.Event) error {
	if e.Type != repo.EventPush && e.Type != repo.EventFilled {
		return nil
	}
	var push repo.PushEvent // stays empty for a new fork or import: its history is not news
	if e.Type == repo.EventPush {
		if err := json.Unmarshal(e.Payload, &push); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, workTimeout)
	defer cancel()
	r, err := f.s.db.Read().RepoByID(ctx, e.RepoID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.State == "deleting" {
		return nil
	} else if err != nil {
		return err
	}
	if r.ParentID != "" { // work in a fork counts once it is merged
		push.Updates = nil
	}
	branches := 0
	for _, u := range push.Updates {
		if !strings.HasPrefix(u.Ref, heads) || u.New == repo.ZeroOID {
			continue
		}
		if branches++; branches > maxBranches {
			break
		}
		if err := f.s.count(ctx, e.RepoID, e.ActorID, u, push.Credit); err != nil {
			return err
		}
	}
	return f.s.language(ctx, e.RepoID)
}

// count records the commits in a push that the pusher wrote. Git lets anyone
// put any name on a commit, so "wrote" means the same address as whoever made
// the newest one. This keeps the history of an imported project from counting
// as the work of the person who imported it. With credit, it is about someone
// else, who made the commit named there.
func (s *Service) count(ctx context.Context, repoID, userID string, u repo.RefUpdate, credit *repo.Credit) error {
	example := u.New
	if credit != nil {
		userID, example = credit.UserID, credit.Commit
	}
	tip, err := s.commits(ctx, repoID, []string{example})
	if errors.Is(err, repo.ErrMissing) || errors.Is(err, repo.ErrTooLarge) {
		return nil // replaced since, or not worth reading
	} else if err != nil {
		return err
	}
	me := address(tip[0].Get("committer"))
	q := repo.RevQuery{To: u.New, ByDate: true, Max: maxCommits}
	var oids []string
	if u.Old != repo.ZeroOID {
		q.From = u.Old
		if oids, err = s.store.RevList(ctx, repoID, q); err != nil {
			q.From = "" // the old commit may be gone; known commits count once anyway
		}
	}
	if q.From == "" {
		if oids, err = s.store.RevList(ctx, repoID, q); err != nil {
			return err
		}
	}
	now := time.Now()
	oldest := now.AddDate(0, -keepMonths, 0)
	var rows []dbq.AddContributionParams
	for len(oids) > 0 {
		n := min(len(oids), chunk)
		list, err := s.commits(ctx, repoID, oids[:n])
		oids = oids[n:]
		if errors.Is(err, repo.ErrTooLarge) {
			continue
		} else if err != nil {
			return err
		}
		for _, c := range list {
			at := c.Authored()
			if address(c.Get("author")) != me || len(c.Parents()) > 1 || at.Before(oldest) {
				continue
			}
			if at.After(now) {
				at = now
			}
			sum := sha256.Sum256([]byte(c.Get("author") + "\n" + c.Subject()))
			rows = append(rows, dbq.AddContributionParams{RepoID: repoID, Key: hex.EncodeToString(sum[:12]), UserID: userID, AuthoredAt: at.Unix()})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		for _, r := range rows {
			if err := q.AddContribution(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) commits(ctx context.Context, repoID string, oids []string) ([]gitobj.Commit, error) {
	objs, err := s.store.ReadObjects(ctx, repoID, oids, maxChunk)
	if err != nil {
		return nil, err
	}
	out := make([]gitobj.Commit, len(objs))
	for i, o := range objs {
		if out[i], err = gitobj.ParseCommit(o); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// address is the email in an author or committer line.
func address(line string) string {
	_, a, _ := strings.Cut(line, "<")
	a, _, _ = strings.Cut(a, ">")
	return strings.ToLower(strings.TrimSpace(a))
}

func (s *Service) language(ctx context.Context, repoID string) error {
	refs, err := s.store.Refs(ctx, repoID, heads)
	if err != nil || len(refs) == 0 {
		return err
	}
	tip := refs[0].OID
	for _, name := range []string{"master", "main"} { // main wins
		for _, r := range refs {
			if r.Name == heads+name {
				tip = r.OID
			}
		}
	}
	out, err := s.store.Diff(ctx, repoID, emptyTree, tip, repo.DiffOptions{Stat: true, Max: maxNames})
	if errors.Is(err, repo.ErrTooLarge) {
		return nil
	} else if err != nil {
		return err
	}
	lang := mostUsed(strings.Split(string(out), "\x00"))
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetRepoLanguage(ctx, dbq.SetRepoLanguageParams{Language: lang, ID: repoID})
	})
}

// mostUsed is the language with the most files. fields alternate between a
// status and a path; a status never looks like a file with an extension.
func mostUsed(fields []string) string {
	count := map[string]int{}
	best := ""
	for _, f := range fields {
		if borrowed(f) {
			continue
		}
		l := languages[strings.ToLower(path.Ext(f))]
		if l == "" {
			continue
		}
		count[l]++
		if best == "" || count[l] > count[best] || count[l] == count[best] && l < best {
			best = l
		}
	}
	return best
}

// borrowed tells whether a file is usually someone else's code.
func borrowed(p string) bool {
	for dir := range strings.SplitSeq(path.Dir(p), "/") {
		switch dir {
		case "vendor", "node_modules", "third_party", "dist":
			return true
		}
	}
	return false
}

var languages = map[string]string{
	".go": "Go", ".rs": "Rust", ".c": "C", ".h": "C", ".cc": "C++", ".cpp": "C++", ".cxx": "C++", ".hpp": "C++", ".cs": "C#",
	".js": "JavaScript", ".mjs": "JavaScript", ".cjs": "JavaScript", ".jsx": "JavaScript", ".ts": "TypeScript", ".tsx": "TypeScript", ".mts": "TypeScript",
	".py": "Python", ".rb": "Ruby", ".php": "PHP", ".java": "Java", ".kt": "Kotlin", ".kts": "Kotlin", ".swift": "Swift", ".m": "Objective-C",
	".scala": "Scala", ".clj": "Clojure", ".ex": "Elixir", ".exs": "Elixir", ".erl": "Erlang", ".hs": "Haskell", ".ml": "OCaml", ".lua": "Lua",
	".zig": "Zig", ".nim": "Nim", ".dart": "Dart", ".r": "R", ".jl": "Julia", ".pl": "Perl", ".sh": "Shell", ".bash": "Shell", ".zsh": "Shell",
	".nix": "Nix", ".vue": "Vue", ".svelte": "Svelte", ".astro": "Astro", ".html": "HTML", ".css": "CSS", ".scss": "CSS", ".tex": "TeX", ".gd": "GDScript",
}
