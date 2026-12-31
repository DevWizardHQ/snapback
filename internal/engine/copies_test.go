package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

// twoPlaces keeps the backups of the job in main and in offsite.
func twoPlaces(t *testing.T, change ...func(*config.Config, *config.Secrets)) (*env, *memStore) {
	t.Helper()
	x := newEnv(t, append([]func(*config.Config, *config.Secrets){func(c *config.Config, _ *config.Secrets) {
		c.Destinations["offsite"] = config.Destination{Type: "s3", Bucket: "far"}
		jobOf(c, func(j *config.Job) { j.Destinations = []string{"main", "offsite"} })
	}}, change...)...)
	far := &memStore{oplog: &oplog{}, objects: map[string][]byte{}, times: map[string]time.Time{}, fail: map[string]error{}, now: x.store.now}
	x.OpenStorage = func(d config.Destination, _ config.S3Keys) (storage.Store, error) {
		if d.Bucket == "far" {
			return far, nil
		}
		return x.store, nil
	}
	return x, far
}

func (x *env) sameEverywhere(far *memStore) {
	x.t.Helper()
	if !slices.Equal(x.store.names(), far.names()) {
		x.t.Fatalf("main has %v\noffsite has %v", x.store.names(), far.names())
	}
	for n, b := range x.store.objects {
		if string(far.objects[n]) != string(b) {
			x.t.Errorf("%s differs", n)
		}
	}
}

func TestBackupGoesToEveryDestination(t *testing.T) {
	x, far := twoPlaces(t)
	x.backupAt(day(1))
	x.sameEverywhere(far)
	if len(far.objects) != 2 || len(x.sent) != 0 || x.lastRun().FailedCopies != nil {
		t.Errorf("objects %v, sent %v, run %+v", far.names(), x.sent, x.lastRun())
	}
	x.workIsEmpty()
}

func TestFailedCopyIsReportedAndMadeUpFor(t *testing.T) {
	x, far := twoPlaces(t)
	far.fail["upload"] = errors.New("quota is used up")
	x.now = day(1)
	m, err := x.Backup(ctx, "shop", BackupOptions{})
	if !errors.Is(err, ErrCopy) || m.Result != manifest.Complete || !strings.Contains(err.Error(), "offsite: ") {
		t.Fatalf("got %+v, %v", m, err)
	}
	r := x.lastRun()
	if r.Result != manifest.Complete || !strings.Contains(r.FailedCopies["offsite"], "quota is used up") {
		t.Errorf("got %+v", r)
	}
	if !strings.Contains(x.sentStatus("copy failed"), "quota is used up") {
		t.Errorf("sent %v", x.sent)
	}
	must(t, x.Pin(ctx, "shop", m.ID, true))
	delete(far.fail, "upload")
	x.backupAt(day(2))
	x.sameEverywhere(far)
	if n := len(far.objects); n != 5 {
		t.Errorf("offsite has %v", far.names())
	}
	x.log.ops = nil
	x.backupAt(day(3))
	if x.log.has("download") {
		t.Error("what was made up for is fetched again")
	}
	x.workIsEmpty()
}

func TestDestinationThatIsDownFailsOnlyTheCopy(t *testing.T) {
	x, far := twoPlaces(t, keepLast(1))
	x.backupAt(day(1))
	far.fail["check"] = errors.New("no route to host")
	x.now = day(2)
	if _, err := x.Backup(ctx, "shop", BackupOptions{}); !errors.Is(err, ErrCopy) {
		t.Fatalf("got %v", err)
	}
	if len(x.list().Entries) != 1 {
		t.Error("main was not pruned")
	}
	if len(far.objects) != 2 {
		t.Errorf("offsite lost its only backup: %v", far.names())
	}
}

func TestMissedCopyThatNoRuleKeepsIsNotFetched(t *testing.T) {
	x, far := twoPlaces(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) {
			j.Retention = config.Retention{Last: 9}
			j.CopyRetention = map[string]config.Retention{"offsite": {Last: 1}}
		})
	})
	far.fail["upload"] = errors.New("no")
	x.now = day(1)
	_, _ = x.Backup(ctx, "shop", BackupOptions{})
	delete(far.fail, "upload")
	m := x.backupAt(day(2))
	if x.log.has("download") || !slices.Equal(far.names(), []string{shopDir + m.ID + ".json", shopDir + m.Archive}) {
		t.Errorf("offsite has %v, log %v", far.names(), x.log.ops)
	}
}

func TestEveryDestinationHasItsOwnRules(t *testing.T) {
	x, far := twoPlaces(t, keepLast(1), func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.CopyRetention = map[string]config.Retention{"offsite": {Last: 2}} })
	})
	for d := 1; d <= 3; d++ {
		x.backupAt(day(d))
	}
	if len(x.store.objects) != 2 || len(far.objects) != 4 {
		t.Errorf("main %v, offsite %v", x.store.names(), far.names())
	}
	p, err := x.PlanPrune(ctx, Location{Job: "shop", Destination: "offsite"}, &config.Retention{Last: 1})
	must(t, err)
	n, err := x.Prune(ctx, Location{Job: "shop", Destination: "offsite"}, p)
	must(t, err)
	if n != 1 || len(far.objects) != 2 || len(x.store.objects) != 2 {
		t.Errorf("deleted %d; main %v, offsite %v", n, x.store.names(), far.names())
	}
}

func TestPruneLeavesOtherServersAlone(t *testing.T) {
	x := newEnv(t)
	if _, err := x.Prune(ctx, Location{Job: "shop", Destination: "main", Server: "other-1"}, x.plan()); err == nil {
		t.Error("another server's backups may be pruned")
	}
}

func TestPinHoldsInEveryDestination(t *testing.T) {
	x, far := twoPlaces(t)
	m := x.backupAt(day(1))
	must(t, x.Pin(ctx, "shop", m.ID, true))
	x.sameEverywhere(far)
	if len(far.objects) != 3 {
		t.Errorf("offsite has %v", far.names())
	}
	must(t, x.Pin(ctx, "shop", m.ID, false))
	x.sameEverywhere(far)
	for _, n := range []string{m.Archive, m.ID + ".json"} {
		delete(x.store.objects, shopDir+n)
	}
	must(t, x.Pin(ctx, "shop", m.ID, true))
	if len(far.objects) != 3 {
		t.Error("a backup that only offsite has was not pinned")
	}
	if err := x.Pin(ctx, "shop", "shop_2020-01-01_000000_aaaa", true); err == nil {
		t.Error("a missing backup was pinned")
	}
}

func TestInterruptedCopyLeavesAGoodBackup(t *testing.T) {
	x, far := twoPlaces(t)
	stop, cancel := withCancel()
	defer cancel()
	far.corrupt = func(_ string, b []byte) []byte { cancel(); return b[:1] }
	m, err := x.Backup(stop, "shop", BackupOptions{})
	if !errors.Is(err, ErrCopy) || m.Result != manifest.Complete {
		t.Fatalf("got %+v, %v", m, err)
	}
	if len(far.objects) != 0 {
		t.Errorf("offsite keeps %v", far.names())
	}
	far.corrupt = nil
	x.now = x.now.Add(time.Hour)
	_, err = x.Backup(ctx, "shop", BackupOptions{})
	must(t, err)
	x.sameEverywhere(far)
}

func TestChecksLookAtEveryDestination(t *testing.T) {
	x, far := twoPlaces(t)
	far.fail["check"] = errors.New("no route to host")
	for _, c := range x.TestJob(ctx, "shop") {
		if (c.Name == "destination offsite") != (c.Err != nil) {
			t.Errorf("got %+v", c)
		}
	}
}

func TestErrorNamesTheOtherDestinations(t *testing.T) {
	x, _ := twoPlaces(t)
	x.backupAt(day(1))
	x.store.fail["sync"] = errors.New("no route to host")
	if _, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", As: "copy"})); err == nil || !strings.Contains(err.Error(), "offsite") {
		t.Errorf("got %v", err)
	}
	r := x.request(DBTarget{Database: "shop", As: "copy"})
	r.Location.Destination = "offsite"
	_, err := x.Restore(ctx, r)
	must(t, err)
	if x.db.data["copy"] != "shop data" {
		t.Error("the copy was not restored")
	}
}

func TestCopyInTheSamePlaceDeletesNothing(t *testing.T) {
	x, _ := twoPlaces(t, func(c *config.Config, _ *config.Secrets) {
		jobOf(c, func(j *config.Job) { j.CopyRetention = map[string]config.Retention{"offsite": {Last: 1}} })
	})
	x.OpenStorage = func(config.Destination, config.S3Keys) (storage.Store, error) { return x.store, nil }
	for d := 1; d <= 3; d++ {
		x.now = day(d)
		if _, err := x.Backup(ctx, "shop", BackupOptions{}); !errors.Is(err, ErrCopy) || !strings.Contains(err.Error(), "same place") {
			t.Fatalf("got %v", err)
		}
	}
	if len(x.store.objects) != 6 {
		t.Errorf("main has %v", x.store.names())
	}
}
