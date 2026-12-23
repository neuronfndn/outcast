// Package badge decides who has a checkmark, or the label of a bot, beside
// their name.
package badge

import (
	"strconv"
	"strings"
)

type Badge string

const (
	None     Badge = ""
	Vouched  Badge = "vouched"  // by enough people on this Cast
	Verified Badge = "verified" // by an admin
	Org      Badge = "org"      // an organization verified by an admin
	Bot      Badge = "bot"      // a program: a label, not a checkmark
)

// Needed is how many people have to vouch for someone.
const Needed = 10

// Of takes the kind of a user, when an admin verified them and how many active
// people vouch for them.
func Of(kind string, verifiedAt *int64, vouches int64) Badge {
	switch {
	case kind == "bot":
		return Bot
	case verifiedAt != nil && kind == "org":
		return Org
	case verifiedAt != nil:
		return Verified
	case vouches >= Needed:
		return Vouched
	}
	return None
}

// Affiliation is an organization that confirms someone as its own, with their
// agreement. Its picture stands after the checkmark.
type Affiliation struct {
	Org, Avatar string
	Title       string // what they do there, or empty
}

// Text says it in words.
func (a Affiliation) Text() string {
	if a.Title == "" {
		return "Affiliated with " + a.Org
	}
	return a.Title + " at " + a.Org
}

// Distrust names who does not trust someone: the reader, as "you", and people
// the reader vouches for. It is empty for everyone else.
type Distrust []string

// Text says it in words.
func (d Distrust) Text() string {
	switch n := len(d); {
	case n == 0:
		return ""
	case n == 1:
		return "Distrusted by " + d[0]
	case n == 2:
		return "Distrusted by " + d[0] + " and " + d[1]
	default:
		return "Distrusted by " + d[0] + ", " + d[1] + " and " + strconv.Itoa(n-2) + " more"
	}
}

// LooksLike reports whether a text that stands near a name could be taken for a
// checkmark.
func LooksLike(text string) bool { return strings.ContainsAny(text, "✓✔☑✅🗸🗹") }
