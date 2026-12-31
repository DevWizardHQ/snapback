package testkit

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"mime"
	"net"
	"net/http/httptest"
	"net/mail"
	"strings"
	"sync"
	"testing"
)

// Mail is a mail server for tests.
type Mail struct {
	Port     int
	StartTLS bool
	Auth     string // what it offers, such as "PLAIN LOGIN"; empty needs no sign-in
	User     string
	Password string
	Silent   bool // never answers

	tls     *tls.Config
	mu      sync.Mutex
	letters []Letter
}

type Letter struct {
	From, Subject, Body string
	To                  []string
	Header              mail.Header
	Encrypted           bool
}

// NewMail starts a server on 127.0.0.1. With secure it speaks TLS from the start.
func NewMail(t *testing.T, secure bool, change func(*Mail)) *Mail {
	t.Helper()
	https := httptest.NewUnstartedServer(nil)
	https.StartTLS()
	m := &Mail{tls: &tls.Config{Certificates: https.TLS.Certificates}}
	https.Close()
	if change != nil {
		change(m)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	Must(t, err)
	t.Cleanup(func() { _ = l.Close() })
	m.Port = l.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
			if secure {
				c = tls.Server(c, m.tls)
			}
			go m.serve(c, secure)
		}
	}()
	return m
}

func (m *Mail) Letters() []Letter {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Letter{}, m.letters...)
}

func (m *Mail) serve(c net.Conn, encrypted bool) {
	defer func() { _ = c.Close() }()
	in := bufio.NewReader(c)
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	ask := func(s string) string {
		say("334 " + base64.StdEncoding.EncodeToString([]byte(s)))
		line, _ := in.ReadString('\n')
		b, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
		return string(b)
	}
	if m.Silent {
		_, _ = io.Copy(io.Discard, in)
		return
	}
	say("220 test")
	signedIn := m.Auth == ""
	l := Letter{Encrypted: encrypted}
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		word, rest, _ := strings.Cut(line, " ")
		switch strings.ToUpper(word) {
		case "EHLO":
			say("250-test")
			if m.StartTLS && !encrypted {
				say("250-STARTTLS")
			}
			if m.Auth != "" {
				say("250-AUTH " + m.Auth)
			}
			say("250 8BITMIME")
		case "STARTTLS":
			say("220 go")
			c, encrypted = tls.Server(c, m.tls), true
			in, l.Encrypted = bufio.NewReader(c), true
		case "AUTH":
			var user, password string
			kind, first, _ := strings.Cut(rest, " ")
			if kind == "PLAIN" {
				b, _ := base64.StdEncoding.DecodeString(first)
				if parts := strings.Split(string(b), "\x00"); len(parts) == 3 {
					user, password = parts[1], parts[2]
				}
			} else {
				user, password = ask("Username:"), ask("Password:")
			}
			if signedIn = user == m.User && password == m.Password; signedIn {
				say("235 welcome")
			} else {
				say("535 wrong user or password")
			}
		case "MAIL":
			if !signedIn {
				say("530 sign in first")
				continue
			}
			l.From = address(rest)
			say("250 ok")
		case "RCPT":
			if strings.Contains(rest, "nobody@") {
				say("550 no such mailbox")
				continue
			}
			l.To = append(l.To, address(rest))
			say("250 ok")
		case "DATA":
			say("354 go on")
			m.keep(l, in)
			say("250 kept")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("500 what?")
		}
	}
}

func address(s string) string {
	_, s, _ = strings.Cut(s, "<")
	s, _, _ = strings.Cut(s, ">")
	return s
}

func (m *Mail) keep(l Letter, in *bufio.Reader) {
	var text strings.Builder
	for {
		line, err := in.ReadString('\n')
		if err != nil || line == ".\r\n" {
			break
		}
		text.WriteString(line)
	}
	if got, err := mail.ReadMessage(strings.NewReader(text.String())); err == nil {
		body, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, got.Body))
		l.Header, l.Body = got.Header, string(body)
		l.Subject, _ = (&mime.WordDecoder{}).DecodeHeader(got.Header.Get("Subject"))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.letters = append(m.letters, l)
}

// Roots has the certificate of every NewMail server. It is for 127.0.0.1.
func Roots() *x509.CertPool {
	s := httptest.NewTLSServer(nil)
	defer s.Close()
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return pool
}
