package httpd

import (
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/profile"
)

const (
	avatarRoute    = "POST /-/settings/avatar"
	orgAvatarRoute = "POST /-/orgs/{org}/avatar"
	botAvatarRoute = "POST /-/bots/{bot}/avatar"
)

// mine is a profile that the signed-in user may change: their own, that of an
// organization they own, or that of a bot they manage.
type mine struct {
	ID, Name string
	Org, Bot bool
}

func (m mine) settings() string {
	if m.Org {
		return ui.OrgURL(m.Name) + "/settings#profile"
	}
	if m.Bot {
		return ui.BotURL(m.Name) + "/settings#profile"
	}
	return "/-/settings#profile"
}

func (m mine) showcase() string { return "/" + m.Name + "?edit=showcase#showcase" }

// self wraps handlers that change a profile, for every kind of address.
func (s *Server) self(h func(*reqCtx, mine) error) handler {
	return func(c *reqCtx) error {
		if bot := c.r.PathValue("bot"); bot != "" {
			b, err := s.Accounts.Bot(c.ctx(), c.sess.User.ID, bot)
			if err != nil {
				return err
			}
			return h(c, mine{ID: b.ID, Name: b.Username, Bot: true})
		}
		name := c.r.PathValue("org")
		if name == "" {
			return h(c, mine{ID: c.sess.User.ID, Name: c.sess.User.Username})
		}
		o, err := s.Orgs.Owned(c.ctx(), c.sess.User.ID, name)
		if err != nil {
			return err
		}
		return h(c, mine{ID: o.ID, Name: o.Username, Org: true})
	}
}

func (s *Server) profilePage(c *reqCtx) error {
	p, err := s.Profiles.Find(c.ctx(), c.actor(), c.r.PathValue("owner"))
	if err != nil {
		return err
	}
	var tab string
	var add profile.Choices
	switch q := c.r.URL.Query(); {
	case q.Get("tab") == "repos":
		tab = "repos"
		if c.sess != nil && c.sess.User.ID == p.ID {
			list, err := s.Repos.ListFor(c.ctx(), p.ID)
			if err != nil {
				return err
			}
			p.Shared = slices.DeleteFunc(list, func(r dbq.ListReposForRow) bool { return r.Repo.OwnerID == p.ID })
		}
	case q.Get("tab") == "vouches":
		tab = "vouches"
	case q.Get("edit") == "showcase" && p.Mine && p.BotOf == "":
		tab = "edit"
		if add, err = s.Profiles.Choices(c.ctx(), p); err != nil {
			return err
		}
	}
	return s.write(c, http.StatusOK, p.Username, func(pg ui.Page) templ.Component { return ui.ProfileShell(pg, p, tab, add) })
}

func (s *Server) showcaseAdd(c *reqCtx, m mine) error {
	v := c.r.PostFormValue
	repo, pull, _ := strings.Cut(v("ref"), "/")
	err := s.Profiles.AddCard(c.ctx(), m.ID, profile.NewCard{Kind: v("kind"), Repo: repo, Pull: pull, Title: v("title"), About: v("about"), URL: v("url")})
	return c.then(err, m.showcase())
}

func (s *Server) showcaseChange(c *reqCtx, m mine) error {
	user, card := m.ID, c.r.PathValue("id")
	switch c.r.PostFormValue("do") {
	case "remove":
		return c.then(s.Profiles.RemoveCard(c.ctx(), user, card), m.showcase())
	case "earlier":
		return c.then(s.Profiles.MoveCard(c.ctx(), user, card, -1), m.showcase())
	case "later":
		return c.then(s.Profiles.MoveCard(c.ctx(), user, card, 1), m.showcase())
	}
	return fail.ErrNotFound
}

func (s *Server) vouch(c *reqCtx) error {
	name := c.r.PathValue("name")
	return c.then(s.Profiles.SetVouch(c.ctx(), c.sess.User.ID, name, c.r.PostFormValue("on") == "1"), "/"+url.PathEscape(name)+"?tab=vouches")
}

func (s *Server) distrust(c *reqCtx) error {
	name := c.r.PathValue("name")
	return c.then(s.Profiles.SetDistrust(c.ctx(), c.sess.User.ID, name, c.r.PostFormValue("on") == "1"), "/"+url.PathEscape(name)+"?tab=vouches")
}

func (s *Server) profileSave(c *reqCtx, m mine) error {
	v := c.r.PostFormValue
	bio := v("bio") // reads the form, which Links needs
	d := profile.Details{Pronouns: v("pronouns"), Bio: bio, Location: v("location"), Links: c.r.PostForm["link"], ShowPrivate: v("show_private") == "1"}
	if m.Org || m.Bot {
		d.Pronouns, d.ShowPrivate = "", false
	}
	err := s.Profiles.Update(c.ctx(), m.ID, d)
	return c.then(err, m.settings())
}

func (s *Server) avatarSave(c *reqCtx, m mine) error {
	data, err := readPicture(c)
	if err != nil {
		return err
	}
	return c.then(s.Profiles.SetAvatar(c.ctx(), m.ID, data), m.settings())
}

// readPicture takes the file out of a form.
func readPicture(c *reqCtx) ([]byte, error) {
	// Read the parts one by one, so that nothing is written to disk.
	form, err := c.r.MultipartReader()
	if err != nil {
		return nil, fail.Invalid("Choose a picture first.")
	}
	for {
		part, err := form.NextPart()
		if err != nil {
			return nil, fail.Invalid("Choose a picture first.")
		}
		if part.FormName() != "picture" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, profile.MaxPicture+1))
		if err != nil {
			return nil, fail.Invalid("The picture did not arrive. Try again.")
		}
		if len(data) == 0 {
			return nil, fail.Invalid("Choose a picture first.")
		}
		return data, nil
	}
}

var errBigPicture = fail.Invalidf("A picture can be up to %d MB.", profile.MaxPicture>>20)

func (s *Server) avatarRemove(c *reqCtx, m mine) error {
	return c.then(s.Profiles.RemoveAvatar(c.ctx(), m.ID), m.settings())
}

// avatar serves a picture. Its address is a hash that changes with it.
func (s *Server) avatar(c *reqCtx) error {
	p, err := s.Profiles.Avatar(c.ctx(), c.r.PathValue("hash"))
	if err != nil {
		return err
	}
	return servePicture(c, p)
}

func servePicture(c *reqCtx, p profile.Picture) error {
	h := c.w.Header()
	h.Set("Content-Type", p.Type)
	h.Set("Content-Length", strconv.Itoa(len(p.Data)))
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	c.w.Write(p.Data)
	return nil
}
