package httpd

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/profile"
)

const avatarRoute = "POST /-/settings/avatar"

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
	case q.Get("edit") == "showcase" && p.Mine:
		tab = "edit"
		if add, err = s.Profiles.Choices(c.ctx(), p); err != nil {
			return err
		}
	}
	return s.write(c, http.StatusOK, p.Username, func(pg ui.Page) templ.Component { return ui.ProfileShell(pg, p, tab, add) })
}

func (s *Server) showcaseAdd(c *reqCtx) error {
	v := c.r.PostFormValue
	repo, pull, _ := strings.Cut(v("ref"), "/")
	err := s.Profiles.AddCard(c.ctx(), c.sess.User.ID, profile.NewCard{Kind: v("kind"), Repo: repo, Pull: pull, Title: v("title"), About: v("about"), URL: v("url")})
	return c.then(err, showcaseURL(c))
}

func (s *Server) showcaseChange(c *reqCtx) error {
	user, card := c.sess.User.ID, c.r.PathValue("id")
	switch c.r.PostFormValue("do") {
	case "remove":
		return c.then(s.Profiles.RemoveCard(c.ctx(), user, card), showcaseURL(c))
	case "earlier":
		return c.then(s.Profiles.MoveCard(c.ctx(), user, card, -1), showcaseURL(c))
	case "later":
		return c.then(s.Profiles.MoveCard(c.ctx(), user, card, 1), showcaseURL(c))
	}
	return fail.ErrNotFound
}

func (s *Server) vouch(c *reqCtx) error {
	name := c.r.PathValue("name")
	return c.then(s.Profiles.SetVouch(c.ctx(), c.sess.User.ID, name, c.r.PostFormValue("on") == "1"), "/"+url.PathEscape(name))
}

func showcaseURL(c *reqCtx) string { return "/" + c.sess.User.Username + "?edit=showcase#showcase" }

func (s *Server) profileSave(c *reqCtx) error {
	v := c.r.PostFormValue
	bio := v("bio") // reads the form, which Links needs
	err := s.Profiles.Update(c.ctx(), c.sess.User.ID, profile.Details{Pronouns: v("pronouns"), Bio: bio, Location: v("location"), Links: c.r.PostForm["link"], ShowPrivate: v("show_private") == "1"})
	return c.then(err, "/-/settings#profile")
}

func (s *Server) avatarSave(c *reqCtx) error {
	// Read the parts one by one, so that nothing is written to disk.
	form, err := c.r.MultipartReader()
	if err != nil {
		return fail.Invalid("Choose a picture first.")
	}
	for {
		part, err := form.NextPart()
		if err != nil {
			return pictureError(err)
		}
		if part.FormName() != "picture" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, profile.MaxPicture+1))
		if err != nil {
			return pictureError(err)
		}
		if len(data) == 0 {
			return fail.Invalid("Choose a picture first.")
		}
		return c.then(s.Profiles.SetAvatar(c.ctx(), c.sess.User.ID, data), "/-/settings#profile")
	}
}

func pictureError(err error) error {
	var big *http.MaxBytesError
	if errors.As(err, &big) {
		return fail.Invalidf("A picture can be up to %d MB.", profile.MaxPicture>>20)
	}
	return fail.Invalid("The picture did not arrive. Try again.")
}

func (s *Server) avatarRemove(c *reqCtx) error {
	return c.then(s.Profiles.RemoveAvatar(c.ctx(), c.sess.User.ID), "/-/settings#profile")
}

// avatar serves a picture. Its address is a hash that changes with it.
func (s *Server) avatar(c *reqCtx) error {
	p, err := s.Profiles.Avatar(c.ctx(), c.r.PathValue("hash"))
	if err != nil {
		return err
	}
	h := c.w.Header()
	h.Set("Content-Type", p.Type)
	h.Set("Content-Length", strconv.Itoa(len(p.Data)))
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	c.w.Write(p.Data)
	return nil
}
