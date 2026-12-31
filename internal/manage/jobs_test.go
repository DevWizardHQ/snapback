package manage

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func shopJob(w *testkit.World) JobChange {
	return JobChange{
		Job: config.Job{Enabled: true, Schedule: "0 2 * * *", Destinations: []string{"main"}, Retention: config.DefaultRetention(),
			Encryption: config.Encryption{Mode: "password"},
			Sources: []config.Source{{Name: "db", Type: "mysql", Host: "localhost", User: "bob", Databases: []string{"shop"}},
				{Name: "files", Type: "files", Paths: []string{w.Files}}}},
		DBPasswords:    map[string]string{"db": "db-secret"},
		BackupPassword: "backup-secret-backup-secret",
	}
}

func unproven(t *testing.T) (*testkit.World, *Manager) {
	w, m := newManager(t)
	ready(t, w, m)
	must(t, m.RemoveJob(context.Background(), "shop"))
	ch := shopJob(w)
	ch.Unproven = true
	must(t, m.SaveJob(context.Background(), "new", ch, true))
	return w, m
}

func TestUnprovenNewJobIsDisabled(t *testing.T) {
	w, _ := unproven(t)
	c, s := w.Settings()
	if j := c.Jobs["new"]; j.Enabled || j.Encryption.Saved || s.Passwords["new"][0] != "backup-secret-backup-secret" || s.Databases["new/db"] != "db-secret" {
		t.Errorf("got %+v, %+v", j, s)
	}
	if strings.Contains(w.Run.Crontab, "backup new") {
		t.Errorf("crontab: %s", w.Run.Crontab)
	}
}

func TestUnprovenChangeIsRefused(t *testing.T) {
	w, m := newManager(t)
	ready(t, w, m)
	ch := shopJob(w)
	ch.BackupPassword, ch.Unproven = "newer", true
	if err := m.SaveJob(context.Background(), "shop", ch, false); !errors.Is(err, ErrNotProven) {
		t.Errorf("got %v", err)
	}
	if _, s := w.Settings(); s.Passwords["shop"][0] != "backup-secret-backup-secret" {
		t.Errorf("got %+v", s.Passwords)
	}
}

func TestEnableNeedsRightProof(t *testing.T) {
	w, m := unproven(t)
	ctx := context.Background()
	wants(t, m.EnableJob(ctx, "new", "wrong"), "That is not the password.")
	if err := m.EnableJob(ctx, "new", ""); !errors.Is(err, ErrNotProven) {
		t.Errorf("got %v", err)
	}
	if c, _ := w.Settings(); c.Jobs["new"].Enabled {
		t.Error("enabled without proof")
	}
	must(t, m.EnableJob(ctx, "new", "backup-secret-backup-secret"))
	if c, _ := w.Settings(); !c.Jobs["new"].Enabled || !c.Jobs["new"].Encryption.Saved || !strings.Contains(w.Run.Crontab, "backup new") {
		t.Errorf("got %+v, %s", c.Jobs["new"], w.Run.Crontab)
	}
	must(t, m.DisableJob(ctx, "new"))
	if strings.Contains(w.Run.Crontab, "backup new") {
		t.Error("a disabled job still has a cron line")
	}
	must(t, m.EnableJob(ctx, "new", ""))
}

func TestEnableWithPublicKeyAsProof(t *testing.T) {
	w, m := newManager(t)
	ready(t, w, m)
	private, public, err := crypt.GenerateKey()
	must(t, err)
	ch := shopJob(w)
	ch.BackupPassword, ch.Unproven, ch.Job.Encryption = "", true, config.Encryption{Mode: "key", Recipient: public}
	must(t, m.SaveJob(context.Background(), "locked", ch, true))
	wants(t, m.EnableJob(context.Background(), "locked", public), "That is the public key")
	must(t, m.EnableJob(context.Background(), "locked", private))
}

func TestPlainEditKeepsProofState(t *testing.T) {
	w, m := unproven(t)
	c, before := w.Settings()
	j := c.Jobs["new"]
	j.Retention.Daily = 30
	must(t, m.SaveJob(context.Background(), "new", JobChange{Job: j}, false))
	c, after := w.Settings()
	if got := c.Jobs["new"]; got.Encryption.Saved || got.Enabled || got.Retention.Daily != 30 || !reflect.DeepEqual(before, after) {
		t.Errorf("got %+v", got)
	}
}

func TestRemovedSourceForgetsPassword(t *testing.T) {
	w, m := newManager(t)
	ready(t, w, m)
	c, _ := w.Settings()
	j := c.Jobs["shop"]
	j.Sources = j.Sources[1:]
	must(t, m.SaveJob(context.Background(), "shop", JobChange{Job: j}, false))
	if _, s := w.Settings(); len(s.Databases) != 0 {
		t.Errorf("got %+v", s.Databases)
	}
}

func TestSaveJobChecksItsName(t *testing.T) {
	w, m := newManager(t)
	ready(t, w, m)
	wants(t, m.SaveJob(context.Background(), "shop", shopJob(w), true), "exists")
	wants(t, m.SaveJob(context.Background(), "nope", shopJob(w), false), "does not exist")
}

func TestFailedScheduleStillSaves(t *testing.T) {
	w, m := newManager(t)
	ready(t, w, m)
	w.Run.Missing = []string{"crontab"}
	ch := shopJob(w)
	ch.Job.Schedule, ch.BackupPassword = "0 3 * * *", ""
	err := m.SaveJob(context.Background(), "shop", ch, false)
	wants(t, err, "the schedule is not active")
	if c, _ := w.Settings(); !Saved(err) || c.Jobs["shop"].Schedule != "0 3 * * *" {
		t.Errorf("got %v, %+v", Saved(err), c.Jobs["shop"])
	}
	if Saved(errors.New("other")) || !Saved(nil) {
		t.Error("Saved is wrong about other results")
	}
}

func TestDatabasesNamesTheProblem(t *testing.T) {
	w, m := newManager(t)
	ctx, conn := context.Background(), dbdump.Conn{Type: "mysql", User: "bob", Password: "db-secret"}
	w.DB.Fail["tools"] = errors.New("mysqldump is not installed")
	_, err := m.Databases(ctx, conn)
	wants(t, err, "mysqldump is not installed")
	delete(w.DB.Fail, "tools")
	w.DB.Fail["ping"] = errors.New("no login with db-secret")
	_, err = m.Databases(ctx, conn)
	wants(t, err, "no login")
	if strings.Contains(err.Error(), "db-secret") {
		t.Errorf("the password is shown: %v", err)
	}
	delete(w.DB.Fail, "ping")
	names, err := m.Databases(ctx, conn)
	if err != nil || len(names) != 1 || names[0] != "shop" || w.DB.Conn.TempDir == "" {
		t.Errorf("got %v, %v, %+v", names, err, w.DB.Conn)
	}
}

func TestExportAndLoad(t *testing.T) {
	w, m := newManager(t)
	ready(t, w, m)
	plain, locked := filepath.Join(w.Home, "plain.toml"), filepath.Join(w.Home, "locked.age")
	must(t, m.Export(plain, ""))
	must(t, m.Export(locked, "export-secret-export-secret"))
	wants(t, m.Export(plain, ""), "exists")
	if b, err := m.ReadExport(plain, ""); err != nil || b.Secrets != nil || len(b.Jobs) != 1 {
		t.Errorf("got %+v, %v", b, err)
	}
	if _, err := m.ReadExport(locked, ""); !errors.Is(err, ErrLocked) {
		t.Errorf("got %v", err)
	}
	b, err := m.ReadExport(locked, "export-secret-export-secret")
	must(t, err)
	must(t, m.RemoveJob(context.Background(), "shop"))
	must(t, m.Load(context.Background(), b))
	if c, s := w.Settings(); len(c.Jobs) != 1 || s.Databases["shop/db"] != "db-secret" || !strings.Contains(w.Run.Crontab, "backup shop") {
		t.Errorf("got %+v, %+v", c, s)
	}
}

func TestSetServerReturnsFolder(t *testing.T) {
	_, m := newManager(t)
	folder, err := m.SetServer(func(c *config.Config) error { return engine.SetupIdentity(c, "web") })
	if err != nil || !strings.HasPrefix(folder, "web-") {
		t.Errorf("got %q, %v", folder, err)
	}
}
