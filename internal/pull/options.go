package pull

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/repo"
)

// pushWait is how long someone who pushes waits for their push request.
const pushWait = 40 * time.Second

// options are what git push -o can say. Any known one asks for a push request.
type options struct {
	title, target, repo string
	description         []string // one option can hold only one line
	stack               bool
	wanted              bool
	unknown             []string
}

func parseOptions(list []string) (o options) {
	for _, x := range list {
		key, v, _ := strings.Cut(x, "=")
		switch key {
		case repo.AllowOption: // read before the push went through
			continue
		case "push-request":
		case "title":
			o.title = v
		case "description":
			o.description = append(o.description, v)
		case "into":
			o.target = v
		case "repo":
			o.repo = v
		case "stack":
			o.stack = true
		default:
			o.unknown = append(o.unknown, key)
			continue
		}
		o.wanted = true
	}
	return o
}

// FromPush opens a push request for a branch that was just pushed. The push
// itself went through already, so problems are only told.
func (s *Service) FromPush(ctx context.Context, a repo.Actor, r *repo.Repo, moved []repo.RefUpdate, list []string) string {
	o := parseOptions(list)
	var notes []string
	if len(o.unknown) > 0 {
		notes = append(notes, fmt.Sprintf("Outcast does not know the option %q. It knows push-request, title, description, into, repo and stack.", cut(o.unknown[0], 50)))
	}
	if o.wanted {
		ctx, cancel := context.WithTimeout(ctx, pushWait)
		defer cancel()
		note, err := s.fromPush(ctx, a, r, moved, o)
		var inv fail.Invalid
		switch {
		case err == nil:
		case errors.As(err, &inv):
			note = "The branch was pushed, but there is no push request: " + inv.Error()
		case errors.Is(err, fail.ErrNotFound), errors.Is(err, fail.ErrForbidden):
			note = "The branch was pushed, but there is no push request: you cannot open one there."
		default:
			s.log.Error("push request from a push", "repo", r.ID, "err", err)
			note = "The branch was pushed, but opening the push request did not work. Open it here: " + s.url(r) + "/pulls/new"
		}
		notes = append(notes, note)
	}
	return strings.Join(notes, "\n")
}

func (s *Service) url(r *repo.Repo) string { return s.base + "/" + r.Path() }

func (s *Service) fromPush(ctx context.Context, a repo.Actor, r *repo.Repo, moved []repo.RefUpdate, o options) (string, error) {
	source := ""
	for _, u := range moved {
		name, ok := strings.CutPrefix(u.Ref, heads)
		if !ok || u.New == repo.ZeroOID {
			continue
		}
		if source != "" {
			return "", fail.Invalid("push one branch at a time for that.")
		}
		source = name
	}
	if source == "" {
		return "", fail.Invalid("no branch changed.")
	}
	into, err := s.destination(ctx, a, r, o.repo)
	if err != nil {
		return "", err
	}
	from := ""
	if into.ID != r.ID {
		from = r.ID
	}
	open, err := s.openFrom(ctx, into.ID, from, source)
	if err != nil {
		return "", err
	}
	if open > 0 {
		return fmt.Sprintf("This updates push request #%d: %s/pulls/%d", open, s.url(into), open), nil
	}
	p, err := s.Propose(ctx, a, into, r.Path(), source, o.target)
	if err != nil {
		return "", err
	}
	if p.Target == "" {
		return "", fail.Invalid("say which branch it should go into, with -o into=<branch>.")
	}
	if p.Problem != "" {
		return "", fail.Invalid(p.Problem)
	}
	var n int64
	if o.stack {
		n, err = s.OpenStack(ctx, a, into, r.Path(), source, p.Target)
	} else {
		if o.title != "" {
			p.Title, p.Body = o.title, ""
		}
		if len(o.description) > 0 {
			p.Body = strings.Join(o.description, "\n")
		}
		n, err = s.Open(ctx, a, into, r.Path(), source, p.Target, p.Title, p.Body)
	}
	if err != nil {
		return "", err
	}
	what := "push request"
	if o.stack {
		what = "a stack of push requests, starting with"
	}
	return fmt.Sprintf("Opened %s #%d into %s: %s/pulls/%d", what, n, p.Target, s.url(into), n), nil
}

// destination is the repo that a push request goes to: the named one, or for a
// fork the repo it came from if the person can see that, or the repo itself.
func (s *Service) destination(ctx context.Context, a repo.Actor, r *repo.Repo, name string) (*repo.Repo, error) {
	if name == "" && r.ParentID != "" {
		names, err := s.repos.Names(ctx, a, r.ParentID)
		if err != nil {
			return nil, err
		}
		name = names[r.ParentID]
	}
	if name == "" || strings.EqualFold(name, r.Path()) {
		return r, nil
	}
	owner, short, _ := strings.Cut(name, "/")
	return s.repos.Find(ctx, a, owner, short, repo.Read)
}

// openFrom is the number of the push request, or the bottom one of the stack,
// that is open for a branch. 0 means none.
func (s *Service) openFrom(ctx context.Context, repoID, from, source string) (int64, error) {
	pulls, stacks, err := s.following(ctx, repoID, from, source)
	if err != nil {
		return 0, err
	}
	if len(pulls) > 0 {
		return pulls[0].Number, nil
	}
	if len(stacks) > 0 {
		st, err := s.stackByID(ctx, repoID, stacks[0].ID)
		if err != nil || len(st.Entries) == 0 {
			return 0, err
		}
		p, err := s.byID(ctx, repoID, st.Entries[0].Pull)
		if err != nil {
			return 0, err
		}
		return p.Number, nil
	}
	return 0, nil
}
