package httpd

import (
	"errors"
	"io"
	"net/http"
	"strconv"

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
	repos := c.r.URL.Query().Get("tab") == "repos"
	return s.write(c, http.StatusOK, p.Username, func(pg ui.Page) templ.Component { return ui.ProfileShell(pg, p, repos) })
}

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
