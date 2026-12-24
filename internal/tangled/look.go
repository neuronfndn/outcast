package tangled

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/neuronfndn/outcast/internal/atproto"
	"github.com/neuronfndn/outcast/internal/badge"
	"github.com/neuronfndn/outcast/internal/clean"
	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/netsafe"
	"github.com/neuronfndn/outcast/internal/profile"
	"github.com/neuronfndn/outcast/internal/repo"
)

// manifest is the record that describes a repo. It is in the account of the
// repo itself, which has a DID, too.
type manifest struct {
	URI   string `json:"uri"`
	Value struct {
		CreatedAt   string `json:"createdAt"`
		Description string `json:"description"`
		Visibility  string `json:"visibility"`
		Declaration struct {
			Name  string `json:"name"`
			Owner string `json:"owner"`
		} `json:"declaration"`
		Source struct {
			DID string `json:"did"`
		} `json:"source"`
	} `json:"value"`
}

// didIn returns the DID that an at:// address starts with.
func (s *Service) didIn(uri string) string {
	did, _, _ := strings.Cut(strings.TrimPrefix(uri, "at://"), "/")
	if !s.people.ValidDID(did) {
		return ""
	}
	return did
}

func (s *Service) row(m manifest) (dbq.Repo, bool) {
	v := m.Value
	return dbq.Repo{ID: s.didIn(m.URI), Name: v.Declaration.Name, Description: clean.Line(v.Description, 200), CreatedAt: clean.Time(v.CreatedAt)},
		nameRE.MatchString(v.Declaration.Name) && (v.Visibility == "" || v.Visibility == "public") && s.didIn(m.URI) != ""
}

type manifests struct {
	Items  []manifest `json:"items"`
	Cursor string     `json:"cursor"`
}

const maxRepos = 500 // shown of one person

func (s *Service) reposOf(ctx context.Context, did string) ([]dbq.Repo, error) {
	var out []dbq.Repo
	cursor := ""
	for asked := 0; asked < maxRepos; asked += 100 {
		q := url.Values{"subject": {did}, "limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		page, err := index[manifests](ctx, s, "repo.listRepos", q)
		if missing(err) {
			break
		} else if err != nil {
			return nil, err
		}
		for _, m := range first(page.Items, 100) {
			if r, ok := s.row(m); ok && m.Value.Declaration.Owner == did {
				out = append(out, r)
			}
		}
		if page.Cursor == "" || page.Cursor == cursor || len(page.Items) == 0 {
			break
		}
		cursor = page.Cursor
	}
	return out, nil
}

// Profile shows someone, as sam.example.com@tangled.
func (s *Service) Profile(ctx context.Context, viewer, owner string) (*profile.Profile, error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	who, err := s.person(ctx, owner)
	if err != nil {
		return nil, err
	}
	var about *struct {
		Value struct {
			Avatar struct {
				Ref struct {
					Link string `json:"$link"`
				} `json:"ref"`
			} `json:"avatar"`
			CreatedAt      string   `json:"createdAt"`
			Description    string   `json:"description"`
			Links          []string `json:"links"`
			Location       string   `json:"location"`
			Pronouns       string   `json:"pronouns"`
			IsOrganization bool     `json:"isOrganization"`
		} `json:"value"`
	}
	p := &profile.Profile{Cast: Label, CastURL: site + who.Name()}
	err = each(2, 2, func(i int) (err error) {
		if i == 0 {
			p.Repos, err = s.reposOf(ctx, who.DID)
			return err
		}
		about, err = ask(ctx, s, "actor.getProfile", url.Values{"actor": {"at://" + who.DID + "/org.tangled.actor.profile/self"}}, about)
		if missing(err) {
			return nil // it is not needed
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if about == nil && len(p.Repos) == 0 {
		return nil, fail.Invalidf("%s has an account, but is not on Tangled.", who.Name())
	}
	p.User = dbq.User{Username: who.Name() + At, Kind: "person"}
	if about != nil {
		v := about.Value
		p.Bio, p.Location, p.CreatedAt = clean.Line(v.Description, 256), clean.Line(v.Location, 60), clean.Time(v.CreatedAt)
		if p.Pronouns = clean.Line(v.Pronouns, 30); badge.LooksLike(p.Pronouns) {
			p.Pronouns = ""
		}
		if v.IsOrganization {
			p.Org, p.Kind = true, "org"
		}
		if atproto.ValidCID(v.Avatar.Ref.Link) {
			p.Avatar = who.DID + "/" + v.Avatar.Ref.Link
		}
		var links []string
		for _, l := range first(v.Links, profile.MaxLinks) {
			if l = clean.WebLink(l); l != "" {
				links = append(links, l)
			}
		}
		p.Links = strings.Join(links, "\n")
	}
	return p, s.standing(ctx, viewer, who.DID, p)
}

// ask is index for a type without a name. The value is only for its type.
func ask[T any](ctx context.Context, s *Service, method string, q url.Values, _ *T) (*T, error) {
	return index[T](ctx, s, method, q)
}

// Picture is a profile picture.
func (s *Service) Picture(ctx context.Context, did, cid string) (kind string, data []byte, err error) {
	if !s.On() {
		return "", nil, fail.ErrNotFound
	}
	return s.people.PictureOf(ctx, did, cid)
}

// Repo is one on Tangled. Its ID is its DID.
type Repo struct {
	*repo.Repo
	URL       string // its page there
	HTTP, SSH string // addresses to clone it from
	main      string // the default branch, if the index knows it
	knot      string // address of the server with the code
	by        string // DID of the owner
}

func (s *Service) Repo(ctx context.Context, owner, name string) (*Repo, error) {
	who, err := s.person(ctx, owner)
	if err != nil {
		return nil, err
	}
	if !nameRE.MatchString(name) {
		return nil, fail.ErrNotFound
	}
	m, err := ask(ctx, s, "repo.getRepoByName", url.Values{"owner": {who.DID}, "name": {name}}, (*struct {
		manifest
		Branch string `json:"defaultBranch"`
		Knot   string `json:"knot"`
	})(nil))
	if err != nil {
		return nil, err
	}
	row, ok := s.row(m.manifest)
	if !ok || m.Value.Declaration.Owner != who.DID || !strings.EqualFold(row.Name, name) {
		return nil, fail.ErrNotFound
	}
	r := &Repo{Repo: &repo.Repo{Repo: row, Owner: who.Name() + At, Access: repo.Read, Cast: Label}, URL: site + who.Name() + "/" + row.Name, by: who.DID}
	switch near := netsafe.Near(s.networks, m.Knot); {
	case near:
		r.knot = "http://" + m.Knot
	case len(m.Knot) <= 253 && hostRE.MatchString(m.Knot):
		r.knot = "https://" + m.Knot
	default:
		return nil, errSilent
	}
	r.HTTP = r.URL
	if who.Handle != "" {
		r.SSH = "git@tangled.org:" + who.Handle + "/" + row.Name
	}
	if clean.Branch(m.Branch) {
		r.main = m.Branch
	}
	return r, nil
}

// Found is a person or repo in the search.
type Found struct {
	Owner string // or the person
	Repo  dbq.Repo
}

const maxFound = 25

// Search asks Tangled for people whose handle starts with the words, and for
// repos about them.
func (s *Service) Search(ctx context.Context, words string) (people []string, repos []Found, err error) {
	if !s.On() {
		return nil, nil, fail.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	err = each(2, 2, func(i int) error {
		if i == 0 {
			if strings.Contains(words, " ") {
				return nil
			}
			list, err := ask(ctx, s, "actor.searchActorsTypeahead", url.Values{"q": {strings.ToLower(words)}, "limit": {"5"}}, (*struct {
				Actors []struct {
					Handle string `json:"handle"`
				} `json:"actors"`
			})(nil))
			if missing(err) {
				return nil
			} else if err != nil {
				return err
			}
			for _, a := range first(list.Actors, 5) {
				if h := strings.ToLower(a.Handle); atproto.ValidHandle(h) {
					people = append(people, h+At)
				}
			}
			return nil
		}
		list, err := ask(ctx, s, "search.query", url.Values{"q": {words}, "nsid": {"org.tangled.repo.manifest"}, "limit": {"25"}}, (*struct {
			Hits []manifest `json:"hits"`
		})(nil))
		if missing(err) {
			return nil
		} else if err != nil {
			return err
		}
		for _, m := range first(list.Hits, maxFound) {
			if r, ok := s.row(m); ok && s.people.ValidDID(m.Value.Declaration.Owner) {
				repos = append(repos, Found{m.Value.Declaration.Owner, r})
			}
		}
		// The index only has the DIDs of their owners.
		return each(len(repos), 6, func(i int) error {
			repos[i].Owner = s.nameOf(ctx, repos[i].Owner) + At
			return nil
		})
	})
	return people, repos, err
}

// nameOf is the handle of someone if it can be found out right now, or else
// their DID, which works everywhere, too.
func (s *Service) nameOf(ctx context.Context, did string) string {
	if p, err := s.people.Person(ctx, did); err == nil {
		return p.Name()
	}
	return did
}

func decode[T any](raw json.RawMessage) (v T, ok bool) {
	err := json.Unmarshal(raw, &v)
	return v, err == nil
}
