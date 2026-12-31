package ui

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

// restoreUI has one backup of job shop, and data that changed after it.
func restoreUI(t *testing.T) *uiTest {
	t.Helper()
	u := shopUI(t)
	backup(t, u, "shop")
	u.w.DB.Data["shop"] = "newer data"
	return u
}

func (u *uiTest) data(want map[string]string) {
	u.t.Helper()
	if !reflect.DeepEqual(u.w.DB.Data, want) {
		u.t.Errorf("databases: %q, want %q", u.w.DB.Data, want)
	}
}

// toHow opens the restore of the newest backup up to the question how.
func toHow(u *uiTest) *uiTest {
	u.t.Helper()
	return u.press("r").wait("Which backup?", "✓ complete").press("enter").wait("What should be restored?").press("enter").wait("How?")
}

func replaceShop(u *uiTest) *uiTest {
	u.t.Helper()
	toHow(u).press("down", "enter").wait("shop will be replaced", "connected users are disconnected", "7 days")
	return u.typeText("shop").press("enter").wait("Start the restore?").press("enter")
}

func TestRestoreIntoNewDatabase(t *testing.T) {
	u := restoreUI(t)
	u.press("r").wait("✓ complete").press("enter").wait("[✓] shop").press("enter").wait("How?").press("enter").wait("shop_restored").press("enter").wait("Start the restore?").press("enter")
	u.wait("✓ shop is restored as shop_restored").press("enter").wait("Which backup?").press("esc").wait("KEPT")
	u.data(map[string]string{"shop": "newer data", "shop_restored": "shop data"})
}

func TestRestoreFromJobScreen(t *testing.T) {
	u := restoreUI(t)
	u.press("enter").wait("✓ complete").press("r").wait("What should be restored?").press("esc").wait("MADE", "every day")
}

func TestRestoreNameWithColon(t *testing.T) {
	w := testkit.New(t)
	w.DB.Data = map[string]string{"a:b": "one"}
	m := setUp(t, w)
	setJob(t, m, "shop", func(j *config.Job) { j.Sources[0].Databases = []string{"a:b"} })
	u := newUI(t, w).wait("shop")
	backup(t, u, "shop")
	toHow(u).press("enter").wait("a:b_restored")
	for range len("a:b_restored") {
		u.press("backspace")
	}
	u.typeText("c:d").press("enter").wait("Start the restore?").press("enter").wait("✓ a:b is restored as c:d")
	u.data(map[string]string{"a:b": "one", "c:d": "one"})
}

func TestRestoreExistingName(t *testing.T) {
	u := restoreUI(t)
	toHow(u).press("enter").wait("shop_restored")
	for range len("_restored") {
		u.press("backspace")
	}
	u.press("enter").wait("shop exists already").never("Start the restore?")
}

func TestReplaceNeedsTypedName(t *testing.T) {
	u := restoreUI(t)
	toHow(u).press("down", "enter").wait("shop will be replaced").typeText("sho").press("enter").wait("Type shop to go on").never("Start the restore?")
	u.typeText("p").press("enter").wait("Start the restore?").press("enter").wait("✓ shop is restored", "safety")
	u.data(map[string]string{"shop": "shop data"})
	kept, _ := os.ReadDir(u.w.Paths().Safety())
	if len(kept) != 1 {
		t.Errorf("%d safety files", len(kept))
	}
}

func TestRestoreRollback(t *testing.T) {
	u := restoreUI(t)
	loads := 0
	u.w.DB.Hook(func(_ context.Context, call string) error {
		if call == "load shop" {
			if loads++; loads == 1 {
				return errors.New("syntax error")
			}
		}
		return nil
	})
	replaceShop(u).wait("✗ shop", "syntax error", "the old data was put back")
	u.data(map[string]string{"shop": "newer data"})
}

func TestRestoreWithNewKey(t *testing.T) {
	private, public, err := crypt.GenerateKey()
	must(t, err)
	other, _, err := crypt.GenerateKey()
	must(t, err)
	w := testkit.New(t)
	m := setUp(t, w)
	setJob(t, m, "shop", func(j *config.Job) {
		j.Encryption = config.Encryption{Mode: "key", Recipient: public, Saved: true}
		j.Sources = j.Sources[:1]
	})
	u := newUI(t, w).wait("shop")
	u.secrets = append(u.secrets, private, other)
	backup(t, u, "shop")
	toHow(u).press("enter").wait("shop_restored").press("enter").wait("Start the restore?").press("enter").wait("needs its password or private key")
	u.paste(other).press("enter").wait("does not open this backup")
	file := filepath.Join(t.TempDir(), "key.txt")
	must(t, os.WriteFile(file, []byte("# my key\n"+private+"\n"), 0o600))
	u.paste(file).press("enter").wait("✓ shop is restored as shop_restored")
	must(t, filepath.WalkDir(w.Home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if b, _ := os.ReadFile(path); strings.Contains(string(b), private) {
			t.Errorf("the key is in %s", path)
		}
		return nil
	}))
}

func TestRestoreAsksForAdmin(t *testing.T) {
	u := restoreUI(t)
	u.w.DB.Admin = "root"
	toHow(u).press("enter").wait("shop_restored").press("enter").wait("Start the restore?").press("enter").wait("an admin account is needed", "only for this restore")
	u.typeText("root").press("enter").typeText("admin-secret").press("enter").wait("✓ shop is restored as shop_restored")
	c, s := u.w.Settings()
	if c.Jobs["shop"].Sources[0].User != "bob" || strings.Contains(strings.Join(s.All(), " "), "admin-secret") {
		t.Error("the admin account was saved")
	}
}

func TestRestoreAsksForRoles(t *testing.T) {
	u := restoreUI(t)
	u.w.DB.Roles = []string{"shop_owner"}
	toHow(u).press("enter").wait("shop_restored").press("enter").wait("Start the restore?").press("enter").wait("shop_owner", "y Create them")
	u.press("y").wait("✓ shop is restored as shop_restored")
	if len(u.w.DB.Roles) != 0 {
		t.Error("the role was not created")
	}
}

func TestRestoreSeveralOneFails(t *testing.T) {
	w := testkit.New(t)
	w.DB.Data = map[string]string{"blog": "b", "forum": "f", "shop": "s"}
	m := setUp(t, w)
	setJob(t, m, "shop", func(j *config.Job) { j.Sources[0].Databases, j.Sources[0].All = nil, true })
	u := newUI(t, w).wait("shop")
	backup(t, u, "shop")
	w.DB.Data["forum"] = "f2"
	w.DB.Fail["load blog_restored"] = errors.New("syntax error")
	toHow(u).wait("Decide for each").press("down", "down", "enter").wait("blog", "forum").press("enter", "down", "enter", "enter")
	u.wait("blog_restored", "shop_restored").press("enter", "enter").wait("forum will be replaced").typeText("forum").press("enter").wait("Start the restore?").press("enter")
	u.wait("✗ blog as blog_restored: syntax error", "✓ forum is restored", "✓ shop is restored as shop_restored")
	u.data(map[string]string{"blog": "b", "forum": "f", "shop": "s", "shop_restored": "s"})
}

func TestRestoreFilesInPlace(t *testing.T) {
	u := restoreUI(t)
	file := filepath.Join(u.w.Files, "a.txt")
	must(t, os.WriteFile(file, []byte("changed"), 0o600))
	u.press("r").wait("✓ complete").press("enter").wait("What should be restored?").press("space", "down", "space", "enter").wait("Where should the files go?")
	u.press("down", "enter").wait("files with the same name are replaced").press("y").wait("Start the restore?").press("enter").wait("✓ files are restored")
	if b, _ := os.ReadFile(file); string(b) != "hello" {
		t.Errorf("got %q", b)
	}
}

func TestRestoreFilesIntoFolder(t *testing.T) {
	u := restoreUI(t)
	dir := t.TempDir()
	t.Chdir(dir)
	u.press("r").wait("✓ complete").press("enter").wait("What should be restored?").press("space", "down", "space", "enter").wait("Where should the files go?")
	u.press("enter").wait("restored-shop").press("enter").wait("Start the restore?").press("enter").wait("✓ files are restored")
	if b, _ := os.ReadFile(filepath.Join(dir, "restored-shop", u.w.Files, "a.txt")); string(b) != "hello" {
		t.Errorf("got %q", b)
	}
}

func TestRestoreV1Zip(t *testing.T) {
	u := shopUI(t)
	must(t, u.m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		j := c.Jobs["shop"]
		j.V1Prefix, j.Sources[0].Databases = "old", []string{"my blog"}
		s.V1Zip = map[string]string{"shop": "testpass123"}
		return nil
	}))
	setJob(t, u.m, "shop", func(j *config.Job) { j.V1Prefix = "old" })
	b, err := os.ReadFile("../v1/testdata/full.zip")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(u.w.Bucket, "old_2026-01-01_020000.zip"), b, 0o600))
	u.press("enter").wait("v1").press("r").wait("[✓] my blog").press("enter").wait("How?").press("enter").wait("Restore my blog as").press("enter").wait("Start the restore?").press("enter")
	u.wait("✓ my blog is restored")
	if u.w.DB.Data["my blog"] == "" {
		t.Errorf("got %q", u.w.DB.Data)
	}
}

func TestRestoreLocalFile(t *testing.T) {
	made := restoreUI(t)
	file := archiveOf(made.w, backup(t, made, "shop").ID)
	w := testkit.New(t)
	w.DB.Data = map[string]string{}
	u := newUI(t, w, func(e *env) screen { return newRestoreFile(e, engine.Location{}) })
	u.wait("Backup file").typeText("/no/such.age").press("enter").wait("no such file")
	for range len("/no/such.age") {
		u.press("backspace")
	}
	u.paste(file).press("enter").wait("Password or private key").typeText("wrong").press("enter").wait("does not open this backup")
	u.paste(backupSecret).press("enter").wait("[✓] shop", "all files").press("enter")
	u.wait("How?", "On a database server…").press("enter").wait("What kind of database?").press("enter").wait("Host").press("enter", "enter").typeText("bob").press("enter").typeText("db-secret").press("enter")
	u.wait("How?").never("another").press("enter").wait("shop").press("enter").wait("Start the restore?").press("enter").wait("✓ shop is restored")
	u.data(map[string]string{"shop": "newer data"})
}

func TestRestoreToAnotherServer(t *testing.T) {
	u := restoreUI(t)
	toHow(u).press("end", "up", "enter").wait("What kind of database?").press("down", "enter").wait("Host").typeText("2").press("enter").typeText("5433").press("enter")
	u.typeText("admin").press("enter").typeText("admin-secret").press("enter").wait("How?").press("enter").wait("shop_restored").press("enter").wait("mariadb at localhost2").press("enter")
	u.wait("✓ shop is restored as shop_restored")
	if c := u.w.DB.Conn; c.Type != "mariadb" || c.Host != "localhost2" || c.Port != 5433 || c.User != "admin" {
		t.Errorf("got %+v", c)
	}
	if c, s := u.w.Settings(); c.Jobs["shop"].Sources[0].Host != "localhost" || s.Databases["shop/db"] != "db-secret" {
		t.Error("the connection was saved")
	}
}

func TestRestoreWithoutSafety(t *testing.T) {
	u := restoreUI(t)
	u.w.DB.Bytes = 1 << 60
	replaceShop(u).wait("✗ shop", "not enough disk space", "w Go on without a safety copy")
	u.data(map[string]string{"shop": "newer data"})
	u.press("w").wait("the old data is lost").typeText("shop").press("enter").wait("✓ shop is restored")
	u.data(map[string]string{"shop": "shop data"})
}

func TestStopRestoreRollsBack(t *testing.T) {
	u := restoreUI(t)
	reached, first := make(chan struct{}), true
	u.w.DB.Hook(func(ctx context.Context, call string) error {
		if call != "load shop" || !first {
			return nil
		}
		first = false
		close(reached)
		<-ctx.Done()
		return ctx.Err()
	})
	replaceShop(u)
	<-reached
	u.press("esc").wait("gets its old data back").press("y").wait("stopped", "the old data was put back")
	u.data(map[string]string{"shop": "newer data"})
	workIsEmpty(t, u.w)
}

func TestRestoreNothingThere(t *testing.T) {
	shopUI(t).press("r").wait("No backups yet", "f From a file")
}

func TestRestoreForgetsOtherServer(t *testing.T) {
	u := restoreUI(t)
	toHow(u).press("end", "up", "enter").wait("What kind of database?").press("enter").wait("Host").press("enter", "enter")
	delete(u.w.DB.Data, "shop")
	u.typeText("admin").press("enter", "enter").wait("How?").never("Replace the present databases")
	u.press("esc").wait("Host").press("esc").wait("What kind").press("esc").wait("How?", "On another database server", "Replace the present databases")
	u.wait("Into mysql at localhost")
}
