package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func backup(t *testing.T, u *uiTest, job string) manifest.Manifest {
	t.Helper()
	m, err := u.m.Eng.Backup(context.Background(), job, engine.BackupOptions{})
	if !errors.Is(err, engine.ErrPartial) {
		must(t, err)
	}
	return m
}

// archiveOf finds a backup's file in the bucket.
func archiveOf(w *testkit.World, id string) string {
	for _, o := range w.Objects() {
		if strings.Contains(o, id) && strings.HasSuffix(o, manifest.ArchiveExt) {
			return filepath.Join(w.Bucket, o)
		}
	}
	w.T.Fatalf("no archive of %s in %v", id, w.Objects())
	return ""
}

func oldZips(t *testing.T, w *testkit.World, names ...string) {
	t.Helper()
	for i, n := range names {
		must(t, os.WriteFile(filepath.Join(w.Bucket, "old_db_"+n+".zip"), []byte(strings.Repeat("x", (i+1)*1000)), 0o600))
	}
}

func TestBackupListShowsEveryKind(t *testing.T) {
	u := shopUI(t)
	setJob(t, u.m, "shop", func(j *config.Job) { j.V1Prefix = "old" })
	good := backup(t, u, "shop")
	must(t, u.m.Eng.Pin(context.Background(), "shop", good.ID, true))
	must(t, os.Remove(archiveOf(u.w, backup(t, u, "shop").ID)))
	u.w.DB.Fail["dump shop"] = errors.New("broken \x1b[2Jtable")
	backup(t, u, "shop")
	delete(u.w.DB.Fail, "dump shop")
	must(t, os.WriteFile(filepath.Join(filepath.Dir(archiveOf(u.w, good.ID)), "shop_2020-01-02T030405Z_abcdef"+manifest.ArchiveExt), []byte("half"), 0o600))
	oldZips(t, u.w, "2019-01-02_030405")
	u.press("enter").wait("✓ complete", "! partial", "✗ broken: archive missing", "pinned", "incomplete upload", "v1", "every day at 02:00")
	u.press("enter").wait("db/shop", "see the log on the server", "Files").press("esc").wait("incomplete upload")
	u.press("end", "enter").wait("made by Snapback 1")
}

func TestJobStorageError(t *testing.T) {
	u := shopUI(t)
	backup(t, u, "shop")
	u.w.BreakStorage(errors.New("the bucket cannot be reached"))
	u.press("enter").wait("the bucket cannot be reached", "ctrl+r Read again")
	u.w.FixStorage()
	u.press("ctrl+r").wait("✓ complete")
}

func TestEmptyJob(t *testing.T) {
	shopUI(t).press("enter").wait("No backups yet").press("space", "v", "d", "enter").wait("No backups yet").press("b").wait("✓ complete backup").press("enter").wait("✓ complete")
}

func TestPinKeepsCursor(t *testing.T) {
	u := shopUI(t)
	for range 3 {
		backup(t, u, "shop")
	}
	u.press("enter").wait("3 backups").press("down").press("space").wait("pinned")
	if l := u.line("▸"); !strings.Contains(l, "pinned") {
		t.Errorf("the cursor is on %q", l)
	}
	u.press("space").gone("pinned")
}

func TestVerifyDamagedBackup(t *testing.T) {
	u := shopUI(t)
	file := archiveOf(u.w, backup(t, u, "shop").ID)
	u.press("enter").wait("✓ complete").press("v").wait("is intact").press("enter")
	b, err := os.ReadFile(file)
	must(t, err)
	b[len(b)/2] ^= 1
	must(t, os.WriteFile(file, b, 0o600))
	u.wait("✓ complete").press("v").wait("✗", "SHA-256")
}

func TestDownloadAsksFolder(t *testing.T) {
	u := shopUI(t)
	m := backup(t, u, "shop")
	dir := t.TempDir()
	t.Chdir(dir)
	u.press("enter").wait("✓ complete").press("d").wait("Folder", filepath.Base(dir)).typeText("/new").press("enter")
	u.wait("still encrypted")
	if _, err := os.Stat(filepath.Join(dir, "new", m.Archive)); err != nil {
		t.Error(err)
	}
	if !strings.Contains(strings.Join(strings.Fields(u.screen()), ""), m.Archive) {
		t.Errorf("no path on\n%s", u.screen())
	}
}

func TestDeleteV1(t *testing.T) {
	u := shopUI(t)
	setJob(t, u.m, "shop", func(j *config.Job) { j.V1Prefix = "old" })
	oldZips(t, u.w, "2019-01-01_000000", "2019-01-02_000000", "2019-01-03_000000")
	u.press("enter").wait("v1").press("x").wait("Backups of Snapback 1").press("down", "enter").wait("2019-01-03", "0 of 3 selected")
	u.press("enter").wait("Select with the space key first").press("space", "down", "space").wait("2 of 3 selected").press("enter").wait("Delete 2").press("y").wait("✓ 2 backups of Snapback 1 were deleted")
	left := strings.Join(u.w.Objects(), " ")
	if strings.Count(left, ".zip") != 1 {
		t.Errorf("left: %s", left)
	}
}

func TestRemoveJobKeepsBackups(t *testing.T) {
	u := shopUI(t)
	backup(t, u, "shop")
	before := len(u.w.Objects())
	u.press("enter").wait("✓ complete").press("x").wait("Remove").press("end", "enter").wait("Its backups stay in storage").typeText("shop").press("enter").wait("No jobs yet", "was removed")
	if c, s := u.w.Settings(); len(c.Jobs) != 0 || len(s.Passwords["shop"]) == 0 || len(u.w.Objects()) != before {
		t.Errorf("got %+v, %v", c.Jobs, u.w.Objects())
	}
}

func TestDisableAndEnable(t *testing.T) {
	u := shopUI(t)
	u.press("enter").wait("No backups yet").press("x").wait("Disable").press("enter").wait("is disabled", "No backups yet")
	if u.job("shop").Enabled {
		t.Error("the job is enabled")
	}
	u.press("x").wait("Edit").press("esc", "e").wait("Enable job shop again?").press("y").wait("is enabled")
	if !u.job("shop").Enabled {
		t.Error("the job is disabled")
	}
}

func TestTestJob(t *testing.T) {
	u := shopUI(t)
	u.w.DB.Fail["ping"] = errors.New("no route to db-secret")
	u.press("enter").wait("No backups yet").press("t").wait("✓ destination main", "✗ database server db", "no route").never("Run the first")
}

func TestOtherServersJobIsReadOnly(t *testing.T) {
	w := testkit.New(t)
	m := setUp(t, w)
	_, err := m.Eng.Backup(context.Background(), "shop", engine.BackupOptions{})
	must(t, err)
	at, err := m.Eng.Browse(context.Background(), "main")
	must(t, err)
	u := newUI(t, w, func(e *env) screen { return newJob(e, at[0]) })
	u.wait("✓ complete", at[0].Server, "r Restore", "v Verify").never("b Backup", "p Prune", "Pin", "e Edit", "x More")
	before := u.screen()
	u.press("b", "p", "space", "e", "t", "x")
	if u.screen() != before {
		t.Errorf("a key did something:\n%s", u.screen())
	}
}

func TestDetailsActionsRepeat(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	u := newUI(t, w).wait("shop")
	backup(t, u, "shop")
	u.press("enter").wait("complete").press("enter").wait("Databases")
	for range 2 {
		u.press("r").wait("What should be restored?").press("esc").wait("Databases")
	}
	for range 2 {
		before := w.Store.Count("download")
		u.press("v").wait("is intact")
		if w.Store.Count("download") == before {
			t.Error("the backup was not read again")
		}
		u.press("enter").wait("Databases")
	}
}

func TestLongMessageKeepsRunning(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	u := newUI(t, w).wait("shop")
	backup(t, u, "shop")
	u.press("enter").wait("complete")
	w.BreakStorage(errors.New(strings.Repeat("some words ", 300)))
	u.press("space").wait("some words", "…").press("esc").wait("KEPT")
}
