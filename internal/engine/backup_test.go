package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/manifest"
)

func TestBackupHappyPath(t *testing.T) {
	x := newEnv(t)
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	must(t, err)
	dir := "web-abc123/shop/"
	up, put := x.log.index("upload "+dir+m.Archive), x.log.index("put "+dir+m.ID+".json")
	if up < 0 || put < up {
		t.Errorf("order: %v", x.log.ops)
	}
	stored, err := manifest.Parse(x.store.objects[dir+m.ID+".json"])
	must(t, err)
	if stored.Result != manifest.Complete || len(stored.Databases) != 2 || len(stored.Files) != 1 || stored.Encryption != "key" ||
		stored.Size != int64(len(x.store.objects[dir+m.Archive])) || stored.Databases[0].Size == 0 {
		t.Errorf("got %+v", stored)
	}
	o, err := crypt.KeyOpener(x.key)
	must(t, err)
	meta, err := archive.ReadMeta(bytes.NewReader(x.store.objects[dir+m.Archive]), o)
	must(t, err)
	if len(meta.Databases) != 2 || meta.Databases[0].Source != "db" || meta.Databases[0].Owner != "owner-of-shop" {
		t.Errorf("got %+v", meta)
	}
	x.workIsEmpty()
	if r := x.lastRun(); r.Result != "complete" || r.ID != m.ID || r.Size != m.Size {
		t.Errorf("got %+v", r)
	}
	if len(x.sent) != 0 {
		t.Errorf("sent %v", x.sent)
	}
}

func TestSuccessNotificationIsOptional(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) { jobOf(c, func(j *config.Job) { j.NotifySuccess = true }) })
	_, err := x.Backup(ctx, "shop", BackupOptions{})
	must(t, err)
	if x.sentStatus("complete") == "" {
		t.Errorf("sent %v", x.sent)
	}
}

func TestOneOfTenDatabasesFails(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) {
			j.Sources = []config.Source{{Name: "db", Type: "mysql", All: true}}
		})
	})
	x.db.data = map[string]string{}
	for i := range 10 {
		x.db.data[fmt.Sprintf("d%d", i)] = "data"
	}
	x.db.fail["dump d4"] = errors.New("table is damaged")
	pruned := false
	x.prune = func(context.Context, config.Config, config.Secrets, Location) (string, error) {
		pruned = true
		return "", nil
	}
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	if !errors.Is(err, ErrPartial) {
		t.Fatalf("got %v", err)
	}
	if m.Result != manifest.Partial || len(m.Databases) != 9 || len(m.Missing) != 1 || m.Missing[0].Name != "d4" || m.Missing[0].Reason != "table is damaged" {
		t.Errorf("got %+v", m)
	}
	if pruned {
		t.Error("pruned after a partial backup")
	}
	if !strings.Contains(x.sentStatus("partial"), "d4") {
		t.Errorf("sent %v", x.sent)
	}
	if x.lastRun().Result != "partial" {
		t.Error("history does not say partial")
	}
}

func TestEverythingFails(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) { jobOf(c, func(j *config.Job) { j.Sources = j.Sources[:1] }) })
	x.db.fail["ping"] = errors.New("connection refused")
	_, err := x.Backup(ctx, "shop", BackupOptions{})
	if err == nil || errors.Is(err, ErrPartial) || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("got %v", err)
	}
	if len(x.store.objects) != 0 || x.log.has("upload") {
		t.Error("something was uploaded")
	}
	if x.lastRun().Result != "failed" || x.sentStatus("failed") == "" {
		t.Errorf("history %+v, sent %v", x.lastRun(), x.sent)
	}
	x.workIsEmpty()
}

func TestMissingFilePathIsPartial(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Sources[1].Paths = append(j.Sources[1].Paths, "/no/such/folder") })
	})
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	if !errors.Is(err, ErrPartial) || len(m.Missing) != 1 || m.Missing[0].Name != "/no/such/folder" || len(m.Files) != 1 {
		t.Errorf("got %+v, %v", m, err)
	}
}

func TestAllDatabasesFindsNone(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.Sources = []config.Source{{Name: "db", Type: "mysql", All: true}} })
	})
	x.db.data = map[string]string{}
	if _, err := x.Backup(ctx, "shop", BackupOptions{}); err == nil || errors.Is(err, ErrPartial) {
		t.Errorf("got %v", err)
	}
	if len(x.store.objects) != 0 {
		t.Error("an empty backup was uploaded")
	}
}

func TestEmptyDumpIsAFailure(t *testing.T) {
	x := newEnv(t)
	x.db.data["blog"] = ""
	if m, err := x.Backup(ctx, "shop", BackupOptions{}); !errors.Is(err, ErrPartial) || len(m.Missing) != 1 {
		t.Errorf("got %+v, %v", m.Missing, err)
	}
}

func TestUploadSizeOrMD5Mismatch(t *testing.T) {
	for name, corrupt := range map[string]func(string, []byte) []byte{
		"size": func(_ string, b []byte) []byte { return b[:len(b)-1] },
		"md5":  func(_ string, b []byte) []byte { b[len(b)-1] ^= 1; return b },
	} {
		x := newEnv(t)
		x.store.corrupt = corrupt
		if _, err := x.Backup(ctx, "shop", BackupOptions{}); err == nil {
			t.Errorf("%s: no error", name)
		}
		if len(x.store.objects) != 0 {
			t.Errorf("%s: left %v", name, x.store.names())
		}
	}
}

func TestManifestUploadFails(t *testing.T) {
	x := newEnv(t)
	x.store.fail["put"] = errors.New("denied")
	if _, err := x.Backup(ctx, "shop", BackupOptions{}); err == nil || errors.Is(err, ErrPartial) {
		t.Errorf("got %v", err)
	}
	if x.lastRun().Result != "failed" || len(x.store.objects) != 1 {
		t.Errorf("got %+v, %v", x.lastRun(), x.store.names())
	}
}

func TestCancelCleansUp(t *testing.T) {
	x := newEnv(t)
	c, cancel := context.WithCancel(ctx)
	x.db.beforeRun = func(_, db string) {
		if db == "blog" {
			cancel()
		}
	}
	if _, err := x.Backup(c, "shop", BackupOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	x.workIsEmpty()
	if len(x.store.objects) != 0 || x.lastRun().Result != "failed" {
		t.Errorf("got %v, %+v", x.store.names(), x.lastRun())
	}
}

func TestNotEnoughDisk(t *testing.T) {
	x := newEnv(t)
	x.db.size = 1 << 60
	_, err := x.Backup(ctx, "shop", BackupOptions{})
	if err == nil || !strings.Contains(err.Error(), x.Paths.Work()) || !strings.Contains(err.Error(), "needs") || !strings.Contains(err.Error(), "free") {
		t.Errorf("got %v", err)
	}
	if x.log.has("dump") {
		t.Error("dumped anyway")
	}
}

func TestDisabledJob(t *testing.T) {
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) { jobOf(c, func(j *config.Job) { j.Enabled = false }) })
	if _, err := x.Backup(ctx, "shop", BackupOptions{}); err == nil || !strings.Contains(err.Error(), "snapback job enable shop") {
		t.Errorf("got %v", err)
	}
	if _, err := x.Backup(ctx, "nope", BackupOptions{}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("got %v", err)
	}
}

func TestPruneFailureKeepsBackupComplete(t *testing.T) {
	x := newEnv(t)
	x.prune = func(context.Context, config.Config, config.Secrets, Location) (string, error) {
		return "", errors.New("prune broke")
	}
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	if err != nil || m.Result != manifest.Complete {
		t.Errorf("got %v, %v", m.Result, err)
	}
	if !strings.Contains(x.sentStatus("warning"), "prune broke") || x.lastRun().Result != "complete" {
		t.Errorf("sent %v", x.sent)
	}
}

func TestIdentityChangedSkipsPrune(t *testing.T) {
	old := machineID
	machineID = func() string { return "this-machine" }
	defer func() { machineID = old }()
	x := newEnv(t, func(c *config.Config, _ *config.Secrets) { c.Server.MachineID = "other-machine" })
	pruned := false
	x.prune = func(context.Context, config.Config, config.Secrets, Location) (string, error) {
		pruned = true
		return "", nil
	}
	_, err := x.Backup(ctx, "shop", BackupOptions{})
	must(t, err)
	if pruned || !strings.Contains(x.sentStatus("warning"), "snapback server") {
		t.Errorf("pruned %v, sent %v", pruned, x.sent)
	}
}

func TestErrorsAreRedacted(t *testing.T) {
	x := newEnv(t)
	x.db.fail["dump blog"] = fmt.Errorf("access denied with %s", dbPassword)
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	history, readErr := os.ReadFile(filepath.Join(x.Paths.StateDir, "history.jsonl"))
	must(t, readErr)
	text := fmt.Sprint(m, err, x.sent, string(history), string(x.store.objects["web-abc123/shop/"+m.ID+".json"]))
	if strings.Contains(text, dbPassword) || !strings.Contains(text, "access denied with ***") {
		t.Errorf("got %s", text)
	}
}

func TestOnlyDatabasesIsMarkedPartial(t *testing.T) {
	x := newEnv(t)
	m, err := x.Backup(ctx, "shop", BackupOptions{Only: "db"})
	must(t, err)
	if m.Result != manifest.Partial || len(m.Files) != 0 || len(m.Databases) != 2 || len(m.Missing) != 1 || m.Missing[0].Source != "www" {
		t.Errorf("got %+v", m)
	}
	if len(x.sent) != 0 {
		t.Errorf("sent %v", x.sent)
	}
	if _, err := x.Backup(ctx, "shop", BackupOptions{Only: "nonsense"}); err == nil {
		t.Error("no error")
	}
}

func TestWorkFolderIsNotBackedUp(t *testing.T) {
	x := newEnv(t)
	x.change(func(c *config.Config, _ *config.Secrets) { c.WorkDir = filepath.Join(x.files, "work") })
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	must(t, err)
	o, err := crypt.KeyOpener(x.key)
	must(t, err)
	out := t.TempDir()
	_, err = archive.Read(ctx, bytes.NewReader(x.store.objects["web-abc123/shop/"+m.Archive]), o, archive.Extract{Files: []string{x.files}, Dir: out})
	must(t, err)
	if found, _ := filepath.Glob(filepath.Join(out, x.files, "work", "*")); len(found) != 0 {
		t.Errorf("found %v", found)
	}
}

func TestJobChecks(t *testing.T) {
	x := newEnv(t)
	x.db.fail["ping"] = errors.New("connection refused")
	got := map[bool]int{}
	for _, c := range x.TestJob(ctx, "shop") {
		got[c.Err == nil]++
	}
	if got[false] != 1 || got[true] < 2 {
		t.Errorf("got %+v", x.TestJob(ctx, "shop"))
	}
}

func TestManifestHidesDeepPaths(t *testing.T) {
	x := newEnv(t)
	deep := filepath.Join(x.files, "clients/secret-name")
	must(t, os.MkdirAll(filepath.Dir(deep), 0o755))
	must(t, os.WriteFile(deep, []byte("x"), 0o000))
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	if len(m.Warnings)+len(m.Missing) == 0 {
		t.Fatalf("an unreadable file was not reported: %v", err)
	}
	for name, b := range x.store.objects {
		if strings.HasSuffix(name, ".json") && strings.Contains(string(b), "secret-name") {
			t.Errorf("%s shows %s", name, b)
		}
	}
}
