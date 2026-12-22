// Package badge decides who has a checkmark beside their name.
package badge

type Badge string

const (
	None     Badge = ""
	Vouched  Badge = "vouched"  // by enough people on this Cast
	Verified Badge = "verified" // by an admin
)

// Needed is how many people have to vouch for someone.
const Needed = 10

// Of takes when an admin verified someone and how many active people vouch.
func Of(verifiedAt *int64, vouches int64) Badge {
	switch {
	case verifiedAt != nil:
		return Verified
	case vouches >= Needed:
		return Vouched
	}
	return None
}
