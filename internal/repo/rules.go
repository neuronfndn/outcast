package repo

import (
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/plain"
)

const (
	maxRules    = 20
	maxRequired = 20

	MaxCheckName = 100
)

// Rules lists the branches that need approvals or checks before anything
// reaches them.
func (m *Manager) Rules(ctx context.Context, repoID string) ([]dbq.ReviewRule, error) {
	return m.db.Read().ReviewRules(ctx, repoID)
}

func ruleOf(rules []dbq.ReviewRule, branch string) dbq.ReviewRule {
	i := slices.IndexFunc(rules, func(r dbq.ReviewRule) bool { return strings.EqualFold(r.Branch, branch) })
	if i < 0 {
		return dbq.ReviewRule{}
	}
	return rules[i]
}

// Approvals is how many a branch needs.
func Approvals(rules []dbq.ReviewRule, branch string) int {
	return int(ruleOf(rules, branch).Approvals)
}

// Checks names those that have to pass before anything reaches a branch.
func Checks(rules []dbq.ReviewRule, branch string) []string { return CheckNames(ruleOf(rules, branch)) }

func CheckNames(r dbq.ReviewRule) []string {
	return strings.FieldsFunc(r.Checks, func(c rune) bool { return c == '\n' })
}

// Guarded reports whether a branch only changes through push requests.
func Guarded(rules []dbq.ReviewRule, branch string) bool { return ruleOf(rules, branch).Branch != "" }

// SetRule makes a branch ask for approvals, checks or both. checks has a name
// on each line.
func (m *Manager) SetRule(ctx context.Context, r *Repo, branch string, approvals int, checks string) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || len(branch) > 200 || strings.ContainsFunc(branch, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) {
		return fail.Invalid("Enter the name of a branch.")
	}
	if approvals < 0 || approvals > 10 {
		return fail.Invalid("Choose between 0 and 10 approvals.")
	}
	var names []string
	for line := range strings.SplitSeq(checks, "\n") {
		name, err := plain.Line(line, "The name of a check", MaxCheckName)
		if err != nil {
			return err
		}
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) > maxRequired {
		return fail.Invalidf("A branch can require up to %d checks.", maxRequired)
	}
	if approvals == 0 && len(names) == 0 {
		return fail.Invalid("Ask for at least one approval, or name a check.")
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		have, err := q.ReviewRules(ctx, r.ID)
		if err != nil {
			return err
		}
		if len(have) >= maxRules && !Guarded(have, branch) {
			return fail.Invalidf("Up to %d branches can be protected.", maxRules)
		}
		return q.SetReviewRule(ctx, dbq.SetReviewRuleParams{RepoID: r.ID, Branch: branch, Approvals: int64(approvals), Checks: strings.Join(names, "\n")})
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

// checkRules refuses changes to protected branches, by anyone. Only
// making such a branch is open, because there is nothing to review it against.
func checkRules(rules []dbq.ReviewRule, updates []RefUpdate, reviewed string) error {
	for _, u := range updates {
		branch, ok := strings.CutPrefix(u.Ref, heads)
		if !ok || u.Ref == reviewed || u.Old == ZeroOID {
			continue
		}
		if Approvals(rules, branch) > 0 {
			return fail.Invalidf("%s only changes through push requests that were approved. Push to another branch and open one.", branch)
		} else if Guarded(rules, branch) {
			return fail.Invalidf("%s only changes through push requests that passed their checks. Push to another branch and open one.", branch)
		}
	}
	return nil
}
