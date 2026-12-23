package admin

import (
	"context"
	"database/sql"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/plain"
)

const (
	maxReason  = 1000
	maxExcerpt = 2000
	maxOpen    = 20 // reports by one person
	keepClosed = 180 * 24 * time.Hour
)

// Report is what someone tells the staff about. The caller has checked that the
// reporter can see it.
type Report struct {
	Kind, Target, RepoID string
	Subject              string // user ID of whoever is responsible
	Label, URL, Excerpt  string
}

func (s *Service) Report(ctx context.Context, userID string, r Report, reason string) error {
	reason = plain.Text(reason)
	if reason == "" {
		return fail.Invalid("Say what is wrong.")
	}
	if utf8.RuneCountInString(reason) > maxReason {
		return fail.Invalidf("A report can be up to %d characters.", maxReason)
	}
	if r.Subject == userID {
		return fail.Invalid("This is yours. You can change or delete it yourself.")
	}
	if x := []rune(r.Excerpt); len(x) > maxExcerpt {
		r.Excerpt = string(x[:maxExcerpt]) + "…"
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		n, err := q.CountReportsBy(ctx, userID)
		if err != nil {
			return err
		}
		if n >= maxOpen {
			return fail.Invalidf("You have %d reports waiting. Give the staff some time first.", n)
		}
		err = q.AddReport(ctx, dbq.AddReportParams{ID: id.New(), ReporterID: userID, Kind: r.Kind, Target: r.Target, RepoID: r.RepoID,
			SubjectID: r.Subject, Label: r.Label, Url: r.URL, Excerpt: r.Excerpt, Reason: reason, CreatedAt: time.Now().Unix()})
		if db.IsUnique(err) {
			return fail.Invalid("You reported this already. The staff will look at it.")
		}
		return err
	})
}

func (s *Service) Waiting(ctx context.Context) (int64, error) {
	return s.db.Read().CountOpenReports(ctx)
}

func (s *Service) Reports(ctx context.Context) (open []dbq.OpenReportsRow, closed []dbq.ClosedReportsRow, err error) {
	if open, err = s.db.Read().OpenReports(ctx); err != nil {
		return nil, nil, err
	}
	closed, err = s.db.Read().ClosedReports(ctx)
	return open, closed, err
}

// OpenReport finds a report that nobody has handled yet.
func (s *Service) OpenReport(ctx context.Context, reportID string) (dbq.Report, error) {
	r, err := s.db.Read().ReportByID(ctx, reportID)
	if err != nil || r.ClosedAt != nil {
		return r, fail.ErrNotFound
	}
	return r, nil
}

// Close handles a report and all others about the same thing. outcome is
// "dismissed", "hidden", "disabled" or "suspended". Only hiding happens here;
// for the last two, the caller has done it.
func (s *Service) Close(ctx context.Context, sess *account.Session, r dbq.Report, outcome string) error {
	return s.accounts.StaffTx(ctx, sess, "report."+outcome, r.Label, nil, func(q *dbq.Queries) error {
		now := time.Now().Unix()
		if outcome == "hidden" {
			if r.Kind != "comment" {
				return fail.ErrNotFound
			}
			if _, err := q.RepoByID(ctx, r.RepoID); errors.Is(err, sql.ErrNoRows) {
				return fail.Invalid("The repo of this comment is gone. Dismiss the report.")
			}
			if err := q.HideComment(ctx, dbq.HideCommentParams{RepoID: r.RepoID, CommentID: r.Target, CreatedAt: now}); err != nil {
				return err
			}
		}
		rows, err := q.CloseReports(ctx, dbq.CloseReportsParams{ClosedAt: &now, ClosedBy: sess.User.Username, Outcome: outcome, Kind: r.Kind, Target: r.Target})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return fail.ErrNotFound
		}
		for _, x := range rows {
			// Without the outcome, which concerns someone else.
			if err := q.CreateNotice(ctx, dbq.CreateNoticeParams{ID: id.New(), UserID: x.ReporterID, Body: "Thank you for your report about " + x.Label + ". The staff has looked at it.", CreatedAt: now}); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClosedReport finds a report whose outcome can be undone.
func (s *Service) ClosedReport(ctx context.Context, reportID string) (dbq.Report, error) {
	r, err := s.db.Read().ReportByID(ctx, reportID)
	if err != nil || r.ClosedAt == nil || r.Outcome != "hidden" && r.Outcome != "disabled" && r.Outcome != "suspended" {
		return r, fail.ErrNotFound
	}
	return r, nil
}

// Undo takes back what a report led to. As with Close, the caller lifts a
// suspension or enables a repo.
func (s *Service) Undo(ctx context.Context, sess *account.Session, r dbq.Report) error {
	return s.accounts.StaffTx(ctx, sess, "report.undone", r.Label, nil, func(q *dbq.Queries) error {
		if r.Outcome == "hidden" {
			if err := q.UnhideComment(ctx, dbq.UnhideCommentParams{RepoID: r.RepoID, CommentID: r.Target}); err != nil {
				return err
			}
		}
		return one(q.UndoReports(ctx, dbq.UndoReportsParams{ClosedBy: sess.User.Username, Kind: r.Kind, Target: r.Target, Outcome: r.Outcome}))
	})
}

// Prune forgets old reports.
func (s *Service) Prune(ctx context.Context) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		before := time.Now().Add(-keepClosed).Unix()
		return q.PruneReports(ctx, &before)
	})
}
