// Package ui holds the HTML templates.
package ui

import (
	"fmt"
	"strconv"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
)

// AssetVersion is part of the address of every static file.
var AssetVersion string

func asset(name string) string { return "/-/static/" + name + "?v=" + AssetVersion }

type Page struct {
	Title, Cast   string
	User, Avatar  string
	Admin, Invite bool

	Active             []dbq.ActiveReposRow
	Home               bool   // this is the front page
	Here               string // full name of the repo it is about
	SideHome, SideRest bool   // whether the sidebar is open there and elsewhere
}

type Settings struct {
	User         dbq.User
	Passkeys     []account.Passkey
	CodesLeft    int64
	Keys         []dbq.SshKey
	Tokens       []dbq.AccessToken
	Emails       []dbq.Email
	Mail         bool
	Orgs         []dbq.OrgsOfRow
	Affiliations []dbq.AffiliationsOfRow
}

type Health struct {
	Git                 string
	DiskFree, DiskTotal uint64
	Database            int64
	Jobs, DeadJobs      int64
	Maintenance         int64
	GitHeavy, GitLight  int
	GitWaiting          int
	Problems            []string
}

func date(unix int64) string { return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04 UTC") }

func dateOr(unix *int64, none string) string {
	if unix == nil {
		return none
	}
	return date(*unix)
}

func num(n int64) string { return strconv.FormatInt(n, 10) }

func numOr(n *int64, unit int64) string {
	if n == nil {
		return ""
	}
	return num(*n / unit)
}

func size[T int64 | uint64](n T) string {
	f, unit := float64(n), "B"
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		if f < 1024 {
			break
		}
		f, unit = f/1024, u
	}
	if unit == "B" {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, unit)
}

func inviteState(i dbq.Invite, now int64) string {
	switch {
	case i.UsedAt != nil:
		return "used " + date(*i.UsedAt)
	case i.RevokedAt != nil:
		return "revoked"
	case i.ExpiresAt <= now:
		return "expired"
	}
	return "open until " + date(i.ExpiresAt)
}

func inviteOpen(i dbq.Invite, now int64) bool {
	return i.UsedAt == nil && i.RevokedAt == nil && i.ExpiresAt > now
}
