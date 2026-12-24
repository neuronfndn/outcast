package tangled

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/profile"
)

// Marks are what people say on Tangled: whom they follow, and what they star
// and vouch for. Each is a public record in their own account. This Cast writes
// it there first, and then keeps a copy to show.

// Kinds of marks. A denouncement is only read, never written.
const (
	Follow   = "follow"
	Star     = "star"
	Vouch    = "vouch"
	Denounce = "denounce"
)

const (
	maxMarks  = 1000 // of one kind, of one person
	maxNames  = 100  // that are looked up in one go
	syncEvery = time.Hour
)

var collections = map[string]string{Follow: atproto.Follow, Star: atproto.Star, Vouch: atproto.Vouch}

func (s *Service) marks(ctx context.Context, userID string) ([]dbq.TangledMark, error) {
	if !s.On() {
		return nil, nil
	}
	return s.db.Read().TangledMarks(ctx, userID)
}

// Marks lists those of one kind, newest first. Some may not have a name yet.
func (s *Service) Marks(ctx context.Context, userID, kind string) ([]dbq.TangledMark, error) {
	all, err := s.marks(ctx, userID)
	return slices.DeleteFunc(all, func(m dbq.TangledMark) bool { return m.Kind != kind }), err
}

// Has tells which marks of someone are on a person or repo, by its DID.
func (s *Service) Has(ctx context.Context, userID, did string) (map[string]bool, error) {
	list, err := s.db.Read().TangledMarksOn(ctx, dbq.TangledMarksOnParams{UserID: userID, Subject: did})
	has := map[string]bool{}
	for _, m := range list {
		has[m.Kind] = true
	}
	return has, err
}

// Of is how the pages of a list name whom a mark is on.
func Of(m dbq.TangledMark) string {
	if m.Owner == "" {
		return m.Subject + At
	}
	return m.Owner + At
}

// standing adds what people here think of someone there.
func (s *Service) standing(ctx context.Context, viewer, did string, p *profile.Profile) error {
	list, err := s.db.Read().TangledVouchers(ctx, did)
	if err != nil {
		return err
	}
	for _, v := range list {
		p.Vouchers = append(p.Vouchers, dbq.VouchersRow(v))
	}
	p.Vouches = len(list)
	me, err := s.people.Account(ctx, viewer)
	if err != nil || me != nil && me.Did == did {
		return err
	}
	p.CanVouch, p.CanFollow = true, true
	if p.Allowed, err = s.people.Allowed(ctx, viewer); err != nil || !p.Allowed {
		return err
	}
	has, err := s.Has(ctx, viewer, did)
	p.Followed, p.Vouched, p.Denounced = has[Follow], has[Vouch], has[Denounce]
	return err
}

func stamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// SetFollow follows someone on Tangled, or stops that.
func (s *Service) SetFollow(ctx context.Context, userID, owner string, on bool) error {
	return s.setPerson(ctx, userID, Follow, owner, on)
}

// SetVouch vouches for someone on Tangled, or takes that back.
func (s *Service) SetVouch(ctx context.Context, userID, owner string, on bool) error {
	return s.setPerson(ctx, userID, Vouch, owner, on)
}

func (s *Service) setPerson(ctx context.Context, userID, kind, owner string, on bool) error {
	if !on {
		return s.unset(ctx, userID, kind, owner, "")
	}
	who, err := s.person(ctx, owner)
	if err != nil {
		return err
	}
	unlock, err := s.locks.Lock(ctx, userID)
	if err != nil {
		return err
	}
	defer unlock()
	me, err := s.ready(ctx, userID, kind)
	if err != nil {
		return err
	}
	if me == who.DID {
		return fail.Invalid("That is your own account.")
	}
	record := map[string]any{"createdAt": stamp()}
	if kind == Vouch {
		// A record of the same person is replaced, and it may say the opposite.
		said, err := s.people.Records(ctx, me, atproto.Vouch)
		if err != nil {
			return errSilent
		}
		for _, r := range said {
			if m, ok := mark(r, Vouch); ok && m.Subject == who.DID && m.Kind == Denounce {
				return fail.Invalidf("You denounced %s on Tangled. Take that back there first.", who.Name())
			} else if ok && m.Subject == who.DID {
				return s.keep(ctx, userID, m, who.Name(), "", "")
			}
		}
		record["kind"] = Vouch
	}
	if err := s.people.Put(ctx, userID, collections[kind], who.DID, record); err != nil {
		return err
	}
	if err := s.keep(ctx, userID, dbq.TangledMark{Kind: kind, Rkey: who.DID, Subject: who.DID, CreatedAt: time.Now().Unix()}, who.Name(), "", ""); err != nil {
		return err
	}
	return s.recent(ctx, who)
}

// ready returns the DID of someone who can add a mark.
func (s *Service) ready(ctx context.Context, userID, kind string) (string, error) {
	me, err := s.people.Account(ctx, userID)
	if err != nil {
		return "", err
	}
	if ok, err := s.people.Allowed(ctx, userID); err != nil {
		return "", err
	} else if !ok || me == nil {
		return "", atproto.ErrNoAccess
	}
	if list, err := s.Marks(ctx, userID, kind); err != nil {
		return "", err
	} else if len(list) >= maxMarks {
		return "", fail.Invalidf("This Cast can keep up to %d of these for you.", maxMarks)
	}
	return me.Did, nil
}

func (s *Service) keep(ctx context.Context, userID string, m dbq.TangledMark, owner, name, about string) error {
	// The record is there already, so the copy is made even if the visitor left.
	ctx = context.WithoutCancel(ctx)
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.AddTangledMark(ctx, dbq.AddTangledMarkParams{UserID: userID, Kind: m.Kind, Rkey: m.Rkey, Subject: m.Subject, Owner: owner, Name: name, About: about, CreatedAt: m.CreatedAt})
	})
}

// SetStar stars a repo on Tangled, or takes that back.
func (s *Service) SetStar(ctx context.Context, userID, owner, name string, on bool) error {
	if !on {
		return s.unset(ctx, userID, Star, owner, name)
	}
	r, err := s.Repo(ctx, owner, name)
	if err != nil {
		return err
	}
	unlock, err := s.locks.Lock(ctx, userID)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := s.ready(ctx, userID, Star); err != nil {
		return err
	}
	if has, err := s.Has(ctx, userID, r.ID); err != nil || has[Star] {
		return err
	}
	key, err := s.people.Create(ctx, userID, atproto.Star, map[string]any{"createdAt": stamp(), "subject": map[string]any{"$type": atproto.Star + "#repo", "identity": r.ID}})
	if err != nil {
		return err
	}
	return s.keep(ctx, userID, dbq.TangledMark{Kind: Star, Rkey: key, Subject: r.ID, CreatedAt: time.Now().Unix()}, strings.TrimSuffix(r.Owner, At), r.Name, r.Description)
}

// unset works even when the person or repo is gone.
func (s *Service) unset(ctx context.Context, userID, kind, owner, name string) error {
	who, ok := strings.CutSuffix(owner, At)
	if !ok || who == "" || !s.On() {
		return fail.ErrNotFound
	}
	unlock, err := s.locks.Lock(ctx, userID)
	if err != nil {
		return err
	}
	defer unlock()
	list, err := s.Marks(ctx, userID, kind)
	if err != nil {
		return err
	}
	match := func(m dbq.TangledMark) bool {
		return (m.Owner == who || m.Subject == who) && strings.EqualFold(m.Name, name)
	}
	if !slices.ContainsFunc(list, match) { // the name may have changed
		did := ""
		if kind == Star {
			if r, err := s.Repo(ctx, owner, name); err == nil {
				did = r.ID
			}
		} else if p, err := s.person(ctx, owner); err == nil {
			did = p.DID
		}
		match = func(m dbq.TangledMark) bool { return m.Subject == did }
	}
	for _, m := range list {
		if !match(m) {
			continue
		}
		if err := s.people.Delete(ctx, userID, collections[kind], m.Rkey); err != nil {
			return err
		}
		ctx := context.WithoutCancel(ctx)
		if err := s.db.Tx(ctx, func(q *dbq.Queries) error {
			return q.RemoveTangledMark(ctx, dbq.RemoveTangledMarkParams{UserID: userID, Kind: kind, Rkey: m.Rkey})
		}); err != nil {
			return err
		}
	}
	return nil
}

// mark reads a record. Older ones name the subject inside, others in their key.
func mark(r atproto.Record, kind string) (dbq.TangledMark, bool) {
	v, ok := decode[struct {
		Kind      string          `json:"kind"`
		CreatedAt string          `json:"createdAt"`
		Subject   json.RawMessage `json:"subject"`
	}](r.Value)
	m := dbq.TangledMark{Kind: kind, Rkey: r.Key, Subject: r.Key, CreatedAt: clean.Time(v.CreatedAt)}
	if did, isText := decode[string](v.Subject); isText && did != "" {
		m.Subject = did
	}
	switch kind {
	case Vouch:
		if m.Kind = v.Kind; m.Kind != Vouch && m.Kind != Denounce {
			return m, false
		}
	case Star:
		on, isRepo := decode[struct {
			Type     string `json:"$type"`
			Identity string `json:"identity"`
		}](v.Subject)
		if !isRepo || on.Type != atproto.Star+"#repo" {
			return m, false // other things can have stars, too
		}
		m.Subject = on.Identity
	}
	return m, ok
}

// Sync copies the marks of everyone whose copy is old, so that what people do
// on Tangled itself shows here, too.
func (s *Service) Sync(ctx context.Context) error {
	if !s.On() {
		return nil
	}
	list, err := s.db.Read().StaleAtprotoAccess(ctx, dbq.StaleAtprotoAccessParams{SyncedAt: time.Now().Add(-syncEvery).Unix(), Limit: 20})
	if err != nil {
		return err
	}
	return each(len(list), 2, func(i int) error { return s.sync(ctx, list[i].UserID, list[i].Did) })
}

// SyncUser does it for one person right now.
func (s *Service) SyncUser(ctx context.Context, userID string) error {
	me, err := s.people.Account(ctx, userID)
	if err != nil || me == nil || !s.On() {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	return s.sync(ctx, userID, me.Did)
}

func (s *Service) sync(ctx context.Context, userID, did string) error {
	unlock, err := s.locks.Lock(ctx, userID)
	if err != nil {
		return err
	}
	defer unlock()
	var now []dbq.TangledMark
	for _, kind := range []string{Follow, Star, Vouch} {
		list, err := s.people.Records(ctx, did, collections[kind])
		if ctx.Err() != nil {
			return ctx.Err()
		} else if err != nil {
			s.log.Debug("copy marks from an account", "did", did, "err", err)
			return s.synced(ctx, userID) // it is tried again in an hour, and the old copy stays
		}
		for _, r := range first(list, maxMarks) {
			if m, ok := mark(r, kind); ok && s.people.ValidDID(m.Subject) {
				now = append(now, m)
			}
		}
	}
	old, err := s.db.Read().TangledMarks(ctx, userID)
	if err != nil {
		return err
	}
	type key struct{ kind, rkey string }
	had := map[key]dbq.TangledMark{}
	for _, m := range old {
		had[key{m.Kind, m.Rkey}] = m
	}
	var unnamed []*dbq.TangledMark
	fresh := false
	for i := range now {
		m := &now[i]
		if o, ok := had[key{m.Kind, m.Rkey}]; ok && o.Subject == m.Subject && o.Owner != "" {
			m.Owner, m.Name, m.About = o.Owner, o.Name, o.About
		} else {
			fresh = fresh || !ok
			unnamed = append(unnamed, m)
		}
	}
	s.name(ctx, first(unnamed, maxNames))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if fresh {
		s.mu.Lock()
		s.seen = time.Time{} // what they did lately is of interest now
		s.mu.Unlock()
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if ok, err := q.HasAtprotoAccess(ctx, userID); err != nil || !ok {
			return err // it was taken back meanwhile
		}
		if err := q.ClearTangledMarks(ctx, userID); err != nil {
			return err
		}
		for _, m := range now {
			if err := q.AddTangledMark(ctx, dbq.AddTangledMarkParams{UserID: userID, Kind: m.Kind, Rkey: m.Rkey, Subject: m.Subject, Owner: m.Owner, Name: m.Name, About: m.About, CreatedAt: m.CreatedAt}); err != nil {
				return err
			}
		}
		return q.AtprotoAccessSynced(ctx, dbq.AtprotoAccessSyncedParams{SyncedAt: time.Now().Unix(), UserID: userID})
	})
}

func (s *Service) synced(ctx context.Context, userID string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return q.AtprotoAccessSynced(ctx, dbq.AtprotoAccessSyncedParams{SyncedAt: time.Now().Unix(), UserID: userID})
	})
}

// name finds out what marks are on. What fails stays without a name for now.
func (s *Service) name(ctx context.Context, list []*dbq.TangledMark) {
	var dids []string
	for _, m := range list {
		if m.Kind == Star {
			dids = append(dids, m.Subject)
		}
	}
	repos := map[string]manifest{}
	for some := range slices.Chunk(dids, 50) {
		found, err := index[manifests](ctx, s, "repo.getReposByRepoDids", map[string][]string{"dids": some})
		if err != nil {
			continue
		}
		for _, r := range found.Items {
			if _, ok := s.row(r); ok && s.people.ValidDID(r.Value.Declaration.Owner) {
				repos[s.didIn(r.URI)] = r
			}
		}
	}
	each(len(list), 6, func(i int) error {
		m, did := list[i], list[i].Subject
		if m.Kind == Star {
			r, ok := repos[m.Subject]
			if !ok {
				return nil
			}
			row, _ := s.row(r)
			did, m.Name, m.About = r.Value.Declaration.Owner, row.Name, row.Description
		}
		if p, err := s.people.Person(ctx, did); err == nil {
			m.Owner = p.Name()
		} else if m.Kind == Star && !errors.Is(err, context.Canceled) {
			m.Owner = did
		}
		return nil
	})
}
