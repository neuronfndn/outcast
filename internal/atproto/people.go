package atproto

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/cache"
	"github.com/neuronfndn/outcast/internal/fail"
)

// Person is anyone on the AT Protocol, linked here or not.
type Person struct {
	DID    string
	Handle string // empty if it does not lead back to them
	server string
}

// Name is the best one for them.
func (p *Person) Name() string {
	if p.Handle != "" {
		return p.Handle
	}
	return p.DID
}

const remember = 15 * time.Minute // who someone is

// ValidHandle tells whether a name could be one of a person.
func ValidHandle(h string) bool { return validHandle(h) }

// ValidDID tells whether the AT Protocol uses an identity like this.
func (s *Service) ValidDID(did string) bool { return s.didURL(did) != "" }

func tell(err error) error {
	switch {
	case errors.Is(err, errNone):
		return fail.ErrNotFound
	case errors.Is(err, errSilent):
		return fail.Invalid("No account answers at that name right now. Check it, or try again in a moment.")
	}
	return err
}

// Person finds someone by a handle, or a DID.
func (s *Service) Person(ctx context.Context, name string) (*Person, error) {
	key := fmt.Sprint("person ", name, " ", time.Now().Unix()/int64(remember.Seconds()))
	return cache.Through(s.people, key, func() (*Person, int, error) {
		p, err := s.person(ctx, name)
		return p, 300, tell(err)
	})
}

func (s *Service) person(ctx context.Context, name string) (*Person, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if strings.HasPrefix(name, "did:") {
		doc, err := s.document(ctx, name)
		if err != nil {
			return nil, err
		}
		handle, err := s.confirmed(ctx, doc)
		if errors.Is(err, errSilent) {
			handle = ""
		} else if err != nil {
			return nil, err
		}
		return &Person{name, handle, strings.TrimSuffix(doc.server(), "/")}, nil
	}
	if !validHandle(name) {
		return nil, errNone
	}
	did, err := s.did(ctx, name)
	if err != nil {
		return nil, err
	}
	doc, err := s.document(ctx, did)
	if err != nil {
		return nil, err
	}
	if doc.handle() != name {
		return nil, errNone
	}
	return &Person{did, name, strings.TrimSuffix(doc.server(), "/")}, nil
}

// Host is the address of the server that has the account, as its owner says.
func (s *Service) Host(ctx context.Context, did string) (string, error) {
	doc, err := s.document(ctx, did)
	if err != nil {
		return "", say(err, "Tangled does not say where this repo is.")
	}
	return strings.TrimSuffix(doc.server(), "/"), nil
}

// PictureOf is a small and clean copy of a picture in the account of someone.
func (s *Service) PictureOf(ctx context.Context, did, cid string) (kind string, data []byte, err error) {
	if !cidRE.MatchString(cid) || !s.ValidDID(did) {
		return "", nil, fail.ErrNotFound
	}
	type picture struct {
		kind string
		data []byte
	}
	p, err := cache.Through(s.people, did+" picture "+cid, func() (picture, int, error) {
		who, err := s.Person(ctx, did)
		if err != nil {
			return picture{}, 0, err
		}
		if !s.address(who.server, true) {
			return picture{}, 0, fail.ErrNotFound
		}
		data, _, err := s.getUpTo(ctx, s.follow, who.server+"/xrpc/com.atproto.sync.getBlob?"+url.Values{"did": {did}, "cid": {cid}}.Encode(), maxPicture)
		if err != nil {
			return picture{}, 0, fail.ErrNotFound
		}
		kind, small, err := s.shrink(ctx, data)
		var bad fail.Invalid
		if errors.As(err, &bad) {
			return picture{}, 0, fail.ErrNotFound
		}
		return picture{kind, small}, len(small), err
	})
	return p.kind, p.data, err
}

// ValidCID tells whether an address could be one of a picture.
func ValidCID(cid string) bool { return cidRE.MatchString(cid) }
