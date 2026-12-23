package repo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/secret"
)

// What a repo does about passwords and keys in a push.
const (
	SecretsOff   = "off"
	SecretsWarn  = "warn"
	SecretsBlock = "block"
)

const (
	maxScan     = 64 << 20 // of new lines in one push
	scanTimeout = 20 * time.Second

	// AllowOption is what someone says who pushes a key on purpose.
	AllowOption = "allow-secrets"
)

func (m *Manager) SetSecrets(ctx context.Context, r *Repo, mode string) error {
	if r.Access < Own {
		return fail.ErrForbidden
	}
	if mode != SecretsOff && mode != SecretsWarn && mode != SecretsBlock {
		return fail.Invalid("Choose one of the options.")
	}
	return m.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.SetRepoSecrets(ctx, dbq.SetRepoSecretsParams{Secrets: mode, ID: r.ID})
	})
}

// checkSecrets looks for passwords and keys in the new commits of a push. Only
// what is certainly a key stops one. A push that is too large to check, or a
// check that does not work, does not.
func (m *Manager) checkSecrets(ctx context.Context, a Actor, repoID string, updates []RefUpdate, in Incoming) (note string, err error) {
	row, err := m.db.Read().RepoByID(ctx, repoID)
	if err != nil || row.Secrets == SecretsOff || in.Patch == nil {
		return "", err
	}
	var oids []string
	for _, u := range updates {
		if u.New != ZeroOID && !slices.Contains(oids, u.New) {
			oids = append(oids, u.New)
		}
	}
	if len(oids) == 0 {
		return "", nil
	}
	quick, cancel := context.WithTimeout(ctx, scanTimeout)
	defer cancel()
	s := &secret.Scanner{Max: maxScan}
	err = in.Patch(quick, oids, s)
	s.Close()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if len(s.Found) == 0 {
		if s.Over || errors.Is(err, context.DeadlineExceeded) {
			return "This push was too large to check all of it for passwords and keys.", nil
		}
		if err != nil {
			m.log.Error("look for secrets in a push", "repo", repoID, "err", err)
		}
		return "", nil
	}
	sure := false
	var b strings.Builder
	for _, f := range s.Found {
		sure = sure || f.Sure
		fmt.Fprintf(&b, "  %s in %s, line %d (commit %.10s)\n", f.Kind, shown(f.Path), f.Line, f.Commit)
	}
	who, err := m.db.Read().UserByID(ctx, a.UserID)
	if err != nil {
		return "", err
	}
	bot := who.Kind == "bot"
	allowed := slices.Contains(in.Options, AllowOption) && !bot
	if row.Secrets == SecretsBlock && sure && !allowed {
		msg := "This push has a password or key in it:\n" + b.String() + "Take it out of that commit and push again."
		if bot {
			return "", fail.Invalid(msg + " If it is not a real one, a person has to push it.")
		}
		return "", fail.Invalid(msg + " If it is not a real one: git push -o " + AllowOption)
	}
	if allowed {
		return "", nil
	}
	return "This push may have a password or key in it:\n" + b.String() + "If it is a real one, replace it where it is used. It stays in the history here.", nil
}

// shown makes a path safe for a terminal.
func shown(path string) string {
	path = strings.Map(func(c rune) rune {
		if c < ' ' || c == 0x7f || c >= 0x80 && c < 0xa0 {
			return '?'
		}
		return c
	}, strings.ToValidUTF8(path, "?"))
	if r := []rune(path); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return path
}
