package ui

import (
	"cmp"
	"strings"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/home"
)

// adminPages is the menu. The ID is the path after /-/admin.
var adminPages = []section{
	{"", "overview", "Health"}, {"/users", "person", "Users"}, {"/repos", "repo", "Repos"}, {"/invites", "mail", "Invites"},
	{"/announcements", "horn", "Announcements"}, {"/settings", "settings", "Settings"}, {"/audit", "book", "Audit log"},
}

func diskUsed(h Health) int64 {
	if h.DiskTotal == 0 {
		return 0
	}
	return int64((h.DiskTotal - h.DiskFree) * 100 / h.DiskTotal)
}

// diskLow matches the warning about the disk.
func diskLow(h Health) bool { return h.DiskFree < h.DiskTotal/20 }

func repoIcon(r dbq.Repo) string {
	if r.Private == 1 {
		return "lock"
	}
	return "repo"
}

var auditTexts = map[string]string{
	"admin.setup":         "became the first admin",
	"admin.setup-link":    "made an admin link",
	"announcement.add":    "announced something",
	"announcement.edit":   "edited an announcement",
	"announcement.delete": "deleted an announcement",
	"announcement.pin":    "pinned an announcement",
	"announcement.unpin":  "unpinned an announcement",
	"invite.create":       "invited",
	"invite.revoke":       "revoked the invite for",
	"repo.delete":         "deleted the repo",
	"repo.disable":        "disabled the repo",
	"repo.enable":         "enabled the repo",
	"settings.update":     "changed the settings",
	"user.delete":         "deleted",
	"user.grant-admin":    "made an admin of",
	"user.revoke-admin":   "took admin away from",
	"user.limits":         "changed the limits of",
	"user.recovery-link":  "made a recovery link for",
	"user.suspend":        "suspended",
	"user.unsuspend":      "lifted the suspension of",
	"user.verify":         "verified",
	"user.unverify":       "removed the checkmark of",
}

func auditText(action string) string { return cmp.Or(auditTexts[action], action) }

// auditTarget leaves out the ids of announcements, which say nothing to people.
func auditTarget(a dbq.AuditLog) string {
	if strings.HasPrefix(a.Action, "announcement.") {
		return ""
	}
	return a.Target
}

func pinAction(n home.Entry) string {
	if n.Pinned {
		return "unpin"
	}
	return "pin"
}

func pinLabel(n home.Entry) string {
	if n.Pinned {
		return "Unpin"
	}
	return "Pin"
}
