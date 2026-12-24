// Package ui holds the HTML templates.
package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/db/dbq"
)

// AssetVersion is part of the address of every static file.
var AssetVersion string

func asset(name string) string { return "/-/static/" + name + "?v=" + AssetVersion }

type Page struct {
	Title, Cast   string
	Theme         string // of the reader, empty for the default
	Dark          bool   // whatever the reader prefers
	User, Avatar  string
	Admin, Invite bool
	Staff         bool  // admins and moderators
	Mail          bool  // this Cast can send email
	Reports       int64 // waiting; only on admin pages
	Unread        int64 // in the inbox
}

type Settings struct {
	User         dbq.User
	Passkeys     []account.Passkey
	CodesLeft    int64
	Keys         []dbq.SshKey
	Machines     []dbq.Machine
	Tokens       []dbq.AccessToken
	Emails       []dbq.Email
	Mail         bool
	InboxMail    bool   // they want what is in their inbox by email, too
	Host         string // of this Cast, as in its address
	Orgs         []dbq.OrgsOfRow
	Bots         []dbq.User
	Affiliations []dbq.AffiliationsOfRow
	Connected    *atproto.Account // on the AT Protocol, or nil
	CanConnect   bool             // providers can reach this Cast
	Tangled      bool             // people can open it from here
	Allowed      bool             // this Cast can follow, star and vouch there for them
	Takes        bool             // and take part in push requests
}

// Connects tells whether there is anything to show about connected accounts.
func (s Settings) Connects() bool { return s.CanConnect || s.Connected != nil }

type Health struct {
	Totals              dbq.CastTotalsRow
	LastBackup          int64 // 0 if there is none
	Git                 string
	DiskFree, DiskTotal uint64
	Database            int64
	Jobs, DeadJobs      int64
	Maintenance         int64
	GitHeavy, GitLight  int
	GitWaiting          int
	Problems            []string
	Version, Newer      string // Newer is empty if there is none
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

// inviteState says why an invite no longer works.
func inviteState(i dbq.Invite) string {
	switch {
	case i.UsedAt != nil:
		return "Used"
	case i.RevokedAt != nil:
		return "Revoked"
	}
	return "Expired"
}

func inviteOpen(i dbq.Invite, now int64) bool {
	return i.UsedAt == nil && i.RevokedAt == nil && i.ExpiresAt > now
}

// HostOf is the address of a Cast as people type it.
func HostOf(publicURL string) string {
	return strings.TrimPrefix(publicURL, "https://")
}
