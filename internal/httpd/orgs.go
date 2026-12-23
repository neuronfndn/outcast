package httpd

import (
	"strconv"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/httpd/ui"
	"github.com/neuronfndn/outcast/internal/repo"
)

const orgsList = "/-/settings#organizations"

func (s *Server) orgCreate(c *reqCtx) error {
	name, err := s.Orgs.Create(c.ctx(), c.sess, c.r.PostFormValue("name"))
	return c.then(err, ui.OrgURL(name)+"/settings")
}

func (s *Server) orgSettings(c *reqCtx) error {
	o, err := s.Orgs.Owned(c.ctx(), c.sess.User.ID, c.r.PathValue("org"))
	if err != nil {
		return err
	}
	list, err := s.Orgs.Members(c.ctx(), o.ID)
	if err != nil {
		return err
	}
	affiliates, public, err := s.Orgs.Affiliates(c.ctx(), o.ID)
	if err != nil {
		return err
	}
	bots, err := s.Accounts.Bots(c.ctx(), o.ID)
	if err != nil {
		return err
	}
	return s.render(c, o.Username, ui.OrgSettings(o, list, affiliates, public, bots, c.sess.User.ID))
}

func (s *Server) orgAction(c *reqCtx) error {
	me, name, v := c.sess.User.ID, c.r.PathValue("org"), c.r.PostFormValue
	people, affiliates := ui.OrgURL(name)+"/settings#people", ui.OrgURL(name)+"/settings#affiliates"
	role, _ := strconv.Atoi(v("role"))
	switch c.r.PathValue("action") {
	case "accept":
		return c.then(s.Orgs.Answer(c.ctx(), me, name, true), "/"+name)
	case "decline":
		return c.then(s.Orgs.Answer(c.ctx(), me, name, false), orgsList)
	case "leave":
		return c.then(s.Orgs.Leave(c.ctx(), me, name), orgsList)
	case "invite":
		return c.then(s.Orgs.Invite(c.ctx(), c.sess, name, v("username"), repo.Access(role)), people)
	case "role":
		if v("user_id") == me && role != int(repo.Own) {
			people = orgsList // no longer theirs to manage
		}
		return c.then(s.Orgs.SetRole(c.ctx(), me, name, v("user_id"), repo.Access(role)), people)
	case "remove":
		return c.then(s.Orgs.Remove(c.ctx(), me, name, v("user_id")), people)
	case "show":
		return c.then(s.Orgs.ShowMembership(c.ctx(), me, name, v("on") == "1"), orgsList)
	case "affiliate":
		return c.then(s.Orgs.Affiliate(c.ctx(), c.sess, name, v("username"), v("title")), affiliates)
	case "unaffiliate":
		return c.then(s.Orgs.Unaffiliate(c.ctx(), me, name, v("user_id")), affiliates)
	case "accept-affiliation":
		return c.then(s.Orgs.AcceptAffiliation(c.ctx(), me, name, v("title")), orgsList)
	case "end-affiliation":
		return c.then(s.Orgs.EndAffiliation(c.ctx(), me, name), orgsList)
	case "by-name":
		return c.then(s.Orgs.SetByName(c.ctx(), me, name, v("on") == "1"), orgsList)
	case "delete":
		if v("confirm") != name {
			return fail.Invalid("Type the name of the organization to delete it.")
		}
		return c.then(s.Orgs.Delete(c.ctx(), c.sess, name), orgsList)
	}
	return fail.ErrNotFound
}
