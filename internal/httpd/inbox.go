package httpd

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/casts"
	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/inbox"
	"github.com/neuronfndn/outcast/internal/repo"
)

func (s *Server) inboxPage(c *reqCtx) error {
	all := c.r.URL.Query().Get("show") == "all"
	now := time.Now().Unix()
	list, err := s.Inbox.List(c.ctx(), c.sess.User.ID, all)
	if err != nil {
		return err
	}
	far, err := s.Casts.Inbox(c.ctx(), c.sess.User.ID, all, 100)
	if err != nil {
		return err
	}
	for _, t := range far {
		it := casts.InboxItem(t)
		it.Actor = ui.Plain(it.Actor)
		list = append(list, it)
	}
	slices.SortStableFunc(list, func(a, b inbox.Item) int { return cmp.Compare(b.At, a.At) })
	return s.render(c, "Inbox", ui.Inbox(list, all, now))
}

// inboxRead marks one thing as read, or everything up to when the page was made.
func (s *Server) inboxRead(c *reqCtx) error {
	v, uid := c.r.PostFormValue, c.sess.User.ID
	back := "/-/inbox"
	if v("show") == "all" {
		back += "?show=all"
	}
	if place, ok := strings.CutPrefix(v("repo"), "@"); ok {
		host, path, _ := strings.Cut(place, "/")
		n, err := strconv.ParseInt(v("item"), 10, 64)
		if err != nil {
			return fail.ErrNotFound
		}
		return c.then(s.Casts.Seen(c.ctx(), uid, host, path, n), back)
	}
	if v("item") != "" {
		return c.then(s.Inbox.Seen(c.ctx(), uid, v("repo"), v("kind"), v("item")), back)
	}
	until, err := strconv.ParseInt(v("until"), 10, 64)
	if err != nil {
		return fail.ErrNotFound
	}
	if err := s.Casts.SeenAll(c.ctx(), uid, until); err != nil {
		return err
	}
	return c.then(s.Inbox.SeenAll(c.ctx(), uid, until), back)
}

func (s *Server) watch(c *reqCtx, r *repo.Repo) error {
	if c.actor().Anonymous() {
		return c.redirect("/-/login")
	}
	if !s.limits.write.Allow(c.actor().UserID) {
		return fail.ErrBusy
	}
	return c.then(s.Inbox.SetWatch(c.ctx(), c.actor().UserID, r, c.r.PostFormValue("on") != ""), refererPath(c.r))
}
