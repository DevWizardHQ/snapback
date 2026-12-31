// Package testkit has the storage, database and crontab stand-ins the tests share.
package testkit

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

func Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Calls records what was asked of a stand-in, and lets a test block or fail it.
type Calls struct {
	mu   sync.Mutex
	log  []string
	hook func(ctx context.Context, call string) error
}

func (c *Calls) Hook(f func(ctx context.Context, call string) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hook = f
}

func (c *Calls) Count(prefix string) (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.log {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func (c *Calls) add(ctx context.Context, call string) error {
	c.mu.Lock()
	c.log = append(c.log, call)
	hook := c.hook
	c.mu.Unlock()
	if hook != nil {
		return hook(ctx, call)
	}
	return nil
}

// DirStore keeps a destination in a local folder.
type DirStore struct {
	Root string
	*Calls
}

func (d DirStore) at(name string) string { return filepath.Join(d.Root, filepath.FromSlash(name)) }

func (d DirStore) Check(ctx context.Context) error { return d.add(ctx, "check") }

func (d DirStore) Dirs(ctx context.Context, dir string) ([]string, error) {
	if err := d.add(ctx, "dirs "+dir); err != nil {
		return nil, err
	}
	entries, _ := os.ReadDir(d.at(dir))
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

func (d DirStore) List(ctx context.Context, dir string) ([]storage.Object, error) {
	if err := d.add(ctx, "list "+dir); err != nil {
		return nil, err
	}
	entries, _ := os.ReadDir(d.at(dir))
	var out []storage.Object
	for _, e := range entries {
		if i, err := e.Info(); err == nil && !e.IsDir() {
			out = append(out, storage.Object{Name: e.Name(), Size: i.Size(), ModTime: i.ModTime()})
		}
	}
	return out, nil
}

func (d DirStore) Stat(ctx context.Context, name string) (storage.Object, error) {
	if err := d.add(ctx, "stat "+name); err != nil {
		return storage.Object{}, err
	}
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

func (d DirStore) Upload(ctx context.Context, local, name string, p storage.Progress) error {
	size := int64(0)
	if st, err := os.Stat(local); err == nil {
		size = st.Size()
	}
	p(size/2, size)
	if err := d.add(ctx, "upload "+name); err != nil {
		return err
	}
	return copyFile(local, d.at(name))
}

func (d DirStore) Download(ctx context.Context, name, local string, _ storage.Progress) error {
	if err := d.add(ctx, "download "+name); err != nil {
		return err
	}
	return copyFile(d.at(name), local)
}

func (d DirStore) Sync(ctx context.Context, dir, pattern, to string) error {
	if err := d.add(ctx, "sync "+dir); err != nil {
		return err
	}
	found, _ := filepath.Glob(filepath.Join(d.at(dir), pattern))
	for _, f := range found {
		if err := copyFile(f, filepath.Join(to, filepath.Base(f))); err != nil {
			return err
		}
	}
	return nil
}

func (d DirStore) Put(ctx context.Context, name string, b []byte) error {
	if err := d.add(ctx, "put "+name); err != nil {
		return err
	}
	return errors.Join(os.MkdirAll(filepath.Dir(d.at(name)), 0o700), os.WriteFile(d.at(name), b, 0o600))
}

func (d DirStore) Delete(ctx context.Context, name string) error {
	if err := d.add(ctx, "delete "+name); err != nil {
		return err
	}
	if err := os.Remove(d.at(name)); err != nil {
		return storage.ErrNotFound
	}
	return nil
}

// FakeDB is a database server. Calls named in Fail return that error, such as "ping" or "dump shop".
type FakeDB struct {
	dbdump.Driver
	Calls
	Data  map[string]string
	Fail  map[string]error
	Roles []string // missing ones
	Admin string   // the only account that may create databases, or empty
	Conn  dbdump.Conn
	Bytes int64
}

func (f *FakeDB) call(ctx context.Context, call string) error {
	return errors.Join(f.add(ctx, call), f.Fail[call])
}

func (*FakeDB) Settings(context.Context, string, archive.DBMeta) error { return nil }
func (f *FakeDB) Tools() error                                         { return f.Fail["tools"] }
func (f *FakeDB) Ping(ctx context.Context) error                       { return f.call(ctx, "ping") }
func (f *FakeDB) List(ctx context.Context) ([]string, error) {
	var out []string
	for n := range f.Data {
		out = append(out, n)
	}
	slices.Sort(out)
	return out, f.call(ctx, "list")
}
func (f *FakeDB) Size(context.Context, string) (int64, error) { return max(f.Bytes, 1), nil }
func (f *FakeDB) Inspect(_ context.Context, db string) (archive.DBMeta, error) {
	return archive.DBMeta{Name: db, Type: cmp.Or(f.Conn.Type, "mysql")}, nil
}
func (f *FakeDB) Tables(context.Context, string) ([]string, error) { return nil, nil }
func (f *FakeDB) Dump(ctx context.Context, db string, w io.Writer) error {
	_, err := io.WriteString(w, f.Data[db])
	return errors.Join(err, f.call(ctx, "dump "+db))
}
func (f *FakeDB) Exists(_ context.Context, db string) (bool, error) {
	_, ok := f.Data[db]
	return ok, nil
}
func (f *FakeDB) CanCreate(context.Context, string) (bool, error) {
	return f.Admin == "" || f.Conn.User == f.Admin, nil
}
func (f *FakeDB) MissingRoles(context.Context, archive.DBMeta) ([]string, error) {
	return f.Roles, nil
}
func (f *FakeDB) CreateRoles(context.Context, []string) error { f.Roles = nil; return nil }
func (f *FakeDB) Create(_ context.Context, db string, _ archive.DBMeta) error {
	f.Data[db] = ""
	return nil
}
func (f *FakeDB) Drop(_ context.Context, db string) error { delete(f.Data, db); return nil }
func (f *FakeDB) Load(ctx context.Context, db string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err = errors.Join(err, f.call(ctx, "load "+db)); err == nil {
		f.Data[db] = string(b)
	}
	return err
}

// Container is what docker tells about one running container.
func Container(name, image string, env ...string) string {
	b, _ := json.Marshal([]any{map[string]any{"Name": "/" + name, "Config": map[string]any{"Image": image, "Env": env}}})
	return string(b)
}

// FakeRunner stands in for the person's real crontab and for missing programs.
type FakeRunner struct {
	runner.Runner
	Crontab string
	mu      sync.Mutex
	missing []string
	Refuse  func(crontab string) bool // makes writing this crontab fail
	Rclone  string                    // its version, when it matters
	Docker  string                    // what docker tells about the running containers, as JSON
}

// Lack sets the programs that are not installed.
func (f *FakeRunner) Lack(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.missing = names
}

func (f *FakeRunner) Look(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if slices.Contains(f.missing, name) {
		return errors.New(name + " is not installed")
	}
	return nil
}

func (f *FakeRunner) Run(ctx context.Context, c runner.Cmd) error {
	if c.Name == "rclone" && slices.Equal(c.Args, []string{"version"}) {
		_, err := fmt.Fprintf(c.Stdout, "rclone v%s\n- os/version: test\n", cmp.Or(f.Rclone, "1.76.1"))
		return err
	}
	if c.Name == "docker" && f.Docker == "" {
		return nil
	}
	if c.Name == "docker" {
		_, err := io.WriteString(c.Stdout, map[bool]string{true: "id\n", false: f.Docker}[c.Args[0] == "ps"])
		return err
	}
	if c.Name != "crontab" {
		return f.Runner.Run(ctx, c)
	}
	if c.Args[0] == "-l" {
		_, err := io.WriteString(c.Stdout, f.Crontab)
		return err
	}
	b, err := io.ReadAll(c.Stdin)
	if f.Refuse != nil && f.Refuse(string(b)) {
		return errors.New("crontab: no access")
	}
	f.Crontab = string(b)
	return err
}

type World struct {
	T                   *testing.T
	Home, Bucket, Files string
	DB                  *FakeDB
	Run                 *FakeRunner
	Store               *Calls
	Far                 string // the folder of any destination whose bucket is "far"
	FarStore            *Calls
}

// New makes an empty home, a bucket, the database "shop" and a folder with a.txt.
func New(t *testing.T) *World {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("run as an ordinary user, so that /etc is never touched")
	}
	w := &World{T: t, Home: t.TempDir(), Bucket: t.TempDir(), Files: t.TempDir(),
		DB: &FakeDB{Data: map[string]string{"shop": "shop data"}, Fail: map[string]error{}}, Run: &FakeRunner{}, Store: &Calls{},
		Far: t.TempDir(), FarStore: &Calls{}}
	t.Setenv("HOME", w.Home)
	w.FixStorage()
	Must(t, os.WriteFile(filepath.Join(w.Files, "a.txt"), []byte("hello"), 0o600))
	return w
}

func (w *World) BreakStorage(err error) {
	w.Store.Hook(func(context.Context, string) error { return err })
}

func (w *World) FixStorage() { w.Store.Hook(nil) }

func (w *World) Paths() paths.Paths { return paths.Resolve(501, w.Home) }

func (w *World) Engine() (*engine.Engine, error) {
	e, err := engine.New(w.Paths())
	if err != nil {
		return nil, err
	}
	w.Run.Runner = e.Runner
	e.Runner = w.Run
	e.OpenDB = func(c dbdump.Conn) (dbdump.Driver, error) { w.DB.Conn = c; return w.DB, nil }
	e.OpenStorage = func(d config.Destination, _ config.S3Keys) (storage.Store, error) {
		if d.Bucket == "far" {
			return DirStore{Root: w.Far, Calls: w.FarStore}, nil
		}
		return DirStore{Root: w.Bucket, Calls: w.Store}, nil
	}
	return e, nil
}

func (w *World) Settings() (config.Config, config.Secrets) {
	w.T.Helper()
	c, s, _, err := config.NewStore(w.Paths()).Load()
	Must(w.T, err)
	return c, s
}

// Objects lists the bucket.
func (w *World) Objects() []string { return w.objects(w.Bucket) }

// FarObjects lists the bucket of the second destination.
func (w *World) FarObjects() []string { return w.objects(w.Far) }

func (w *World) objects(dir string) (out []string) {
	Must(w.T, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return err
	}))
	return out
}
