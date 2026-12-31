package ui

import (
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
)

func TestTryARestore(t *testing.T) {
	u := shopUI(t)
	backup(t, u, "shop")
	u.press("enter").wait("✓ complete").press("enter").wait("t Test a restore").press("t").wait("can be restored", "removed again")
	if len(u.w.DB.Data) != 1 {
		t.Errorf("the server holds %v", u.w.DB.Data)
	}
	u.press("enter").wait("t Test a restore").press("esc").wait("restore test good")
	u.w.DB.Admin = "root"
	u.press("x").wait("Test a restore").press("down", "enter").wait("may not make databases").press("enter").wait("restore test failed")
	u.press("esc").wait("1 need attention", "restore test of")
}

func TestTryARestoreWithAKey(t *testing.T) {
	u := shopUI(t)
	private, public, err := crypt.GenerateKey()
	must(t, err)
	setJob(t, u.m, "shop", func(j *config.Job) { j.Encryption = config.Encryption{Mode: "key", Recipient: public, Saved: true} })
	backup(t, u, "shop")
	u.press("enter").wait("✓ complete").press("enter").wait("t Test a restore").press("t").wait("Password or private key").paste(private).press("enter").wait("can be restored")
}

func TestPlanRestoreTests(t *testing.T) {
	u := shopUI(t)
	part(u, "Restore test").wait("How often?", "loaded into databases of its own").press("up").wait("▸ A cron", "How often?").press("up", "up", "up").wait("▸ Every week").press("enter")
	u.wait("Day").press("enter").wait("Time").press("enter").wait("On which server?").press("down", "enter").wait("What kind of database?")
	u.never("Redis").press("enter").wait("Host").press("ctrl+u").typeText("spare").press("enter", "enter").wait("User").typeText("tester").press("enter").wait("Password").typeText("spare-password").press("enter")
	u.wait("▸ Restore test", "every Sunday at 02:00, on spare")
	got := u.job("shop").Test
	if got.Schedule != "0 2 * * 0" || got.Server == nil || got.Server.User != "tester" {
		t.Errorf("got %+v", got)
	}
	_, sec, _, err := u.m.Settings()
	must(t, err)
	if sec.Databases["shop/"+config.TestServer] != "spare-password" {
		t.Error("the password is not saved")
	}
	u.press("enter").wait("How often?").press("enter").wait("Day").press("enter").wait("Time").press("enter").wait("On which server?").press("up", "enter").wait("▸ Restore test", "every Sunday at 02:00").gone("on spare")
	if u.job("shop").Test.Server != nil {
		t.Errorf("got %+v", u.job("shop").Test)
	}
}
