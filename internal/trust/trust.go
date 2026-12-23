// Package trust knows whom people do not trust. Unlike vouches, that is not for
// everyone to see.
package trust

import (
	"context"

	"github.com/neuronfndn/outcast/internal/badge"
	"github.com/neuronfndn/outcast/internal/db/dbq"
)

// Warnings returns, by user ID, whom the viewer or the people they vouch for do
// not trust. Someone signed out gets none.
func Warnings(ctx context.Context, q *dbq.Queries, viewer string) (map[string]badge.Distrust, error) {
	if viewer == "" {
		return nil, nil
	}
	rows, err := q.DistrustsSeenBy(ctx, viewer)
	if err != nil {
		return nil, err
	}
	by := map[string][]dbq.DistrustsSeenByRow{}
	for _, r := range rows {
		by[r.UserID] = append(by[r.UserID], r)
	}
	out := map[string]badge.Distrust{}
	for id, list := range by {
		out[id] = Names(list)
	}
	return out, nil
}

// Names lists who said so, with the viewer as "you".
func Names(rows []dbq.DistrustsSeenByRow) badge.Distrust {
	var out badge.Distrust
	for _, r := range rows {
		if r.Mine == 1 {
			out = append(out, "you")
		} else {
			out = append(out, r.Username)
		}
	}
	return out
}
