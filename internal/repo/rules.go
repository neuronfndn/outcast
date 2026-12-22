package repo

import (
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

const maxRules = 20

// Rules lists the branches that need approvals before anything reaches them.
func (m *Manager) Rules(ctx context.Context, repoID string) ([]dbq.ReviewRule, error) {
	return m.db.Read().ReviewRules(ctx, repoID)
}

// Approvals is how many a branch needs.
func Approvals(rules []dbq.ReviewRule, branch string) int {
	i := slices.IndexFunc(rules, func(r dbq.ReviewRule) bool { return strings.EqualFold(r.Branch, branch) })
	if i < 0 {
		return 0
	}
	return int(rules[i].Approvals)
}

func (m *Manager) SetRule(ctx context.Context, r *Repo, branch string, approvals int) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || len(branch) > 200 || strings.ContainsFunc(branch, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) {
		return fail.Invalid("Enter the name of a branch.")
	}
	if approvals < 1 || approvals > 10 {
		return fail.Invalid("Choose between 1 and 10 approvals.")
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		have, err := q.ReviewRules(ctx, r.ID)
		if err != nil {
			return err
		}
		if len(have) >= maxRules && Approvals(have, branch) == 0 {
			return fail.Invalidf("Up to %d branches can require reviews.", maxRules)
		}
		return q.SetReviewRule(ctx, dbq.SetReviewRuleParams{RepoID: r.ID, Branch: branch, Approvals: int64(approvals)})
	})
}

func (m *Manager) RemoveRule(ctx context.Context, r *Repo, branch string) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		n, err := q.RemoveReviewRule(ctx, dbq.RemoveReviewRuleParams{RepoID: r.ID, Branch: branch})
		if err == nil && n == 0 {
			return fail.ErrNotFound
		}
		return err
	})
}

// checkRules refuses changes to branches that need reviews, by anyone. Only
// making such a branch is open, because there is nothing to review it against.
func checkRules(rules []dbq.ReviewRule, updates []RefUpdate, reviewed string) error {
	for _, u := range updates {
		branch, ok := strings.CutPrefix(u.Ref, heads)
		if !ok || u.Ref == reviewed || u.Old == ZeroOID {
			continue
		}
		if Approvals(rules, branch) > 0 {
			return fail.Invalidf("%s only changes through push requests that were approved. Push to another branch and open one.", branch)
		}
	}
	return nil
}
