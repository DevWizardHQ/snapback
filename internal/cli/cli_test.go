package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/storage"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

var must = testkit.Must

type world struct {
	*testkit.World
	t   *testing.T
	tty bool
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{World: testkit.New(t), t: t}
	oldEngine, oldTerminal := newEngine, isTerminal
	t.Cleanup(func() { newEngine, isTerminal = oldEngine, oldTerminal })
	newEngine = func(paths.Paths) (*engine.Engine, error) { return w.Engine() }
	isTerminal = func(any) bool { return w.tty }
	return w
}

type result struct {
	code     int
	out, err string
}

func (w *world) do(in io.Reader, args ...string) result {
	w.t.Helper()
	if in == nil {
		in = strings.NewReader("")
	}
	var out, errOut bytes.Buffer
	if a, ok := in.(*answers); ok {
		a.screen = func() string { return out.String() + errOut.String() }
	}
	code := Run(context.Background(), args, in, &out, &errOut)
	return result{code, out.String(), errOut.String()}
}

func (w *world) ok(args ...string) result {
	w.t.Helper()
	r := w.do(nil, args...)
	if r.code != 0 {
		w.t.Fatalf("snapback %s: exit %d\n%s%s", strings.Join(args, " "), r.code, r.out, r.err)
	}
	return r
}

// answers types one line per Read, worked out from what is on the screen.
type answers struct {
	screen func() string
	next   []func(screen string) string
}

func (a *answers) Read(p []byte) (int, error) {
	if len(a.next) == 0 {
		return 0, io.EOF
	}
	line := a.next[0](a.screen()) + "\n"
	a.next = a.next[1:]
	return copy(p, line), nil
}

func typed(lines ...string) *answers {
	a := &answers{}
	for _, l := range lines {
		a.next = append(a.next, func(string) string { return l })
	}
	return a
}

func (w *world) file(text string) string {
	w.t.Helper()
	f, err := os.CreateTemp(w.t.TempDir(), "secret")
	must(w.t, err)
	_, err = f.WriteString(text + "\n")
	must(w.t, err)
	must(w.t, f.Close())
	return f.Name()
}

// ready has a server name, a destination and an enabled job.
func (w *world) ready() {
	w.t.Helper()
	w.ok("server", "init", "web")
	w.ok("destination", "add", "main", "--bucket", "b", "--access-key-id", "ID", "--secret-key-file", w.file("s3-secret"))
	w.ok("job", "add", "shop", "--type", "mysql", "--user", "bob", "--password-file", w.file("db-secret"), "--database", "shop",
		"--path", w.Files, "--schedule", "0 2 * * *", "--backup-password-file", w.file("backup-secret-backup-secret"))
}

func TestExitCodes(t *testing.T) {
	w := newWorld(t)
	w.ready()
	if r := w.do(nil, "backup"); r.code != 0 || !strings.Contains(r.out, "complete") {
		t.Errorf("complete: %+v", r)
	}
	w.DB.Fail["dump shop"] = errors.New("broken table")
	if r := w.do(nil, "backup", "shop"); r.code != 3 || !strings.Contains(r.err, "broken table") {
		t.Errorf("partial: %+v", r)
	}
	w.BreakStorage(errors.New("no bucket"))
	if r := w.do(nil, "backup", "--all"); r.code != 1 || !strings.Contains(r.err, "no bucket") {
		t.Errorf("failed: %+v", r)
	}
	for _, args := range [][]string{{"backup", "--nonsense"}, {"nonsense"}, {"verify", "shop"}, {"backup", "shop", "--all"}} {
		if r := w.do(nil, args...); r.code != 2 {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

func TestHelpAndVersionWithoutConfig(t *testing.T) {
	w := newWorld(t)
	for _, args := range [][]string{{}, {"help"}, {"version"}, {"backup", "--help"}, {"job", "add", "--help"}} {
		if r := w.do(nil, args...); r.code != 0 || r.out == "" {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if _, err := os.Stat(filepath.Join(w.Home, ".snapback")); err == nil {
		t.Error("help made a settings folder")
	}
	export := w.file("version = 2\n[server]\nname = 'web'\nid = 'abc123'")
	for _, args := range [][]string{{"job", "add", "x"}, {"import-v1"}, {"config", "import", export}} {
		if r := w.do(nil, args...); strings.Contains(r.err, "no settings") || strings.Contains(r.err, config.ErrNoConfig.Error()) {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if r := newWorld(t).do(nil, "list"); r.code != 1 || r.err == "" {
		t.Errorf("list: %+v", r)
	}
}

func TestNoSecretFlags(t *testing.T) {
	public := map[string]bool{"access-key-id": true, "public-key": true}
	word := regexp.MustCompile(`password|secret|key|token|url`)
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			safe := public[f.Name] || f.Value.Type() == "bool" || strings.HasSuffix(f.Name, "-file")
			if word.MatchString(f.Name) && !safe {
				t.Errorf("%s --%s takes a secret on the command line", c.CommandPath(), f.Name)
			}
		})
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk((&app{}).root())
}

var shown = regexp.MustCompile(`(?m)^    (\S+)$`)

func lastShown(screen string) string {
	m := shown.FindAllStringSubmatch(screen, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

func TestPasswordJobNeedsProof(t *testing.T) {
	w := newWorld(t)
	w.tty = true
	w.ok("server", "init", "web")
	w.ok("destination", "add", "main", "--remote", "r", "--bucket", "b")
	add := []string{"job", "add", "shop", "--path", w.Files}
	r := w.do(typed("not it", "still not it", "no"), add...)
	c, s := w.Settings()
	if c.Jobs["shop"].Enabled || len(s.Passwords["shop"]) != 1 || !strings.Contains(r.out+r.err, "job enable shop") {
		t.Errorf("enabled without proof: %+v", r)
	}
	if r := w.do(nil, "backup", "shop"); r.code != 1 {
		t.Errorf("a disabled job ran: %+v", r)
	}
	pw := s.Passwords["shop"][0]
	if strings.Count(r.out+r.err, pw) != 1 {
		t.Errorf("password shown %d times", strings.Count(r.out+r.err, pw))
	}
	if r := w.do(typed(pw), "job", "enable", "shop"); r.code != 0 || strings.Contains(r.out+r.err, pw) {
		t.Errorf("got %+v", r)
	}
	w.ok("job", "disable", "shop")
	w.ok("job", "enable", "shop")
	if c, _ := w.Settings(); !c.Jobs["shop"].Enabled {
		t.Error("not enabled")
	}
	w.checkLogHides(pw)
	w.ok("job", "remove", "shop", "--yes")
	if r := w.do(&answers{next: []func(string) string{lastShown}}, add...); r.code != 0 {
		t.Errorf("got %+v", r)
	}
	if c, _ := w.Settings(); !c.Jobs["shop"].Enabled {
		t.Error("typing the password back did not enable the job")
	}
}

func (w *world) checkLogHides(secret string) {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.Home, ".snapback/logs/snapback.log"))
	must(w.t, err)
	if len(b) == 0 || strings.Contains(string(b), secret) {
		w.t.Errorf("log is empty or shows a secret:\n%s", b)
	}
}

func TestKeyJobNeedsProof(t *testing.T) {
	w := newWorld(t)
	w.tty = true
	w.ok("server", "init", "web")
	w.ok("destination", "add", "main", "--remote", "r", "--bucket", "b")
	private := ""
	publicKey := func(string) string {
		c, _ := w.Settings()
		return c.Jobs["shop"].Encryption.Recipient
	}
	remember := func(screen string) string { private = lastShown(screen); return "" }
	r := w.do(&answers{next: []func(string) string{remember, publicKey, publicKey}}, "job", "add", "shop", "--path", w.Files, "--encryption", "key")
	c, _ := w.Settings()
	if c.Jobs["shop"].Enabled || !strings.HasPrefix(private, "AGE-SECRET-KEY-") {
		t.Fatalf("got %+v", r)
	}
	if r := w.do(typed(c.Jobs["shop"].Encryption.Recipient, "", ""), "job", "enable", "shop"); r.code != 1 {
		t.Errorf("the public key was taken as proof: %+v", r)
	}
	if r := w.do(typed(private), "job", "enable", "shop"); r.code != 0 {
		t.Errorf("got %+v", r)
	}
	must(t, filepath.Walk(filepath.Join(w.Home, ".snapback"), func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), private) {
				t.Errorf("%s holds the private key", p)
			}
		}
		return err
	}))
	_, public, err := crypt.GenerateKey()
	must(t, err)
	w.tty = false
	w.ok("job", "add", "two", "--path", w.Files, "--public-key", public)
	if c, _ := w.Settings(); !c.Jobs["two"].Enabled {
		t.Error("an own public key counts as saved")
	}
}

func TestPasswordChangeKeepsOld(t *testing.T) {
	w := newWorld(t)
	w.ready()
	w.ok("job", "edit", "shop", "--backup-password-file", w.file("newone-secret-newone-secret"))
	c, s := w.Settings()
	if !reflect.DeepEqual(s.Passwords["shop"], []string{"newone-secret-newone-secret", "backup-secret-backup-secret"}) || !c.Jobs["shop"].Enabled {
		t.Errorf("got %v", s.Passwords)
	}
	w.tty = true
	if r := w.do(typed("x", "x", "x"), "job", "edit", "shop", "--new-password"); r.code != 1 {
		t.Errorf("got %+v", r)
	}
	if _, s := w.Settings(); len(s.Passwords["shop"]) != 2 {
		t.Error("the password changed without proof")
	}
}

func TestJobEdit(t *testing.T) {
	w := newWorld(t)
	w.ready()
	if !strings.Contains(w.Run.Crontab, "0 2 * * *") {
		t.Errorf("crontab: %s", w.Run.Crontab)
	}
	w.ok("job", "edit", "shop", "--schedule", "0 5 * * *", "--daily", "9", "--exclude", "*.log")
	w.ok("job", "edit", "shop", "--source", "old", "--type", "postgresql", "--all-databases", "--password-file", w.file("pg-secret"))
	c, s := w.Settings()
	j := c.Jobs["shop"]
	if j.Schedule != "0 5 * * *" || j.Retention.Daily != 9 || j.Retention.Weekly != 4 || len(j.Sources) != 3 || j.Sources[0].User != "bob" ||
		!reflect.DeepEqual(j.Sources[1].Exclude, []string{"*.log"}) || !j.Sources[2].All || s.Databases["shop/old"] != "pg-secret" || s.Databases["shop/db"] != "db-secret" {
		t.Errorf("got %+v", j)
	}
	if !strings.Contains(w.Run.Crontab, "0 5 * * *") || strings.Contains(w.Run.Crontab, "0 2 * * *") {
		t.Errorf("crontab: %s", w.Run.Crontab)
	}
	w.ok("job", "edit", "shop", "--remove-source", "old")
	if c, s := w.Settings(); len(c.Jobs["shop"].Sources) != 2 || s.Databases["shop/old"] != "" {
		t.Error("the source was not removed")
	}
	if r := w.do(nil, "job", "edit", "shop", "--schedule", "often"); r.code == 0 {
		t.Error("accepted a bad schedule")
	}
	w.ok("job", "remove", "shop", "--yes")
	c, s = w.Settings()
	if len(c.Jobs) != 0 || len(s.Databases) != 0 || len(s.Passwords["shop"]) == 0 || strings.Contains(w.Run.Crontab, "backup shop") {
		t.Errorf("got %+v, %+v, %s", c.Jobs, s, w.Run.Crontab)
	}
}

func TestDestinationIsTestedBeforeSaving(t *testing.T) {
	w := newWorld(t)
	w.BreakStorage(errors.New("access denied"))
	if r := w.do(nil, "destination", "add", "main", "--remote", "r", "--bucket", "b"); r.code != 1 || !strings.Contains(r.err, "access denied") {
		t.Errorf("got %+v", r)
	}
	w.FixStorage()
	w.ready()
	if r := w.do(nil, "destination", "remove", "main", "--yes"); r.code != 1 || !strings.Contains(r.err, "shop") {
		t.Errorf("got %+v", r)
	}
}

func failing(err error) func(context.Context, string) error {
	return func(context.Context, string) error { return err }
}

func (w *world) backedUp() {
	w.t.Helper()
	w.ready()
	w.ok("backup")
	w.DB.Data["shop"] = "newer data"
}

func TestOverwriteNeedsTypedName(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	restore := []string{"restore", "shop", "--db", "shop"}
	if r := w.do(nil, append(restore, "--yes")...); r.code != 1 || !strings.Contains(r.err, "--overwrite") {
		t.Errorf("got %+v", r)
	}
	w.tty = true
	if r := w.do(typed("sho"), append(restore, "--overwrite")...); r.code != 1 || w.DB.Data["shop"] != "newer data" {
		t.Errorf("got %+v", r)
	}
	if r := w.do(typed("shop"), append(restore, "--overwrite")...); r.code != 0 || w.DB.Data["shop"] != "shop data" || !strings.Contains(r.out, "safety_") {
		t.Errorf("got %+v", r)
	}
	w.tty = false
	w.ok("restore", "shop", "--db", "shop:copy", "--files", w.Files, "--to", filepath.Join(w.Home, "out"), "--yes")
	b, _ := os.ReadFile(filepath.Join(w.Home, "out", w.Files, "a.txt"))
	if w.DB.Data["copy"] != "shop data" || string(b) != "hello" {
		t.Errorf("got %v, %q", w.DB.Data, b)
	}
	w.ok(append(restore, "--overwrite", "--yes")...)
}

func TestNonInteractiveNeverHangs(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	for want, args := range map[string][]string{
		"--yes":                  {"restore", "shop", "--db", "shop:x"},
		"--backup-password-file": {"job", "add", "x", "--path", w.Files},
		"--password-file":        {"job", "add", "x", "--type", "mysql", "--database", "shop", "--backup-password-file", w.file("p")},
		"--url-file":             {"notify", "add", "ops", "--type", "slack"},
		"--secret-key-file":      {"destination", "add", "d", "--bucket", "b", "--access-key-id", "x"},
	} {
		if r := w.do(nil, args...); r.code != 2 || !strings.Contains(r.err, want) {
			t.Errorf("%v: %+v", args, r)
		}
	}
	w.ok("job", "edit", "shop", "--last", "1")
	w.ok("job", "edit", "shop", "--daily", "0", "--weekly", "0", "--monthly", "0", "--yearly", "0", "--last", "2")
	w.ok("backup")
	w.ok("job", "edit", "shop", "--last", "1")
	if r := w.do(nil, "prune", "shop"); r.code != 2 || !strings.Contains(r.err, "--yes") {
		t.Errorf("got %+v", r)
	}
	if r := w.ok("prune", "shop", "--dry-run"); !strings.Contains(r.out, "DELETE") {
		t.Errorf("got %+v", r)
	}
	if r := w.ok("prune", "shop", "--yes"); !strings.Contains(r.out, "Deleted 1") {
		t.Errorf("got %+v", r)
	}
}

func TestLostServerRestore(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	c, _ := w.Settings()
	server := c.Server.Name + "-" + c.Server.ID
	w.Home = t.TempDir()
	t.Setenv("HOME", w.Home)
	w.ok("destination", "add", "old", "--remote", "r", "--bucket", "b")
	if r := w.ok("list", "--all-servers"); !strings.Contains(r.out, server) {
		t.Errorf("got %+v", r)
	}
	w.ok("restore", "shop", "--server", server, "--destination", "old", "--password-file", w.file("backup-secret-backup-secret"),
		"--db", "shop:rescued", "--db-type", "mysql", "--db-user", "root", "--db-password-file", w.file("x"), "--yes")
	if w.DB.Data["rescued"] != "shop data" {
		t.Errorf("got %v", w.DB.Data)
	}
	w.ok("server", "adopt", server, "--yes")
	if n, _ := w.Settings(); n.Server.ID != c.Server.ID {
		t.Errorf("got %+v", n.Server)
	}
}

func TestConfigShowHidesSecrets(t *testing.T) {
	w := newWorld(t)
	w.ready()
	r := w.ok("config", "show")
	for _, s := range []string{"db-secret", "backup-secret-backup-secret", "s3-secret"} {
		if strings.Contains(r.out+r.err, s) {
			t.Errorf("shows %s", s)
		}
	}
	if !strings.Contains(r.out, "[jobs.shop]") {
		t.Errorf("got %s", r.out)
	}
}

func TestExportImport(t *testing.T) {
	w := newWorld(t)
	w.ready()
	plain, locked := filepath.Join(w.Home, "plain.toml"), filepath.Join(w.Home, "locked.age")
	w.ok("config", "export", plain)
	w.ok("config", "export", locked, "--with-secrets", "--password-file", w.file("export-secret-export-secret"))
	a, err := os.ReadFile(plain)
	must(t, err)
	b, err := os.ReadFile(locked)
	must(t, err)
	st, err := os.Stat(locked)
	must(t, err)
	if strings.Contains(string(a), "secret") || !bytes.HasPrefix(b, []byte("age-encryption.org")) || st.Mode().Perm() != 0o600 {
		t.Errorf("got %s", a)
	}
	c, s := w.Settings()
	w.Home = t.TempDir()
	t.Setenv("HOME", w.Home)
	if r := w.do(nil, "config", "import", locked, "--password-file", w.file("wrong")); r.code != 1 {
		t.Errorf("got %+v", r)
	}
	w.ok("config", "import", locked, "--password-file", w.file("export-secret-export-secret"))
	c2, s2 := w.Settings()
	for _, c := range []config.Config{c, c2} {
		j := c.Jobs["shop"]
		j.Since = time.Time{}
		c.Jobs["shop"] = j
	}
	if !reflect.DeepEqual(c, c2) || !reflect.DeepEqual(s, s2) {
		t.Errorf("got  %+v\nwant %+v", c2, c)
	}
	if r := w.do(nil, "config", "import", plain); r.code != 2 {
		t.Errorf("replaced settings without asking: %+v", r)
	}
	w.ok("config", "import", plain, "--yes")
	if _, s3 := w.Settings(); !reflect.DeepEqual(s, s3) {
		t.Error("an import without secrets dropped the saved ones")
	}
}

const v1Cron = "MAILTO=me\n0 4 * * * /usr/local/bin/snapback backup >> /x.log 2>&1\n"

func (w *world) v1(replace ...string) string {
	w.t.Helper()
	b, err := os.ReadFile("../v1/testdata/config.conf")
	must(w.t, err)
	text := strings.NewReplacer(append(replace, `"/etc/my app"`, "", "/var/www/html\"\n", w.Files+"\"\n", "db1, db2", "shop",
		"https://hooks.slack.com/services/T/B/X", "")...).Replace(string(b))
	file := filepath.Join(w.Home, ".snapback/config.conf")
	must(w.t, os.MkdirAll(filepath.Dir(file), 0o755))
	must(w.t, os.WriteFile(file, []byte(text), 0o644))
	w.Run.Crontab = v1Cron
	return file
}

func TestImportV1Activate(t *testing.T) {
	w := newWorld(t)
	file := w.v1()
	w.BreakStorage(errors.New("no access"))
	first := w.do(nil, "import-v1", "--activate")
	if first.code != 1 || w.Run.Crontab != v1Cron {
		t.Errorf("got %+v, %s", first, w.Run.Crontab)
	}
	if c, _ := w.Settings(); c.Jobs["main"].Enabled {
		t.Error("enabled although the test failed")
	}
	w.FixStorage()
	r := w.ok("import-v1", "--activate")
	c, s := w.Settings()
	if j := c.Jobs["main"]; !j.Enabled || j.Schedule != "0 4 * * *" || s.Passwords["main"][0] != "testpass123" || c.Server.Name == "" {
		t.Errorf("got %+v", j)
	}
	if strings.Contains(w.Run.Crontab, ">>") || !strings.Contains(w.Run.Crontab, "0 4 * * *") || !strings.HasPrefix(w.Run.Crontab, "MAILTO=me\n") {
		t.Errorf("crontab:\n%s", w.Run.Crontab)
	}
	st, err := os.Stat(file + ".v1")
	must(t, err)
	if _, err := os.Stat(file); err == nil || st.Mode().Perm() != 0o600 {
		t.Error("the old settings are still readable by others")
	}
	if !strings.Contains(first.out+first.err, "change these passwords") || strings.Contains(r.out+r.err, "testpass123") {
		t.Errorf("got %+v", r)
	}
	w.ok("backup")
}

func TestImportV1NeedsPasswordNoTerminal(t *testing.T) {
	w := newWorld(t)
	file := w.v1("ZIP_PASSWORD='testpass123'", "ZIP_PASSWORD=''")
	if r := w.do(nil, "import-v1", "--activate"); r.code != 2 || w.Run.Crontab != v1Cron {
		t.Errorf("got %+v", r)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error("v1's settings were moved")
	}
	if _, err := os.Stat(filepath.Join(w.Home, ".snapback/config.toml")); err == nil {
		t.Error("settings were saved")
	}
}

func TestListJSON(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	r := w.ok("list", "--json")
	var got []struct {
		Job     string
		Backups []struct {
			ID, Result string
			Pinned     bool
		}
	}
	must(t, json.Unmarshal([]byte(r.out), &got))
	if len(got) != 1 || got[0].Job != "shop" || len(got[0].Backups) != 1 || got[0].Backups[0].Result != "complete" || r.err != "" {
		t.Errorf("got %+v", r)
	}
	id := got[0].Backups[0].ID
	w.ok("pin", "shop", id)
	if r := w.ok("list"); !strings.Contains(r.out, "pinned") {
		t.Errorf("got %s", r.out)
	}
	w.ok("unpin", "shop", id)
	w.ok("verify", "shop", id)
	r = w.ok("download", "shop", id, w.Home)
	if _, err := os.Stat(filepath.Join(w.Home, id+".tar.zst.age")); err != nil {
		t.Errorf("%v: %+v", err, r)
	}
}

func TestV1CommandNames(t *testing.T) {
	w := newWorld(t)
	w.ready()
	for _, args := range [][]string{{"backup-db"}, {"backup-files"}, {"cleanup"}, {"cron", "0 6 * * *"}} {
		if r := w.ok(args...); strings.Count(r.err, "v1 command") != 1 {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if c, _ := w.Settings(); c.Jobs["shop"].Schedule != "0 6 * * *" {
		t.Errorf("got %q", c.Jobs["shop"].Schedule)
	}
}

func TestScheduledRunIsQuiet(t *testing.T) {
	w := newWorld(t)
	w.ready()
	if r := w.ok("backup", "shop", "--scheduled"); r.out+r.err != "" {
		t.Errorf("got %+v", r)
	}
	if r := w.ok("logs"); !strings.Contains(r.out, "complete") {
		t.Errorf("got %+v", r)
	}
	w.checkLogHides("db-secret")
}

func TestCommandsAreDocumented(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	must(t, err)
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Hidden || c.Name() == "help" {
			return
		}
		if !c.HasSubCommands() {
			if !strings.Contains(string(b), "`"+c.CommandPath()) {
				t.Errorf("the README does not mention %s", c.CommandPath())
			}
			c.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
				if name := strings.TrimSuffix(f.Name, "-stdin"); f.Name != "help" && !strings.Contains(string(b), "--"+name) {
					t.Errorf("the README does not mention --%s of %s", f.Name, c.CommandPath())
				}
			})
		}
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk((&app{}).root())
}

func TestEditDoesNotReplaceProof(t *testing.T) {
	w := newWorld(t)
	w.tty = true
	w.ok("server", "init", "web")
	w.ok("destination", "add", "main", "--remote", "r", "--bucket", "b")
	for _, mode := range []string{"key", "password"} {
		w.do(typed("a", "b", "c"), "job", "add", mode, "--path", w.Files, "--encryption", mode)
		w.ok("job", "edit", mode, "--daily", "14")
		if r := w.do(typed("a", "b", "c"), "job", "enable", mode); r.code != 1 {
			t.Errorf("%s: enabled without proof after an edit: %+v", mode, r)
		}
		r := w.do(typed("a", "b", "c"), "job", "edit", mode, "--encryption", mode)
		if r.code != 1 || lastShown(r.out+r.err) == "" {
			t.Errorf("%s: asking for the encryption again made no new secret: %+v", mode, r)
		}
		secret := ""
		answer := func(screen string) string { secret = lastShown(screen); return secret }
		if r := w.do(&answers{next: []func(string) string{answer}}, "job", "edit", mode, "--encryption", mode); r.code != 0 {
			t.Errorf("%s: %+v", mode, r)
		}
		w.ok("job", "enable", mode)
	}
}

func TestActivateKeepsEdits(t *testing.T) {
	w := newWorld(t)
	w.v1()
	w.Run.Crontab = strings.Replace(v1Cron, "0 4 * * *", "0 4 * * 1#2", 1)
	old := w.Run.Crontab
	w.ok("import-v1")
	if r := w.do(nil, "import-v1", "--activate"); r.code != 1 || !strings.Contains(r.err, "schedule") || w.Run.Crontab != old {
		t.Errorf("activated without a schedule: %+v\n%s", r, w.Run.Crontab)
	}
	if r := w.do(nil, "import-v1"); r.code != 1 || !strings.Contains(r.err, "already") {
		t.Errorf("imported again: %+v", r)
	}
	w.ok("job", "edit", "main", "--schedule", "0 4 * * 7", "--host", "db.internal")
	w.ok("import-v1", "--activate")
	c, _ := w.Settings()
	j := c.Jobs["main"]
	host := ""
	for _, s := range j.Sources {
		host += s.Host
	}
	if !j.Enabled || j.Schedule != "0 4 * * 7" || host != "db.internal" || !strings.Contains(w.Run.Crontab, "0 4 * * 7") {
		t.Errorf("got %+v\n%s", j, w.Run.Crontab)
	}
}

func TestOldPasswordsSurviveImports(t *testing.T) {
	w := newWorld(t)
	w.ready()
	locked := filepath.Join(w.Home, "locked.age")
	w.ok("config", "export", locked, "--with-secrets", "--password-file", w.file("export-secret-export-secret"))
	w.ok("job", "edit", "shop", "--backup-password-file", w.file("newest-secret-newest-secret"))
	w.ok("backup")
	w.ok("restore", "shop", "--db", "shop", "--overwrite", "--yes")
	_, before := w.Settings()
	w.ok("config", "import", locked, "--password-file", w.file("export-secret-export-secret"), "--yes")
	_, after := w.Settings()
	if !reflect.DeepEqual(after.Passwords["shop"], []string{"backup-secret-backup-secret", "newest-secret-newest-secret"}) || after.SafetyKey != before.SafetyKey || after.SafetyKey == "" {
		t.Errorf("got %v", after.Passwords)
	}
	w.v1()
	w.ok("import-v1")
	w.ok("job", "edit", "main", "--backup-password-file", w.file("second"))
	w.ok("job", "remove", "main", "--yes")
	w.ok("import-v1")
	if _, s := w.Settings(); !reflect.DeepEqual(s.Passwords["main"], []string{"testpass123", "second"}) {
		t.Errorf("got %v", s.Passwords["main"])
	}
}

func TestKeyFileOnStandardInput(t *testing.T) {
	w := newWorld(t)
	w.ready()
	private, public, err := crypt.GenerateKey()
	must(t, err)
	w.ok("job", "edit", "shop", "--public-key", public)
	w.ok("backup")
	in := strings.NewReader("# created: today\n# public key: " + public + "\n" + private + "\n")
	if r := w.do(in, "restore", "shop", "--key-stdin", "--db", "shop:copy", "--yes"); r.code != 0 {
		t.Errorf("got %+v", r)
	}
}

func TestAsksWhenSavedPasswordIsWrong(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	must(t, config.NewStore(paths.Resolve(501, w.Home)).Update(func(_ *config.Config, s *config.Secrets) error {
		s.Passwords["shop"] = []string{"another"}
		return nil
	}))
	if r := w.do(nil, "restore", "shop", "--db", "shop:copy", "--yes"); r.code != 2 || !strings.Contains(r.err, "--password-file") {
		t.Errorf("got %+v", r)
	}
	w.tty = true
	if r := w.do(typed("backup-secret-backup-secret"), "restore", "shop", "--db", "shop:copy", "--yes"); r.code != 0 {
		t.Errorf("got %+v", r)
	}
}

func TestActivateAfterUnprovenPassword(t *testing.T) {
	w := newWorld(t)
	w.v1()
	w.ok("import-v1")
	must(t, config.NewStore(paths.Resolve(501, w.Home)).Update(func(c *config.Config, _ *config.Secrets) error {
		j := c.Jobs["main"]
		j.Encryption.Saved = false
		c.Jobs["main"] = j
		return nil
	}))
	r := w.do(nil, "import-v1", "--activate")
	if r.code != 1 || !strings.Contains(r.err, "job edit main --encryption password") || w.Run.Crontab != v1Cron {
		t.Fatalf("got %+v", r)
	}
	w.tty = true
	answer := &answers{next: []func(string) string{lastShown}}
	if r := w.do(answer, "job", "edit", "main", "--encryption", "password"); r.code != 0 {
		t.Fatalf("got %+v", r)
	}
	w.ok("import-v1", "--activate")
	if c, _ := w.Settings(); !c.Jobs["main"].Enabled || w.Run.Crontab == v1Cron {
		t.Errorf("not activated: %+v", c.Jobs["main"])
	}
}

func TestNoArgumentsOpensUI(t *testing.T) {
	w := newWorld(t)
	old, opened := openUI, 0
	t.Cleanup(func() { openUI = old })
	openUI = func(context.Context, *manage.Manager, io.Reader, io.Writer) error { opened++; return nil }
	t.Setenv("TERM", "xterm")
	if r := w.do(nil); r.code != 0 || opened != 0 || !strings.Contains(r.out, "Usage") {
		t.Errorf("without a terminal: opened %d, %+v", opened, r)
	}
	w.tty = true
	if r := w.do(nil); r.code != 0 || opened != 1 || r.out != "" {
		t.Errorf("in a terminal: opened %d, %+v", opened, r)
	}
	broken := filepath.Join(w.Home, ".snapback", "config.toml")
	must(t, os.MkdirAll(filepath.Dir(broken), 0o700))
	must(t, os.WriteFile(broken, []byte("nonsense"), 0o600))
	if r := w.do(nil); r.code != 1 || opened != 1 || r.err == "" {
		t.Errorf("with broken settings: opened %d, %+v", opened, r)
	}
	must(t, os.Remove(broken))
	t.Setenv("TERM", "dumb")
	if r := w.do(nil); r.code != 0 || opened != 1 || !strings.Contains(r.out, "Usage") {
		t.Errorf("dumb terminal: opened %d, %+v", opened, r)
	}
}

func TestListCleansServerNames(t *testing.T) {
	var out bytes.Buffer
	a := &app{out: &out}
	a.printList([]listed{{Server: "web\x1b[2J", Job: "shop", Backups: []listedBackup{{Broken: "bad\x1b[2J"}},
		Incomplete: []storage.Object{{Name: "half\x1b[2J"}}, V1: []storage.Object{{Name: "old\x1b[2J"}}}})
	if got := out.String(); strings.Contains(got, "\x1b") || strings.Count(got, "·[2J") != 4 {
		t.Errorf("got %q", got)
	}
}

func TestSelfCheck(t *testing.T) {
	w := newWorld(t)
	want := fmt.Sprintf("ok %s %d\n", engine.Version, config.CurrentVersion)
	if r := w.ok("self-check"); r.out != want {
		t.Errorf("no settings: got %q", r.out)
	}
	w.ready()
	before, err := os.ReadFile(w.Paths().Config())
	must(t, err)
	if r := w.ok("self-check"); r.out != want {
		t.Errorf("got %q", r.out)
	}
	if after, _ := os.ReadFile(w.Paths().Config()); !bytes.Equal(before, after) {
		t.Error("the settings changed")
	}
	must(t, os.WriteFile(w.Paths().Config(), append(before, "\n[unknown]\n"...), 0o600))
	if r := w.do(nil, "self-check"); r.code != 1 || !strings.Contains(r.err, "unknown") {
		t.Errorf("got %+v", r)
	}
}

func TestDoctorCommand(t *testing.T) {
	w := newWorld(t)
	w.ready()
	if r := w.do(nil, "doctor"); r.code != 0 || !strings.Contains(r.out, "✓ settings") || !strings.Contains(r.out, "✓ programs") {
		t.Errorf("got %+v", r)
	}
	w.Run.Lack("rclone")
	if r := w.do(nil, "doctor"); r.code != 1 || !strings.Contains(r.out, "✗ rclone: rclone is not installed\n    Fix: ") || !strings.Contains(r.err, "problems: 1") {
		t.Errorf("got %+v", r)
	}
}
