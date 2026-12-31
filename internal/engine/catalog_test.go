package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manifest"
)

const shopDir = "web-abc123/shop/"

func (x *env) backupAt(at time.Time) manifest.Manifest {
	x.t.Helper()
	x.now = at
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	must(x.t, err)
	return m
}

func day(d int) time.Time { return time.Date(2026, 6, d, 2, 0, 0, 0, time.UTC) }

func keepLast(n int) func(*config.Config, *config.Secrets) {
	return func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Retention = config.Retention{Last: n} })
	}
}

func entry(t *testing.T, c Catalog, id string) Entry {
	t.Helper()
	i := slices.IndexFunc(c.Entries, func(e Entry) bool { return e.ID == id })
	if i < 0 {
		t.Fatalf("%s is not listed", id)
	}
	return c.Entries[i]
}

func (x *env) list() Catalog {
	x.t.Helper()
	c, err := x.List(ctx, Location{Job: "shop"})
	must(x.t, err)
	return c
}

func TestListNewestFirst(t *testing.T) {
	x := newEnv(t)
	a, b := x.backupAt(day(1)), x.backupAt(day(2))
	c := x.list()
	if len(c.Entries) != 2 || c.Entries[0].ID != b.ID || c.Entries[1].ID != a.ID || c.Entries[0].Broken != "" {
		t.Errorf("got %+v", c.Entries)
	}
}

func TestMissingOrTruncatedArchiveIsNotGood(t *testing.T) {
	x := newEnv(t)
	good := x.backupAt(day(1))
	short := x.backupAt(day(2))
	gone := x.backupAt(day(3))
	x.store.objects[shopDir+short.Archive] = []byte("half")
	delete(x.store.objects, shopDir+gone.Archive)
	c := x.list()
	if entry(t, c, short.ID).Broken != "archive size differs" || entry(t, c, gone.ID).Broken != "archive missing" {
		t.Errorf("got %+v", c.Entries)
	}
	p, err := x.PlanPrune(ctx, Location{Job: "shop"}, &config.Retention{Last: 1})
	must(t, err)
	_, err = x.Prune(ctx, Location{Job: "shop"}, p)
	must(t, err)
	for name, want := range map[string]bool{good.Archive: true, good.ID + ".json": true, short.ID + ".json": true, gone.ID + ".json": false} {
		if _, ok := x.store.objects[shopDir+name]; ok != want {
			t.Errorf("%s exists: %v", name, ok)
		}
	}
}

func TestArchiveWithoutManifest(t *testing.T) {
	x := newEnv(t, keepLast(1))
	orphan := manifest.NewID("shop", day(1)) + manifest.ArchiveExt
	x.store.set(shopDir+orphan, []byte("x"))
	x.backupAt(day(2))
	x.backupAt(day(3))
	c := x.list()
	if len(c.Incomplete) != 1 || c.Incomplete[0].Name != orphan || len(c.Entries) != 1 {
		t.Errorf("got %+v, %d entries", c.Incomplete, len(c.Entries))
	}
}

func TestForeignFilesUntouched(t *testing.T) {
	x := newEnv(t, keepLast(1), func(c *config.Config, _ *config.Secrets) { jobOf(c, func(j *config.Job) { j.V1Prefix = "old" }) })
	other := x.backupAt(day(1))
	text := strings.ReplaceAll(string(x.store.objects[shopDir+other.ID+".json"]), "shop_", "blog_")
	text = strings.ReplaceAll(text, `"job": "shop"`, `"job": "blog"`)
	otherID := strings.Replace(other.ID, "shop_", "blog_", 1)
	foreign := []string{shopDir + "notes.txt", shopDir + otherID + ".json", shopDir + otherID + manifest.ArchiveExt, "old_2026-01-01_020000.zip", "holiday.zip"}
	for _, n := range foreign {
		x.store.set(n, []byte("mine"))
	}
	x.store.set(foreign[1], []byte(text))
	x.backupAt(day(2))
	x.backupAt(day(3))
	for _, n := range foreign {
		if _, ok := x.store.objects[n]; !ok {
			t.Errorf("%s was deleted", n)
		}
	}
	c := x.list()
	if len(c.Entries) != 1 || len(c.V1) != 1 || c.V1[0].Name != "old_2026-01-01_020000.zip" {
		t.Errorf("got %d entries, v1 %+v", len(c.Entries), c.V1)
	}
}

func TestBadManifestIsReportedNotFatal(t *testing.T) {
	x := newEnv(t)
	good, bad := x.backupAt(day(1)), x.backupAt(day(2))
	x.store.objects[shopDir+bad.ID+".json"] = []byte("{")
	c := x.list()
	if len(c.Entries) != 2 || entry(t, c, bad.ID).Broken == "" || entry(t, c, good.ID).Broken != "" {
		t.Errorf("got %+v", c.Entries)
	}
	p, err := x.PlanPrune(ctx, Location{Job: "shop"}, &config.Retention{Last: 1})
	must(t, err)
	if n, err := x.Prune(ctx, Location{Job: "shop"}, p); n != 0 || err != nil {
		t.Errorf("deleted %d, %v", n, err)
	}
}

func TestPruneRunsAfterBackup(t *testing.T) {
	x := newEnv(t, keepLast(2))
	first := x.backupAt(day(1))
	x.backupAt(day(2))
	x.backupAt(day(3))
	if c := x.list(); len(c.Entries) != 2 {
		t.Errorf("%d entries", len(c.Entries))
	}
	if x.log.index("delete "+shopDir+first.Archive) > x.log.index("delete "+shopDir+first.ID+".json") {
		t.Errorf("order: %v", x.log.ops)
	}
}

func TestSizeLimitWarns(t *testing.T) {
	x := newEnv(t, func(c *config.Config, s *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Retention = config.Retention{Last: 5, MaxSizeMB: 1} })
	})
	must(t, os.WriteFile(filepath.Join(x.files, "big"), randomBytes(2<<20), 0o600))
	x.backupAt(day(1))
	if !strings.Contains(x.sentStatus("warning"), "size limit") {
		t.Errorf("sent %v", x.sent)
	}
}

func TestPruneDeletesArchiveThenManifest(t *testing.T) {
	x := newEnv(t)
	old := x.backupAt(day(1))
	x.backupAt(day(2))
	p, err := x.PlanPrune(ctx, Location{Job: "shop"}, &config.Retention{Last: 1})
	must(t, err)
	x.store.fail["delete "+shopDir+old.ID+".json"] = errors.New("network")
	if n, err := x.Prune(ctx, Location{Job: "shop"}, p); err == nil || n != 0 {
		t.Errorf("got %d, %v", n, err)
	}
	if entry(t, x.list(), old.ID).Broken != "archive missing" {
		t.Error("the half-deleted backup must show as broken")
	}
	x.store.fail = map[string]error{}
	p, err = x.PlanPrune(ctx, Location{Job: "shop"}, nil)
	must(t, err)
	if n, err := x.Prune(ctx, Location{Job: "shop"}, p); err != nil || n != 1 {
		t.Errorf("got %d, %v", n, err)
	}
	if len(x.list().Entries) != 1 {
		t.Error("the leftover manifest is still there")
	}
}

func TestPruneRechecksUnderLock(t *testing.T) {
	x := newEnv(t)
	old, newest := x.backupAt(day(1)), x.backupAt(day(2))
	p, err := x.PlanPrune(ctx, Location{Job: "shop"}, &config.Retention{Last: 1})
	must(t, err)
	must(t, x.Pin(ctx, "shop", old.ID, true))
	if n, err := x.Prune(ctx, Location{Job: "shop"}, p); err != nil || n != 0 {
		t.Errorf("got %d, %v", n, err)
	}
	must(t, x.Pin(ctx, "shop", old.ID, false))
	delete(x.store.objects, shopDir+newest.Archive)
	if n, err := x.Prune(ctx, Location{Job: "shop"}, p); err != nil || n != 0 {
		t.Errorf("the last good backup was deleted: %d, %v", n, err)
	}
}

func TestPruneRefusesOnAClone(t *testing.T) {
	x := newEnv(t)
	x.backupAt(day(1))
	x.backupAt(day(2))
	p, err := x.PlanPrune(ctx, Location{Job: "shop"}, &config.Retention{Last: 1})
	must(t, err)
	old := machineID
	machineID = func() string { return "clone" }
	defer func() { machineID = old }()
	x.change(func(c *config.Config, _ *config.Secrets) { c.Server.MachineID = "original" })
	if n, err := x.Prune(ctx, Location{Job: "shop"}, p); err == nil || n != 0 {
		t.Errorf("got %d, %v", n, err)
	}
}

func TestPinIsMarkerObject(t *testing.T) {
	x := newEnv(t)
	m := x.backupAt(day(1))
	before := string(x.store.objects[shopDir+m.ID+".json"])
	must(t, x.Pin(ctx, "shop", m.ID, true))
	if _, ok := x.store.objects[shopDir+m.ID+".pin"]; !ok || !entry(t, x.list(), m.ID).Pinned {
		t.Error("not pinned")
	}
	if string(x.store.objects[shopDir+m.ID+".json"]) != before {
		t.Error("the manifest was rewritten")
	}
	must(t, x.Pin(ctx, "shop", m.ID, false))
	must(t, x.Pin(ctx, "shop", m.ID, false))
	if entry(t, x.list(), m.ID).Pinned {
		t.Error("still pinned")
	}
	if err := x.Pin(ctx, "shop", manifest.NewID("shop", day(9)), true); err == nil {
		t.Error("pinned a backup that does not exist")
	}
}

func TestVerifyDetectsChangedByte(t *testing.T) {
	x := newEnv(t)
	m := x.backupAt(day(1))
	loc := Location{Job: "shop"}
	must(t, x.Verify(ctx, loc, m.ID))
	x.workIsEmpty()
	dir := t.TempDir()
	path, err := x.Download(ctx, loc, "latest", dir)
	must(t, err)
	if b, _ := os.ReadFile(path); string(b) != string(x.store.objects[shopDir+m.Archive]) || filepath.Base(path) != m.Archive {
		t.Errorf("downloaded %s", path)
	}
	x.store.objects[shopDir+m.Archive][100] ^= 1
	if err := x.Verify(ctx, loc, m.ID); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("got %v", err)
	}
	if _, err := x.Download(ctx, loc, m.ID, t.TempDir()); err == nil {
		t.Error("downloaded a damaged backup")
	}
	x.workIsEmpty()
}

func TestDeleteV1OnlyAcceptsV1Names(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) { jobOf(c, func(j *config.Job) { j.V1Prefix = "old" }) })
	names := []string{"old_db_2026-01-01_020000.zip", "old_files_2026-01-01_020000.zip", "old_2026-01-01.zip", "older_2026-01-01_020000.zip"}
	for _, n := range names {
		x.store.set(n, []byte("x"))
	}
	if err := x.DeleteV1(ctx, "shop", []string{names[0], names[3]}); err == nil || len(x.store.objects) != 4 {
		t.Errorf("got %v, %v", err, x.store.names())
	}
	must(t, x.DeleteV1(ctx, "shop", names[:2]))
	if !reflect.DeepEqual(x.store.names(), names[2:]) {
		t.Errorf("got %v", x.store.names())
	}
}

func TestBrowseOtherServers(t *testing.T) {
	x := newEnv(t)
	m := x.backupAt(day(1))
	var other manifest.Manifest
	must(t, json.Unmarshal(x.store.objects[shopDir+m.ID+".json"], &other))
	other.ServerName, other.ServerID = "old-web", "ffff00"
	b, err := json.Marshal(other)
	must(t, err)
	x.store.set("old-web-ffff00/shop/"+m.ID+".json", b)
	x.store.set("old-web-ffff00/shop/"+m.Archive, x.store.objects[shopDir+m.Archive])
	x.store.set("photos/2024/a.jpg", nil)
	x.store.set("photos/2024/a.json", []byte("{}"))
	got, err := x.Browse(ctx, "main")
	must(t, err)
	want := []Location{{"main", "old-web-ffff00", "shop"}, {"main", "web-abc123", "shop"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	c, err := x.List(ctx, want[0])
	must(t, err)
	if len(c.Entries) != 1 || c.Entries[0].Broken != "" || c.Entries[0].ServerID != "ffff00" {
		t.Errorf("got %+v", c.Entries)
	}
	if _, err := x.List(ctx, Location{Destination: "main", Server: "../x", Job: "shop"}); err == nil {
		t.Error("accepted a path as server")
	}
}

func TestPrunerAsksStorageOnce(t *testing.T) {
	x := newEnv(t)
	for d := range 3 {
		x.backupAt(day(d + 1))
	}
	x.log.ops = nil
	syncs := 0
	p, err := x.Pruner(ctx, Location{Job: "shop"})
	must(t, err)
	syncs = len(x.log.ops)
	for _, last := range []int{1, 2, 3} {
		got, err := p.Plan(config.Retention{Last: last})
		must(t, err)
		plain, err := x.PlanPrune(ctx, Location{Job: "shop"}, &config.Retention{Last: last})
		must(t, err)
		if !reflect.DeepEqual(got, plain) {
			t.Errorf("last %d: got %+v, want %+v", last, got, plain)
		}
		kept := 0
		for _, d := range got.Decisions {
			if d.Keep {
				kept++
			}
		}
		if kept != last {
			t.Errorf("last %d keeps %d", last, kept)
		}
	}
	if syncs != 1 || len(x.log.ops) != 4 {
		t.Errorf("%d listings, then %v", syncs, x.log.ops)
	}
	if _, err := p.Plan(config.Retention{}); err == nil {
		t.Error("a plan that keeps nothing was accepted")
	}
	if p.Rules() != config.DefaultRetention() {
		t.Errorf("got %+v", p.Rules())
	}
}
