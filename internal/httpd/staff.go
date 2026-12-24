package httpd

import (
	"errors"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/admin"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
)

const logoRoute = "POST /-/admin/branding/logo"

// report takes a report about r and says thanks.
func (s *Server) report(c *reqCtx, r admin.Report, back string) error {
	if err := s.Admin.Report(c.ctx(), c.sess.User.ID, r, c.r.PostFormValue("reason")); err != nil {
		return err
	}
	return s.render(c, "Thank you", ui.Reported(back))
}

func (s *Server) reportUser(c *reqCtx) error {
	p, err := s.Profiles.Find(c.ctx(), c.actor(), c.r.PathValue("name"))
	if err != nil {
		return err
	}
	back := "/" + p.Username
	return s.report(c, admin.Report{Kind: "user", Target: p.ID, Subject: p.ID, Label: p.Username, URL: back, Excerpt: p.Bio}, back)
}

func (s *Server) reportRepo(c *reqCtx, r *repo.Repo) error {
	if c.actor().Anonymous() {
		return c.redirect("/-/login")
	}
	if !s.limits.write.Allow(c.actor().UserID) {
		return fail.ErrBusy
	}
	back := "/" + r.Path()
	return s.report(c, admin.Report{Kind: "repo", Target: r.ID, RepoID: r.ID, Subject: r.OwnerID, Label: r.Path(), URL: back}, back)
}

func (s *Server) reportComment(c *reqCtx, r *repo.Repo, n int64) error {
	v, err := s.Pulls.Get(c.ctx(), c.actor(), r, n)
	if err != nil {
		return err
	}
	it := v.Written(c.r.PostFormValue("comment"))
	if it == nil {
		return fail.ErrNotFound
	}
	subject, who := it.Actor, ""
	if name, host, ok := pull.GuestOf(it.Actor); ok {
		who = name + "@" + host
	} else if u, err := s.Accounts.AdminUser(c.ctx(), it.Actor); err != nil {
		return err // whoever deleted their account cannot be dealt with
	} else {
		who = u.Username
	}
	back := pullURL(r, n)
	return s.report(c, admin.Report{Kind: "comment", Target: it.ID, RepoID: r.ID, Subject: subject,
		Label: "a comment by " + who + " in " + r.Path() + " #" + strconv.FormatInt(n, 10), URL: back + "#c-" + it.ID, Excerpt: it.Body}, back)
}

func (s *Server) adminReports(c *reqCtx) error {
	open, closed, err := s.Admin.Reports(c.ctx())
	if err != nil {
		return err
	}
	return s.renderAdmin(c, "/reports", "Reports", ui.AdminReports(open, closed, c.sess.IsAdmin()))
}

func (s *Server) adminReportAction(c *reqCtx) error {
	const back = "/-/admin/reports"
	id, action := c.r.PathValue("id"), c.r.PathValue("action")
	if action == "undo" {
		return c.then(s.undoReport(c, id), back)
	}
	r, err := s.Admin.OpenReport(c.ctx(), id)
	if err != nil {
		return err
	}
	outcome := ""
	switch {
	case action == "dismiss":
		outcome = "dismissed"
	case action == "hide" && r.Kind == "comment":
		outcome = "hidden"
	case action == "disable" && r.Kind == "repo":
		outcome, err = "disabled", s.Repos.SetDisabled(c.ctx(), c.sess, r.Target, true)
	case action == "suspend" && !strings.HasPrefix(r.SubjectID, "~"):
		outcome, err = "suspended", s.Accounts.SetSuspended(c.ctx(), c.sess, r.SubjectID, true)
	default:
		return fail.ErrNotFound
	}
	if err != nil && !errors.Is(err, fail.ErrNotFound) { // someone was faster
		return err
	}
	return c.then(s.Admin.Close(c.ctx(), c.sess, r, outcome), back)
}

func (s *Server) undoReport(c *reqCtx, id string) error {
	r, err := s.Admin.ClosedReport(c.ctx(), id)
	if err != nil {
		return err
	}
	switch r.Outcome {
	case "disabled":
		err = s.Repos.SetDisabled(c.ctx(), c.sess, r.Target, false)
	case "suspended":
		err = s.Accounts.SetSuspended(c.ctx(), c.sess, r.SubjectID, false)
	}
	if err != nil && !errors.Is(err, fail.ErrNotFound) {
		return err
	}
	return s.Admin.Undo(c.ctx(), c.sess, r)
}

func (s *Server) adminStaff(c *reqCtx) error {
	list, err := s.Accounts.Staff(c.ctx())
	if err != nil {
		return err
	}
	return s.renderAdmin(c, "/staff", "Staff", ui.AdminStaff(list))
}

func (s *Server) adminStaffAdd(c *reqCtx) error {
	u, err := s.Accounts.PersonNamed(c.ctx(), c.r.PostFormValue("username"))
	if err != nil {
		return err
	}
	switch c.r.PostFormValue("role") {
	case "moderator":
		err = s.Accounts.SetModerator(c.ctx(), c.sess, u.ID, true)
	case "admin":
		err = s.Accounts.SetAdmin(c.ctx(), c.sess, u.ID, true)
	default:
		return fail.Invalid("Choose a role.")
	}
	return c.then(err, "/-/admin/staff")
}

func (s *Server) adminFeatures(c *reqCtx) error {
	return s.renderAdmin(c, "/features", "Features", ui.AdminFeatures(s.Settings.Get()))
}

func (s *Server) adminFeaturesSave(c *reqCtx) error {
	on := func(name string) bool { return c.r.PostFormValue(name) == "on" }
	v := s.Settings.Get()
	v.PublicRepos, v.Forks, v.Imports, v.NewOrgs, v.Webhooks = on("public_repos"), on("forks"), on("imports"), on("new_orgs"), on("webhooks")
	return c.then(s.Accounts.SaveSettings(c.ctx(), c.sess, v), "/-/admin/features")
}

func (s *Server) adminBranding(c *reqCtx) error {
	return s.renderAdmin(c, "/branding", "Branding", ui.AdminBranding(s.Settings.Get()))
}

func (s *Server) adminBrandingSave(c *reqCtx) error {
	v := s.Settings.Get()
	v.Accent = c.r.PostFormValue("accent")
	return c.then(s.Accounts.SaveSettings(c.ctx(), c.sess, v), "/-/admin/branding")
}

func (s *Server) adminLogoSave(c *reqCtx) error {
	data, err := readPicture(c)
	if err != nil {
		return err
	}
	p, err := s.Profiles.Shrink(c.ctx(), data)
	if err != nil {
		return err
	}
	return c.then(s.Admin.SetLogo(c.ctx(), c.sess, &p), "/-/admin/branding")
}

func (s *Server) adminLogoRemove(c *reqCtx) error {
	return c.then(s.Admin.SetLogo(c.ctx(), c.sess, nil), "/-/admin/branding")
}

func (s *Server) logo(c *reqCtx) error {
	p, err := s.Admin.Logo(c.ctx(), c.r.PathValue("hash"))
	if err != nil {
		return err
	}
	return servePicture(c, p)
}

func (s *Server) adminJobs(c *reqCtx) error {
	list, err := s.Admin.Jobs(c.ctx())
	if err != nil {
		return err
	}
	return s.renderAdmin(c, "/jobs", "Jobs", ui.AdminJobs(list))
}

func (s *Server) adminJobAction(c *reqCtx) error {
	event, err := strconv.ParseInt(c.r.PathValue("event"), 10, 64)
	if err != nil {
		return fail.ErrNotFound
	}
	switch consumer := c.r.PathValue("consumer"); c.r.PathValue("action") {
	case "retry":
		err = s.Admin.RetryJob(c.ctx(), c.sess, consumer, event)
	case "drop":
		err = s.Admin.DropJob(c.ctx(), c.sess, consumer, event)
	default:
		return fail.ErrNotFound
	}
	return c.then(err, "/-/admin/jobs")
}

func (s *Server) adminBackups(c *reqCtx) error {
	list, err := s.Admin.Backups()
	if err != nil {
		return err
	}
	return s.renderAdmin(c, "/backups", "Backups", ui.AdminBackups(list, s.Admin.BackingUp(), s.Admin.BackupDir(), s.Settings.Get()))
}

func (s *Server) adminBackupNow(c *reqCtx) error {
	return c.then(s.Admin.BackupNow(c.ctx(), c.sess), "/-/admin/backups")
}

func (s *Server) adminBackupsSave(c *reqCtx) error {
	v := s.Settings.Get()
	v.BackupDaily = c.r.PostFormValue("daily") == "on"
	if err := numbers(c, amount{"keep", &v.BackupKeep, 1}); err != nil {
		return err
	}
	return c.then(s.Accounts.SaveSettings(c.ctx(), c.sess, v), "/-/admin/backups")
}

func (s *Server) adminUpdates(c *reqCtx) error {
	u := s.Admin.Updates()
	if u.Busy {
		c.w.Header().Set("Refresh", "5")
	}
	return s.renderAdmin(c, "/updates", "Updates", ui.AdminUpdates(u, s.Settings.Get()))
}

func (s *Server) adminUpdatesCheck(c *reqCtx) error {
	return c.then(s.Admin.CheckUpdates(c.ctx(), c.sess), "/-/admin/updates")
}

func (s *Server) adminUpdate(c *reqCtx) error {
	return c.then(s.Admin.Update(c.ctx(), c.sess), "/-/admin/updates")
}

func (s *Server) adminUpdatesSave(c *reqCtx) error {
	v := s.Settings.Get()
	v.UpdateCheck = c.r.PostFormValue("check") == "on"
	v.AutoUpdate = c.r.PostFormValue("auto") == "on"
	if v.AutoUpdate && !v.UpdateCheck {
		return fail.Invalid("Installing new versions needs looking for them. Turn both on, or both off.")
	}
	return c.then(s.Accounts.SaveSettings(c.ctx(), c.sess, v), "/-/admin/updates")
}
