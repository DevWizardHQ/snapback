package ui

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

// tenDays makes a job with one backup on each of the last ten days.
func tenDays(t *testing.T) *uiTest {
	t.Helper()
	w := testkit.New(t)
	m := setUp(t, w)
	setJob(t, m, "shop", func(j *config.Job) { j.Retention = config.Retention{Last: 1, Daily: 20} })
	u := newUI(t, w).wait("shop")
	for i := range 10 {
		at := time.Now().AddDate(0, 0, i-9)
		u.m.Eng.Now = func() time.Time { return at }
		backup(t, u, "shop")
	}
	u.m.Eng.Now = time.Now
	setJob(t, m, "shop", func(j *config.Job) { j.Retention.Daily = 7 })
	return u.press("p").wait("Keep 7", "Delete 3")
}

func archives(u *uiTest) (n int) {
	for _, o := range u.w.Objects() {
		if strings.HasSuffix(o, ".age") {
			n++
		}
	}
	return n
}

func TestPrunePreviewFollowsNumbers(t *testing.T) {
	u := tenDays(t)
	listed := u.w.Store.Count("list")
	u.wait("KEEP", "last, daily", "DELETE", "no rule keeps it").press("tab", "backspace").typeText("1").wait("Keep 1", "Delete 9")
	u.press("+", "+").wait("Keep 3", "Delete 7").press("-").wait("Keep 2", "Delete 8")
	if n := u.w.Store.Count("list"); n != listed {
		t.Errorf("storage was listed %d times more", n-listed)
	}
	u.press("down", "down").wait("▸ DELETE")
}

func TestPruneDeletesOnlyWhatWasShown(t *testing.T) {
	u := tenDays(t)
	u.press("enter").wait("Delete 3 backups").press("y").wait("✓ 3 backups were deleted")
	if n := archives(u); n != 7 {
		t.Errorf("%d are left", n)
	}
	u.press("enter").wait("Nothing to delete")
}

func TestPruneAllZeros(t *testing.T) {
	u := tenDays(t)
	u.press("backspace").typeText("0").press("tab", "backspace").typeText("0").wait("would keep nothing").press("enter").never("Delete 1", "enter Prune")
	if n := archives(u); n != 10 {
		t.Errorf("%d are left", n)
	}
}

func TestPruneSavesNumbers(t *testing.T) {
	for answer, want := range map[string]int{"s": 2, "o": 7} {
		u := tenDays(t)
		u.press("tab", "backspace").typeText("2").wait("Delete 8").press("enter").wait("The numbers were changed", "s Prune and save the numbers", "o Prune once with them")
		u.press(answer).wait("Delete 8 backups").press("y").wait("✓ 8 backups were deleted")
		if got := u.job("shop").Retention.Daily; got != want || archives(u) != 2 {
			t.Errorf("%s: daily is %d, %d backups", answer, got, archives(u))
		}
	}
}

func TestPruneSavesNumbersWithoutDeleting(t *testing.T) {
	u := tenDays(t)
	u.press("tab", "backspace").typeText("30").wait("Nothing to delete").press("enter").wait("Save these numbers").press("y").wait("saved")
	if got := u.job("shop").Retention.Daily; got != 30 || archives(u) != 10 {
		t.Errorf("daily is %d, %d backups", got, archives(u))
	}
}

func TestPruneOverLimit(t *testing.T) {
	u := shopUI(t)
	noise := make([]byte, 2<<20)
	_, _ = rand.Read(noise)
	must(t, os.WriteFile(filepath.Join(u.w.Files, "noise"), noise, 0o600))
	backup(t, u, "shop")
	u.press("p").wait("Keep 1").press("shift+tab").typeText(".0009").wait("still 1.0 MB over the size limit")
	u.press("esc").wait("not saved").press("y").wait("KEPT")
}

func TestPruneRefusedOnCopiedServer(t *testing.T) {
	w := testkit.New(t)
	m := setUp(t, w)
	if c, _ := w.Settings(); c.Server.MachineID == "" {
		t.Skip("this machine has no ID")
	}
	u := newUI(t, w).wait("shop")
	must(t, m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error { c.Server.MachineID = "other"; return nil }))
	u.press("p").wait("this is another machine than before", "i Server").press("enter").never("Delete 1")
	u.press("i").wait("server")
}
