package notify_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/notify"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

var event = notify.Event{Server: "web", Job: "shop", Result: "failed", Message: "ডিস্ক full", Time: time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)}

const token = "123456:ABC-def_1"

func telegram(t *testing.T, h http.HandlerFunc) func(notify.Event, string) error {
	srv := httptest.NewServer(h)
	old := notify.Telegram
	notify.Telegram = srv.URL
	t.Cleanup(func() { srv.Close(); notify.Telegram = old })
	return func(e notify.Event, secret string) error {
		return notify.Send(context.Background(), []config.Channel{{Name: "tg", Type: "telegram", Chat: "-1001"}}, map[string]string{"tg": secret}, e)
	}
}

func TestTelegram(t *testing.T) {
	var path string
	var got map[string]string
	send := telegram(t, func(_ http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
	})
	testkit.Must(t, send(event, token))
	if path != "/bot"+token+"/sendMessage" || got["chat_id"] != "-1001" || !strings.Contains(got["text"], "job shop: ডিস্ক full") {
		t.Errorf("got %s %v", path, got)
	}
	long := event
	long.Message = strings.Repeat("😀x", 4000)
	testkit.Must(t, send(long, token))
	if n := len(utf16.Encode([]rune(got["text"]))); n > 4096 || n < 4000 || strings.Contains(got["text"], "\uFFFD") {
		t.Errorf("%d units", n)
	}
}

func TestTelegramErrors(t *testing.T) {
	send := telegram(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"ok":false,"description":"Bad Request: chat not found"}`)
	})
	if err := send(event, token); err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Errorf("got %v", err)
	}
	if err := send(event, "../x"); err == nil || !strings.Contains(err.Error(), "token") {
		t.Errorf("got %v", err)
	}
	notify.Telegram = "http://127.0.0.1:1"
	if err := send(event, token); err == nil || strings.Contains(err.Error(), "ABC") {
		t.Errorf("got %v", err)
	}
}

func TestEmail(t *testing.T) {
	notify.Roots = testkit.Roots()
	t.Cleanup(func() { notify.Roots = nil })
	login := func(m *testkit.Mail) { m.User, m.Password, m.Auth = "bob", "mail-secret", "PLAIN LOGIN" }
	for name, c := range map[string]struct {
		security string
		change   func(*testkit.Mail)
		want     string
	}{
		"tls":              {"tls", login, ""},
		"starttls":         {"starttls", func(m *testkit.Mail) { login(m); m.StartTLS = true }, ""},
		"only LOGIN":       {"tls", func(m *testkit.Mail) { login(m); m.Auth = "LOGIN" }, ""},
		"plain, own host":  {"none", login, ""},
		"no starttls":      {"starttls", login, "does not offer STARTTLS"},
		"wrong password":   {"tls", func(m *testkit.Mail) { login(m); m.Password = "other" }, "wrong user or password"},
		"needs no sign-in": {"none", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			m := testkit.NewMail(t, c.security == "tls", c.change)
			ch := config.Channel{Name: "mail", Type: "email", Host: "127.0.0.1", Port: m.Port, Security: c.security, From: "Snapback <snapback@example.com>", To: []string{"a@example.com", "Bob <b@example.com>"}}
			if c.change != nil {
				ch.User = "bob"
			}
			testkit.Must(t, config.Config{Notify: []config.Channel{ch}}.Validate())
			err := notify.Send(context.Background(), []config.Channel{ch}, map[string]string{"mail": "mail-secret"}, event)
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "mail-secret") || len(m.Letters()) != 0 {
					t.Errorf("got %v, %v", err, m.Letters())
				}
				return
			}
			testkit.Must(t, err)
			all := m.Letters()
			if len(all) != 1 {
				t.Fatalf("got %d letters", len(all))
			}
			l := all[0]
			if l.From != "snapback@example.com" || strings.Join(l.To, ",") != "a@example.com,b@example.com" || l.Encrypted != (c.security != "none") ||
				l.Subject != "[failed] Snapback on web: shop" || !strings.Contains(l.Body, "ডিস্ক full") || l.Header.Get("Date") == "" {
				t.Errorf("got %+v", l)
			}
		})
	}
}

func TestEmailCannotAddHeaders(t *testing.T) {
	m := testkit.NewMail(t, false, nil)
	ch := config.Channel{Name: "mail", Type: "email", Host: "127.0.0.1", Port: m.Port, Security: "none", From: "a@example.com", To: []string{"b@example.com"}}
	e := event
	e.Result, e.Message = "failed\r\nBcc: evil@example.com", strings.Repeat("a line that is long\n.\r\n", 200)
	testkit.Must(t, notify.Send(context.Background(), []config.Channel{ch}, nil, e))
	l := m.Letters()[0]
	if l.Header.Get("Bcc") != "" || !strings.HasSuffix(strings.TrimSpace(l.Body), ".") || strings.Count(l.Body, "a line") != 200 {
		t.Errorf("got %+v", l.Header)
	}
}

func TestUnknownCertificateIsRefused(t *testing.T) {
	m := testkit.NewMail(t, true, nil)
	ch := config.Channel{Name: "mail", Type: "email", Host: "127.0.0.1", Port: m.Port, Security: "tls", From: "a@example.com", To: []string{"b@example.com"}}
	if err := notify.Send(context.Background(), []config.Channel{ch}, nil, event); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("got %v", err)
	}
}

func TestSilentMailServerIsLeft(t *testing.T) {
	m := testkit.NewMail(t, false, func(m *testkit.Mail) { m.Silent = true })
	ch := config.Channel{Name: "mail", Type: "email", Host: "127.0.0.1", Port: m.Port, Security: "none", From: "a@example.com", To: []string{"b@example.com"}}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := notify.Send(ctx, []config.Channel{ch}, nil, event); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("got %v", err)
	}
}

func TestDeadChannelDoesNotHoldUpTheOthers(t *testing.T) {
	m := testkit.NewMail(t, false, func(m *testkit.Mail) { m.Silent = true })
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer hook.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := notify.Send(ctx, []config.Channel{{Name: "mail", Type: "email", Host: "127.0.0.1", Port: m.Port, Security: "none", From: "a@example.com", To: []string{"b@example.com"}}, {Name: "hook", Type: "webhook"}}, map[string]string{"hook": hook.URL}, event)
	if err == nil || strings.Contains(err.Error(), "hook") {
		t.Errorf("got %v", err)
	}
}
