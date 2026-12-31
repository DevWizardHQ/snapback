package ui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/storage"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func clearLine(u *uiTest) *uiTest {
	u.t.Helper()
	return u.press("ctrl+u")
}

func nameServer(u *uiTest, name string) *uiTest {
	u.t.Helper()
	u.wait("Set up this server").press("enter").wait("Name of this server")
	return clearLine(u).typeText(name).press("enter").wait("New destination")
}

func addDestination(u *uiTest) *uiTest {
	u.t.Helper()
	u.wait("for you, such as main").typeText("main").press("enter").wait("Where are the backups stored?").press("enter").wait("Provider").press("enter")
	u.wait("Bucket").typeText("b").press("enter", "enter").wait("Region").press("enter").wait("Access key ID").typeText("ID").press("enter")
	return u.typeText("s3-secret").press("enter")
}

func TestFirstRunToFirstBackup(t *testing.T) {
	w := testkit.New(t)
	u := newUI(t, w)
	nameServer(u, "web")
	addDestination(u).wait("New job", "for the job, such as shop").typeText("files").press("enter")
	u.wait("What should be backed up?").press("down", "enter").wait("Folder or file").typeText(w.Files).press("enter").wait("Another one").press("enter").wait("Leave out").press("enter").wait("What about links?").press("enter")
	u.wait("Where to?").press("enter").wait("How often?").press("enter").wait("Time").press("enter").wait("How are the backups locked?").press("down", "enter")
	u.wait("at least 12").typeText("my own long secret").press("enter").typeText("my own long secret").press("enter").wait("How many backups to keep")
	for range 7 {
		u.press("enter")
	}
	u.wait("Save this job?").press("enter").wait("Job files is saved and enabled", "b Run the first backup").press("b").wait("✓ complete").press("enter")
	u.wait("KEPT", "1 enabled")
	if !slices.ContainsFunc(w.Objects(), func(o string) bool { return strings.HasSuffix(o, ".age") }) {
		t.Errorf("got %v", w.Objects())
	}
}

func TestSetupGoesOn(t *testing.T) {
	w := testkit.New(t)
	m := newManager(t, w)
	_, err := m.SetServer(func(c *config.Config) error { return engine.SetupIdentity(c, "web") })
	must(t, err)
	u := newUI(t, w).wait("New destination")
	addDestination(u).wait("New job")
	newUI(t, w).wait("New job", "for the job, such as shop").press("esc").wait("No jobs yet")
}

// lostServer leaves the backups of a server in the bucket, and starts on a new one.
func lostServer(t *testing.T) (*uiTest, string) {
	t.Helper()
	w := testkit.New(t)
	setUp(t, w)
	old := newUI(t, w).wait("shop")
	backup(t, old, "shop")
	c, _ := w.Settings()
	folder := storage.ServerDir(c.Server)
	w.Home = t.TempDir()
	t.Setenv("HOME", w.Home)
	w.DB.Data = map[string]string{}
	u := newUI(t, w).wait("Restore from a server that is gone").press("down", "enter").wait("New destination")
	addDestination(u).wait(folder, "shop").press("enter").wait("✓ complete").press("enter").wait("[✓] shop").press("enter")
	u.wait("How?", "On a database server…").press("enter").wait("What kind of database?").press("enter").wait("Host").press("enter", "enter").typeText("bob").press("enter").typeText("db-secret").press("enter")
	u.wait("How?").press("enter").wait("Restore shop as").press("enter").wait("Start the restore?").press("enter").wait("needs its password")
	u.paste(backupSecret).press("enter").wait("✓ shop is restored").press("enter").wait("Which backup?").press("esc")
	u.wait("Is "+folder+" gone for good?", "y It is gone", "n No")
	u.data(map[string]string{"shop": "shop data"})
	return u, folder
}

func TestLostServer(t *testing.T) {
	u, folder := lostServer(t)
	u.press("y").wait("New job")
	c, _ := u.w.Settings()
	if storage.ServerDir(c.Server) != folder {
		t.Errorf("got %+v, want %s", c.Server, folder)
	}
}

func TestAdoptNeedsAnswer(t *testing.T) {
	u, folder := lostServer(t)
	before := u.w.Objects()
	u.press("n").wait("New job")
	c, _ := u.w.Settings()
	if c.Server.Name == "" || storage.ServerDir(c.Server) == folder || !reflect.DeepEqual(before, u.w.Objects()) {
		t.Errorf("got %+v", c.Server)
	}
}

const v1Cron = "MAILTO=me\n0 4 * * * /usr/local/bin/snapback backup >> /x.log 2>&1\n"

func putV1(t *testing.T, w *testkit.World, cron string, change ...string) string {
	t.Helper()
	b, err := os.ReadFile("../v1/testdata/config.conf")
	must(t, err)
	text := strings.NewReplacer(append(change, `"/etc/my app"`, "", "/var/www/html\"\n", w.Files+"\"\n", "db1, db2", "shop",
		"https://hooks.slack.com/services/T/B/X", "")...).Replace(string(b))
	file := filepath.Join(w.Home, ".snapback/config.conf")
	must(t, os.MkdirAll(filepath.Dir(file), 0o755))
	must(t, os.WriteFile(file, []byte(text), 0o644))
	w.Run.Crontab = cron
	return file
}

func TestV1Takeover(t *testing.T) {
	w := testkit.New(t)
	file := putV1(t, w, v1Cron)
	u := newUI(t, w)
	u.secrets = append(u.secrets, "testpass123")
	u.wait("Take over from Snapback 1").press("enter").wait("every day at 04:00", "change these passwords", "Import these settings?").press("enter")
	u.wait("Snapback 1 stays in charge until you switch", "s Switch now")
	if w.Run.Crontab != v1Cron {
		t.Errorf("crontab changed too early:\n%s", w.Run.Crontab)
	}
	u.press("s").wait("✓ Snapback 2 is in charge", "config.conf.v1").press("enter").wait("KEPT", "1 enabled")
	st, err := os.Stat(file + ".v1")
	must(t, err)
	if st.Mode().Perm() != 0o600 || strings.Contains(w.Run.Crontab, ">>") || !strings.Contains(w.Run.Crontab, "0 4 * * *") || !u.job("main").Enabled {
		t.Errorf("%v, crontab:\n%s", st.Mode(), w.Run.Crontab)
	}
}

func TestV1TakeoverOfTheCommand(t *testing.T) {
	w := testkit.New(t)
	putV1(t, w, v1Cron)
	dir := filepath.Join(w.Home, "bin")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "snapback"), []byte("#!/bin/bash\n# Snapback v1.0.2 - Database & Files Backup Tool\n"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "snapback-v2"), []byte(testkit.Program("2.0.0")), 0o755))
	prepare = func(m *manage.Manager) {
		m.Self, m.Binary = filepath.Join(dir, "snapback-v2"), filepath.Join(dir, "snapback")
	}
	t.Cleanup(func() { prepare = func(*manage.Manager) {} })
	newUI(t, w).wait("Take over from Snapback 1").press("enter").wait("Import these settings?").press("enter").wait("s Switch now").press("s").wait("The command snapback starts this version now")
	b, err := os.ReadFile(filepath.Join(dir, "snapback"))
	must(t, err)
	if _, gone := os.Stat(filepath.Join(dir, "snapback-v2")); gone == nil || string(b) != testkit.Program("2.0.0") || !strings.Contains(w.Run.Crontab, filepath.Join(dir, "snapback")+" backup main") {
		t.Errorf("%s\n%s", b, w.Run.Crontab)
	}
}

func TestV1Later(t *testing.T) {
	w := testkit.New(t)
	putV1(t, w, v1Cron)
	u := newUI(t, w).wait("Take over from Snapback 1").press("enter").wait("Import these settings?").press("enter").wait("s Switch now").press("enter")
	u.wait("KEPT", "Snapback 1 is still in charge").press("e").wait("s Switch now").press("s").wait("✓ Snapback 2 is in charge")
}

func TestV1TestFails(t *testing.T) {
	w := testkit.New(t)
	putV1(t, w, v1Cron)
	w.BreakStorage(errors.New("no access"))
	u := newUI(t, w).wait("Take over from Snapback 1").press("enter").wait("Import these settings?").press("enter")
	u.wait("no access", "Snapback 1 stays in charge").never("s Switch now")
	if w.Run.Crontab != v1Cron || u.job("main").Enabled {
		t.Errorf("crontab:\n%s", w.Run.Crontab)
	}
}

func TestV1WithoutScheduleOrPassword(t *testing.T) {
	w := testkit.New(t)
	putV1(t, w, "99 4 * * * /usr/local/bin/snapback backup >> /x.log 2>&1\n", "ZIP_PASSWORD='testpass123'", "ZIP_PASSWORD=''")
	u := newUI(t, w).wait("Take over from Snapback 1").press("enter").wait("Import these settings?").press("enter")
	u.wait("Snapback 1 had no ZIP password").typeText("my own long secret").press("enter").typeText("my own long secret").press("enter")
	u.wait("How often?").press("enter").wait("Time").press("enter").wait("s Switch now").press("s").wait("✓ Snapback 2 is in charge")
	if j := u.job("main"); j.Schedule != "0 2 * * *" || !j.Enabled {
		t.Errorf("got %+v", j)
	}
}

func TestExportImport(t *testing.T) {
	made := shopUI(t)
	file := filepath.Join(t.TempDir(), "settings.age")
	made.press("s").wait("Export settings").press("down", "down", "down").wait("▸ Export")
	made.press("enter").wait("File").press("ctrl+u").typeText(file).press("enter").wait("Password", "again").typeText("export-secret-export-secret").press("enter").typeText("another").press("enter")
	made.wait("not the same").press("ctrl+u").typeText("export-secret-export-secret").press("enter").wait("The settings are in")
	b, err := os.ReadFile(file)
	must(t, err)
	if !strings.HasPrefix(string(b), "age-encryption.org") || strings.Contains(string(b), "secret") {
		t.Errorf("got %q", b)
	}
	c, s := made.w.Settings()

	w := made.w
	w.Home = t.TempDir()
	t.Setenv("HOME", w.Home)
	u := newUI(t, w).wait("Load an exported settings file").press("down", "down", "enter").wait("Settings file").typeText(file).press("enter")
	u.wait("Password").typeText("wrong").press("enter").wait("does not open").typeText("export-secret-export-secret").press("enter").wait("Load these settings?").press("enter").wait("KEPT", "shop")
	c2, s2 := w.Settings()
	for _, c := range []config.Config{c, c2} {
		j := c.Jobs["shop"]
		j.Since = time.Time{}
		c.Jobs["shop"] = j
	}
	if !reflect.DeepEqual(c, c2) || !reflect.DeepEqual(s, s2) {
		t.Errorf("got  %+v\nwant %+v", c2, c)
	}
	setJob(t, u.m, "shop", func(j *config.Job) { j.Schedule = "0 5 * * *" })
	u.press("s").wait("Import settings").press("down", "down", "down", "down").wait("▸ Import").press("enter").wait("Settings file").typeText(file).press("enter")
	u.wait("Password").typeText("export-secret-export-secret").press("enter").wait("Load these settings?").press("enter").wait("All settings of this server are replaced").press("n")
	if got := u.job("shop").Schedule; got != "0 5 * * *" {
		t.Errorf("replaced without a yes: %s", got)
	}
	u.press("enter").wait("All settings of this server are replaced").press("y").wait("The settings are loaded")
	if got := u.job("shop").Schedule; got != "0 2 * * *" {
		t.Errorf("not replaced: %s", got)
	}
}

func copied(t *testing.T) (*uiTest, config.Server) {
	t.Helper()
	w := testkit.New(t)
	m := setUp(t, w)
	before, _ := w.Settings()
	if before.Server.MachineID == "" {
		t.Skip("this machine has no ID")
	}
	must(t, m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error { c.Server.MachineID = "other"; return nil }))
	return newUI(t, w).wait("another machine").press("i").wait("c It is a copy", "m It moved"), before.Server
}

func TestCopiedServer(t *testing.T) {
	u, before := copied(t)
	u.press("c").wait("new, empty backup folder").press("y").wait("This server is now")
	c, _ := u.w.Settings()
	if c.Server.ID == before.ID || u.m.Eng.IdentityChanged(c) {
		t.Errorf("got %+v", c.Server)
	}
}

func TestMovedServer(t *testing.T) {
	u, before := copied(t)
	u.press("m").wait("gone for good").press("y").wait("This server is")
	c, _ := u.w.Settings()
	if c.Server != before {
		t.Errorf("got %+v, want %+v", c.Server, before)
	}
	u.press("esc").wait("KEPT").never("another machine")
}

func TestRenameServer(t *testing.T) {
	u := shopUI(t)
	u.press("s").wait("Server").press("down", "down", "enter").wait("web-", "r Rename").press("r").wait("Name of this server")
	clearLine(u).typeText("blog").press("enter").wait("new, empty backup folder").press("y").wait("blog-")
	if c, _ := u.w.Settings(); c.Server.Name != "blog" {
		t.Errorf("got %+v", c.Server)
	}
}

func TestOtherServers(t *testing.T) {
	u := shopUI(t)
	backup(t, u, "shop")
	u.press("s").wait("Backups of other servers").press("end", "enter").wait("web-", "shop").press("esc").wait("Settings")
}

func TestConfiguredServerKeepsItsFolder(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	u := newUI(t, w).wait("shop")
	backup(t, u, "shop")
	c, _ := w.Settings()
	folder := storage.ServerDir(c.Server)
	_, err := newManager(t, w).SetServer(func(c *config.Config) error { return engine.SetupIdentity(c, "second") })
	must(t, err)
	c, _ = w.Settings()
	own := storage.ServerDir(c.Server)

	u = newUI(t, w, func(e *env) screen { return newOthers(e) }).wait(folder).press("enter").wait("Which backup?").press("enter").wait("What should be restored?")
	u.press("enter").wait("How?").press("enter").wait("Restore shop as").press("enter").wait("Start the restore?").press("enter").wait("✓ shop is restored as shop_restored")
	u.press("enter").wait("Which backup?").press("esc").wait("Continue as this server").gone("gone for good")
	u.press("c").wait("gone for good", own, "no longer listed or pruned").press("esc")
	if c, _ := w.Settings(); storage.ServerDir(c.Server) != own {
		t.Errorf("got %+v", c.Server)
	}
}
