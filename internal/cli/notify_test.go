package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/notify"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func TestTelegramChannel(t *testing.T) {
	w := newWorld(t)
	w.ready()
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { _ = json.NewDecoder(r.Body).Decode(&got) }))
	old := notify.Telegram
	notify.Telegram = srv.URL
	t.Cleanup(func() { srv.Close(); notify.Telegram = old })
	r := w.ok("notify", "add", "tg", "--type", "telegram", "--chat", "@team", "--token-file", w.file("123:token_x"))
	c, s := w.Settings()
	if got["chat_id"] != "@team" || s.Webhooks["tg"] != "123:token_x" || c.Notify[0].Chat != "@team" || strings.Contains(r.out+r.err, "token_x") {
		t.Errorf("got %v, %+v, %+v", got, c.Notify, r)
	}
	if r := w.ok("notify", "list"); !strings.Contains(r.out, "tg  telegram  @team") {
		t.Errorf("got %q", r.out)
	}
	if r := w.ok("config", "show"); strings.Contains(r.out, "token_x") {
		t.Error("the token is shown")
	}
}

func TestEmailChannel(t *testing.T) {
	w := newWorld(t)
	w.ready()
	m := testkit.NewMail(t, false, func(m *testkit.Mail) { m.Auth, m.User, m.Password = "PLAIN", "bob", "mail-pw" })
	add := []string{"notify", "add", "mail", "--type", "email", "--host", "127.0.0.1", "--port", strconv.Itoa(m.Port), "--security", "none", "--from", "a@example.com", "--to", "b@example.com", "--to", "c@example.com"}
	if r := w.do(nil, add...); r.code != 1 || !strings.Contains(r.err, "sign in first") {
		t.Errorf("got %+v", r)
	}
	w.ok(append(add, "--user", "bob", "--password-file", w.file("mail-pw"))...)
	if l := m.Letters(); len(l) != 1 || len(l[0].To) != 2 || !strings.Contains(l[0].Body, "notifications work") {
		t.Errorf("got %+v", l)
	}
	if c, _ := w.Settings(); len(c.Notify) != 1 {
		t.Errorf("got %+v", c.Notify)
	}
}

func TestChannelFlagsMustFit(t *testing.T) {
	w := newWorld(t)
	w.ready()
	for want, args := range map[string][]string{
		"--host does not go with": {"--type", "slack", "--host", "x"},
		"--url-file does not go":  {"--type", "telegram", "--chat", "1", "--url-file", "x"},
		"number of a chat":        {"--type", "telegram"},
		"mail server":             {"--type", "email"},
		"at least one receiver":   {"--type", "email", "--host", "x", "--from", "a@b.c"},
		"not an email address":    {"--type", "email", "--host", "x", "--from", "ab", "--to", "a@b.c"},
		"encrypted connection":    {"--type", "email", "--host", "x", "--from", "a@b.c", "--to", "a@b.c", "--security", "none", "--user", "u"},
		"--token-file":            {"--type", "telegram", "--chat", "1"},
	} {
		if r := w.do(nil, append([]string{"notify", "add", "x"}, args...)...); r.code != 2 || !strings.Contains(r.err, want) {
			t.Errorf("%v: %+v", args, r)
		}
	}
}
