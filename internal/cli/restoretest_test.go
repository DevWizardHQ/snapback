package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
)

func TestRestoreTestCommand(t *testing.T) {
	w := newWorld(t)
	w.ready()
	if r := w.do(nil, "restore-test", "shop"); r.code != 3 || !strings.Contains(r.err, "no complete backup yet") {
		t.Errorf("without a backup: %+v", r)
	}
	w.ok("backup")
	if r := w.ok("restore-test", "shop"); !strings.Contains(r.out, "can be restored") {
		t.Errorf("got %+v", r)
	}
	if len(w.DB.Data) != 1 {
		t.Errorf("the server holds %v", w.DB.Data)
	}
	if r := w.ok("restore-test", "shop", "--scheduled"); r.out+r.err != "" {
		t.Errorf("got %+v", r)
	}
	w.DB.Admin = "root"
	if r := w.do(nil, "restore-test", "shop"); r.code != 1 || !strings.Contains(r.err, "may not make databases") {
		t.Errorf("got %+v", r)
	}
	if r := w.do(nil, "restore-test", "nojob"); r.code != 1 || !strings.Contains(r.err, "does not exist") {
		t.Errorf("got %+v", r)
	}
}

func TestRestoreTestSettings(t *testing.T) {
	w := newWorld(t)
	w.ready()
	file := w.file("spare-password")
	w.ok("job", "edit", "shop", "--test-schedule", "0 5 * * 0", "--test-type", "mariadb", "--test-host", "spare", "--test-user", "tester", "--test-password-file", file)
	got := w.job("shop").Test
	if got.Schedule != "0 5 * * 0" || got.Server == nil || got.Server.Host != "spare" || got.Server.User != "tester" {
		t.Errorf("got %+v", got)
	}
	if !strings.Contains(w.Run.Crontab, "0 5 * * 0") || !strings.Contains(w.Run.Crontab, "restore-test shop --scheduled") {
		t.Errorf("crontab: %s", w.Run.Crontab)
	}
	w.ok("backup")
	w.ok("restore-test", "shop")
	if w.DB.Conn.Host != "spare" || w.DB.Conn.Password != "spare-password" {
		t.Errorf("connected to %+v", w.DB.Conn)
	}
	w.ok("job", "edit", "shop", "--daily", "3")
	secrets, err := os.ReadFile(filepath.Join(w.Home, ".snapback", "secrets.toml"))
	if err != nil || !strings.Contains(string(secrets), "spare-password") {
		t.Errorf("another change lost the password: %v", err)
	}
	if r := w.ok("config", "show"); strings.Contains(r.out, "spare-password") {
		t.Error("the password is shown")
	}
	w.ok("job", "edit", "shop", "--no-test-server", "--test-schedule", "")
	if got := w.job("shop").Test; got != (config.RestoreTest{}) || strings.Contains(w.Run.Crontab, "restore-test") {
		t.Errorf("got %+v, crontab %s", got, w.Run.Crontab)
	}
	secrets, _ = os.ReadFile(filepath.Join(w.Home, ".snapback", "secrets.toml"))
	if strings.Contains(string(secrets), "spare-password") {
		t.Error("the password stayed")
	}
	for _, args := range [][]string{{"--test-host", "spare"}, {"--no-test-server", "--test-type", "mysql"}} {
		if r := w.do(nil, append([]string{"job", "edit", "shop"}, args...)...); r.code != 2 {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if r := w.do(nil, "job", "edit", "shop", "--test-schedule", "now"); r.code == 0 {
		t.Errorf("got %+v", r)
	}
}
