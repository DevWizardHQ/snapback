package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
)

// twoPlaces is ready with a job whose backups also go to "offsite".
func (w *world) twoPlaces() {
	w.t.Helper()
	w.ready()
	w.ok("destination", "add", "offsite", "--bucket", "far", "--access-key-id", "ID", "--secret-key-file", w.file("s3-secret"))
	w.ok("job", "edit", "shop", "--destination", "main", "--destination", "offsite")
}

func (w *world) job(name string) config.Job {
	c, _ := w.Settings()
	return c.Jobs[name]
}

func TestJobWithCopies(t *testing.T) {
	w := newWorld(t)
	w.twoPlaces()
	if got := w.job("shop").Destinations; !reflect.DeepEqual(got, []string{"main", "offsite"}) {
		t.Fatalf("got %v", got)
	}
	w.ok("backup")
	if n := len(w.FarObjects()); n != 2 {
		t.Errorf("%d files are offsite", n)
	}
	w.DB.Data["shop"] = "newer"
	w.ok("restore", "shop", "--destination", "offsite", "--db", "shop:copy", "--yes")
	if w.DB.Data["copy"] != "shop data" {
		t.Errorf("got %v", w.DB.Data)
	}
	w.FarStore.Hook(failing(errors.New("no such bucket")))
	if r := w.do(nil, "backup"); r.code != 3 || !strings.Contains(r.out, "complete backup") || !strings.Contains(r.err, "offsite") {
		t.Errorf("got %+v", r)
	}
	if r := w.do(nil, "backup", "--all"); r.code != 3 || !strings.Contains(r.err, "no such bucket") {
		t.Errorf("got %+v", r)
	}
	if r := w.do(nil, "job", "edit", "shop", "--destination", "main", "--destination", "nowhere"); r.code == 0 {
		t.Errorf("got %+v", r)
	}
}

func TestRulesForOneCopy(t *testing.T) {
	w := newWorld(t)
	w.twoPlaces()
	main := w.job("shop").Retention
	w.ok("job", "edit", "shop", "--retention-for", "offsite", "--daily", "1", "--last", "1", "--weekly", "0")
	want := main
	want.Daily, want.Last, want.Weekly = 1, 1, 0
	if j := w.job("shop"); j.Retention != main || j.Rules("offsite") != want {
		t.Errorf("got %+v", j)
	}
	w.ok("job", "edit", "shop", "--daily", "9")
	if j := w.job("shop"); j.Retention.Daily != 9 || j.Rules("offsite") != want {
		t.Errorf("got %+v", j)
	}
	w.ok("job", "edit", "shop", "--retention-for", "offsite", "--same-retention")
	if j := w.job("shop"); j.CopyRetention != nil {
		t.Errorf("got %+v", j)
	}
	for _, args := range [][]string{{"--retention-for", "other", "--daily", "1"}, {"--retention-for", "offsite"}, {"--same-retention"}, {"--retention-for", "offsite", "--same-retention", "--daily", "1"}} {
		if r := w.do(nil, append([]string{"job", "edit", "shop"}, args...)...); r.code != 2 {
			t.Errorf("%v: got %+v", args, r)
		}
	}
	w.ok("job", "edit", "shop", "--retention-for", "offsite", "--daily", "1")
	w.ok("job", "edit", "shop", "--destination", "main")
	if j := w.job("shop"); j.CopyRetention != nil || len(j.Destinations) != 1 {
		t.Errorf("got %+v", j)
	}
}

func TestPruneEveryDestination(t *testing.T) {
	w := newWorld(t)
	w.twoPlaces()
	w.ok("backup")
	w.ok("backup")
	w.ok("job", "edit", "shop", "--last", "1", "--daily", "1", "--weekly", "0", "--monthly", "0", "--yearly", "0")
	w.ok("job", "edit", "shop", "--retention-for", "offsite", "--last", "5")
	r := w.ok("prune", "shop", "--dry-run")
	if !strings.Contains(r.out, "main") || !strings.Contains(r.out, "offsite") || strings.Count(r.out, "Keep ") != 2 {
		t.Errorf("got %+v", r)
	}
	if r := w.ok("prune", "shop", "--dry-run", "--destination", "offsite"); strings.Count(r.out, "Keep ") != 1 || !strings.Contains(r.out, "Keep 2") {
		t.Errorf("got %+v", r)
	}
	w.ok("prune", "shop", "--yes")
	if n, far := len(w.Objects()), len(w.FarObjects()); n != 2 || far != 4 {
		t.Errorf("main has %d files, offsite %d", n, far)
	}
}
