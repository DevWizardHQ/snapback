package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// dirStore keeps a destination in a local folder.
type dirStore struct {
	root string
	fail *error
}

func (d dirStore) at(name string) string       { return filepath.Join(d.root, filepath.FromSlash(name)) }
func (d dirStore) Check(context.Context) error { return *d.fail }
func (d dirStore) Dirs(_ context.Context, dir string) ([]string, error) {
	entries, _ := os.ReadDir(d.at(dir))
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}
func (d dirStore) List(_ context.Context, dir string) ([]storage.Object, error) {
	entries, _ := os.ReadDir(d.at(dir))
	var out []storage.Object
	for _, e := range entries {
		if i, err := e.Info(); err == nil && !e.IsDir() {
			out = append(out, storage.Object{Name: e.Name(), Size: i.Size(), ModTime: i.ModTime()})
		}
	}
	return out, nil
}
func (d dirStore) Stat(_ context.Context, name string) (storage.Object, error) {
	i, err := os.Stat(d.at(name))
	if err != nil {
		return storage.Object{}, storage.ErrNotFound
	}
	return storage.Object{Name: path.Base(name), Size: i.Size()}, nil
}
func copyFile(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o600)
}
func (d dirStore) Upload(_ context.Context, local, name string, _ storage.Progress) error {
	return copyFile(local, d.at(name))
}
func (d dirStore) Download(_ context.Context, name, local string, _ storage.Progress) error {
	return copyFile(d.at(name), local)
}
func (d dirStore) Sync(_ context.Context, dir, pattern, to string) error {
	found, _ := filepath.Glob(filepath.Join(d.at(dir), pattern))
	for _, f := range found {
		if err := copyFile(f, filepath.Join(to, filepath.Base(f))); err != nil {
			return err
		}
	}
	return nil
}
func (d dirStore) Put(_ context.Context, name string, b []byte) error {
	must := os.MkdirAll(filepath.Dir(d.at(name)), 0o700)
	return errors.Join(must, os.WriteFile(d.at(name), b, 0o600))
}
func (d dirStore) Delete(_ context.Context, name string) error { return os.Remove(d.at(name)) }

type fakeDB struct {
	dbdump.Driver
	data map[string]string
	fail map[string]error
}

func (*fakeDB) Settings(context.Context, string, archive.DBMeta) error { return nil }
func (f *fakeDB) Tools() error                                         { return nil }
func (f *fakeDB) Ping(context.Context) error                           { return f.fail["ping"] }
func (f *fakeDB) List(context.Context) ([]string, error) {
	var out []string
	for n := range f.data {
		out = append(out, n)
	}
	return out, nil
}
func (f *fakeDB) Size(context.Context, string) (int64, error) { return 1, nil }
func (f *fakeDB) Inspect(_ context.Context, db string) (archive.DBMeta, error) {
	return archive.DBMeta{Name: db, Type: "mysql"}, nil
}
func (f *fakeDB) Dump(_ context.Context, db string, w io.Writer) error {
	_, err := io.WriteString(w, f.data[db])
	return errors.Join(err, f.fail["dump "+db])
}
func (f *fakeDB) Exists(_ context.Context, db string) (bool, error) {
	_, ok := f.data[db]
	return ok, nil
}
func (f *fakeDB) CanCreate(context.Context, string) (bool, error) { return true, nil }
func (f *fakeDB) MissingRoles(context.Context, archive.DBMeta) ([]string, error) {
	return nil, nil
}
func (f *fakeDB) Create(_ context.Context, db string, _ archive.DBMeta) error {
	f.data[db] = ""
	return nil
}
func (f *fakeDB) Drop(_ context.Context, db string) error { delete(f.data, db); return nil }
func (f *fakeDB) Load(_ context.Context, db string, r io.Reader) error {
	b, err := io.ReadAll(r)
	f.data[db] = string(b)
	return err
}

// fakeRunner stands in for the person's real crontab.
type fakeRunner struct {
	runner.Runner
	crontab string
}

func (f *fakeRunner) Look(string) error { return nil }
func (f *fakeRunner) Run(ctx context.Context, c runner.Cmd) error {
	if c.Name != "crontab" {
		return f.Runner.Run(ctx, c)
	}
	if c.Args[0] == "-l" {
		_, err := io.WriteString(c.Stdout, f.crontab)
		return err
	}
	b, err := io.ReadAll(c.Stdin)
	f.crontab = string(b)
	return err
}

type world struct {
	t       *testing.T
	home    string
	bucket  string
	files   string
	db      *fakeDB
	run     *fakeRunner
	storage error
	tty     bool
}

func newWorld(t *testing.T) *world {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("run as an ordinary user, so that /etc is never touched")
	}
	w := &world{t: t, home: t.TempDir(), bucket: t.TempDir(), files: t.TempDir(),
		db: &fakeDB{data: map[string]string{"shop": "shop data"}, fail: map[string]error{}}, run: &fakeRunner{}}
	t.Setenv("HOME", w.home)
	must(t, os.WriteFile(filepath.Join(w.files, "a.txt"), []byte("hello"), 0o600))
	oldEngine, oldTerminal := newEngine, isTerminal
	t.Cleanup(func() { newEngine, isTerminal = oldEngine, oldTerminal })
	newEngine = func(p paths.Paths) (*engine.Engine, error) {
		e, err := engine.New(p)
		w.run.Runner = e.Runner
		e.Runner = w.run
		e.OpenDB = func(dbdump.Conn) (dbdump.Driver, error) { return w.db, nil }
		e.OpenStorage = func(config.Destination, config.S3Keys) (storage.Store, error) {
			return dirStore{root: w.bucket, fail: &w.storage}, nil
		}
		return e, err
	}
	isTerminal = func(io.Reader) bool { return w.tty }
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

func (w *world) config() (config.Config, config.Secrets) {
	w.t.Helper()
	c, s, _, err := config.NewStore(paths.Resolve(501, w.home)).Load()
	must(w.t, err)
	return c, s
}

// ready has a server name, a destination and an enabled job.
func (w *world) ready() {
	w.t.Helper()
	w.ok("server", "init", "web")
	w.ok("destination", "add", "main", "--bucket", "b", "--access-key-id", "ID", "--secret-key-file", w.file("s3-secret"))
	w.ok("job", "add", "shop", "--type", "mysql", "--user", "bob", "--password-file", w.file("db-secret"), "--database", "shop",
		"--path", w.files, "--schedule", "0 2 * * *", "--backup-password-file", w.file("backup-secret"))
}

func TestExitCodes(t *testing.T) {
	w := newWorld(t)
	w.ready()
	if r := w.do(nil, "backup"); r.code != 0 || !strings.Contains(r.out, "complete") {
		t.Errorf("complete: %+v", r)
	}
	w.db.fail["dump shop"] = errors.New("broken table")
	if r := w.do(nil, "backup", "shop"); r.code != 3 || !strings.Contains(r.err, "broken table") {
		t.Errorf("partial: %+v", r)
	}
	w.storage = errors.New("no bucket")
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
	if _, err := os.Stat(filepath.Join(w.home, ".snapback")); err == nil {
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
	add := []string{"job", "add", "shop", "--path", w.files}
	r := w.do(typed("not it", "still not it", "no"), add...)
	c, s := w.config()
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
	if c, _ := w.config(); !c.Jobs["shop"].Enabled {
		t.Error("not enabled")
	}
	w.checkLogHides(pw)
	w.ok("job", "remove", "shop", "--yes")
	if r := w.do(&answers{next: []func(string) string{lastShown}}, add...); r.code != 0 {
		t.Errorf("got %+v", r)
	}
	if c, _ := w.config(); !c.Jobs["shop"].Enabled {
		t.Error("typing the password back did not enable the job")
	}
}

func (w *world) checkLogHides(secret string) {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.home, ".snapback/logs/snapback.log"))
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
		c, _ := w.config()
		return c.Jobs["shop"].Encryption.Recipient
	}
	remember := func(screen string) string { private = lastShown(screen); return "" }
	r := w.do(&answers{next: []func(string) string{remember, publicKey, publicKey}}, "job", "add", "shop", "--path", w.files, "--encryption", "key")
	c, _ := w.config()
	if c.Jobs["shop"].Enabled || !strings.HasPrefix(private, "AGE-SECRET-KEY-") {
		t.Fatalf("got %+v", r)
	}
	if r := w.do(typed(c.Jobs["shop"].Encryption.Recipient, "", ""), "job", "enable", "shop"); r.code != 1 {
		t.Errorf("the public key was taken as proof: %+v", r)
	}
	if r := w.do(typed(private), "job", "enable", "shop"); r.code != 0 {
		t.Errorf("got %+v", r)
	}
	must(t, filepath.Walk(filepath.Join(w.home, ".snapback"), func(p string, i os.FileInfo, err error) error {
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
	w.ok("job", "add", "two", "--path", w.files, "--public-key", public)
	if c, _ := w.config(); !c.Jobs["two"].Enabled {
		t.Error("an own public key counts as saved")
	}
}

func TestPasswordChangeKeepsOld(t *testing.T) {
	w := newWorld(t)
	w.ready()
	w.ok("job", "edit", "shop", "--backup-password-file", w.file("new-secret"))
	c, s := w.config()
	if !reflect.DeepEqual(s.Passwords["shop"], []string{"new-secret", "backup-secret"}) || !c.Jobs["shop"].Enabled {
		t.Errorf("got %v", s.Passwords)
	}
	w.tty = true
	if r := w.do(typed("x", "x", "x"), "job", "edit", "shop", "--new-password"); r.code != 1 {
		t.Errorf("got %+v", r)
	}
	if _, s := w.config(); len(s.Passwords["shop"]) != 2 {
		t.Error("the password changed without proof")
	}
}

func TestJobEdit(t *testing.T) {
	w := newWorld(t)
	w.ready()
	if !strings.Contains(w.run.crontab, "0 2 * * *") {
		t.Errorf("crontab: %s", w.run.crontab)
	}
	w.ok("job", "edit", "shop", "--schedule", "0 5 * * *", "--daily", "9", "--exclude", "*.log")
	w.ok("job", "edit", "shop", "--source", "old", "--type", "postgresql", "--all-databases", "--password-file", w.file("pg-secret"))
	c, s := w.config()
	j := c.Jobs["shop"]
	if j.Schedule != "0 5 * * *" || j.Retention.Daily != 9 || j.Retention.Weekly != 4 || len(j.Sources) != 3 || j.Sources[0].User != "bob" ||
		!reflect.DeepEqual(j.Sources[1].Exclude, []string{"*.log"}) || !j.Sources[2].All || s.Databases["shop/old"] != "pg-secret" || s.Databases["shop/db"] != "db-secret" {
		t.Errorf("got %+v", j)
	}
	if !strings.Contains(w.run.crontab, "0 5 * * *") || strings.Contains(w.run.crontab, "0 2 * * *") {
		t.Errorf("crontab: %s", w.run.crontab)
	}
	w.ok("job", "edit", "shop", "--remove-source", "old")
	if c, s := w.config(); len(c.Jobs["shop"].Sources) != 2 || s.Databases["shop/old"] != "" {
		t.Error("the source was not removed")
	}
	if r := w.do(nil, "job", "edit", "shop", "--schedule", "often"); r.code == 0 {
		t.Error("accepted a bad schedule")
	}
	w.ok("job", "remove", "shop", "--yes")
	c, s = w.config()
	if len(c.Jobs) != 0 || len(s.Databases) != 0 || len(s.Passwords["shop"]) == 0 || strings.Contains(w.run.crontab, "backup shop") {
		t.Errorf("got %+v, %+v, %s", c.Jobs, s, w.run.crontab)
	}
}

func TestDestinationIsTestedBeforeSaving(t *testing.T) {
	w := newWorld(t)
	w.storage = errors.New("access denied")
	if r := w.do(nil, "destination", "add", "main", "--remote", "r", "--bucket", "b"); r.code != 1 || !strings.Contains(r.err, "access denied") {
		t.Errorf("got %+v", r)
	}
	w.storage = nil
	w.ready()
	if r := w.do(nil, "destination", "remove", "main", "--yes"); r.code != 1 || !strings.Contains(r.err, "shop") {
		t.Errorf("got %+v", r)
	}
}

func (w *world) backedUp() {
	w.t.Helper()
	w.ready()
	w.ok("backup")
	w.db.data["shop"] = "newer data"
}

func TestOverwriteNeedsTypedName(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	restore := []string{"restore", "shop", "--db", "shop"}
	if r := w.do(nil, append(restore, "--yes")...); r.code != 1 || !strings.Contains(r.err, "--overwrite") {
		t.Errorf("got %+v", r)
	}
	w.tty = true
	if r := w.do(typed("sho"), append(restore, "--overwrite")...); r.code != 1 || w.db.data["shop"] != "newer data" {
		t.Errorf("got %+v", r)
	}
	if r := w.do(typed("shop"), append(restore, "--overwrite")...); r.code != 0 || w.db.data["shop"] != "shop data" || !strings.Contains(r.out, "safety_") {
		t.Errorf("got %+v", r)
	}
	w.tty = false
	w.ok("restore", "shop", "--db", "shop:copy", "--files", w.files, "--to", filepath.Join(w.home, "out"), "--yes")
	b, _ := os.ReadFile(filepath.Join(w.home, "out", w.files, "a.txt"))
	if w.db.data["copy"] != "shop data" || string(b) != "hello" {
		t.Errorf("got %v, %q", w.db.data, b)
	}
	w.ok(append(restore, "--overwrite", "--yes")...)
}

func TestNonInteractiveNeverHangs(t *testing.T) {
	w := newWorld(t)
	w.backedUp()
	for want, args := range map[string][]string{
		"--yes":                  {"restore", "shop", "--db", "shop:x"},
		"--backup-password-file": {"job", "add", "x", "--path", w.files},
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
	c, _ := w.config()
	server := c.Server.Name + "-" + c.Server.ID
	w.home = t.TempDir()
	t.Setenv("HOME", w.home)
	w.ok("destination", "add", "old", "--remote", "r", "--bucket", "b")
	if r := w.ok("list", "--all-servers"); !strings.Contains(r.out, server) {
		t.Errorf("got %+v", r)
	}
	w.ok("restore", "shop", "--server", server, "--destination", "old", "--password-file", w.file("backup-secret"),
		"--db", "shop:rescued", "--db-type", "mysql", "--db-user", "root", "--db-password-file", w.file("x"), "--yes")
	if w.db.data["rescued"] != "shop data" {
		t.Errorf("got %v", w.db.data)
	}
	w.ok("server", "adopt", server, "--yes")
	if n, _ := w.config(); n.Server.ID != c.Server.ID {
		t.Errorf("got %+v", n.Server)
	}
}

func TestConfigShowHidesSecrets(t *testing.T) {
	w := newWorld(t)
	w.ready()
	r := w.ok("config", "show")
	for _, s := range []string{"db-secret", "backup-secret", "s3-secret"} {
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
	plain, locked := filepath.Join(w.home, "plain.toml"), filepath.Join(w.home, "locked.age")
	w.ok("config", "export", plain)
	w.ok("config", "export", locked, "--with-secrets", "--password-file", w.file("export-pw"))
	a, err := os.ReadFile(plain)
	must(t, err)
	b, err := os.ReadFile(locked)
	must(t, err)
	st, err := os.Stat(locked)
	must(t, err)
	if strings.Contains(string(a), "secret") || !bytes.HasPrefix(b, []byte("age-encryption.org")) || st.Mode().Perm() != 0o600 {
		t.Errorf("got %s", a)
	}
	c, s := w.config()
	w.home = t.TempDir()
	t.Setenv("HOME", w.home)
	if r := w.do(nil, "config", "import", locked, "--password-file", w.file("wrong")); r.code != 1 {
		t.Errorf("got %+v", r)
	}
	w.ok("config", "import", locked, "--password-file", w.file("export-pw"))
	c2, s2 := w.config()
	if !reflect.DeepEqual(c, c2) || !reflect.DeepEqual(s, s2) {
		t.Errorf("got  %+v\nwant %+v", c2, c)
	}
	if r := w.do(nil, "config", "import", plain); r.code != 2 {
		t.Errorf("replaced settings without asking: %+v", r)
	}
	w.ok("config", "import", plain, "--yes")
	if _, s3 := w.config(); !reflect.DeepEqual(s, s3) {
		t.Error("an import without secrets dropped the saved ones")
	}
}

const v1Cron = "MAILTO=me\n0 4 * * * /usr/local/bin/snapback backup >> /x.log 2>&1\n"

func (w *world) v1(replace ...string) string {
	w.t.Helper()
	b, err := os.ReadFile("../v1/testdata/config.conf")
	must(w.t, err)
	text := strings.NewReplacer(append(replace, `"/etc/my app"`, "", "/var/www/html\"\n", w.files+"\"\n", "db1, db2", "shop",
		"https://hooks.slack.com/services/T/B/X", "")...).Replace(string(b))
	file := filepath.Join(w.home, ".snapback/config.conf")
	must(w.t, os.MkdirAll(filepath.Dir(file), 0o755))
	must(w.t, os.WriteFile(file, []byte(text), 0o644))
	w.run.crontab = v1Cron
	return file
}

func TestImportV1Activate(t *testing.T) {
	w := newWorld(t)
	file := w.v1()
	w.storage = errors.New("no access")
	first := w.do(nil, "import-v1", "--activate")
	if first.code != 1 || w.run.crontab != v1Cron {
		t.Errorf("got %+v, %s", first, w.run.crontab)
	}
	if c, _ := w.config(); c.Jobs["main"].Enabled {
		t.Error("enabled although the test failed")
	}
	w.storage = nil
	r := w.ok("import-v1", "--activate")
	c, s := w.config()
	if j := c.Jobs["main"]; !j.Enabled || j.Schedule != "0 4 * * *" || s.Passwords["main"][0] != "testpass123" || c.Server.Name == "" {
		t.Errorf("got %+v", j)
	}
	if strings.Contains(w.run.crontab, ">>") || !strings.Contains(w.run.crontab, "0 4 * * *") || !strings.HasPrefix(w.run.crontab, "MAILTO=me\n") {
		t.Errorf("crontab:\n%s", w.run.crontab)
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
	if r := w.do(nil, "import-v1", "--activate"); r.code != 2 || w.run.crontab != v1Cron {
		t.Errorf("got %+v", r)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error("v1's settings were moved")
	}
	if _, err := os.Stat(filepath.Join(w.home, ".snapback/config.toml")); err == nil {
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
	r = w.ok("download", "shop", id, w.home)
	if _, err := os.Stat(filepath.Join(w.home, id+".tar.zst.age")); err != nil {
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
	if c, _ := w.config(); c.Jobs["shop"].Schedule != "0 6 * * *" {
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

func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	l := logFile{path: filepath.Join(dir, "snapback.log"), limit: 100}
	for i := range 100 {
		l.write(fmt.Sprintf("line %d", i))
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
		w.do(typed("a", "b", "c"), "job", "add", mode, "--path", w.files, "--encryption", mode)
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
	w.run.crontab = strings.Replace(v1Cron, "0 4 * * *", "0 4 * * 1#2", 1)
	old := w.run.crontab
	w.ok("import-v1")
	if r := w.do(nil, "import-v1", "--activate"); r.code != 1 || !strings.Contains(r.err, "schedule") || w.run.crontab != old {
		t.Errorf("activated without a schedule: %+v\n%s", r, w.run.crontab)
	}
	if r := w.do(nil, "import-v1"); r.code != 1 || !strings.Contains(r.err, "already") {
		t.Errorf("imported again: %+v", r)
	}
	w.ok("job", "edit", "main", "--schedule", "0 4 * * 7", "--host", "db.internal")
	w.ok("import-v1", "--activate")
	c, _ := w.config()
	j := c.Jobs["main"]
	host := ""
	for _, s := range j.Sources {
		host += s.Host
	}
	if !j.Enabled || j.Schedule != "0 4 * * 7" || host != "db.internal" || !strings.Contains(w.run.crontab, "0 4 * * 7") {
		t.Errorf("got %+v\n%s", j, w.run.crontab)
	}
}

func TestOldPasswordsSurviveImports(t *testing.T) {
	w := newWorld(t)
	w.ready()
	locked := filepath.Join(w.home, "locked.age")
	w.ok("config", "export", locked, "--with-secrets", "--password-file", w.file("export-pw"))
	w.ok("job", "edit", "shop", "--backup-password-file", w.file("newer-secret"))
	w.ok("backup")
	w.ok("restore", "shop", "--db", "shop", "--overwrite", "--yes")
	_, before := w.config()
	w.ok("config", "import", locked, "--password-file", w.file("export-pw"), "--yes")
	_, after := w.config()
	if !reflect.DeepEqual(after.Passwords["shop"], []string{"backup-secret", "newer-secret"}) || after.SafetyKey != before.SafetyKey || after.SafetyKey == "" {
		t.Errorf("got %v", after.Passwords)
	}
	w.v1()
	w.ok("import-v1")
	w.ok("job", "edit", "main", "--backup-password-file", w.file("second"))
	w.ok("job", "remove", "main", "--yes")
	w.ok("import-v1")
	if _, s := w.config(); !reflect.DeepEqual(s.Passwords["main"], []string{"testpass123", "second"}) {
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
	must(t, config.NewStore(paths.Resolve(501, w.home)).Update(func(_ *config.Config, s *config.Secrets) error {
		s.Passwords["shop"] = []string{"another"}
		return nil
	}))
	if r := w.do(nil, "restore", "shop", "--db", "shop:copy", "--yes"); r.code != 2 || !strings.Contains(r.err, "--password-file") {
		t.Errorf("got %+v", r)
	}
	w.tty = true
	if r := w.do(typed("backup-secret"), "restore", "shop", "--db", "shop:copy", "--yes"); r.code != 0 {
		t.Errorf("got %+v", r)
	}
}

func TestActivateAfterUnprovenPassword(t *testing.T) {
	w := newWorld(t)
	w.v1()
	w.ok("import-v1")
	must(t, config.NewStore(paths.Resolve(501, w.home)).Update(func(c *config.Config, _ *config.Secrets) error {
		j := c.Jobs["main"]
		j.Encryption.Saved = false
		c.Jobs["main"] = j
		return nil
	}))
	r := w.do(nil, "import-v1", "--activate")
	if r.code != 1 || !strings.Contains(r.err, "job edit main --encryption password") || w.run.crontab != v1Cron {
		t.Fatalf("got %+v", r)
	}
	w.tty = true
	answer := &answers{next: []func(string) string{lastShown}}
	if r := w.do(answer, "job", "edit", "main", "--encryption", "password"); r.code != 0 {
		t.Fatalf("got %+v", r)
	}
	w.ok("import-v1", "--activate")
	if c, _ := w.config(); !c.Jobs["main"].Enabled || w.run.crontab == v1Cron {
		t.Errorf("not activated: %+v", c.Jobs["main"])
	}
}
