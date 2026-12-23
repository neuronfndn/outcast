package httpd

import (
	"strings"

	"github.com/neuronfndn/outcast/internal/httpd/ui"
)

func (s *Server) botCreate(c *reqCtx) error {
	name, err := s.Accounts.CreateBot(c.ctx(), c.sess, c.r.PostFormValue("owner"), c.r.PostFormValue("name"))
	return c.then(err, ui.BotURL(name)+"/settings")
}

func (s *Server) botSettings(c *reqCtx) error {
	b, err := s.Accounts.Bot(c.ctx(), c.sess.User.ID, c.r.PathValue("bot"))
	if err != nil {
		return err
	}
	at := strings.Replace(s.Config.PublicURL, "://", "://"+b.Username+"@", 1)
	return s.render(c, b.Username, ui.BotSettings(ui.BotView{Bot: b, Host: s.Config.Host(), CloneURL: at + "/" + b.Owner.Username + "/your-repo"}))
}

func (s *Server) botDelete(c *reqCtx) error {
	b, err := s.Accounts.Bot(c.ctx(), c.sess.User.ID, c.r.PathValue("bot"))
	if err != nil {
		return err
	}
	back := "/-/settings#bots"
	if b.Owner.Kind == "org" {
		back = ui.OrgURL(b.Owner.Username) + "/settings#bots"
	}
	return c.then(s.Accounts.DeleteBot(c.ctx(), c.sess, b.Username), back)
}
