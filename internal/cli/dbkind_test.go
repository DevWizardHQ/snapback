package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func (w *world) source(job string) config.Source {
	c, _ := w.Settings()
	return c.Jobs[job].Sources[0]
}

func TestJobInContainer(t *testing.T) {
	w := newWorld(t)
	w.ready()
	w.Run.Docker = testkit.Container("shop-db", "mysql:8.4", "MYSQL_ROOT_PASSWORD=container-secret")
	proof := w.file("backup-secret-backup-secret")
	w.ok("job", "add", "boxed", "--container", "shop-db", "--container-account", "--database", "shop", "--backup-password-file", proof)
	want := config.Source{Name: "db", Type: "mysql", Container: "shop-db", User: "root", Databases: []string{"shop"}}
	if got := w.source("boxed"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	if _, s := w.Settings(); s.Databases["boxed/db"] != "container-secret" {
		t.Error("the password of the container was not saved")
	}
	if r := w.do(nil, "job", "add", "y", "--container", "other", "--all-databases", "--backup-password-file", proof); r.code != 1 || !strings.Contains(r.err, "other") {
		t.Errorf("got %+v", r)
	}
	w.ok("job", "edit", "boxed", "--container", "", "--host", "10.0.0.2")
	if got := w.source("boxed"); got.Container != "" || got.Host != "10.0.0.2" {
		t.Errorf("got %+v", got)
	}
}

func TestJobsWithoutAccount(t *testing.T) {
	w := newWorld(t)
	w.ready()
	proof := w.file("backup-secret-backup-secret")
	w.DB.Data["/srv/a.db"] = "sqlite data"
	w.ok("job", "add", "lite", "--type", "sqlite", "--database", "/srv/a.db", "--backup-password-file", proof)
	w.ok("job", "add", "cache", "--type", "redis", "--no-password", "--backup-password-file", proof)
	w.ok("job", "add", "mongo", "--type", "mongodb", "--all-databases", "--backup-password-file", proof)
	if got := w.source("lite"); !reflect.DeepEqual(got, config.Source{Name: "db", Type: "sqlite", Databases: []string{"/srv/a.db"}}) {
		t.Errorf("got %+v", got)
	}
	if got := w.source("cache"); !got.All || got.Host != "localhost" {
		t.Errorf("got %+v", got)
	}
	w.ok("backup", "lite")
	dir := filepath.Join(w.Home, "dumps")
	w.ok("restore", "lite", "--db", "/srv/a.db", "--db-to", dir, "--yes")
	if b, err := os.ReadFile(filepath.Join(dir, "a.db")); err != nil || string(b) != "sqlite data" {
		t.Errorf("got %q, %v", b, err)
	}
	w.ok("restore", "lite", "--db", "/srv/a.db:/srv/b.db", "--yes")
	if w.DB.Data["/srv/b.db"] != "sqlite data" {
		t.Errorf("got %q", w.DB.Data)
	}
}

func TestRestoreIntoAServerNeedsItsType(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	w.DB.Data["shop"] = "newer"
	for _, flag := range [][]string{{"--db-container", "test"}, {"--db-host", "10.0.0.2"}, {"--db-port", "3307"}, {"--db-socket", "/s"}, {"--db-user", "x"}, {"--db-password-file", w.file("x")}} {
		r := w.do(nil, append([]string{"restore", "shop", "--db", "shop", "--overwrite", "--yes"}, flag...)...)
		if r.code != 2 || !strings.Contains(r.err, "--db-type") {
			t.Errorf("%v: got %+v", flag, r)
		}
	}
	if w.DB.Data["shop"] != "newer" {
		t.Error("the job's own database was replaced")
	}
	if r := w.do(nil, "restore", "shop", "--files", "/", "--to", t.TempDir(), "--db-to", "x", "--yes"); r.code != 2 {
		t.Errorf("got %+v", r)
	}
}

func TestRestoreNamesTheServer(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	w.tty = true
	if r := w.do(typed("n"), "restore", "shop", "--db", "shop:copy"); !strings.Contains(r.err, "mysql, bob@localhost") {
		t.Errorf("got %+v", r)
	}
	if r := w.do(typed("n"), "restore", "shop", "--db", "shop:copy", "--db-type", "mongodb", "--db-container", "box"); !strings.Contains(r.err, "mongodb, container box") {
		t.Errorf("got %+v", r)
	}
}

func TestEditDoesNotTurnASourceIntoAnother(t *testing.T) {
	w := newWorld(t)
	w.ready()
	was := w.source("shop")
	w.Run.Docker = testkit.Container("pg", "postgres:17", "POSTGRES_PASSWORD=container-secret")
	for _, args := range [][]string{{"--type", "redis"}, {"--container", "pg"}} {
		r := w.do(nil, append([]string{"job", "edit", "shop"}, args...)...)
		if r.code != 2 || !strings.Contains(r.err, "--source") {
			t.Errorf("%v: got %+v", args, r)
		}
	}
	if got := w.source("shop"); !reflect.DeepEqual(got, was) {
		t.Errorf("got %+v", got)
	}
	w.ok("job", "edit", "shop", "--type", "mariadb")
	if got := w.source("shop"); got.Type != "mariadb" || got.User != "bob" {
		t.Errorf("got %+v", got)
	}
	w.ok("job", "edit", "shop", "--source", "db", "--type", "sqlite", "--database", "/srv/a.db")
	if got := w.source("shop"); !reflect.DeepEqual(got, config.Source{Name: "db", Type: "sqlite", Databases: []string{"/srv/a.db"}}) {
		t.Errorf("got %+v", got)
	}
}
