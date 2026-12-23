package httpd

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/plain"
	"github.com/neuronfndn/outcast/internal/settings"
)

const pageSize = 100

// renderAdmin shows an admin page. here is its path after /-/admin.
func (s *Server) renderAdmin(c *reqCtx, here, title string, body templ.Component) error {
	return s.write(c, http.StatusOK, title, func(p ui.Page) templ.Component { return ui.Admin(p, here, body) })
}

func (s *Server) adminHealth(c *reqCtx) error {
	return s.renderAdmin(c, "", "Health", ui.AdminHealth(s.Health(c.ctx())))
}

func (s *Server) adminUsers(c *reqCtx) error {
	list, err := s.Accounts.AdminUsers(c.ctx(), c.r.FormValue("after"), pageSize)
	if err != nil {
		return err
	}
	next := ""
	if len(list) == pageSize {
		next = list[len(list)-1].Username
	}
	return s.renderAdmin(c, "/users", "Users", ui.AdminUsers(list, next))
}

func (s *Server) adminUser(c *reqCtx) error {
	u, err := s.Accounts.AdminUser(c.ctx(), c.r.PathValue("id"))
	if err != nil {
		return err
	}
	repos, size, err := s.Repos.Usage(c.ctx(), u.ID)
	if err != nil {
		return err
	}
	return s.renderAdmin(c, "/users", u.Username, ui.AdminUser(u, repos, size, s.Settings.Get()))
}

func (s *Server) adminUserAction(c *reqCtx) error {
	uid := c.r.PathValue("id")
	back := "/-/admin/users/" + uid
	var err error
	switch c.r.PathValue("action") {
	case "grant-admin":
		err = s.Accounts.SetAdmin(c.ctx(), c.sess, uid, true)
	case "revoke-admin":
		err = s.Accounts.SetAdmin(c.ctx(), c.sess, uid, false)
		if uid == c.sess.User.ID {
			back = "/" // these pages are closed to them now
		}
	case "verify":
		err = s.Accounts.SetVerified(c.ctx(), c.sess, uid, true)
	case "unverify":
		err = s.Accounts.SetVerified(c.ctx(), c.sess, uid, false)
	case "suspend":
		err = s.Accounts.SetSuspended(c.ctx(), c.sess, uid, true)
	case "unsuspend":
		err = s.Accounts.SetSuspended(c.ctx(), c.sess, uid, false)
	case "delete":
		err = s.Accounts.DeleteUser(c.ctx(), c.sess, uid)
		back = "/-/admin/users"
	case "limits":
		repos, err1 := optional(c.r.PostFormValue("max_repos"), 1)
		size, err2 := optional(c.r.PostFormValue("max_mb"), settings.MB)
		if err1 != nil || err2 != nil {
			return fail.Invalid("Limits must be whole numbers, or empty for the default.")
		}
		err = s.Accounts.SetLimits(c.ctx(), c.sess, uid, repos, size)
	case "recovery":
		link, err := s.Accounts.IssueRecovery(c.ctx(), c.sess, uid)
		if err != nil {
			return err
		}
		return s.render(c, "Recovery link", ui.Secret("Give this link to the user over a channel you trust. It works once, for one hour.", link, back))
	default:
		return fail.ErrNotFound
	}
	return c.then(err, back)
}

func optional(v string, unit int64) (*int64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 32)
	n *= unit
	return &n, err
}

func (s *Server) adminInvites(c *reqCtx) error {
	list, err := s.Accounts.AdminInvites(c.ctx())
	if err != nil {
		return err
	}
	return s.renderAdmin(c, "/invites", "Invites", ui.AdminInvites(list, s.Accounts.MailEnabled(), time.Now().Unix()))
}

func (s *Server) adminSettingsPage(c *reqCtx) error {
	return s.renderAdmin(c, "/settings", "Cast settings", ui.AdminSettings(s.Settings.Get()))
}

func (s *Server) adminSettingsSave(c *reqCtx) error {
	v := s.Settings.Get()
	v.Name = strings.TrimSpace(c.r.PostFormValue("name"))
	v.About = plain.Text(c.r.PostFormValue("about"))
	v.UsersCanInvite = c.r.PostFormValue("users_can_invite") == "on"
	for _, f := range []struct {
		name string
		p    *int64
		unit int64
	}{
		{"invite_days", &v.InviteDays, 1},
		{"max_repos_per_user", &v.MaxReposPerUser, 1},
		{"max_orgs_per_user", &v.MaxOrgsPerUser, 1},
		{"max_mb_per_user", &v.MaxBytesPerUser, settings.MB},
		{"max_mb_per_repo", &v.MaxBytesPerRepo, settings.MB},
		{"max_push_mb", &v.MaxPushBytes, settings.MB},
		{"git_procs", &v.GitProcs, 1},
		{"git_procs_per_repo", &v.GitProcsPerRepo, 1},
		{"git_queue", &v.GitQueue, 1},
		{"git_queue_seconds", &v.GitQueueSeconds, 1},
		{"git_run_seconds", &v.GitRunSeconds, 1},
	} {
		n, err := optional(c.r.PostFormValue(f.name), f.unit)
		if err != nil || n == nil {
			return fail.Invalid("Every limit must be a whole number.")
		}
		*f.p = *n
	}
	return c.then(s.Accounts.SaveSettings(c.ctx(), c.sess, v), "/-/admin/settings")
}

func (s *Server) adminAudit(c *reqCtx) error {
	before, _ := strconv.ParseInt(c.r.FormValue("before"), 10, 64)
	list, err := s.Accounts.Audit(c.ctx(), before, pageSize)
	if err != nil {
		return err
	}
	var next int64
	if len(list) == pageSize {
		next = list[len(list)-1].ID
	}
	return s.renderAdmin(c, "/audit", "Audit log", ui.AdminAudit(list, next))
}

func (s *Server) adminAnnouncements(c *reqCtx) error {
	list, err := s.Home.Announcements(c.ctx(), 0)
	if err != nil {
		return err
	}
	return s.renderAdmin(c, "/announcements", "Announcements", ui.AdminAnnouncements(list))
}

func (s *Server) announce(c *reqCtx) error {
	v := c.r.PostFormValue
	return c.then(s.Home.Announce(c.ctx(), c.sess, v("body"), v("pin") == "on"), "/-/admin/announcements")
}

func (s *Server) announcementAction(c *reqCtx) error {
	id := c.r.PathValue("id")
	var err error
	switch c.r.PathValue("action") {
	case "edit":
		err = s.Home.EditAnnouncement(c.ctx(), c.sess, id, c.r.PostFormValue("body"))
	case "delete":
		err = s.Home.DeleteAnnouncement(c.ctx(), c.sess, id)
	case "pin":
		err = s.Home.Pin(c.ctx(), c.sess, id)
	case "unpin":
		err = s.Home.Pin(c.ctx(), c.sess, "")
	default:
		return fail.ErrNotFound
	}
	return c.then(err, "/-/admin/announcements")
}
