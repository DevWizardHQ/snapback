package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/manifest"
)

func (x *env) opener() *crypt.Opener {
	x.t.Helper()
	o, err := crypt.KeyOpener(x.key)
	must(x.t, err)
	return &o
}

func (x *env) request(targets ...DBTarget) RestoreRequest {
	return RestoreRequest{Location: Location{Job: "shop"}, ID: Latest, Opener: x.opener(), Databases: targets}
}

// seeded has one backup; afterwards the live database holds newer data.
func seeded(t *testing.T, change ...func(*config.Config, *config.Secrets)) (*env, manifest.Manifest) {
	t.Helper()
	x := newEnv(t, change...)
	m := x.backupAt(day(1))
	x.db.data["shop"] = "newer data"
	x.log.ops = nil
	return x, m
}

func (x *env) untouched() {
	x.t.Helper()
	for _, op := range []string{"create", "drop", "load", "roles"} {
		if x.log.has(op) {
			x.t.Errorf("%s was called: %v", op, x.log.ops)
		}
	}
}

func TestRestoreIntoNewDatabase(t *testing.T) {
	x, _ := seeded(t)
	r, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", As: "shop_copy"}))
	must(t, err)
	if x.db.data["shop_copy"] != "shop data" || x.db.data["shop"] != "newer data" || r.Databases[0].Target.Source != "db" {
		t.Errorf("got %v, %+v", x.db.data, r)
	}
	if x.db.conns[len(x.db.conns)-1].Password != dbPassword {
		t.Error("did not use the job's account")
	}
	x.workIsEmpty()
}

func TestNewDatabaseRefusesExistingName(t *testing.T) {
	x, _ := seeded(t)
	if _, err := x.Restore(ctx, x.request(DBTarget{Database: "shop"})); !errors.Is(err, ErrExists) {
		t.Errorf("got %v", err)
	}
	x.untouched()
	if x.log.has("download") {
		t.Error("downloaded before noticing")
	}
}

func TestNothingChangesBeforeArchiveIsProven(t *testing.T) {
	wrong, _, err := crypt.GenerateKey()
	must(t, err)
	wrongOpener, err := crypt.KeyOpener(wrong)
	must(t, err)
	for name, damage := range map[string]func(x *env, m manifest.Manifest, r *RestoreRequest){
		"sha":       func(x *env, m manifest.Manifest, _ *RestoreRequest) { x.store.objects[shopDir+m.Archive][200] ^= 1 },
		"wrong key": func(_ *env, _ manifest.Manifest, r *RestoreRequest) { r.Opener = &wrongOpener },
		"no dump":   func(_ *env, _ manifest.Manifest, r *RestoreRequest) { r.Databases[0].Database = "other" },
		"truncated local file": func(x *env, m manifest.Manifest, r *RestoreRequest) {
			b := x.store.objects[shopDir+m.Archive]
			r.LocalFile = filepath.Join(x.t.TempDir(), "x")
			must(x.t, os.WriteFile(r.LocalFile, b[:len(b)-20], 0o600))
		},
	} {
		x, m := seeded(t)
		r := x.request(DBTarget{Database: "shop", As: "shop", Overwrite: true})
		damage(x, m, &r)
		if _, err := x.Restore(ctx, r); err == nil {
			t.Errorf("%s: no error", name)
		}
		x.untouched()
		x.workIsEmpty()
	}
}

func TestOverwriteOrder(t *testing.T) {
	x, _ := seeded(t)
	r, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", Overwrite: true}))
	must(t, err)
	want := []string{"download", "dump shop", "drop shop", "create shop", "load shop"}
	last := -1
	for _, op := range want {
		i := x.log.index(op)
		if i <= last {
			t.Fatalf("%s is out of order: %v", op, x.log.ops)
		}
		last = i
	}
	if x.db.data["shop"] != "shop data" {
		t.Errorf("got %q", x.db.data["shop"])
	}
	st, err := os.Stat(r.Databases[0].SafetyFile)
	must(t, err)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", st.Mode().Perm())
	}
}

func TestLoadFailureRollsBack(t *testing.T) {
	x, _ := seeded(t)
	x.db.fail["load shop shop data"] = errors.New("syntax error")
	r, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", Overwrite: true}))
	if err == nil || !strings.Contains(err.Error(), "syntax error") {
		t.Errorf("got %v", err)
	}
	d := r.Databases[0]
	if !d.RolledBack || d.RollbackErr != nil || d.Err == nil || x.db.data["shop"] != "newer data" {
		t.Errorf("got %+v, %v", d, x.db.data)
	}
}

func TestRollbackFailureKeepsSafetyFile(t *testing.T) {
	x, _ := seeded(t)
	x.db.fail["load shop"] = errors.New("server went away")
	r, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", Overwrite: true}))
	d := r.Databases[0]
	if d.RolledBack || d.RollbackErr == nil || err == nil || !strings.Contains(err.Error(), d.SafetyFile) {
		t.Errorf("got %+v, %v", d, err)
	}
	if _, err := os.Stat(d.SafetyFile); err != nil {
		t.Error(err)
	}
}

func TestFailedNewDatabaseIsRemoved(t *testing.T) {
	x, _ := seeded(t)
	x.db.fail["load copy"] = errors.New("syntax error")
	if _, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", As: "copy"})); err == nil {
		t.Error("no error")
	}
	if _, ok := x.db.data["copy"]; ok {
		t.Error("a half-loaded database was left")
	}
	x.db.fail = map[string]error{"create copy": errors.New("exists already")}
	x.log.ops = nil
	_, _ = x.Restore(ctx, x.request(DBTarget{Database: "shop", As: "copy"}))
	if x.log.has("drop") {
		t.Error("dropped a database it did not create")
	}
}

func TestCancelDuringLoadStillRollsBack(t *testing.T) {
	x, _ := seeded(t)
	c, cancel := context.WithCancel(ctx)
	x.db.beforeRun = func(op, _ string) {
		if op == "load" {
			cancel()
		}
	}
	r, err := x.Restore(c, x.request(DBTarget{Database: "shop", Overwrite: true}, DBTarget{Database: "blog", As: "blog2"}))
	if !errors.Is(err, context.Canceled) || !r.Databases[0].RolledBack || x.db.data["shop"] != "newer data" {
		t.Errorf("got %v, %+v, %v", err, r, x.db.data)
	}
	if x.log.has("create blog2") {
		t.Error("went on after the cancel")
	}
}

func TestSafetyWorksForKeyJobs(t *testing.T) {
	x, _ := seeded(t)
	r, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", Overwrite: true}))
	must(t, err)
	file := r.Databases[0].SafetyFile
	if filepath.Dir(file) != x.Paths.Safety() {
		t.Errorf("safety file is %s", file)
	}
	req := RestoreRequest{Location: Location{Job: "shop"}, LocalFile: file, Databases: []DBTarget{{Database: "shop", As: "before"}}}
	_, err = x.Restore(ctx, req)
	must(t, err)
	if x.db.data["before"] != "newer data" {
		t.Errorf("got %v", x.db.data)
	}
}

func TestSafetyDiskShort(t *testing.T) {
	x, _ := seeded(t)
	x.db.size = 1 << 60
	r := x.request(DBTarget{Database: "shop", Overwrite: true})
	if _, err := x.Restore(ctx, r); err == nil || !strings.Contains(err.Error(), "disk space") || x.log.has("drop") {
		t.Errorf("got %v, %v", err, x.log.ops)
	}
	r.NoSafety = true
	got, err := x.Restore(ctx, r)
	must(t, err)
	if x.db.data["shop"] != "shop data" || got.Databases[0].SafetyFile != "" {
		t.Errorf("got %v", x.db.data)
	}
}

func TestSafetyExpiry(t *testing.T) {
	x, _ := seeded(t)
	r, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", Overwrite: true}))
	must(t, err)
	mine := filepath.Join(x.Paths.Safety(), "mine.sql")
	must(t, os.WriteFile(mine, nil, 0o600))
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	x.backupAt(day(7))
	if !exists(r.Databases[0].SafetyFile) {
		t.Error("removed too early")
	}
	x.backupAt(day(9))
	if exists(r.Databases[0].SafetyFile) || !exists(mine) {
		t.Error("expiry removed the wrong files")
	}
}

func TestNeedAdmin(t *testing.T) {
	x, _ := seeded(t)
	x.db.noCreate = true
	r := x.request(DBTarget{Database: "shop", As: "copy"})
	var need *NeedAdminError
	if _, err := x.Restore(ctx, r); !errors.As(err, &need) || need.Source != "db" {
		t.Fatalf("got %v", err)
	}
	x.untouched()
	r.Databases[0].Conn = &dbdump.Conn{Type: "mysql", User: "admin", Password: "admin-password"}
	_, err := x.Restore(ctx, r)
	must(t, err)
	b, err := os.ReadFile(x.Paths.Secrets())
	must(t, err)
	if strings.Contains(string(b), "admin-password") {
		t.Error("the admin password was saved")
	}
}

func TestMissingRoles(t *testing.T) {
	x, _ := seeded(t)
	x.db.missing = []string{"joe"}
	r := x.request(DBTarget{Database: "shop", As: "copy"})
	var missing *MissingRolesError
	if _, err := x.Restore(ctx, r); !errors.As(err, &missing) || !reflect.DeepEqual(missing.Roles, []string{"joe"}) {
		t.Fatalf("got %v", err)
	}
	x.untouched()
	r.CreateRoles = true
	_, err := x.Restore(ctx, r)
	must(t, err)
	if x.log.index("roles joe") > x.log.index("create copy") || !x.log.has("roles joe") {
		t.Errorf("got %v", x.log.ops)
	}
}

func TestSeveralDatabasesOneFails(t *testing.T) {
	x, _ := seeded(t)
	x.db.fail["load a"] = errors.New("broken")
	r, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", As: "a"}, DBTarget{Database: "blog", As: "b"}))
	if err == nil || !strings.Contains(err.Error(), "a:") || x.db.data["b"] != "blog data" || r.Databases[1].Err != nil {
		t.Errorf("got %v, %v", err, x.db.data)
	}
}

func TestKeyJobWithoutKey(t *testing.T) {
	x, _ := seeded(t)
	r := x.request(DBTarget{Database: "shop", As: "copy"})
	r.Opener = nil
	if _, err := x.Restore(ctx, r); !errors.Is(err, ErrNeedKey) || x.log.has("download") {
		t.Errorf("got %v", err)
	}
}

func TestLatestSkipsPartial(t *testing.T) {
	x, _ := seeded(t)
	x.now = day(2)
	x.db.fail["dump blog"] = errors.New("broken")
	if _, err := x.Backup(ctx, "shop", BackupOptions{}); !errors.Is(err, ErrPartial) {
		t.Fatal(err)
	}
	_, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", As: "copy"}))
	must(t, err)
	if x.db.data["copy"] != "shop data" {
		t.Errorf("got %q", x.db.data["copy"])
	}
}

func TestLocalFileWithoutJob(t *testing.T) {
	x, m := seeded(t)
	file := filepath.Join(t.TempDir(), m.Archive)
	must(t, os.WriteFile(file, x.store.objects[shopDir+m.Archive], 0o600))
	must(t, os.Remove(x.Paths.Config()))
	r := RestoreRequest{LocalFile: file, Databases: []DBTarget{{Database: "shop", As: "copy"}}}
	if _, err := x.Restore(ctx, r); !errors.Is(err, ErrNeedKey) {
		t.Errorf("got %v", err)
	}
	r.Opener = x.opener()
	if _, err := x.Restore(ctx, r); err == nil || !strings.Contains(err.Error(), "connection") {
		t.Errorf("got %v", err)
	}
	r.Databases[0].Conn = &dbdump.Conn{Type: "mysql", User: "me"}
	_, err := x.Restore(ctx, r)
	must(t, err)
	r.Databases[0] = DBTarget{Database: "blog", As: "other", Conn: &dbdump.Conn{Type: "postgresql"}}
	if _, err := x.Restore(ctx, r); err == nil {
		t.Error("loaded a MySQL dump into PostgreSQL")
	}
}

func TestFilesDoNotRemoveExtraFiles(t *testing.T) {
	x, _ := seeded(t)
	r := RestoreRequest{Location: Location{Job: "shop"}, ID: Latest, Opener: x.opener(), Files: []string{x.files}, Dir: t.TempDir()}
	index, extra := filepath.Join(x.files, "index.html"), filepath.Join(x.files, "extra")
	must(t, os.WriteFile(index, []byte("changed"), 0o644))
	must(t, os.WriteFile(extra, []byte("mine"), 0o644))
	must(t, os.MkdirAll(filepath.Join(r.Dir, x.files), 0o755))
	must(t, os.WriteFile(filepath.Join(r.Dir, extra), []byte("mine"), 0o644))
	_, err := x.Restore(ctx, r)
	must(t, err)
	if b, _ := os.ReadFile(filepath.Join(r.Dir, index)); string(b) != "hello" {
		t.Errorf("got %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(r.Dir, extra)); string(b) != "mine" {
		t.Error("an extra file was removed")
	}
	if b, _ := os.ReadFile(index); string(b) != "changed" {
		t.Error("the original was changed")
	}
}

func TestRestoreRequestIsChecked(t *testing.T) {
	x, _ := seeded(t)
	for name, r := range map[string]RestoreRequest{
		"nothing":     x.request(),
		"no folder":   {Location: Location{Job: "shop"}, ID: Latest, Files: []string{"/"}},
		"two folders": {Location: Location{Job: "shop"}, ID: Latest, Files: []string{"/"}, Dir: "/x", InPlace: true},
		"same name":   x.request(DBTarget{Database: "shop", As: "a"}, DBTarget{Database: "blog", As: "a"}),
	} {
		if _, err := x.Restore(ctx, r); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	x.untouched()
	x.db.hidden = []string{"mysql"}
	x.db.data["mysql"] = "system"
	if _, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", As: "mysql", Overwrite: true})); err == nil {
		t.Error("overwrote a system database")
	}
	x.untouched()
}

func TestRestorePasswordJobNeedsNoInput(t *testing.T) {
	x := newEnv(t, func(c *config.Config, s *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Encryption = config.Encryption{Mode: "password"} })
		s.Passwords = map[string][]string{"shop": {"first-password"}}
	})
	m := x.backupAt(day(1))
	x.change(func(_ *config.Config, s *config.Secrets) {
		s.Passwords["shop"] = []string{"second-password", "first-password"}
	})
	_, err := x.Restore(ctx, RestoreRequest{Location: Location{Job: "shop"}, ID: m.ID, Databases: []DBTarget{{Source: "db", Database: "shop", As: "copy"}}})
	must(t, err)
	if x.db.data["copy"] != "shop data" || !slices.Contains(x.store.names(), shopDir+m.Archive) {
		t.Errorf("got %v", x.db.data)
	}
	if !bytes.HasPrefix(x.store.objects[shopDir+m.Archive], []byte("age-encryption.org/v1")) {
		t.Error("not an age file")
	}
}

func TestV1ZipRestore(t *testing.T) {
	x, _ := seeded(t, func(c *config.Config, s *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.V1Prefix = "old" })
		s.V1Zip = map[string]string{"shop": "testpass123"}
	})
	b, err := os.ReadFile("../v1/testdata/full.zip")
	must(t, err)
	const name = "old_2026-01-01_020000.zip"
	x.store.set(name, b)
	r := RestoreRequest{Location: Location{Job: "shop"}, ID: name, Databases: []DBTarget{{Database: "shop", As: "from_v1"}},
		Files: []string{"/var/www/html/hard.html"}, Dir: t.TempDir()}
	_, err = x.Restore(ctx, r)
	must(t, err)
	if len(x.db.data["from_v1"]) != 62893 {
		t.Errorf("loaded %d bytes", len(x.db.data["from_v1"]))
	}
	if b, _ := os.ReadFile(filepath.Join(r.Dir, "var/www/html/hard.html")); string(b) != "hello v1" {
		t.Errorf("got %q", b)
	}
	x.workIsEmpty()

	r = RestoreRequest{LocalFile: "../v1/testdata/full.zip", Databases: []DBTarget{{Database: "my blog", As: "b", Conn: &dbdump.Conn{Type: "mysql"}}}}
	if _, err := x.Restore(ctx, r); !errors.Is(err, ErrNeedKey) {
		t.Errorf("got %v", err)
	}
	r.ZipPassword = "wrong"
	if _, err := x.Restore(ctx, r); !errors.Is(err, crypt.ErrWrongKey) {
		t.Errorf("got %v", err)
	}
	r.ZipPassword = "testpass123"
	_, err = x.Restore(ctx, r)
	must(t, err)
	r.Location, r.LocalFile, r.ID = Location{Job: "shop"}, "", "old_2020-01-01_020000.zip"
	if _, err := x.Restore(ctx, r); err == nil {
		t.Error("a v1 backup that is not listed was accepted")
	}
}

func TestOverwriteTwoFromOneDump(t *testing.T) {
	x := newEnv(t)
	_, err := x.Backup(ctx, "shop", BackupOptions{})
	must(t, err)
	x.db.data["shop"], x.db.data["blog"] = "new shop", "new blog"
	_, err = x.Restore(ctx, RestoreRequest{Location: Location{Job: "shop"}, ID: Latest, Opener: x.opener(), Databases: []DBTarget{
		{Database: "shop", As: "shop", Overwrite: true}, {Database: "shop", As: "blog", Overwrite: true}}})
	must(t, err)
	if x.db.data["shop"] != "shop data" || x.db.data["blog"] != "shop data" {
		t.Errorf("got %v", x.db.data)
	}
}

func TestSettingsAreRestoredAfterTheData(t *testing.T) {
	x := newEnv(t)
	_, err := x.Backup(ctx, "shop", BackupOptions{})
	must(t, err)
	x.db.fail["settings copy"] = errors.New("unknown setting")
	var warned string
	x.Progress = func(s Step) {
		if s.Phase == "warning" {
			warned = s.Item
		}
	}
	_, err = x.Restore(ctx, RestoreRequest{Location: Location{Job: "shop"}, ID: Latest, Opener: x.opener(), Databases: []DBTarget{{Database: "shop", As: "copy"}}})
	must(t, err)
	if x.db.data["copy"] != "shop data" || !strings.Contains(warned, "unknown setting") {
		t.Errorf("got %v, %q", x.db.data, warned)
	}
}

func TestContentsOfLocalFile(t *testing.T) {
	x, m := seeded(t)
	file := filepath.Join(t.TempDir(), m.Archive)
	must(t, os.WriteFile(file, x.store.objects[shopDir+m.Archive], 0o600))
	r := RestoreRequest{LocalFile: file}
	if _, err := x.Contents(ctx, r); !errors.Is(err, ErrNeedKey) {
		t.Errorf("got %v", err)
	}
	wrong, err := crypt.PasswordOpener("wrong")
	must(t, err)
	r.Opener = &wrong
	if _, err := x.Contents(ctx, r); !errors.Is(err, crypt.ErrWrongKey) {
		t.Errorf("got %v", err)
	}
	must(t, os.Remove(x.Paths.Config()))
	r.Opener = x.opener()
	items, err := x.Contents(ctx, r)
	must(t, err)
	if len(items) != 2 || items[0].Name != "shop" || items[1].Name != "blog" || items[0].Source != "db" {
		t.Errorf("got %+v", items)
	}
}

func TestCancelDuringDropRollsBack(t *testing.T) {
	x, _ := seeded(t)
	c, cancel := context.WithCancel(ctx)
	x.db.beforeRun = func(op, _ string) {
		if op == "drop" {
			cancel()
		}
	}
	r, err := x.Restore(c, x.request(DBTarget{Database: "shop", Overwrite: true}))
	if !errors.Is(err, context.Canceled) || !r.Databases[0].RolledBack || x.db.data["shop"] != "newer data" {
		t.Errorf("got %v, %+v, %v", err, r, x.db.data)
	}
}

func TestErrorHasNoForeignLines(t *testing.T) {
	x, _ := seeded(t)
	x.db.data["a\n✓ complete"] = "old"
	_, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", As: "a\n✓ complete"}))
	if !errors.Is(err, ErrExists) || strings.Contains(err.Error(), "\n") {
		t.Errorf("got %v", err)
	}
}
