package atproto

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

// The kinds of records that this Cast writes for people who allow it. It asks
// for these and nothing else, so it cannot write a post, for example.
const (
	Follow = "org.tangled.graph.follow"
	Vouch  = "org.tangled.graph.vouch"
	Star   = "org.tangled.feed.star"
	Attest = "org.tangled.graph.attestation" // that something in a repo is by them
	Fork   = "org.tangled.repo.declaration"  // that a repo is theirs
)

var collections = []string{Follow, Vouch, Star}

// wide is the scope that covers them.
var wide = scope + " repo:" + strings.Join(collections, " repo:")

// more is only asked for when someone wants to take part in push requests on
// Tangled. Those are in the account of the repo, not in theirs, so this Cast
// gets tokens from their server that let it do single things there.
var (
	more  = []string{Attest, Fork}
	calls = []string{
		"com.atproto.repo.createRecord", "com.atproto.repo.putRecord", "com.atproto.repo.deleteRecord",
		"org.tangled.repo.createRepo", "org.tangled.repo.deleteRepo", "org.tangled.review.submitPatch", "org.tangled.git.receivePack",
	}
	widest = wide + " repo:" + strings.Join(more, " repo:") + " rpc:" + strings.Join(calls, "?aud=* rpc:") + "?aud=*"
)

// ErrNoAccess means that someone did not allow this Cast to write to their
// account, or took that back.
const ErrNoAccess = fail.Invalid("Allow this Cast to do that in your account first.")

const errRefused = fail.Invalid("The server of your account did not accept that. Try again in a moment.")

// access is what it takes to write to an account. It is only stored encrypted.
type access struct {
	Key     []byte    `json:"key"` // tokens work only with it
	Server  string    `json:"server"`
	Issuer  string    `json:"issuer"`
	Token   string    `json:"token"` // address for new ones
	Revoke  string    `json:"revoke"`
	Access  string    `json:"access"`
	Refresh string    `json:"refresh"`
	Until   time.Time `json:"until"`
	Take    bool      `json:"take"` // it covers push requests, too
}

func (a *access) prover() (*prover, error) {
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), a.Key)
	return &prover{key: k}, err
}

func (s *Service) sealAccess(did string, a *access) ([]byte, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	// The DID is part of it, so that a row works for no other account.
	return s.keys.seal.Seal(nil, nil, b, []byte(did)), nil
}

func (s *Service) openAccess(did string, sealed []byte) (*access, error) {
	b, err := s.keys.seal.Open(nil, nil, sealed, []byte(did))
	if err != nil {
		return nil, err
	}
	a := &access{}
	return a, json.Unmarshal(b, a)
}

// Locks let only one request of each person through at a time. Two that use the
// same refresh token look like theft to a provider.
type Locks struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

// Lock waits for the turn of a user.
func (l *Locks) Lock(ctx context.Context, user string) (unlock func(), err error) {
	for {
		l.mu.Lock()
		if l.held == nil {
			l.held = map[string]chan struct{}{}
		}
		wait, busy := l.held[user]
		if !busy {
			done := make(chan struct{})
			l.held[user] = done
			l.mu.Unlock()
			return func() {
				l.mu.Lock()
				delete(l.held, user)
				l.mu.Unlock()
				close(done)
			}, nil
		}
		l.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Allowed tells whether this Cast can write to the account of someone.
func (s *Service) Allowed(ctx context.Context, userID string) (bool, error) {
	return s.db.Read().HasAtprotoAccess(ctx, userID)
}

// Takes tells whether this Cast can also take part in push requests for someone.
func (s *Service) Takes(ctx context.Context, userID string) (bool, error) {
	_, a, err := s.load(ctx, userID)
	if errors.Is(err, ErrNoAccess) {
		return false, nil
	}
	return err == nil && a.Take, err
}

func (s *Service) load(ctx context.Context, userID string) (did string, a *access, err error) {
	row, err := s.db.Read().AtprotoAccess(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNoAccess
	} else if err != nil {
		return "", nil, err
	}
	if a, err = s.openAccess(row.Did, row.Sealed); err != nil {
		// The key is another one, as after a restore.
		return "", nil, errors.Join(ErrNoAccess, s.forget(ctx, userID))
	}
	return row.Did, a, nil
}

// forget drops the access to an account and what was copied from it.
func (s *Service) forget(ctx context.Context, userID string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		return errors.Join(q.EndAtprotoAccess(ctx, userID), q.ClearTangledMarks(ctx, userID))
	})
}

// Stop gives the access to an account back. Its records stay as they are.
func (s *Service) Stop(ctx context.Context, userID string) error {
	unlock, err := s.locks.Lock(ctx, userID)
	if err != nil {
		return err
	}
	defer unlock()
	_, a, err := s.load(ctx, userID)
	if errors.Is(err, ErrNoAccess) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.forget(ctx, userID); err != nil {
		return err
	}
	if p, err := a.prover(); err == nil {
		s.giveBack(ctx, p, a.Issuer, a.Revoke, a.Refresh)
	}
	return nil
}

// Leaving is for before an account here is deleted. What it returns gives the
// access back at the provider, for when that has worked.
func (s *Service) Leaving(ctx context.Context, userID string) func() {
	_, a, err := s.load(ctx, userID)
	if err != nil {
		return func() {}
	}
	return func() {
		if p, err := a.prover(); err == nil {
			s.giveBack(ctx, p, a.Issuer, a.Revoke, a.Refresh)
		}
	}
}

func (s *Service) giveBack(ctx context.Context, p *prover, issuer, at, token string) {
	if token == "" || !s.address(at, false) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if _, err := s.post(ctx, p, issuer, at, url.Values{"token": {token}}); err != nil {
		s.log.Debug("give access back", "issuer", issuer, "err", err)
	}
}

// refresh gets new tokens. The old ones stop working then, so the new ones are
// stored at once, even if the visitor has left.
func (s *Service) refresh(ctx context.Context, userID, did string, a *access, p *prover) error {
	ctx = context.WithoutCancel(ctx)
	v, err := s.post(ctx, p, a.Issuer, a.Token, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {a.Refresh}})
	if errors.Is(err, errNone) || err == nil && (v.Subject != did || !covers(v.Scope, a.scope()) || !a.take(v)) {
		return errors.Join(ErrNoAccess, s.forget(ctx, userID))
	} else if err != nil {
		return say(err, "")
	}
	sealed, err := s.sealAccess(did, a)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		_, err := q.RenewAtprotoAccess(ctx, dbq.RenewAtprotoAccessParams{Sealed: sealed, UserID: userID})
		return err
	})
}

// take keeps the tokens of an answer. It is false if there are not both.
func (a *access) take(v *answer) bool {
	if v.AccessToken == "" || v.RefreshToken == "" || !strings.EqualFold(v.TokenType, "DPoP") {
		return false
	}
	a.Access, a.Refresh = v.AccessToken, v.RefreshToken
	a.Until = time.Now().Add(time.Duration(min(max(v.ExpiresIn, 0), 3600)) * time.Second)
	return true
}

func (a *access) scope() string {
	if a.Take {
		return widest
	}
	return wide
}

// covers tells whether a scope allows all that this Cast asked for.
func covers(got, asked string) bool {
	have := strings.Fields(strings.ReplaceAll(got, "%2A", "*"))
	return !slices.ContainsFunc(strings.Fields(asked), func(want string) bool { return !slices.Contains(have, want) })
}

// call sends one request to the server of an account, as its owner.
func (s *Service) call(ctx context.Context, userID, method string, in func(did string) map[string]any, out any) error {
	return s.ask(ctx, userID, method, nil, in, out)
}

// Token is a proof for another server that a request is from someone here. It
// is good for one method there, and only for some minutes.
func (s *Service) Token(ctx context.Context, userID, audience, method string) (string, error) {
	if !slices.Contains(calls, method) {
		return "", errors.New("not something that a Cast does")
	}
	if ok, err := s.Takes(ctx, userID); err != nil {
		return "", err
	} else if !ok {
		return "", ErrNoAccess
	}
	var out struct {
		Token string `json:"token"`
	}
	q := url.Values{"aud": {audience}, "lxm": {method}, "exp": {strconv.FormatInt(time.Now().Add(tokenLasts).Unix(), 10)}}
	if err := s.ask(ctx, userID, "com.atproto.server.getServiceAuth", q, nil, &out); err != nil {
		return "", err
	}
	if len(out.Token) > 8000 || !tokenRE.MatchString(out.Token) {
		return "", errRefused
	}
	return out.Token, nil
}

const tokenLasts = 5 * time.Minute

var tokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)

// ask gets something if there is no in.
func (s *Service) ask(ctx context.Context, userID, method string, q url.Values, in func(did string) map[string]any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	unlock, err := s.locks.Lock(ctx, userID)
	if err != nil {
		return err
	}
	defer unlock()
	did, a, err := s.load(ctx, userID)
	if err != nil {
		return err
	}
	p, err := a.prover()
	if err != nil {
		return err
	}
	var body []byte
	if in != nil {
		if body, err = json.Marshal(in(did)); err != nil {
			return err
		}
	}
	renewed := false
	renew := func() error {
		renewed = true
		q := &prover{key: p.key} // providers and servers have nonces of their own
		return s.refresh(ctx, userID, did, a, q)
	}
	if time.Until(a.Until) < 30*time.Second {
		if err := renew(); err != nil {
			return err
		}
	}
	at := a.Server + "/xrpc/" + method
	for nonces := 0; ; {
		status, code, data, err := s.send(ctx, p, a, at, q, body)
		switch {
		case err != nil:
			return say(err, "")
		case status == http.StatusOK:
			if out != nil && json.Unmarshal(data, out) != nil {
				return errRefused
			}
			return nil
		case code == "use_dpop_nonce" && nonces < 2:
			nonces++
			continue
		case status == http.StatusUnauthorized && !renewed:
			if err := renew(); err != nil {
				return err
			}
			continue
		case status >= 500 || status == http.StatusTooManyRequests:
			return say(errSilent, "")
		}
		s.log.Warn("an account server refused", "server", a.Server, "method", method, "status", status, "error", short(code))
		return errRefused
	}
}

func (s *Service) send(ctx context.Context, p *prover, a *access, at string, q url.Values, body []byte) (status int, code string, data []byte, err error) {
	sum := sha256.Sum256([]byte(a.Access))
	verb := http.MethodPost
	if body == nil {
		verb = http.MethodGet
	}
	proof, err := p.proof(verb, at, map[string]any{"ath": b64(sum[:])})
	if err != nil {
		return 0, "", nil, err
	}
	if len(q) > 0 {
		at += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, verb, at, bytes.NewReader(body))
	if err != nil {
		return 0, "", nil, errNone
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "Outcast")
	req.Header.Set("Authorization", "DPoP "+a.Access)
	req.Header.Set("DPoP", proof)
	res, err := s.client.Do(req)
	if err != nil {
		return 0, "", nil, errSilent
	}
	defer res.Body.Close()
	if data, err = read(res.Body, maxDocument); err != nil {
		return 0, "", nil, err
	}
	p.hear(res)
	var v answer
	json.Unmarshal(data, &v)
	if v.Error != "use_dpop_nonce" && strings.Contains(res.Header.Get("WWW-Authenticate"), `error="use_dpop_nonce"`) {
		v.Error = "use_dpop_nonce"
	}
	return res.StatusCode, v.Error, data, nil
}

func known(collection string) bool {
	return slices.Contains(collections, collection) || slices.Contains(more, collection)
}

// Put writes a record with a key, over the one that may be there.
func (s *Service) Put(ctx context.Context, userID, collection, key string, record map[string]any) error {
	if !known(collection) {
		return errors.New("not a kind of record that a Cast writes")
	}
	record["$type"] = collection
	return s.call(ctx, userID, "com.atproto.repo.putRecord", func(did string) map[string]any {
		return map[string]any{"repo": did, "collection": collection, "rkey": key, "record": record}
	}, nil)
}

// Create writes a new record and returns its key.
func (s *Service) Create(ctx context.Context, userID, collection string, record map[string]any) (key string, err error) {
	if !known(collection) {
		return "", errors.New("not a kind of record that a Cast writes")
	}
	record["$type"] = collection
	var made struct {
		URI string `json:"uri"`
	}
	err = s.call(ctx, userID, "com.atproto.repo.createRecord", func(did string) map[string]any {
		return map[string]any{"repo": did, "collection": collection, "record": record}
	}, &made)
	if err != nil {
		return "", err
	}
	if key = made.URI[strings.LastIndexByte(made.URI, '/')+1:]; !recordKey(key) {
		return "", errRefused
	}
	return key, nil
}

// Delete removes a record. One that is gone already is fine.
func (s *Service) Delete(ctx context.Context, userID, collection, key string) error {
	if !known(collection) {
		return errors.New("not a kind of record that a Cast writes")
	}
	return s.call(ctx, userID, "com.atproto.repo.deleteRecord", func(did string) map[string]any {
		return map[string]any{"repo": did, "collection": collection, "rkey": key}
	}, nil)
}

func recordKey(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 512 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".-_:~", r))
	})
}

// Record is a public one in an account.
type Record struct {
	Key   string
	Value json.RawMessage
}

const recordPages = 10 // of 100

// Records lists the newest public records of a kind.
func (s *Service) Records(ctx context.Context, did, collection string) ([]Record, error) {
	doc, err := s.document(ctx, did)
	if err != nil {
		return nil, err
	}
	server := strings.TrimSuffix(doc.server(), "/")
	if !s.address(server, true) {
		return nil, errNone
	}
	var out []Record
	cursor := ""
	for range recordPages {
		q := url.Values{"repo": {did}, "collection": {collection}, "limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		data, _, err := s.getUpTo(ctx, s.client, server+"/xrpc/com.atproto.repo.listRecords?"+q.Encode(), 1<<20)
		if err != nil {
			return nil, err
		}
		var page struct {
			Cursor  string `json:"cursor"`
			Records []struct {
				URI   string          `json:"uri"`
				Value json.RawMessage `json:"value"`
			} `json:"records"`
		}
		if json.Unmarshal(data, &page) != nil {
			return nil, errSilent
		}
		for _, r := range page.Records[:min(len(page.Records), 100)] {
			if key := r.URI[strings.LastIndexByte(r.URI, '/')+1:]; recordKey(key) {
				out = append(out, Record{key, r.Value})
			}
		}
		if page.Cursor == "" || page.Cursor == cursor || len(page.Records) == 0 {
			break
		}
		cursor = page.Cursor
	}
	return out, nil
}
