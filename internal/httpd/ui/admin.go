package ui

import (
	"cmp"
	"net/url"
	"strings"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/home"
)

type pageGroup struct {
	Label string
	Staff bool // moderators see it too
	Pages []section
}

// adminPages is the menu. An ID is the path after /-/admin.
var adminPages = []pageGroup{
	{"Overview", false, []section{{"", "overview", "Health"}}},
	{"Moderation", true, []section{{"/reports", "flag", "Reports"}}},
	{"People", false, []section{{"/users", "person", "Users"}, {"/orgs", "people", "Organizations"}, {"/bots", "bot", "Bots"}, {"/invites", "mail", "Invites"}, {"/staff", "shield", "Staff"}}},
	{"Content", false, []section{{"/repos", "repo", "Repos"}, {"/announcements", "horn", "Announcements"}}},
	{"Settings", false, []section{{"/settings", "settings", "General"}, {"/branding", "pencil", "Branding"}, {"/limits", "stack", "Limits"}, {"/features", "check", "Features"}, {"/casts", "globe", "Other Casts"}}},
	{"System", false, []section{{"/jobs", "clock", "Jobs"}, {"/backups", "folder", "Backups"}, {"/updates", "download", "Updates"}, {"/audit", "book", "Audit log"}}},
}

type choice struct{ ID, Label string }

var (
	userChoices  = []choice{{"", "All"}, {"suspended", "Suspended"}, {"verified", "Verified"}, {"limits", "Own limits"}}
	botChoices   = userChoices[:2]
	repoChoices  = []choice{{"", "All"}, {"largest", "Largest first"}, {"public", "Public"}, {"private", "Private"}, {"disabled", "Disabled"}}
	auditChoices = []choice{{"", "Everything"}, {"user", "Users"}, {"repo", "Repos"}, {"report", "Reports"}, {"settings", "Settings"}, {"invite", "Invites"}, {"announcement", "Announcements"}, {"backup", "Backups"}, {"update", "Updates"}, {"job", "Jobs"}, {"cast", "Casts"}, {"admin", "Admin links"}}
)

// UsersPath is the admin page with every account of a kind.
func UsersPath(kind string) string {
	switch kind {
	case "org":
		return "/orgs"
	case "bot":
		return "/bots"
	}
	return "/users"
}

func nextURL(path string, f Filter) templ.SafeURL {
	q := url.Values{"after": {f.Next}}
	if f.Search != "" {
		q.Set("q", f.Search)
	}
	if f.Only != "" {
		q.Set("only", f.Only)
	}
	return templ.URL("/-/admin" + path + "?" + q.Encode())
}

func emptyText(f Filter) string {
	if f.Search != "" || f.Only != "" {
		return "Nothing matches."
	}
	return "Nothing here yet."
}

func reportIcon(kind string) string {
	if kind == "user" {
		return "person"
	}
	return kind
}

func outcomeText(outcome, subject string) string {
	switch outcome {
	case "dismissed":
		return "Dismissed"
	case "hidden":
		return "Comment hidden"
	case "disabled":
		return "Repo disabled"
	case "suspended":
		return subject + " suspended"
	}
	return "Undone"
}

func canUndo(outcome string) bool {
	return outcome == "hidden" || outcome == "disabled" || outcome == "suspended"
}

// reportTitle leaves the names of people and repos as they are.
func reportTitle(kind, label string) string {
	if kind == "comment" {
		return upperFirst(label)
	}
	return label
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func logoTitle(hash string) string {
	if hash == "" {
		return "The star"
	}
	return "Your logo"
}

func jobURL(j dbq.ListJobsRow, action string) templ.SafeURL {
	return templ.URL("/-/admin/jobs/" + url.PathEscape(j.Consumer) + "/" + num(j.EventID) + "/" + action)
}

var jobTexts = map[string]string{
	"repo-delete":  "Delete the files of a repo",
	"pull-push":    "Update push requests after a push",
	"profile-push": "Update profiles after a push",
}

func triesText(n int64) string {
	switch n {
	case 0:
		return "Not tried yet"
	case 1:
		return "Failed once"
	}
	return "Failed " + num(n) + " times"
}

func jobText(consumer string) string { return cmp.Or(jobTexts[consumer], consumer) }

func jobWarning(consumer string) string {
	if consumer == "repo-delete" {
		return "The files of the deleted repo stay on the disk."
	}
	return "What it should have updated stays as it is until the next push."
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
	"admin.setup":           "became the first admin",
	"admin.setup-link":      "made an admin link",
	"announcement.add":      "announced something",
	"announcement.edit":     "edited an announcement",
	"announcement.delete":   "deleted an announcement",
	"announcement.pin":      "pinned an announcement",
	"announcement.unpin":    "unpinned an announcement",
	"invite.create":         "invited",
	"invite.revoke":         "revoked the invite for",
	"backup.create":         "made a backup",
	"update.check":          "looked for updates",
	"update.install":        "started the update to",
	"job.retry":             "retried a job",
	"job.drop":              "forgot a job",
	"report.dismissed":      "dismissed the report about",
	"report.hidden":         "hid",
	"report.disabled":       "closed the report about",
	"report.suspended":      "closed the report about",
	"report.undone":         "undid the decision about",
	"settings.logo":         "changed the logo",
	"user.grant-moderator":  "made a moderator of",
	"user.revoke-moderator": "took moderator away from",
	"repo.delete":           "deleted the repo",
	"repo.disable":          "disabled the repo",
	"repo.enable":           "enabled the repo",
	"settings.update":       "changed the settings",
	"user.delete":           "deleted",
	"user.grant-admin":      "made an admin of",
	"user.revoke-admin":     "took admin away from",
	"user.limits":           "changed the limits of",
	"user.recovery-link":    "made a recovery link for",
	"user.suspend":          "suspended",
	"user.unsuspend":        "lifted the suspension of",
	"user.verify":           "verified",
	"user.unverify":         "removed the checkmark of",
}

func auditText(action string) string { return cmp.Or(auditTexts[action], action) }

// auditTarget leaves out the ids of announcements and names of jobs, which say nothing to people.
func auditTarget(a dbq.AuditLog) string {
	if strings.HasPrefix(a.Action, "announcement.") || strings.HasPrefix(a.Action, "job.") {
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
