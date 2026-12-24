package ui

import (
	"cmp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/account"
	"github.com/neuronfndn/outcast/internal/db/dbq"
)

func accountSections(mail, connects bool) []section {
	list := []section{{"profile", "person", "Profile"}, {"appearance", "picture", "Appearance"}}
	if connects {
		list = append(list, section{"connected", "link", "Connected account"})
	}
	list = append(list, []section{{"passkeys", "key", "Passkeys"}, {"recovery", "lifebuoy", "Recovery codes"}, {"keys", "terminal", "SSH keys"}, {"machines", "laptop", "Machines"}, {"tokens", "ticket", "Access tokens"}, {"bots", "bot", "Bots"}, {"organizations", "org", "Organizations"}}...)
	if mail {
		list = append(list, section{"email", "mail", "Email"})
	}
	return append(list, section{"sessions", "door", "Sessions"}, section{"outport", "pod", "Outport"})
}

func initial(name string) string {
	r, _ := utf8.DecodeRuneInString(name)
	return strings.ToUpper(string(r))
}

func unixDay(unix int64) string { return day(time.Unix(unix, 0)) }

func pressed(on bool) string {
	if on {
		return "true"
	}
	return "false"
}

// ago is exact enough for people: "5 minutes ago", or a date after a month.
func ago(unix int64) string { return since(time.Unix(unix, 0), time.Now()) }

func since(t, now time.Time) string {
	switch d := now.Sub(t); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d/time.Minute), "minute") + " ago"
	case d < 24*time.Hour:
		return plural(int(d/time.Hour), "hour") + " ago"
	case d < 30*24*time.Hour:
		return plural(int(d/(24*time.Hour)), "day") + " ago"
	}
	return "on " + day(t)
}

func lastUsed(unix int64, ever bool) string {
	if !ever {
		return "Never used"
	}
	return "Last used " + ago(unix)
}

func lastUsedAt(unix *int64) string {
	if unix == nil {
		return "Never used"
	}
	return lastUsed(*unix, true)
}

func expiry(unix *int64) string {
	switch {
	case unix == nil:
		return "Never expires"
	case *unix <= time.Now().Unix():
		return "Expired"
	}
	return "Expires on " + day(time.Unix(*unix, 0))
}

func scopeName(scope string) string {
	switch scope {
	case account.ScopeWrite:
		return "Read and write"
	case account.ScopeMerge:
		return "Read, write, approve and merge"
	case account.ScopeChecks:
		return "Read and report checks"
	}
	return "Read"
}

func titleOr(title, other string) string { return cmp.Or(title, other) }

func membershipText(o dbq.OrgsOfRow) string {
	if o.VerifiedAt != nil && o.Shown == 1 {
		return roleName(o.Role) + " · on your profile"
	}
	return roleName(o.Role)
}
