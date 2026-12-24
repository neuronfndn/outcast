package account

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/events"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/settings"
)

// AdminTx runs an admin action. It re-reads the actor's rights inside the
// transaction, requires a recent passkey check and writes the audit entry with
// the change, so no admin action can skip any of the three.
func (s *Service) AdminTx(ctx context.Context, sess *Session, action, target string, detail any, fn func(q *dbq.Queries) error) error {
	return s.staffTx(ctx, sess, action, target, detail, func(q *dbq.Queries, by dbq.User) error {
		if by.IsAdmin != 1 {
			return fail.ErrNotFound
		}
		return fn(q)
	})
}

// StaffTx is AdminTx for what moderators can do too.
func (s *Service) StaffTx(ctx context.Context, sess *Session, action, target string, detail any, fn func(q *dbq.Queries) error) error {
	return s.staffTx(ctx, sess, action, target, detail, func(q *dbq.Queries, _ dbq.User) error { return fn(q) })
}

func (s *Service) staffTx(ctx context.Context, sess *Session, action, target string, detail any, fn func(q *dbq.Queries, by dbq.User) error) error {
	if !sess.IsStaff() {
		return fail.ErrNotFound
	}
	if err := s.requireFresh(sess); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		u, err := q.UserByID(ctx, sess.User.ID)
		if err != nil {
			return err
		}
		if u.IsAdmin != 1 && u.IsModerator != 1 || u.State != "active" {
			return fail.ErrNotFound
		}
		if err := fn(q, u); err != nil {
			return err
		}
		return s.audit(ctx, q, sess, action, target, detail)
	})
}

// adminUser runs an admin action on one user.
func (s *Service) adminUser(ctx context.Context, sess *Session, userID, action string, detail any, fn func(q *dbq.Queries, u dbq.User) error) error {
	return s.staffUser(ctx, sess, userID, action, detail, func(q *dbq.Queries, by, u dbq.User) error {
		if by.IsAdmin != 1 {
			return fail.ErrNotFound
		}
		return fn(q, u)
	})
}

// staffUser runs what moderators can also do to a user.
func (s *Service) staffUser(ctx context.Context, sess *Session, userID, action string, detail any, fn func(q *dbq.Queries, by, u dbq.User) error) error {
	u, err := s.db.Read().UserByID(ctx, userID)
	if err != nil {
		return notFound(err)
	}
	return s.staffTx(ctx, sess, action, u.Username, detail, func(q *dbq.Queries, by dbq.User) error {
		u, err := q.UserByID(ctx, userID)
		if err != nil {
			return err
		}
		if u.State == "deleted" {
			return fail.ErrNotFound
		}
		if err := fn(q, by, u); err != nil {
			return err
		}
		n, err := q.CountActiveAdmins(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return fail.Invalid("This is the last admin. Make someone else an admin first.")
		}
		return nil
	})
}

// AdminUsers lists people or organizations by name. only narrows them down.
func (s *Service) AdminUsers(ctx context.Context, kind, search, only, after string, n int64) ([]dbq.User, error) {
	return s.db.Read().ListUsers(ctx, dbq.ListUsersParams{Kind: kind, Search: strings.TrimSpace(search), Only: only, After: after, N: n})
}

func (s *Service) AdminUser(ctx context.Context, id string) (dbq.User, error) {
	u, err := s.db.Read().UserByID(ctx, id)
	if err == nil && u.State == "deleted" {
		err = fail.ErrNotFound
	}
	return u, notFound(err)
}

func (s *Service) SetAdmin(ctx context.Context, sess *Session, userID string, admin bool) error {
	action, v := "user.revoke-admin", int64(0)
	if admin {
		action, v = "user.grant-admin", 1
	}
	return s.adminUser(ctx, sess, userID, action, nil, func(q *dbq.Queries, u dbq.User) error {
		if admin && (u.State != "active" || u.Kind != "person") {
			return fail.Invalid("Only active users can be admins.")
		}
		return q.SetUserAdmin(ctx, dbq.SetUserAdminParams{IsAdmin: v, ID: u.ID})
	})
}

// SetModerator lets someone handle reports, or stops that.
func (s *Service) SetModerator(ctx context.Context, sess *Session, userID string, on bool) error {
	action, v := "user.revoke-moderator", int64(0)
	if on {
		action, v = "user.grant-moderator", 1
	}
	return s.adminUser(ctx, sess, userID, action, nil, func(q *dbq.Queries, u dbq.User) error {
		if on && (u.State != "active" || u.Kind != "person") {
			return fail.Invalid("Only active users can be moderators.")
		}
		return q.SetUserModerator(ctx, dbq.SetUserModeratorParams{IsModerator: v, ID: u.ID})
	})
}

// Staff are the admins and moderators.
func (s *Service) Staff(ctx context.Context) ([]dbq.User, error) { return s.db.Read().ListStaff(ctx) }

// PersonNamed finds an account to give a role to.
func (s *Service) PersonNamed(ctx context.Context, name string) (dbq.User, error) {
	u, err := s.db.Read().UserByName(ctx, strings.TrimSpace(name))
	if errors.Is(err, sql.ErrNoRows) || err == nil && (u.State != "active" || u.Kind != "person") {
		return u, fail.Invalid("There is no user with that name.")
	}
	return u, err
}

// SetVerified gives someone the filled checkmark, or takes it away.
func (s *Service) SetVerified(ctx context.Context, sess *Session, userID string, verified bool) error {
	action, at := "user.unverify", (*int64)(nil)
	if verified {
		now := s.unix()
		action, at = "user.verify", &now
	}
	return s.adminUser(ctx, sess, userID, action, nil, func(q *dbq.Queries, u dbq.User) error {
		if verified && (u.State != "active" || u.Kind == "bot") {
			return fail.Invalid("Only active people and organizations can be verified.")
		}
		return q.SetUserVerified(ctx, dbq.SetUserVerifiedParams{VerifiedAt: at, ID: u.ID})
	})
}

func (s *Service) SetSuspended(ctx context.Context, sess *Session, userID string, suspended bool) error {
	action, state := "user.unsuspend", "active"
	if suspended {
		action, state = "user.suspend", "suspended"
	}
	return s.staffUser(ctx, sess, userID, action, nil, func(q *dbq.Queries, by, u dbq.User) error {
		if by.IsAdmin != 1 && (u.IsAdmin == 1 || u.IsModerator == 1) {
			return fail.Invalid("Only admins can do this to other staff.")
		}
		if err := q.DeleteUserSessions(ctx, dbq.DeleteUserSessionsParams{UserID: u.ID}); err != nil {
			return err
		}
		return q.SetUserState(ctx, dbq.SetUserStateParams{State: state, ID: u.ID})
	})
}

// EventUserDeleted tells the repository service to retire a user's repos.
const EventUserDeleted = "user.deleted"

// DeleteUser also deletes organizations.
func (s *Service) DeleteUser(ctx context.Context, sess *Session, userID string) error {
	return s.adminUser(ctx, sess, userID, "user.delete", nil, func(q *dbq.Queries, u dbq.User) error {
		orphans, err := q.OnlyOwnerOf(ctx, u.ID)
		if err != nil {
			return err
		}
		if len(orphans) > 0 {
			return fail.Invalidf("%s is the only owner of %s. Delete that first, or have them add another owner.", u.Username, strings.Join(orphans, ", "))
		}
		return Retire(ctx, q, u.ID, sess.User.ID)
	})
}

// Retire removes every way to sign in and everything shown on a profile, and
// the same for their bots. The row stays so that the name cannot be taken over.
func Retire(ctx context.Context, q *dbq.Queries, userID, actorID string) error {
	bots, err := q.BotsOf(ctx, &userID)
	if err != nil {
		return err
	}
	for _, b := range bots { // which have none of their own
		if err := Retire(ctx, q, b.ID, actorID); err != nil {
			return err
		}
	}
	now := time.Now().Unix()
	for _, err := range []error{
		q.DeleteUserSessions(ctx, dbq.DeleteUserSessionsParams{UserID: userID}),
		q.DeleteUserIdentities(ctx, userID),
		q.DeleteRecoveryCodes(ctx, userID),
		q.DeleteUserEmails(ctx, userID),
		q.DeleteUserSSHKeys(ctx, userID),
		q.DeleteUserTokens(ctx, userID),
		q.DeleteUserMachines(ctx, userID),
		q.DeleteUserMachineLogins(ctx, &userID),
		q.SetProfile(ctx, dbq.SetProfileParams{ID: userID}),
		q.SetUserAvatar(ctx, dbq.SetUserAvatarParams{ID: userID}),
		q.DeleteAvatar(ctx, userID),
		q.ClearShowcase(ctx, userID),
		q.ClearVouches(ctx, userID),
		q.ClearDistrusts(ctx, userID),
		q.ClearBookmarks(ctx, userID),
		q.ClearViewed(ctx, userID),
		q.ClearCastBookmarks(ctx, userID),
		q.ClearFollows(ctx, userID),
		q.ClearCastFollows(ctx, userID),
		q.ClearCastThreads(ctx, userID),
		q.ClearGuestBlocks(ctx, userID),
		q.ClearTangledMarks(ctx, userID),
		q.ClearGuestVouches(ctx, userID),
		q.RetractCastVouches(ctx, dbq.RetractCastVouchesParams{Now: &now, UserID: userID}), // the other Casts are told
		q.ClearInbox(ctx, userID),
		q.ClearWatches(ctx, userID),
		q.ClearMutes(ctx, userID),
		q.NoInboxMail(ctx, userID),
		q.ClearMembers(ctx, userID),
		q.ClearAffiliates(ctx, userID),
		q.SetUserVerified(ctx, dbq.SetUserVerifiedParams{ID: userID}),
		q.DeleteUserLinks(ctx, dbq.DeleteUserLinksParams{Kind: linkRecovery, UserID: &userID}),
		q.SetUserAdmin(ctx, dbq.SetUserAdminParams{IsAdmin: 0, ID: userID}),
		q.SetUserModerator(ctx, dbq.SetUserModeratorParams{IsModerator: 0, ID: userID}),
		q.SetUserState(ctx, dbq.SetUserStateParams{State: "deleted", DeletedAt: &now, ID: userID}),
		events.Emit(ctx, q, EventUserDeleted, "", actorID, map[string]string{"user_id": userID}),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

// SetLimits overrides quotas for one user. nil restores the default.
func (s *Service) SetLimits(ctx context.Context, sess *Session, userID string, repos, bytes *int64) error {
	for _, v := range []*int64{repos, bytes} {
		if v != nil && *v < 0 {
			return fail.Invalid("Limits cannot be negative.")
		}
	}
	return s.adminUser(ctx, sess, userID, "user.limits", map[string]*int64{"max_repos": repos, "max_bytes": bytes}, func(q *dbq.Queries, u dbq.User) error {
		return q.SetUserLimits(ctx, dbq.SetUserLimitsParams{MaxRepos: repos, MaxBytes: bytes, ID: u.ID})
	})
}

// IssueRecovery returns a recovery link for the admin to pass on.
func (s *Service) IssueRecovery(ctx context.Context, sess *Session, userID string) (link string, err error) {
	err = s.adminUser(ctx, sess, userID, "user.recovery-link", nil, func(q *dbq.Queries, u dbq.User) error {
		if u.State != "active" || u.Kind != "person" {
			return fail.Invalid("Only active users can get one.")
		}
		if link, err = s.newRecoveryLink(ctx, q, u.ID); err != nil {
			return err
		}
		return s.notify(ctx, q, u.ID, "The admin "+sess.User.Username+" created a recovery link for your account.")
	})
	return link, err
}

func (s *Service) AdminInvites(ctx context.Context) ([]dbq.ListInvitesRow, error) {
	return s.db.Read().ListInvites(ctx)
}

func (s *Service) SaveSettings(ctx context.Context, sess *Session, v settings.Values) error {
	if err := v.Validate(); err != nil {
		return fail.Invalidf("Settings not saved: %v.", err)
	}
	if err := s.AdminTx(ctx, sess, "settings.update", "", v, func(q *dbq.Queries) error { return s.settings.Save(ctx, q, v) }); err != nil {
		return err
	}
	s.settings.Apply(v)
	return nil
}

// Audit lists what the staff did, newest first. who is a name on either side of
// an action, about is what it was done to.
func (s *Service) Audit(ctx context.Context, who, about string, before, n int64) ([]dbq.AuditLog, error) {
	if before <= 0 {
		before = math.MaxInt64
	}
	return s.db.Read().ListAudit(ctx, dbq.ListAuditParams{Who: strings.TrimSpace(who), About: about, Before: before, N: n})
}
