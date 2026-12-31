package manage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

var (
	must = testkit.Must
	s3   = config.Destination{Type: "s3", Bucket: "b"}
	keys = config.S3Keys{AccessKeyID: "ID", SecretAccessKey: "s3-secret"}
)

func newManager(t *testing.T) (*testkit.World, *Manager) {
	t.Helper()
	w := testkit.New(t)
	eng, err := w.Engine()
	must(t, err)
	m, err := New(eng)
	must(t, err)
	m.Binary = "/usr/local/bin/snapback"
	return w, m
}

func wants(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Errorf("got %v, want %q", err, text)
	}
}

func TestDestinationIsTestedBeforeSaving(t *testing.T) {
	w, m := newManager(t)
	ctx := context.Background()
	w.BreakStorage(errors.New("no access"))
	wants(t, m.SaveDestination(ctx, "main", s3, keys), "was not saved")
	if _, _, _, err := m.Settings(); !errors.Is(err, config.ErrNoConfig) {
		t.Errorf("settings were written: %v", err)
	}
	w.FixStorage()
	must(t, m.SaveDestination(ctx, "main", s3, keys))
	if c, s := w.Settings(); c.Destinations["main"] != s3 || s.S3["main"] != keys {
		t.Errorf("got %+v, %+v", c, s)
	}
}

func TestSwitchToRemoteForgetsKeys(t *testing.T) {
	w, m := newManager(t)
	must(t, m.SaveDestination(context.Background(), "main", s3, keys))
	must(t, m.SaveDestination(context.Background(), "main", config.Destination{Type: "rclone", Remote: "r", Bucket: "b"}, config.S3Keys{}))
	if _, s := w.Settings(); len(s.S3) != 0 {
		t.Errorf("got %+v", s.S3)
	}
}

func TestUsedDestinationStays(t *testing.T) {
	w, m := newManager(t)
	ready(t, w, m)
	wants(t, m.RemoveDestination("main"), "is used by job shop")
	wants(t, m.RemoveDestination("other"), "does not exist")
}

func TestChannelIsTestedBeforeSaving(t *testing.T) {
	w, m := newManager(t)
	code := http.StatusInternalServerError
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(code) }))
	defer srv.Close()
	ch := config.Channel{Name: "ops", Type: "webhook"}
	wants(t, m.SaveChannel(context.Background(), ch, srv.URL+"/token"), "nothing was saved")
	code = http.StatusOK
	must(t, m.SaveChannel(context.Background(), ch, srv.URL+"/token"))
	c, s := w.Settings()
	if len(c.Notify) != 1 || s.Webhooks["ops"] != srv.URL+"/token" {
		t.Errorf("got %+v, %+v", c.Notify, s.Webhooks)
	}
	text, err := os.ReadFile(w.Paths().Config())
	must(t, err)
	if strings.Contains(string(text), "token") {
		t.Error("the address is in the settings file")
	}
	must(t, m.RemoveChannel("ops"))
	if c, s := w.Settings(); len(c.Notify)+len(s.Webhooks) != 0 {
		t.Errorf("got %+v, %+v", c.Notify, s.Webhooks)
	}
}

func TestLogTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapback.log")
	l := &Log{path: path, limit: 10 << 20}
	if got, err := l.Tail(200); err != nil || len(got) != 0 {
		t.Errorf("no file: %v, %v", got, err)
	}
	var b strings.Builder
	for i := range 40000 {
		fmt.Fprintf(&b, "%06d a line of the log\n", i)
	}
	must(t, os.WriteFile(path, []byte(b.String()), 0o600))
	got, err := l.Tail(200)
	must(t, err)
	if len(got) != 200 || got[0] != "039800 a line of the log" || got[199] != "039999 a line of the log" {
		t.Errorf("got %d lines, first %q", len(got), got[0])
	}
	if got, _ := l.Tail(1 << 20); !strings.HasSuffix(got[0], " a line of the log") || len(got[0]) != 24 {
		t.Errorf("the first line is cut: %q", got[0])
	}
}

func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	l := &Log{path: filepath.Join(dir, "snapback.log"), limit: 100}
	for i := range 100 {
		l.Write(fmt.Sprintf("line %d", i))
	}
	files, _ := os.ReadDir(dir)
	b, _ := os.ReadFile(l.path)
	if len(files) != 6 || !strings.Contains(string(b), "line 99") {
		t.Errorf("%d files, newest: %s", len(files), b)
	}
	if st, _ := os.Stat(l.path); st.Mode().Perm() != 0o600 {
		t.Error("the log is not private")
	}
}

// ready names the server and adds a destination and an enabled job "shop".
func ready(t *testing.T, w *testkit.World, m *Manager) {
	t.Helper()
	ctx := context.Background()
	_, err := m.SetServer(func(c *config.Config) error { return engine.SetupIdentity(c, "web") })
	must(t, err)
	must(t, m.SaveDestination(ctx, "main", s3, keys))
	ch := shopJob(w)
	ch.Job.Encryption.Saved = true
	must(t, m.SaveJob(ctx, "shop", ch, true))
}
