package schedule

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

func TestRootWithoutCronFolder(t *testing.T) {
	old := cronFile
	defer func() { cronFile = old }()
	cronFile = filepath.Join(t.TempDir(), "cron.d", "snapback")
	r := &crontab{}
	jobs := map[string]config.Job{"shop": {Enabled: true, Schedule: "0 2 * * *"}}
	if err := Install(context.Background(), paths.Paths{Root: true}, jobs, "/b/snapback", r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.content, "0 2 * * * /b/snapback backup shop --scheduled") {
		t.Errorf("crontab:\n%s", r.content)
	}
}

type crontab struct {
	content string
	err     error
	writes  int
}

func (c *crontab) Look(string) error { return nil }
func (c *crontab) Run(_ context.Context, cmd runner.Cmd) error {
	if cmd.Args[0] == "-l" {
		if c.err != nil {
			return c.err
		}
		_, err := io.WriteString(cmd.Stdout, c.content)
		return err
	}
	b, err := io.ReadAll(cmd.Stdin)
	c.content = string(b)
	c.writes++
	return err
}

var jobs = map[string]config.Job{
	"shop":   {Enabled: true, Schedule: "0 2 * * *"},
	"blog":   {Enabled: true, Schedule: "*/30 * * * *"},
	"off":    {Schedule: "0 3 * * *"},
	"manual": {Enabled: true},
}

func TestCronDFile(t *testing.T) {
	old := cronFile
	defer func() { cronFile = old }()
	cronFile = filepath.Join(t.TempDir(), "snapback")
	if err := installFile(jobs, "/usr/local/bin/snapback"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(cronFile)
	text := string(b)
	for spec, want := range map[string]bool{"0 2 * * *": true, "0 3 * * *": false} {
		now := maps.Clone(jobs)
		now["shop"] = config.Job{Enabled: true, Schedule: spec}
		if same, err := Matches(context.Background(), paths.Paths{Root: true}, now, "/usr/local/bin/snapback", nil); err != nil || same != want {
			t.Errorf("%s: %v %v", spec, same, err)
		}
	}
	for _, want := range []string{"0 2 * * * root /usr/local/bin/snapback backup shop --scheduled\n", "*/30 * * * * root", "PATH=", "HOME=/root\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "off") || strings.Contains(text, "manual") {
		t.Error("contains a job that must not run")
	}
	if st, _ := os.Stat(cronFile); st.Mode().Perm() != 0o644 {
		t.Errorf("mode %o", st.Mode().Perm())
	}
	if err := installFile(nil, "/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cronFile); err == nil {
		t.Error("file must go when nothing is scheduled")
	}
}

func TestUserCrontabKeepsOtherLines(t *testing.T) {
	mine := "MAILTO=me\n0 1 * * * /home/a/snapback-notes.sh\n"
	c := &crontab{content: mine}
	for range 2 {
		if err := installCrontab(context.Background(), jobs, "/home/a b/bin/snapback", c); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.HasPrefix(c.content, mine) || strings.Count(c.content, "# BEGIN SNAPBACK") != 1 {
		t.Errorf("got\n%s", c.content)
	}
	if !strings.Contains(c.content, "0 2 * * * '/home/a b/bin/snapback' backup shop --scheduled\n") {
		t.Errorf("got\n%s", c.content)
	}
	if err := installCrontab(context.Background(), nil, "/x", c); err != nil {
		t.Fatal(err)
	}
	if c.content != mine {
		t.Errorf("got %q", c.content)
	}
}

func TestCrontabReadFailureStops(t *testing.T) {
	c := &crontab{err: &runner.ExitError{Code: 1, Stderr: "permission denied"}}
	if err := installCrontab(context.Background(), jobs, "/x", c); err == nil || c.writes != 0 {
		t.Errorf("got %v, %d writes", err, c.writes)
	}
	c = &crontab{err: &runner.ExitError{Code: 1, Stderr: "crontab: no crontab for a"}}
	if err := installCrontab(context.Background(), jobs, "/x", c); err != nil || c.writes != 1 {
		t.Errorf("got %v, %d writes", err, c.writes)
	}
	c = &crontab{err: errors.New("x")}
	if err := installCrontab(context.Background(), jobs, "/x", c); err == nil {
		t.Error("no error")
	}
}

func TestCrontabWithBrokenMarkers(t *testing.T) {
	c := &crontab{content: "# BEGIN SNAPBACK\n0 1 * * * /important\n"}
	if err := installCrontab(context.Background(), jobs, "/x", c); err == nil || c.writes != 0 {
		t.Error("a missing end marker must stop the change")
	}
}

func TestOverdue(t *testing.T) {
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.UTC) }
	for _, tt := range []struct {
		spec      string
		last, now time.Time
		want      bool
	}{
		{"0 2 * * *", at(30, 2, 5), at(31, 1, 0), false},
		{"0 2 * * *", at(30, 2, 5), at(31, 2, 30), false},
		{"0 2 * * *", at(30, 2, 5), at(31, 3, 1), true},
		{"0 2 * * *", at(31, 2, 5), at(31, 12, 0), false},
		{"", at(1, 0, 0), at(31, 0, 0), false},
	} {
		if got := Overdue(tt.spec, tt.last, tt.now); got != tt.want {
			t.Errorf("%+v: got %v", tt, got)
		}
	}
}
