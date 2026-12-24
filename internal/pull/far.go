package pull

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/repo"
)

// People of other Casts take part with IDs like ~amy@a.example. Their Cast
// vouches for each thing they do, and package casts checks that. A fork there
// is written the same way, like ~amy@a.example/kelp, where a push request here
// has the ID of the repo that it comes from.

// Guest is someone on another Cast who does something here.
func Guest(name, host string) repo.Actor {
	return repo.Actor{UserID: sureStranger + name + "@" + host, Username: name + "@" + host}
}

// GuestOf takes the ID of such a person apart.
func GuestOf(id string) (name, host string, ok bool) {
	p, ok := stranger(id)
	return p.Name, p.From, ok && p.Sure
}

// Far knows the repos on other Casts.
type Far interface {
	// Tip is the newest commit of a branch, or empty if there is none.
	Tip(ctx context.Context, owner, host, name, branch string) (string, error)
	// Address is where Git finds a repo.
	Address(owner, host, name string) string
}

// SetFar has to be called before anything else.
func (s *Service) SetFar(f Far) { s.far = f }

var farName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)

// farRepo reads the full name of a fork on another Cast.
func farRepo(from string) (owner, host, name string, ok bool) {
	full, ok := strings.CutPrefix(from, sureStranger)
	who, name, _ := strings.Cut(full, "/")
	owner, host, _ = strings.Cut(who, "@")
	return owner, host, name, ok && host != "" && account.CheckUsername(owner) == nil && farName.MatchString(name)
}

// forkName is what readers see, out of the names of repos here.
func forkName(names map[string]string, from string) string {
	if _, _, _, ok := farRepo(from); ok {
		return from[1:]
	}
	return names[from]
}

type farKey struct{}

// ahead asks for a branch of a fork on another Cast and takes in its commits,
// before the repo is locked, so that a slow server holds up nobody else. What
// follows with the returned context finds the branch where it was then.
func (s *Service) ahead(ctx context.Context, actor string, to dbq.Repo, from, branch string) (context.Context, error) {
	owner, host, name, ok := farRepo(from)
	if !ok {
		return ctx, nil
	}
	tip, err := s.far.Tip(ctx, owner, host, name, branch)
	if err != nil {
		return ctx, err
	}
	branches := map[string]string{}
	if tip != "" {
		branches[branch] = tip
		_, err := s.commit(ctx, to.ID, tip)
		if errors.Is(err, repo.ErrMissing) {
			if err = s.repos.BringFar(ctx, actor, s.far.Address(owner, host, name), branch, to); err == nil {
				_, err = s.commit(ctx, to.ID, tip)
			}
			if errors.Is(err, repo.ErrMissing) {
				err = fail.Invalid("The branch changed at the same time. Try again.")
			}
		}
		if err != nil {
			return ctx, err
		}
	}
	return context.WithValue(ctx, farKey{}, branches), nil
}

// CatchUp takes in what was pushed to the fork on another Cast that a push
// request comes from. That Cast says so.
func (s *Service) CatchUp(ctx context.Context, a repo.Actor, r *repo.Repo, number int64) error {
	p, stackID, err := s.byNumber(ctx, r.ID, number)
	if err != nil {
		return err
	}
	_, host, _, ok := farRepo(p.From)
	if _, by, guest := GuestOf(a.UserID); !ok || !guest || by != host || r.Access < repo.Read {
		return fail.ErrForbidden
	}
	if p.State != Open || p.Unreadable {
		return nil
	}
	if ctx, err = s.ahead(ctx, a.UserID, r.Repo, p.From, p.Source); err != nil {
		return err
	}
	if stackID != "" {
		return s.followStack(ctx, r.ID, a.UserID, stackID, p.From, p.Source, "", repo.RefUpdate{})
	}
	return s.followPull(ctx, r.ID, a.UserID, p.ID, p.From, p.Source, "", repo.RefUpdate{})
}

// need brings the newest commit of a branch of the original into a fork, if it
// went on since. Only comparisons need it.
func (s *Service) need(ctx context.Context, actor string, fork *repo.Repo, branch, oid, address string) error {
	_, err := s.commit(ctx, fork.ID, oid)
	if !errors.Is(err, repo.ErrMissing) {
		return err
	}
	if err := s.repos.BringFar(ctx, actor, address, branch, fork.Repo); err != nil {
		return err
	}
	if _, err = s.commit(ctx, fork.ID, oid); errors.Is(err, repo.ErrMissing) {
		return fail.Invalid("The branch changed at the same time. Try again.")
	}
	return err
}

// RangeFar tells which commits a push request from a branch of a fork here has,
// to a branch elsewhere that is at onto. head is empty without such a branch.
func (s *Service) RangeFar(ctx context.Context, actor string, fork *repo.Repo, source, target, onto, address string) (base, head string, err error) {
	branches, err := s.branches(ctx, fork.ID)
	if head = branches[source]; err != nil || head == "" {
		return "", "", err
	}
	if err := s.need(ctx, actor, fork, target, onto, address); err != nil {
		return "", "", err
	}
	if base, err = s.mergeBase(ctx, fork.ID, onto, head); err != nil {
		return "", "", err
	} else if base == "" {
		return "", "", errUnrelated
	} else if base == head {
		return "", "", fail.Invalidf("%s has no commits that %s does not have already.", cut(source, 100), cut(target, 100))
	}
	return base, head, nil
}

// Knows tells whether a repo here has a commit.
func (s *Service) Knows(ctx context.Context, repoID, oid string) (bool, error) {
	_, err := s.commit(ctx, repoID, oid)
	if errors.Is(err, repo.ErrMissing) {
		return false, nil
	}
	return err == nil, err
}

// ProposeFar previews a push request from fork, which is here, to a repo on
// another Cast. onto is where its target branch is, and address where to find
// the repo.
func (s *Service) ProposeFar(ctx context.Context, actor string, fork *repo.Repo, pr *Proposal, onto, address string) error {
	ctx, cancel := context.WithTimeout(ctx, workTimeout)
	defer cancel()
	branches, err := s.branches(ctx, fork.ID)
	if err != nil {
		return busy(ctx, err)
	}
	pr.Sources = slices.Sorted(maps.Keys(branches))
	if pr.Source == "" {
		return nil
	}
	err = func() error {
		head := branches[pr.Source]
		if head == "" {
			return fail.Invalidf("There is no branch named %q.", cut(pr.Source, 100))
		}
		if onto == "" {
			return fail.Invalidf("There is no branch named %q.", cut(pr.Target, 100))
		}
		if err := s.need(ctx, actor, fork, pr.Target, onto, address); err != nil {
			return err
		}
		return s.describe(ctx, fork.ID, onto, head, pr)
	}()
	var inv fail.Invalid
	if errors.As(err, &inv) {
		pr.Problem, err = inv.Error(), nil
	}
	return busy(ctx, err)
}
