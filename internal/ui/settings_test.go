package ui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func destinationsUI(t *testing.T) *uiTest {
	t.Helper()
	return shopUI(t).press("s").wait("Destinations").press("enter").wait("main", "n Add")
}

// addS3 fills the form for S3 storage up to its last page.
func addS3(u *uiTest, name, bucket string) *uiTest {
	u.t.Helper()
	u.press("n").wait("Name").typeText(name).press("enter").wait("S3 storage").press("enter")
	u.wait("Cloudflare R2").press("enter").wait("Bucket").typeText(bucket).press("enter").wait("Folder").press("enter").press("enter")
	return u.wait("Access key ID").typeText("KEYID").press("enter").typeText("s3-secret")
}

func TestAddDestination(t *testing.T) {
	u := destinationsUI(t)
	reached, release := blocked(u.w, "check")
	addS3(u, "second", "bucket-2").press("enter")
	<-reached
	u.wait("Testing")
	u.w.FixStorage()
	close(release)
	u.wait("second", "bucket-2", "n Add")
	c, s := u.w.Settings()
	if d := c.Destinations["second"]; d.Type != "s3" || d.Provider != "AWS" || d.Bucket != "bucket-2" || s.S3["second"].SecretAccessKey != "s3-secret" {
		t.Errorf("got %+v, %+v", d, s.S3)
	}
}

func TestBrokenDestinationKeepsInput(t *testing.T) {
	u := destinationsUI(t)
	u.w.BreakStorage(errors.New("access denied"))
	addS3(u, "second", "bucket-2").press("enter").wait("access denied", "KEYID")
	if c, _ := u.w.Settings(); len(c.Destinations) != 1 {
		t.Errorf("got %+v", c.Destinations)
	}
	u.press("esc").wait("bucket-2")
	u.w.FixStorage()
	u.press("enter", "enter", "enter").wait("KEYID").press("enter", "enter").wait("second", "n Add")
}

func TestAddRemote(t *testing.T) {
	u := destinationsUI(t)
	u.press("n").wait("Name").typeText("drive").press("enter").wait("S3 storage").press("down", "enter")
	u.wait("Remote").typeText("mydrive").press("enter").typeText("backups").press("enter", "enter").wait("drive", "n Add")
	if c, _ := u.w.Settings(); c.Destinations["drive"] != (config.Destination{Type: "rclone", Remote: "mydrive", Bucket: "backups"}) {
		t.Errorf("got %+v", c.Destinations["drive"])
	}
}

func TestEditDestinationKeepsSecret(t *testing.T) {
	u := destinationsUI(t)
	u.press("enter").wait("Cloudflare R2").press("enter").wait("Region").press("enter", "enter").typeText("eu-central-1").press("enter")
	u.wait("Access key ID", "leave empty to keep").press("enter", "enter").wait("n Add")
	c, s := u.w.Settings()
	if c.Destinations["main"].Region != "eu-central-1" || s.S3["main"] != (config.S3Keys{AccessKeyID: "ID", SecretAccessKey: "s3-secret"}) {
		t.Errorf("got %+v, %+v", c.Destinations["main"], s.S3)
	}
}

func TestChangedBucketWarns(t *testing.T) {
	u := destinationsUI(t)
	u.press("enter").wait("Cloudflare R2").press("enter").wait("Bucket").typeText("-new").press("enter", "enter", "enter")
	u.wait("its backups will no longer be listed or pruned").press("n").wait("b-new")
	u.press("enter", "enter", "enter").wait("no longer be listed").press("y").wait("Access key ID").press("enter", "enter").wait("n Add")
	if c, _ := u.w.Settings(); c.Destinations["main"].Bucket != "b-new" {
		t.Errorf("got %+v", c.Destinations["main"])
	}
}

func TestRemoveUsedDestination(t *testing.T) {
	u := destinationsUI(t)
	u.press("x").wait("Its backups stay there").press("y").wait("is used by job shop", "main")
	must(t, u.m.RemoveJob(context.Background(), "shop"))
	u.press("x").wait("Its backups stay there").press("y").wait("No destinations yet")
}

func TestAddWebhook(t *testing.T) {
	var sent atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	defer hook.Close()
	u := shopUI(t)
	u.secrets = append(u.secrets, hook.URL)
	u.press("s", "down", "enter").wait("No notifications yet").press("n").wait("Name").typeText("ops").press("enter").wait("Slack")
	u.press("down", "down", "down", "down", "enter").wait("Address").paste(hook.URL+"/token").press("enter").wait("ops", "n Add")
	if _, s := u.w.Settings(); sent.Load() != 1 || s.Webhooks["ops"] != hook.URL+"/token" {
		t.Errorf("%d messages, %+v", sent.Load(), s.Webhooks)
	}
	u.press("x").wait("Remove").press("y").wait("No notifications yet")
}

func TestFormValidates(t *testing.T) {
	u := destinationsUI(t)
	u.press("n").wait("Name").typeText("My Bucket!").press("enter").wait("small letters, numbers and dashes").never("S3 storage")
	for range len("My Bucket!") {
		u.press("backspace")
	}
	u.typeText("main").press("enter").wait("exists already")
	u.typeText("2").press("enter").wait("S3 storage")
}

func TestLeaveChangedForm(t *testing.T) {
	u := destinationsUI(t)
	u.press("n").wait("Name").press("esc").wait("n Add")
	u.press("n").wait("Name").typeText("q").press("esc").wait("Discard the changes?").press("n").wait("Name").press("ctrl+c").wait("Discard the changes?")
	u.press("n", "esc").press("y").wait("n Add")
}

func TestTypeName(t *testing.T) {
	var done atomic.Bool
	u := newUI(t, testkit.New(t), func(e *env) screen {
		return typeName(e, "Replace", "shop will be replaced", "shop", func() tea.Cmd { done.Store(true); return pop() })
	})
	u.wait("shop will be replaced").typeText("sho").press("enter").wait("Type shop to go on")
	if done.Load() {
		t.Error("went on with a wrong name")
	}
	u.typeText("p").press("enter")
	if !done.Load() {
		t.Error("did not go on")
	}
}

func TestStopSlowCheck(t *testing.T) {
	u := destinationsUI(t)
	reached, _ := blocked(u.w, "check")
	addS3(u, "second", "bucket-2").press("enter")
	<-reached
	u.wait("Testing").press("esc").wait("KEYID").never("Testing")
}

func TestLongListInForm(t *testing.T) {
	var picked []string
	u := newUI(t, testkit.New(t), func(e *env) screen {
		var options []huh.Option[string]
		for i := range 60 {
			options = append(options, huh.NewOption(string(rune('A'+i%26))+string(rune('a'+i/26)), string(rune('A'+i%26))+string(rune('a'+i/26))))
		}
		return newForm(e, "Pick", &picked, []page{{fields: func() []huh.Field {
			return []huh.Field{huh.NewMultiSelect[string]().Title("Pick some").Options(options...).Value(&picked)}
		}}}, func() tea.Cmd { return pop() })
	})
	u.wait("Aa").press("end").wait("Hc").press("space").wait("✓")
	u.press("/").typeText("Bb").wait("Bb").press("esc").wait("Bb").never("Discard")
}
