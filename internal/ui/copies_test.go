package ui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

// twoPlaces has job "shop" whose backups also go to "offsite".
func twoPlaces(t *testing.T) *uiTest {
	t.Helper()
	w := testkit.New(t)
	m := setUp(t, w)
	must(t, m.SaveDestination(context.Background(), "offsite", config.Destination{Type: "s3", Bucket: "far"}, config.S3Keys{AccessKeyID: "ID", SecretAccessKey: "s3-secret"}))
	setJob(t, m, "shop", func(j *config.Job) { j.Destinations = []string{"main", "offsite"} })
	return newUI(t, w).wait("shop")
}

func TestChooseCopies(t *testing.T) {
	u := twoPlaces(t)
	setJob(t, u.m, "shop", func(j *config.Job) { j.Destinations = []string{"main"} })
	part(u, "Destination").wait("Where to?").press("enter").wait("Copies", "offsite").press("space", "enter").wait("main, offsite")
	if got := u.job("shop").Destinations; !reflect.DeepEqual(got, []string{"main", "offsite"}) {
		t.Errorf("got %v", got)
	}
	u.press("enter").wait("Where to?").press("down", "enter").wait("Copies", "main").press("enter").wait("▸ Destination")
	if got := u.job("shop").Destinations; got[0] != "offsite" {
		t.Errorf("got %v", got)
	}
}

func TestFailedCopyIsShown(t *testing.T) {
	u := twoPlaces(t)
	u.w.FarStore.Hook(func(context.Context, string) error { return errors.New("no such bucket") })
	u.press("b").wait("✓ complete backup", "offsite", "no such bucket").press("enter").wait("copy failed", "1 need attention", "copy to offsite: ")
}

func TestLookAtACopy(t *testing.T) {
	u := twoPlaces(t)
	m := backup(t, u, "shop")
	u.press("enter").wait("✓ complete", "o Look in offsite")
	must(t, u.m.Eng.Verify(context.Background(), engine.Location{Job: "shop", Destination: "offsite"}, m.ID))
	calls := u.w.FarStore.Count("list")
	u.press("o").wait("shop › offsite", "✓ complete", "o Look in main")
	if u.w.FarStore.Count("list") == calls {
		t.Error("the other destination was not read")
	}
	u.press("v").wait("is intact").press("enter").wait("o Look in main").press("p").wait("offsite › Prune", "Keep 1")
	u.press("tab", "backspace").typeText("30").press("enter").wait("Save these numbers").press("y").wait("The numbers are saved")
	j := u.job("shop")
	if j.Rules("offsite").Daily != 30 || j.Retention.Daily != config.DefaultRetention().Daily {
		t.Errorf("got %+v", j)
	}
	u.press("esc").wait("o Look in main", "30 daily").press("o").wait("o Look in offsite", "7 daily")
}

func TestEditRulesOfACopy(t *testing.T) {
	u := twoPlaces(t)
	part(u, "Retention of offsite").wait("Newest").press("enter", "backspace").typeText("9").press("enter", "enter", "enter", "enter")
	u.wait("Size limit").press("enter", "enter").wait("9 daily", "n Add")
	j := u.job("shop")
	if j.Rules("offsite").Daily != 9 || j.Retention.Daily != 7 || strings.Join(j.Destinations, " ") != "main offsite" {
		t.Errorf("got %+v", j)
	}
}
