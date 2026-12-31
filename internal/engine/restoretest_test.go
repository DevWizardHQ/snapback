package engine

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/state"
)

func (x *env) test() (state.Test, error) {
	x.t.Helper()
	return x.RestoreTest(ctx, TestRequest{Location: Location{Job: "shop"}, ID: Latest, Opener: x.opener()})
}

func (x *env) onlyOwnData() {
	x.t.Helper()
	if got := slices.Sorted(maps.Keys(x.db.data)); !slices.Equal(got, []string{"blog", "shop"}) || x.db.data["shop"] != "shop data" {
		x.t.Errorf("the server holds %v", got)
	}
	left, err := state.TestDatabases(x.Paths, "shop")
	if err != nil || len(left) != 0 {
		x.t.Errorf("left behind: %v, %v", left, err)
	}
	x.workIsEmpty()
}

func (x *env) lastTest() state.Test {
	x.t.Helper()
	all, err := state.Tests(x.Paths)
	must(x.t, err)
	return all["shop"]
}

func (x *env) backedUp() string {
	x.t.Helper()
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	must(x.t, err)
	return m.ID
}

func TestRestoreTestLoadsEveryDatabaseAndRemovesIt(t *testing.T) {
	x := newEnv(t)
	id := x.backedUp()
	loaded := 0
	x.db.beforeRun = func(op, db string) {
		if op == "load" && strings.HasPrefix(db, TestPrefix) {
			loaded++
			if left, _ := state.TestDatabases(x.Paths, "shop"); len(left) != 1 || left[0].Name != db {
				t.Errorf("not written down: %v", left)
			}
		}
	}
	got, err := x.test()
	must(t, err)
	if got.ID != id || got.Result != state.TestGood || loaded != 2 || x.lastTest().ID != id {
		t.Errorf("got %+v, %d loaded", got, loaded)
	}
	x.onlyOwnData()
	if len(x.sent) != 0 {
		t.Errorf("sent %v", x.sent)
	}
	x.change(func(c *config.Config, _ *config.Secrets) { jobOf(c, func(j *config.Job) { j.NotifySuccess = true }) })
	_, err = x.test()
	must(t, err)
	if x.sentStatus("restore test") == "" {
		t.Errorf("sent %v", x.sent)
	}
}

func TestRestoreTestReportsWhatIsWrong(t *testing.T) {
	for name, c := range map[string]struct {
		breakIt func(x *env)
		want    string
	}{
		"loading fails": {func(x *env) {
			x.db.beforeRun = func(op, db string) {
				if op == "load" {
					x.db.fail["load "+db] = errors.New("bad row")
				}
			}
		}, "bad row"},
		"no rights":    {func(x *env) { x.db.noCreate = true }, "may not make databases"},
		"no server":    {func(x *env) { x.db.fail["ping"] = errors.New("refused") }, "refused"},
		"lost a user":  {func(x *env) { x.db.missing = []string{"alice"} }, "alice"},
		"lost a table": {func(x *env) { x.db.tables = nil }, "1 of 2 tables are missing after loading: orders"},
		"damaged": {func(x *env) {
			for name, b := range x.store.objects {
				if strings.HasSuffix(name, ".age") {
					b[len(b)/2] ^= 1
				}
			}
		}, "SHA-256"},
	} {
		t.Run(name, func(t *testing.T) {
			x := newEnv(t)
			x.db.tables = map[string][]string{"shop": {"Items", "orders"}}
			if name == "lost a table" {
				x.db.fallback = []string{"items"}
			} else {
				x.db.fallback = []string{"items", "orders"}
			}
			x.backedUp()
			c.breakIt(x)
			got, err := x.test()
			if err == nil || !strings.Contains(err.Error(), c.want) || got.Result != state.TestFailed || x.lastTest().Error != err.Error() {
				t.Errorf("got %+v, %v", got, err)
			}
			if !strings.Contains(x.sentStatus("restore test failed"), c.want) {
				t.Errorf("sent %v", x.sent)
			}
			x.onlyOwnData()
		})
	}
}

func TestTablesMadeDuringABackupAreNotExpected(t *testing.T) {
	x := newEnv(t)
	x.db.tables = map[string][]string{"shop": {"items", "gone"}}
	x.db.fallback = []string{"items"}
	x.db.beforeRun = func(op, db string) {
		if op == "dump" {
			x.db.tables = map[string][]string{"shop": {"items", "new"}}
		}
	}
	x.backedUp()
	_, err := x.test()
	must(t, err)
}

func TestRestoreTestIsSkippedWithoutABackup(t *testing.T) {
	x := newEnv(t)
	got, err := x.test()
	if !errors.Is(err, ErrTestSkipped) || got.Result != state.TestSkipped || x.sentStatus("restore test skipped") == "" {
		t.Errorf("got %+v, %v, sent %v", got, err, x.sent)
	}
}

func TestRestoreTestNeedsTheKey(t *testing.T) {
	x := newEnv(t)
	x.backedUp()
	wrongKey, _, err := crypt.GenerateKey()
	must(t, err)
	wrong, err := crypt.KeyOpener(wrongKey)
	must(t, err)
	if _, err := x.RestoreTest(ctx, TestRequest{Location: Location{Job: "shop"}, ID: Latest}); !errors.Is(err, ErrNeedKey) {
		t.Errorf("got %v", err)
	}
	if _, err := x.RestoreTest(ctx, TestRequest{Location: Location{Job: "shop"}, ID: Latest, Opener: &wrong}); !errors.Is(err, crypt.ErrWrongKey) {
		t.Errorf("got %v", err)
	}
	if x.lastTest().Result != "" || len(x.sent) != 0 {
		t.Errorf("recorded %+v, sent %v", x.lastTest(), x.sent)
	}
}

func TestStoppedRestoreTestCleansUp(t *testing.T) {
	x := newEnv(t)
	x.backedUp()
	stopped, stop := withCancel()
	x.db.beforeRun = func(op, _ string) {
		if op == "load" {
			stop()
		}
	}
	if _, err := x.RestoreTest(stopped, TestRequest{Location: Location{Job: "shop"}, ID: Latest, Opener: x.opener()}); err == nil {
		t.Error("no error")
	}
	x.onlyOwnData()
	if x.lastTest().Result != "" {
		t.Errorf("recorded %+v", x.lastTest())
	}
}

func TestNextRestoreTestRemovesWhatAKilledOneLeft(t *testing.T) {
	x := newEnv(t)
	x.backedUp()
	for _, d := range []state.TestDatabase{{Job: "shop", Source: "db", Name: TestPrefix + "old"}, {Job: "shop", Source: "db", Name: "blog"}, {Job: "shop", Source: config.TestServer, Name: TestPrefix + "far"}} {
		must(t, state.AddTestDatabase(x.Paths, d))
	}
	x.db.data[TestPrefix+"old"] = "half"
	_, err := x.test()
	must(t, err)
	if _, there := x.db.data[TestPrefix+"old"]; there || x.db.data["blog"] == "" {
		t.Errorf("the server holds %v", x.db.data)
	}
	if left, _ := state.TestDatabases(x.Paths, "shop"); len(left) != 1 || left[0].Name != "blog" {
		t.Errorf("left %v", left)
	}
}

func TestTestDatabasesAreNotBackedUp(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Sources[0].Databases, j.Sources[0].All = nil, true })
	})
	x.db.data[TestPrefix+"old"] = "half"
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	must(t, err)
	if len(m.Databases) != 2 {
		t.Errorf("got %v", m.Databases)
	}
}

func TestRestoreTestUsesTheTestServer(t *testing.T) {
	x := newEnv(t, func(c *config.Config, s *config.Secrets) {
		jobOf(c, func(j *config.Job) {
			j.Test.Server = &config.Source{Name: "test", Type: "mariadb", Host: "spare", User: "tester"}
		})
		s.Databases["shop/"+config.TestServer] = "spare-password"
	})
	x.backedUp()
	x.db.missing = []string{"alice"}
	x.db.conns = nil
	_, err := x.test()
	must(t, err)
	if len(x.db.conns) != 2 || x.db.conns[0].Host != "spare" || x.db.conns[0].Password != "spare-password" {
		t.Errorf("connected to %+v", x.db.conns)
	}
	if !x.log.has("roles alice") {
		t.Errorf("no users were made: %v", x.log.ops)
	}
}

func TestKeyJobIsTestedWhileItIsBackedUp(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Test.Schedule = "0 0 * * 0" })
	})
	loads := 0
	x.db.beforeRun = func(op, _ string) {
		if op == "load" {
			loads++
			if len(x.store.objects) == 0 {
				t.Error("tested before the backup was stored")
			}
		}
	}
	id := x.backedUp()
	if loads != 2 || x.lastTest().Result != state.TestGood || x.lastTest().ID != id {
		t.Errorf("%d loaded, %+v", loads, x.lastTest())
	}
	x.onlyOwnData()
	x.now = x.now.Add(24 * time.Hour)
	x.backedUp()
	if loads != 2 {
		t.Errorf("tested again too soon")
	}
	x.now = x.now.Add(7 * 24 * time.Hour)
	x.db.beforeRun = func(op, db string) {
		if op == "load" {
			x.db.fail["load "+db] = errors.New("bad row")
		}
	}
	x.backedUp()
	if x.lastTest().Result != state.TestFailed || x.sentStatus("restore test failed") == "" || x.lastRun().Result != "complete" {
		t.Errorf("%+v, sent %v", x.lastTest(), x.sent)
	}
	x.onlyOwnData()
}

func TestRestoreTestChecksRedisWithoutAServer(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Sources[0] = config.Source{Name: "db", Type: "redis", All: true} })
	})
	x.db.kind = "redis"
	x.backedUp()
	x.db.conns = nil
	_, err := x.test()
	if err == nil || !strings.Contains(err.Error(), "Redis") || len(x.db.conns) != 0 {
		t.Errorf("got %v, connected to %v", err, x.db.conns)
	}
	x.onlyOwnData()
}

func TestRestoreTestDoesNotFillTheServer(t *testing.T) {
	x := newEnv(t)
	x.backedUp()
	x.FreeSpace = func(context.Context, dbdump.Driver) int64 { return 1000 }
	if got, err := x.test(); !errors.Is(err, ErrTestSkipped) || got.Result != state.TestSkipped || x.log.has("create "+TestPrefix) {
		t.Errorf("got %+v, %v", got, err)
	}
	x.onlyOwnData()
}

func TestRestoreTestStopsWhenAnOldCopyStays(t *testing.T) {
	x := newEnv(t)
	x.backedUp()
	must(t, state.AddTestDatabase(x.Paths, state.TestDatabase{Job: "shop", Source: "db", Name: TestPrefix + "old"}))
	x.db.fail["drop "+TestPrefix+"old"] = errors.New("in use")
	if got, err := x.test(); err == nil || got.Result != state.TestFailed || !strings.Contains(err.Error(), "left by an earlier") || x.log.has("create") {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestFirstKeyTestWaitsForItsTime(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Test.Schedule = "0 0 * * 0" })
	})
	x.change(func(c *config.Config, _ *config.Secrets) { jobOf(c, func(j *config.Job) { j.Since = x.now }) })
	x.backedUp()
	if x.lastTest().ID != "" {
		t.Error("tested before the time that was chosen")
	}
	x.now = x.now.Add(7 * 24 * time.Hour)
	x.backedUp()
	if x.lastTest().Result != state.TestGood {
		t.Errorf("got %+v", x.lastTest())
	}
}
