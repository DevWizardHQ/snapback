package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func toKind(u *uiTest, name string) *uiTest {
	u.t.Helper()
	u.press("n").wait("Name").typeText(name).press("enter").wait("What should be backed up?").press("enter")
	return u.wait("What kind of database?")
}

func TestJobInContainer(t *testing.T) {
	u := shopUI(t)
	u.w.Run.Docker = testkit.Container("shop-db", "postgres:17", "POSTGRES_PASSWORD=container-secret")
	u.secrets = append(u.secrets, "container-secret")
	toKind(u, "blog").press("end", "enter").wait("Which container?", "shop-db: PostgreSQL").press("enter").wait("In container shop-db", "User", "postgres").never("Host")
	toSecret(toEncryption(u.press("enter", "enter").wait("Which databases?")))
	u.wait("Backup password of job blog")
	want := []config.Source{{Name: "db", Type: "postgresql", Container: "shop-db", User: "postgres", Databases: []string{"shop"}}}
	if got := u.job("blog").Sources; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	if _, s := u.w.Settings(); s.Databases["blog/db"] != "container-secret" {
		t.Error("the password was not saved")
	}
}

func TestNoContainers(t *testing.T) {
	u := shopUI(t)
	toKind(u, "blog").press("end", "enter").wait("no container of a database is running")
}

func TestSQLiteJob(t *testing.T) {
	u := shopUI(t)
	u.w.DB.Data["/srv/a.db"] = "sqlite data"
	toKind(u, "blog").press("end", "up", "enter").wait("SQLite file").typeText("a.db").press("enter").wait("the full path starts with /")
	for range "a.db" {
		u.press("backspace")
	}
	u.typeText("/no.db").press("enter", "enter").wait("/no.db does not exist")
	for range "/no.db" {
		u.press("backspace")
	}
	u.typeText("/srv/a.db").press("enter", "enter").wait("Where to?")
	u.press("enter").wait("How often?").press("enter").wait("Time").press("enter").wait("nobody can ever open")
	toSecret(u).wait("Backup password of job blog")
	if got := u.job("blog").Sources; !reflect.DeepEqual(got, []config.Source{{Name: "db", Type: "sqlite", Databases: []string{"/srv/a.db"}}}) {
		t.Errorf("got %+v", got)
	}
}

func TestRestoreAsFiles(t *testing.T) {
	u := restoreUI(t)
	dir := filepath.Join(t.TempDir(), "out")
	toHow(u).press("end", "enter").wait("each database becomes a file").press("ctrl+u")
	u.paste(dir).press("enter").wait("shop as a file in", "Start the restore?").press("enter").wait("shop is in")
	if b, err := os.ReadFile(filepath.Join(dir, "shop.sql")); err != nil || string(b) != "shop data" {
		t.Errorf("got %q, %v", b, err)
	}
	u.data(map[string]string{"shop": "newer data"})
}

func TestRedisIsReplaced(t *testing.T) {
	w := testkit.New(t)
	w.DB.Data = map[string]string{"redis": "keys"}
	m := setUp(t, w)
	setJob(t, m, "shop", func(j *config.Job) {
		j.Sources = []config.Source{{Name: "db", Type: "redis", All: true, Host: "localhost"}}
	})
	u := newUI(t, w).wait("shop")
	backup(t, u, "shop")
	w.DB.Data["redis"] = "newer"
	u.press("r").wait("✓ complete").press("enter").wait("[✓] redis").press("enter").wait("How?", "Replace").never("new name")
	u.press("enter").wait("Redis is stopped for a moment").typeText("redis").press("enter").wait("Start the restore?").press("enter").wait("✓ redis is restored")
	u.data(map[string]string{"redis": "keys"})
}
