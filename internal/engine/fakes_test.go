package engine

import (
	"cmp"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/retention"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// oplog is shared by the fakes, so tests can check the order across them.
type oplog struct {
	mu  sync.Mutex
	ops []string
}

func (l *oplog) add(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ops = append(l.ops, fmt.Sprintf(format, a...))
}

func (l *oplog) has(prefix string) bool { return l.index(prefix) >= 0 }

func (l *oplog) index(prefix string) int {
	return slices.IndexFunc(l.ops, func(o string) bool { return strings.HasPrefix(o, prefix) })
}

type memStore struct {
	*oplog
	objects map[string][]byte
	times   map[string]time.Time
	fail    map[string]error
	noMD5   bool
	corrupt func(name string, b []byte) []byte
	now     func() time.Time
}

func (s *memStore) failure(op, name string) error {
	for prefix, err := range s.fail {
		if strings.HasPrefix(op+" "+name, prefix) {
			return err
		}
	}
	return nil
}

func (s *memStore) set(name string, b []byte) {
	s.objects[name], s.times[name] = b, s.now()
}

func (s *memStore) object(name, shown string) storage.Object {
	o := storage.Object{Name: shown, Size: int64(len(s.objects[name])), ModTime: s.times[name]}
	if !s.noMD5 {
		sum := md5.Sum(s.objects[name])
		o.MD5 = hex.EncodeToString(sum[:])
	}
	return o
}

func (s *memStore) names() []string {
	var out []string
	for n := range s.objects {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (s *memStore) Check(context.Context) error { return s.failure("check", "") }

func (s *memStore) Dirs(_ context.Context, dir string) ([]string, error) {
	var out []string
	for _, n := range s.names() {
		rest, ok := strings.CutPrefix(n, strings.TrimSuffix(dir, "/")+"/")
		if dir == "" {
			rest, ok = n, true
		}
		if name, _, deeper := strings.Cut(rest, "/"); ok && deeper && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, s.failure("dirs", dir)
}

func (s *memStore) List(_ context.Context, dir string) ([]storage.Object, error) {
	var out []storage.Object
	for _, n := range s.names() {
		if d := path.Dir(n); d == dir || dir == "" && d == "." {
			out = append(out, s.object(n, path.Base(n)))
		}
	}
	return out, s.failure("list", dir)
}

func (s *memStore) Stat(_ context.Context, name string) (storage.Object, error) {
	if _, ok := s.objects[name]; !ok {
		return storage.Object{}, storage.ErrNotFound
	}
	return s.object(name, path.Base(name)), s.failure("stat", name)
}

func (s *memStore) Upload(ctx context.Context, local, name string, _ storage.Progress) error {
	s.add("upload %s", name)
	if err := errors.Join(ctx.Err(), s.failure("upload", name)); err != nil {
		return err
	}
	b, err := os.ReadFile(local)
	if s.corrupt != nil {
		b = s.corrupt(name, b)
	}
	s.set(name, b)
	return err
}

func (s *memStore) Download(ctx context.Context, name, local string, _ storage.Progress) error {
	s.add("download %s", name)
	if err := errors.Join(ctx.Err(), s.failure("download", name)); err != nil {
		return err
	}
	b, ok := s.objects[name]
	if !ok {
		return storage.ErrNotFound
	}
	return os.WriteFile(local, b, 0o600)
}

func (s *memStore) Sync(_ context.Context, dir, pattern, localDir string) error {
	s.add("sync %s", dir)
	if err := s.failure("sync", dir); err != nil {
		return err
	}
	if err := os.RemoveAll(localDir); err != nil {
		return err
	}
	if err := os.MkdirAll(localDir, 0o700); err != nil {
		return err
	}
	for _, n := range s.names() {
		if ok, _ := path.Match(pattern, path.Base(n)); ok && path.Dir(n) == dir {
			if err := os.WriteFile(filepath.Join(localDir, path.Base(n)), s.objects[n], 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *memStore) Put(ctx context.Context, name string, b []byte) error {
	s.add("put %s", name)
	if err := errors.Join(ctx.Err(), s.failure("put", name)); err != nil {
		return err
	}
	s.set(name, b)
	return nil
}

func (s *memStore) Delete(ctx context.Context, name string) error {
	s.add("delete %s", name)
	if err := errors.Join(ctx.Err(), s.failure("delete", name)); err != nil {
		return err
	}
	if _, ok := s.objects[name]; !ok {
		return storage.ErrNotFound
	}
	delete(s.objects, name)
	return nil
}

type memDB struct {
	*oplog
	data      map[string]string
	fail      map[string]error
	size      int64
	noCreate  bool
	missing   []string
	tables    map[string][]string
	fallback  []string // the tables of every test database
	kind      string
	hidden    []string
	conns     []dbdump.Conn
	beforeRun func(op, db string)
}

func (d *memDB) run(ctx context.Context, op, db string) error {
	d.add("%s %s", op, db)
	if d.beforeRun != nil {
		d.beforeRun(op, db)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.fail[op+" "+db]
}

func (d *memDB) Settings(ctx context.Context, db string, _ archive.DBMeta) error {
	return d.run(ctx, "settings", db)
}
func (d *memDB) Tools() error                   { return d.fail["tools"] }
func (d *memDB) Ping(ctx context.Context) error { return errors.Join(ctx.Err(), d.fail["ping"]) }
func (d *memDB) List(context.Context) ([]string, error) {
	var out []string
	for n := range d.data {
		if !slices.Contains(d.hidden, n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, d.fail["list"]
}
func (d *memDB) Size(context.Context, string) (int64, error) { return d.size, nil }
func (d *memDB) Inspect(_ context.Context, db string) (archive.DBMeta, error) {
	if _, ok := d.data[db]; !ok {
		return archive.DBMeta{}, fmt.Errorf("database %q does not exist", db)
	}
	return archive.DBMeta{Name: db, Type: cmp.Or(d.kind, "mysql"), Charset: "utf8mb4", Owner: "owner-of-" + db}, nil
}
func (d *memDB) Tables(_ context.Context, db string) ([]string, error) {
	if strings.HasPrefix(db, TestPrefix) {
		return d.fallback, nil
	}
	return d.tables[db], nil
}
func (d *memDB) Dump(ctx context.Context, db string, w io.Writer) error {
	if err := d.run(ctx, "dump", db); err != nil {
		return err
	}
	_, err := io.WriteString(w, d.data[db])
	return err
}
func (d *memDB) Exists(_ context.Context, db string) (bool, error) {
	_, ok := d.data[db]
	return ok, d.fail["exists "+db]
}
func (d *memDB) CanCreate(context.Context, string) (bool, error) {
	return !d.noCreate || d.conns[len(d.conns)-1].User == "admin", nil
}
func (d *memDB) MissingRoles(context.Context, archive.DBMeta) ([]string, error) {
	return d.missing, nil
}
func (d *memDB) CreateRoles(ctx context.Context, roles []string) error {
	return d.run(ctx, "roles", strings.Join(roles, ","))
}
func (d *memDB) Create(ctx context.Context, db string, m archive.DBMeta) error {
	if err := d.run(ctx, "create", db); err != nil {
		return err
	}
	if _, ok := d.data[db]; ok {
		return errors.New("exists")
	}
	d.data[db] = ""
	return nil
}
func (d *memDB) Drop(ctx context.Context, db string) error {
	if err := d.run(ctx, "drop", db); err != nil {
		return err
	}
	delete(d.data, db)
	return nil
}
func (d *memDB) Load(ctx context.Context, db string, r io.Reader) error {
	b, _ := io.ReadAll(r)
	d.data[db] = string(b[:len(b)/2])
	if err := d.run(ctx, "load", db); err != nil {
		return err
	}
	if err := d.fail["load "+db+" "+string(b)]; err != nil {
		return err
	}
	d.data[db] = string(b)
	return nil
}

type env struct {
	*Engine
	t     *testing.T
	log   *oplog
	store *memStore
	db    *memDB
	key   string
	files string
	now   time.Time
	sent  []map[string]string
}

const dbPassword = "db-secret-password"

func newEnv(t *testing.T, change ...func(*config.Config, *config.Secrets)) *env {
	t.Helper()
	p := paths.Resolve(501, t.TempDir())
	eng, err := New(p)
	must(t, err)
	x := &env{Engine: eng, t: t, log: &oplog{}, now: time.Date(2026, 6, 1, 2, 0, 0, 0, time.UTC), files: t.TempDir()}
	x.store = &memStore{oplog: x.log, objects: map[string][]byte{}, times: map[string]time.Time{}, fail: map[string]error{},
		now: func() time.Time { return x.now }}
	x.db = &memDB{oplog: x.log, data: map[string]string{"shop": "shop data", "blog": "blog data"}, fail: map[string]error{}}
	eng.Now = func() time.Time { return x.now }
	eng.OpenDB = func(c dbdump.Conn) (dbdump.Driver, error) { x.db.conns = append(x.db.conns, c); return x.db, nil }
	eng.OpenStorage = func(config.Destination, config.S3Keys) (storage.Store, error) { return x.store, nil }
	must(t, os.WriteFile(filepath.Join(x.files, "index.html"), []byte("hello"), 0o644))

	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var m map[string]string
		_ = json.NewDecoder(r.Body).Decode(&m)
		x.sent = append(x.sent, m)
	}))
	t.Cleanup(hook.Close)

	private, public, err := crypt.GenerateKey()
	must(t, err)
	x.key = private
	c := config.Config{
		Server:       config.Server{Name: "web", ID: "abc123"},
		Destinations: map[string]config.Destination{"main": {Type: "s3", Bucket: "b"}},
		Notify:       []config.Channel{{Name: "ops", Type: "webhook"}},
		Jobs: map[string]config.Job{"shop": {
			Enabled: true, Destinations: []string{"main"}, Encryption: config.Encryption{Mode: "key", Recipient: public},
			Retention: config.DefaultRetention(),
			Sources: []config.Source{
				{Name: "db", Type: "mysql", Host: "localhost", User: "bob", Databases: []string{"shop", "blog"}},
				{Name: "www", Type: "files", Paths: []string{x.files}},
			},
		}},
	}
	sec := config.Secrets{Databases: map[string]string{"shop/db": dbPassword}, Webhooks: map[string]string{"ops": hook.URL}}
	for _, f := range change {
		f(&c, &sec)
	}
	must(t, eng.Store.Save(c, sec))
	return x
}

func (x *env) change(f func(*config.Config, *config.Secrets)) {
	x.t.Helper()
	must(x.t, x.Store.Update(func(c *config.Config, s *config.Secrets) error { f(c, s); return nil }))
}

func (x *env) lastRun() state.Run {
	x.t.Helper()
	runs, err := state.Last(x.Paths, "shop", 1)
	must(x.t, err)
	if len(runs) == 0 {
		x.t.Fatal("nothing in history")
	}
	return runs[0]
}

func (x *env) workIsEmpty() {
	x.t.Helper()
	entries, err := os.ReadDir(x.Paths.Work())
	must(x.t, err)
	if len(entries) != 0 {
		x.t.Errorf("work folder holds %v", entries)
	}
}

func (x *env) sentStatus(status string) string {
	for _, m := range x.sent {
		if m["status"] == status {
			return m["message"]
		}
	}
	return ""
}

func jobOf(c *config.Config, f func(*config.Job)) {
	j := c.Jobs["shop"]
	f(&j)
	c.Jobs["shop"] = j
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func withCancel() (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }

func (x *env) plan() retention.Plan {
	x.t.Helper()
	p, err := x.PlanPrune(ctx, Location{Job: "shop"}, nil)
	must(x.t, err)
	return p
}
