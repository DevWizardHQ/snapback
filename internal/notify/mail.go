package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

const mailTimeout = 20 * time.Second

// Roots are the certificates a mail server is checked with; nil means those of the system.
var Roots *x509.CertPool

func sendMail(ctx context.Context, c config.Channel, password string, e Event) error {
	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return errors.New("the address of the sender is not valid")
	}
	var to []*mail.Address
	for _, a := range c.To {
		one, err := mail.ParseAddress(a)
		if err != nil {
			return errors.New("the address of a receiver is not valid")
		}
		to = append(to, one)
	}
	ctx, cancel := context.WithTimeout(ctx, mailTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.MailPort())))
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	err = talk(conn, c, password, from, to, letter(from, to, e))
	if ctx.Err() != nil {
		return errors.New("the mail server took too long")
	}
	return err
}

func talk(conn net.Conn, c config.Channel, password string, from *mail.Address, to []*mail.Address, text []byte) error {
	secure := &tls.Config{ServerName: c.Host, RootCAs: Roots, MinVersion: tls.VersionTLS12}
	if c.Security == "tls" {
		conn = tls.Client(conn, secure)
	}
	s, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		return err
	}
	if c.Security == "starttls" {
		if ok, _ := s.Extension("STARTTLS"); !ok {
			return errors.New("the mail server does not offer STARTTLS, so nothing was sent")
		}
		if err := s.StartTLS(secure); err != nil {
			return err
		}
	}
	if c.User != "" {
		_, kinds := s.Extension("AUTH")
		auth := smtp.PlainAuth("", c.User, password, c.Host)
		if k := strings.Fields(strings.ToUpper(kinds)); !slices.Contains(k, "PLAIN") && slices.Contains(k, "LOGIN") {
			auth = &loginAuth{user: c.User, password: password}
		}
		if err := s.Auth(auth); err != nil {
			return fmt.Errorf("sign in: %w", err)
		}
	}
	if err := s.Mail(from.Address); err != nil {
		return err
	}
	for _, a := range to {
		if err := s.Rcpt(a.Address); err != nil {
			return fmt.Errorf("%s: %w", a.Address, err)
		}
	}
	w, err := s.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(text); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_ = s.Quit()
	return nil
}

func letter(from *mail.Address, to []*mail.Address, e Event) []byte {
	var names []string
	for _, a := range to {
		names = append(names, a.String())
	}
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	domain := from.Address[strings.LastIndex(from.Address, "@")+1:]
	var b bytes.Buffer
	for _, h := range [][2]string{
		{"From", from.String()}, {"To", strings.Join(names, ", ")},
		{"Subject", mime.QEncoding.Encode("utf-8", fmt.Sprintf("[%s] Snapback on %s: %s", e.Result, e.Server, e.Job))},
		{"Date", e.Time.Format(time.RFC1123Z)}, {"Message-ID", "<" + hex.EncodeToString(id) + "@" + domain + ">"},
		{"Auto-Submitted", "auto-generated"}, {"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"}, {"Content-Transfer-Encoding", "base64"},
	} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	body := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("Server: %s\r\nJob:    %s\r\nResult: %s\r\nTime:   %s\r\n\r\n%s\r\n",
		e.Server, e.Job, e.Result, e.Time.Format("2006-01-02 15:04:05 -0700"), e.Message)))
	for len(body) > 76 {
		b.WriteString(body[:76] + "\r\n")
		body = body[76:]
	}
	b.WriteString(body + "\r\n")
	return b.Bytes()
}

// loginAuth is the older way to sign in that some mail servers offer alone.
type loginAuth struct{ user, password string }

func (a *loginAuth) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS && !config.LocalHost(s.Name) {
		return "", nil, errors.New("the connection is not encrypted")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(from))) {
	case "username:":
		return []byte(a.user), nil
	case "password:":
		return []byte(a.password), nil
	}
	return nil, errors.New("the mail server asked something unexpected")
}
