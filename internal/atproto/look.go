package atproto

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

const (
	maxPicture = 1 << 20 // Bluesky allows a little less
	maxName    = 64
)

var cidRE = regexp.MustCompile(`^b[a-z2-7]{50,100}$`)

// Shrink makes a small and clean picture from a file that anyone may have made.
type Shrink func(ctx context.Context, data []byte) (kind string, small []byte, err error)

// face is how an account shows itself on Bluesky and Tangled.
type face struct {
	name    string
	picture string // its CID, or empty
	kind    string
	data    []byte
}

// look reads the face of an account from its server. It leaves out the data of
// the picture called known. A name comes back even if its picture does not.
func (s *Service) look(ctx context.Context, server, did, known string) (face, error) {
	var f face
	if !s.address(server, true) {
		return f, errNone
	}
	at := server + "/xrpc/com.atproto.repo.getRecord?" + url.Values{"repo": {did}, "collection": {"app.bsky.actor.profile"}, "rkey": {"self"}}.Encode()
	data, _, err := s.get(ctx, s.client, at)
	if errors.Is(err, errNone) {
		return f, nil // not everyone has a profile
	} else if err != nil {
		return f, err
	}
	var r struct {
		Value struct {
			Name   string `json:"displayName"`
			Avatar struct {
				Ref struct {
					Link string `json:"$link"`
				} `json:"ref"`
			} `json:"avatar"`
		} `json:"value"`
	}
	if json.Unmarshal(data, &r) != nil {
		return f, nil
	}
	f.name = cleanName(r.Value.Name)
	cid := r.Value.Avatar.Ref.Link
	if !cidRE.MatchString(cid) {
		return f, nil
	}
	if cid == known {
		f.picture = cid
		return f, nil
	}
	data, _, err = s.getUpTo(ctx, s.follow, server+"/xrpc/com.atproto.sync.getBlob?"+url.Values{"did": {did}, "cid": {cid}}.Encode(), maxPicture)
	if errors.Is(err, errNone) {
		return f, nil
	} else if err != nil {
		return f, err
	}
	kind, small, err := s.shrink(ctx, data)
	var bad fail.Invalid
	if errors.As(err, &bad) {
		return f, nil // some kinds of pictures cannot be read here
	} else if err != nil {
		return f, err
	}
	f.picture, f.kind, f.data = cid, kind, small
	return f, nil
}

// cleanName keeps what can be seen, on one line.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case r == '\u200d' || unicode.IsPrint(r) && r != unicode.ReplacementChar: // the first one joins emoji
			return r
		}
		return -1
	}, s)
	list := []rune(strings.Join(strings.Fields(s), " "))
	return strings.TrimSpace(string(list[:min(len(list), maxName)]))
}

// Waiting is the account that a user is about to link, if state is of their
// attempt. It proves nothing yet.
func (s *Service) Waiting(userID, state string) *Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.attempts[userID]
	if a == nil || a.state != state || time.Since(a.started) > expiry {
		return nil
	}
	return &Account{Did: a.did, Handle: a.handle, Name: a.face.name, Picture: a.face.picture}
}

// Picture is that of the account a user linked, or is about to.
func (s *Service) Picture(ctx context.Context, userID, cid string) (kind string, data []byte, err error) {
	if !cidRE.MatchString(cid) {
		return "", nil, fail.ErrNotFound
	}
	s.mu.Lock()
	a := s.attempts[userID]
	s.mu.Unlock()
	if a != nil && a.face.picture == cid {
		return a.face.kind, a.face.data, nil
	}
	p, err := s.db.Read().AtprotoPicture(ctx, dbq.AtprotoPictureParams{UserID: userID, Picture: cid})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, fail.ErrNotFound
	}
	return p.PictureType, p.PictureData, err
}
