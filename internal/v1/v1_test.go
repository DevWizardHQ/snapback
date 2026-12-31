package v1

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

var (
	ctx  = context.Background()
	real = runner.New(runner.NewRedactor())
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, replace ...string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/config.conf")
	must(t, err)
	path := filepath.Join(t.TempDir(), "config.conf")
	must(t, os.WriteFile(path, []byte(strings.NewReplacer(replace...).Replace(string(b))), 0o644))
	must(t, os.Chmod(path, 0o644))
	return path
}

func imported(t *testing.T, replace ...string) Imported {
	t.Helper()
	got, err := Import(ctx, fixture(t, replace...), real)
	must(t, err)
	return got
}

func TestImportMapsEverything(t *testing.T) {
	got := imported(t)
	if want := (config.Destination{Type: "rclone", Remote: "s3backup", Bucket: "acme-backups", Path: "Backups/web"}); got.Destination != want {
		t.Errorf("got %+v", got.Destination)
	}
	want := config.Job{
		Destinations: []string{DestinationName}, NotifySuccess: true, V1Prefix: "nightly",
		Encryption: config.Encryption{Mode: "password"},
		Retention:  config.Retention{Last: 3, Daily: 16, Weekly: 8, Monthly: 4, Yearly: 2, KeepAllDays: 7, MaxSizeMB: 5000},
		Sources: []config.Source{
			{Name: "db", Type: "mysql", Host: "localhost", Port: 3307, User: "backup", Databases: []string{"db1", "db2"}},
			{Name: "files", Type: "files", Paths: []string{"/var/www/html", "/etc/my app"}, Exclude: []string{"/var/www/html/vendor", "*.log"}, FollowSymlinks: true},
		},
	}
	if !reflect.DeepEqual(got.Job, want) {
		t.Errorf("got  %+v\nwant %+v", got.Job, want)
	}
	if !reflect.DeepEqual(got.Secrets.Passwords, map[string][]string{JobName: {"testpass123"}}) || got.Secrets.V1Zip[JobName] != "testpass123" || got.NeedsPassword {
		t.Errorf("got %+v", got.Secrets)
	}
	if !reflect.DeepEqual(got.Channel, config.Channel{Name: ChannelName, Type: "slack"}) || got.Secrets.Webhooks[ChannelName] != "https://hooks.slack.com/services/T/B/X" {
		t.Errorf("got %+v", got.Channel)
	}
	c := config.Config{Destinations: map[string]config.Destination{DestinationName: got.Destination}, Jobs: map[string]config.Job{JobName: got.Job}, Notify: []config.Channel{got.Channel}}
	must(t, c.Validate())
}

func TestImportVariants(t *testing.T) {
	if s := imported(t, `"db1, db2"`, `"*"`).Job.Sources[0]; !s.All || len(s.Databases) != 0 {
		t.Errorf("got %+v", s)
	}
	if s := imported(t, `"db1, db2"`, `""`).Job.Sources[0]; !reflect.DeepEqual(s.Databases, []string{"shop"}) {
		t.Errorf("got %+v", s)
	}
	if s := imported(t, `"mysql"`, `"postgres"`, `"3307"`, `""`).Job.Sources[0]; s.Type != "postgresql" || s.Port != 5432 {
		t.Errorf("got %+v", s)
	}
	if s := imported(t, "BACKUP_FILES=true", "BACKUP_FILES=false").Job.Sources; len(s) != 1 || s[0].Name != "db" {
		t.Errorf("got %+v", s)
	}
	for _, change := range [][]string{{`"mysql"`, `"none"`}, {"BACKUP_DATABASE=true", "BACKUP_DATABASE=false"}} {
		if s := imported(t, change...).Job.Sources; len(s) != 1 || s[0].Name != "files" {
			t.Errorf("got %+v", s)
		}
	}
	if c := imported(t, "hooks.slack.com", "discord.com").Channel; c.Type != "discord" {
		t.Errorf("got %+v", c)
	}
	if c := imported(t, "hooks.slack.com", "example.com").Channel; c.Type != "webhook" {
		t.Errorf("got %+v", c)
	}
	if _, err := Import(ctx, fixture(t, "BACKUP_FILES=true", "BACKUP_FILES=false", `"mysql"`, `"none"`), real); err == nil {
		t.Error("nothing to back up, but no error")
	}
}

func TestImportPasswordCharacters(t *testing.T) {
	if got := imported(t).Secrets.Databases[JobName+"/db"]; got != "p$x\"y\\z#1 `id`" {
		t.Errorf("got %q", got)
	}
}

func TestImportWithoutZipPassword(t *testing.T) {
	got := imported(t, "'testpass123'", "''")
	if !got.NeedsPassword || len(got.Secrets.Passwords) != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestImportRefusesUnsafeOwner(t *testing.T) {
	path := fixture(t)
	marker := filepath.Join(t.TempDir(), "ran")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = f.WriteString("\ntouch " + marker + "\n")
	must(t, err)
	must(t, f.Close())
	must(t, os.Chmod(path, 0o646))
	if _, err := Import(ctx, path, real); err == nil || !strings.Contains(err.Error(), "other users can change") {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the file was run")
	}
	if safeOwner(12345, 501) || !safeOwner(0, 501) || !safeOwner(501, 501) {
		t.Error("wrong owner rule")
	}
}

func TestImportRefusesPlaceholders(t *testing.T) {
	for field, change := range map[string][]string{
		"DB_PASSWORD":  {"'p$x\"y\\z#1 `id`'", `"your_password"`},
		"S3_BUCKET":    {"acme-backups", "your-bucket-name"},
		"ZIP_PASSWORD": {"testpass123", "change-this-password"},
	} {
		if _, err := Import(ctx, fixture(t, change...), real); err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("%s: got %v", field, err)
		}
	}
}

func TestImportWarnsToChangePasswords(t *testing.T) {
	if text := strings.Join(imported(t).Warnings, "\n"); !strings.Contains(text, "change these passwords") {
		t.Errorf("got %s", text)
	}
}

func TestImportErrorShowsNoSecret(t *testing.T) {
	_, err := Import(ctx, fixture(t, "VERIFY_UPLOAD=true", "syntax (error"), real)
	if err == nil || strings.Contains(err.Error(), "testpass123") {
		t.Errorf("got %v", err)
	}
}

func TestListZip(t *testing.T) {
	dbs, files, err := List("testdata/full.zip")
	if err != nil || !files || !reflect.DeepEqual(dbs, []string{"my blog", "shop"}) {
		t.Errorf("got %q, %v, %v", dbs, files, err)
	}
	dbs, files, err = List("testdata/db.zip")
	if err != nil || files || len(dbs) != 2 {
		t.Errorf("got %q, %v, %v", dbs, files, err)
	}
}

func TestReadZipEncrypted(t *testing.T) {
	dir := t.TempDir()
	x := archive.Extract{
		Dumps: map[string]string{"/shop": filepath.Join(dir, "shop.sql"), "/my blog": filepath.Join(dir, "blog.sql")},
		Files: []string{"/var/www/html"}, Dir: dir,
	}
	warnings, err := ReadZip(ctx, "testdata/full.zip", "testpass123", x)
	if err != nil || len(warnings) != 0 {
		t.Fatal(warnings, err)
	}
	shop, _ := os.ReadFile(x.Dumps["/shop"])
	blog, _ := os.ReadFile(x.Dumps["/my blog"])
	if len(shop) != 62893 || !strings.HasSuffix(string(shop), "VALUES (2000);\n") || string(blog) != "SELECT 1;\n" {
		t.Errorf("got %d bytes, %q", len(shop), blog)
	}
	www := filepath.Join(dir, "var/www/html")
	for name, want := range map[string]string{"index.html": "hello v1", "hard.html": "hello v1", "link": "hello v1"} {
		if b, _ := os.ReadFile(filepath.Join(www, name)); string(b) != want {
			t.Errorf("%s: got %q", name, b)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(www, "sub/numbers.txt")); len(b) != 13893 {
		t.Errorf("numbers.txt has %d bytes", len(b))
	}
	if to, _ := os.Readlink(filepath.Join(www, "link")); to != "index.html" {
		t.Errorf("link points to %q", to)
	}
}

func TestReadZipHardLinkAlone(t *testing.T) {
	x := archive.Extract{Files: []string{"/var/www/html/index.html"}, Dir: t.TempDir()}
	if _, err := ReadZip(ctx, "testdata/full.zip", "testpass123", x); err == nil || !strings.Contains(err.Error(), "/var/www/html/hard.html") {
		t.Errorf("got %v", err)
	}
}

func TestReadZipWithoutPassword(t *testing.T) {
	out := filepath.Join(t.TempDir(), "x")
	_, err := ReadZip(ctx, "testdata/db.zip", "", archive.Extract{Dumps: map[string]string{"/shop": out}})
	must(t, err)
	if b, _ := os.ReadFile(out); len(b) != 62893 {
		t.Errorf("got %d bytes", len(b))
	}
	if _, err := ReadZip(ctx, "testdata/db.zip", "", archive.Extract{Dumps: map[string]string{"/nope": out}}); err == nil {
		t.Error("a missing database gave no error")
	}
}

func TestReadZipWrongPassword(t *testing.T) {
	if _, err := ReadZip(ctx, "testdata/full.zip", "", archive.Extract{}); !errors.Is(err, ErrPassword) {
		t.Errorf("got %v", err)
	}
	for i := range 300 {
		if _, err := ReadZip(ctx, "testdata/full.zip", "wrong"+strings.Repeat("x", i), archive.Extract{}); !errors.Is(err, ErrPassword) {
			t.Fatalf("password %d: got %v", i, err)
		}
	}
}

func TestReadZipDamaged(t *testing.T) {
	b, err := os.ReadFile("testdata/db.zip")
	must(t, err)
	b[len(b)/2] ^= 0xff
	path := filepath.Join(t.TempDir(), "x.zip")
	must(t, os.WriteFile(path, b, 0o600))
	if _, err := ReadZip(ctx, path, "", archive.Extract{}); err == nil {
		t.Error("no error")
	}
}

type crontab struct{ content string }

func (c *crontab) Look(string) error { return nil }
func (c *crontab) Run(_ context.Context, cmd runner.Cmd) error {
	if cmd.Args[0] == "-l" {
		_, err := io.WriteString(cmd.Stdout, c.content)
		return err
	}
	b, err := io.ReadAll(cmd.Stdin)
	c.content = string(b)
	return err
}

const v1Line = "0 2 * * * /usr/local/bin/snapback backup >> /var/log/snapback.log 2>&1\n"

func TestDetect(t *testing.T) {
	p := paths.Resolve(501, t.TempDir())
	if got, err := Detect(ctx, p, &crontab{content: v1Line}); err != nil || got != nil {
		t.Errorf("got %+v, %v", got, err)
	}
	must(t, p.Ensure())
	must(t, os.WriteFile(filepath.Join(p.ConfigDir, "config.conf"), nil, 0o600))
	got, err := Detect(ctx, p, &crontab{content: "# x\n" + v1Line})
	must(t, err)
	if got == nil || got.Schedule != "0 2 * * *" || got.CronLine != strings.TrimSpace(v1Line) || !got.User {
		t.Errorf("got %+v", got)
	}
	got, err = Detect(ctx, p, &crontab{})
	must(t, err)
	if got == nil || got.CronLine != "" || got.Schedule != "" {
		t.Errorf("got %+v", got)
	}
}

func TestRemoveCronLineOnlyV1(t *testing.T) {
	keep := "MAILTO=me\n5 4 * * * /home/me/copy-snapback-logs.sh\n"
	after := "0 3 * * * '/x/snapback' backup shop --scheduled\n"
	c := &crontab{content: keep + v1Line + after}
	must(t, RemoveCronLine(ctx, Found{CronLine: strings.TrimSpace(v1Line)}, c))
	if c.content != keep+after {
		t.Errorf("got\n%s", c.content)
	}
	must(t, RemoveCronLine(ctx, Found{}, c))
	if c.content != keep+after {
		t.Errorf("got\n%s", c.content)
	}
}
