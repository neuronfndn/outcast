// Package mail sends optional email. A Cast works fully without it.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/config"
)

type Message struct{ To, Subject, Body string }

// Mailer queues mail in memory, so requests never wait on a mail server and
// their timing does not reveal whether anything was sent.
type Mailer struct {
	cfg   *config.Config
	log   *slog.Logger
	queue chan Message
}

func New(cfg *config.Config, log *slog.Logger) *Mailer {
	return &Mailer{cfg: cfg, log: log, queue: make(chan Message, 100)}
}

func (m *Mailer) Enabled() bool { return m.cfg.MailEnabled() }

func (m *Mailer) Send(msg Message) {
	select {
	case m.queue <- msg:
	default:
		m.log.Error("mail queue is full, dropping message", "subject", msg.Subject)
	}
}

func (m *Mailer) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-m.queue:
			if m.cfg.SMTP.Host == "" {
				m.log.Info("mail (development, not sent)", "to", msg.To, "subject", msg.Subject, "body", msg.Body)
				continue
			}
			if err := m.deliver(ctx, msg); err != nil {
				m.log.Error("send mail", "subject", msg.Subject, "err", err)
			}
		}
	}
}

// Address checks that s is one plain address and returns it.
func Address(s string) (string, error) {
	a, err := mail.ParseAddress(strings.TrimSpace(s))
	if err != nil || a.Name != "" || a.Address != strings.TrimSpace(s) || len(a.Address) > 254 || strings.ContainsAny(a.Address, "\r\n \"") {
		return "", errors.New("that is not a valid email address")
	}
	return a.Address, nil
}

// Check signs in to the mail server without sending anything.
func Check(ctx context.Context, c config.SMTP) error {
	if _, err := mail.ParseAddress(c.From); err != nil {
		return fmt.Errorf("the sender %q is not an email address", c.From)
	}
	cl, err := dial(ctx, c)
	if err != nil {
		return err
	}
	return cl.Quit()
}

func (m *Mailer) deliver(ctx context.Context, msg Message) error {
	c := m.cfg.SMTP
	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return fmt.Errorf("smtp.from: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cl, err := dial(ctx, c)
	if err != nil {
		return err
	}
	defer cl.Close()
	if err := cl.Mail(from.Address); err != nil {
		return err
	}
	if err := cl.Rcpt(msg.To); err != nil {
		return err
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		from, msg.To, mime.QEncoding.Encode("utf-8", msg.Subject), time.Now().Format(time.RFC1123Z), strings.ReplaceAll(msg.Body, "\n", "\r\n"))
	if err := w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}

// dial connects and signs in. The deadline of ctx holds for all that follows.
func dial(ctx context.Context, c config.SMTP) (*smtp.Client, error) {
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	tlsCfg := &tls.Config{ServerName: c.Host}
	var conn net.Conn
	var err error
	if c.Port == 465 {
		conn, err = (&tls.Dialer{Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if ok, _ := cl.Extension("STARTTLS"); ok && c.Port != 465 {
		if err := cl.StartTLS(tlsCfg); err != nil {
			cl.Close()
			return nil, err
		}
	}
	if c.Username != "" { // PlainAuth refuses to send a password without TLS
		if err := cl.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
			cl.Close()
			return nil, err
		}
	}
	return cl, nil
}
