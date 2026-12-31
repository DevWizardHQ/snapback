package ui

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/notify"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func TestAddTelegram(t *testing.T) {
	code := http.StatusBadRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"ok":false,"description":"chat not found"}`))
	}))
	old := notify.Telegram
	notify.Telegram = srv.URL
	t.Cleanup(func() { srv.Close(); notify.Telegram = old })
	u := shopUI(t)
	u.press("s").wait("Notifications").press("down", "enter").wait("No notifications yet").press("n").wait("Name").typeText("tg").press("enter")
	u.wait("Where should failures").press("down", "down").wait("▸ Telegram").press("enter").wait("@BotFather", "Bot token").typeText("123:abc").press("enter").typeText("-100200").press("enter").wait("chat not found")
	code = http.StatusOK
	u.press("enter").press("enter").wait("tg", "telegram", "-100200")
	if _, s := u.w.Settings(); s.Webhooks["tg"] != "123:abc" {
		t.Errorf("got %v", s.Webhooks)
	}
}

func TestAddAndEditEmail(t *testing.T) {
	m := testkit.NewMail(t, false, nil)
	u := shopUI(t)
	u.press("s").wait("Notifications").press("down", "enter").wait("No notifications yet").press("n").wait("Name").typeText("mail").press("enter")
	u.wait("Where should failures").press("down", "down", "down").wait("▸ Email").press("enter").wait("Mail server").typeText("127.0.0.1").press("enter").press("down", "down", "enter").typeText(strconv.Itoa(m.Port)).press("enter")
	u.wait("From").typeText("a@example.com").press("enter").typeText("b@example.com, c@example.com").press("enter", "enter").wait("Password").press("enter").wait("b@example.com, c@example.com", "n Add")
	c, _ := u.w.Settings()
	if l := m.Letters(); len(l) != 1 || len(l[0].To) != 2 || c.Notify[0].Security != "none" {
		t.Errorf("got %+v, %+v", l, c.Notify)
	}
	u.press("enter").wait("Where should failures").press("enter").wait("Mail server", "127.0.0.1").press("enter", "enter", "enter").wait("From").press("enter").typeText(", d@example.com").press("enter", "enter", "enter").wait("d@example.com", "n Add")
	if l := m.Letters(); len(l) != 2 || len(l[1].To) != 3 {
		t.Errorf("got %+v", l)
	}
}
