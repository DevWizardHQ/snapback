package dbdump

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/runner"
)

const secretText = `p"a's $HOME %41`

func TestContainerCommands(t *testing.T) {
	for kind, program := range map[string]string{"mysql": "mysql", "postgresql": "pg_dump", "redis": "redis-cli", "mongodb": "mongosh"} {
		f := &fake{reply: func(c call, out io.Writer) error { return nil }}
		_ = driver(t, Conn{Type: kind, User: "u", Password: secretText, Container: "db-1"}, f).Ping(ctx)
		c := f.last()
		if c.name != "docker" || !strings.HasPrefix(c.args, "exec -i ") || !strings.Contains(c.args, " db-1 ") || !strings.Contains(c.args, program) {
			t.Errorf("%s: got %s", kind, c.args)
		}
		for _, k := range f.calls {
			if strings.Contains(k.args, "HOME %") {
				t.Errorf("%s: the password is an argument: %s", kind, k.args)
			}
		}
		if !strings.Contains(f.calls[0].env, "HOME") && !strings.Contains(c.env, "HOME") {
			t.Errorf("%s: the password is not given: %q", kind, c.env)
		}
	}
}

// The script of RunWithFile runs in the container's own shell.
func TestContainerFile(t *testing.T) {
	f := &fake{}
	d := &tools{run: f, container: "db"}
	noErr(t, d.RunWithFile(ctx, runner.Cmd{Name: "cat"}, "", "one "+secretText+"\ntwo `x` $(y)\\"))
	argv := f.last().argv
	for i, a := range argv {
		if a == "sh" {
			c := exec.Command("sh", argv[i+1:]...)
			c.Env = append(os.Environ(), f.last().env)
			out, err := c.CombinedOutput()
			if want := "one " + secretText + "\ntwo `x` $(y)\\\n"; err != nil || string(out) != want {
				t.Errorf("got %q, %v", out, err)
			}
			return
		}
	}
	t.Errorf("got %q", argv)
}

func TestContainerReady(t *testing.T) {
	answer, failure := "true\n", error(nil)
	f := &fake{reply: func(c call, out io.Writer) error { _, _ = io.WriteString(out, answer); return failure }}
	c := Conn{Type: "redis", Container: "db"}
	noErr(t, driver(t, c, f).Tools())
	answer = "false\n"
	if err := driver(t, c, f).Tools(); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("got %v", err)
	}
	failure = errors.New("No such container: db")
	if err := driver(t, c, f).Tools(); err == nil || !strings.Contains(err.Error(), "No such container") {
		t.Errorf("got %v", err)
	}
	f.missing = map[string]bool{"docker": true}
	if err := driver(t, c, f).Tools(); err == nil || !strings.Contains(err.Error(), "docker is not installed") {
		t.Errorf("got %v", err)
	}
	if _, err := Open(Conn{Type: "sqlite", Container: "db"}, f); err == nil {
		t.Error("SQLite in a container was accepted")
	}
}

func TestContainers(t *testing.T) {
	f := &fake{reply: func(c call, out io.Writer) error {
		text := "aa\nbb\n"
		if strings.Contains(c.args, "inspect aa bb") {
			text = `[{"Name":"/shop-db","Config":{"Image":"mysql:8.4","Env":["MYSQL_ROOT_PASSWORD=a=b"]}},
				{"Name":"/ui","Config":{"Image":"mongo-express:1"}},{"Name":"/web","Config":{"Image":"nginx"}},
				{"Name":"/pg","Config":{"Image":"registry.local:5000/supabase/postgres@sha256:0a","Env":["POSTGRES_PASSWORD=x"]}},
				{"Name":"/cache","Config":{"Image":"valkey/valkey:8","Cmd":["valkey-server","--requirepass","y"]}}]`
		}
		_, err := io.WriteString(out, text)
		return err
	}}
	got, err := Containers(ctx, f)
	noErr(t, err)
	want := []Container{{"shop-db", "mysql:8.4", "mysql", "root", "a=b"}, {"pg", "registry.local:5000/supabase/postgres@sha256:0a", "postgresql", "postgres", "x"},
		{"cache", "valkey/valkey:8", "redis", "", "y"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestMongoURI(t *testing.T) {
	for want, c := range map[string]Conn{
		"mongodb://localhost/?directConnection=true&serverSelectionTimeoutMS=15000":                                     {},
		"mongodb://u%40x:p%20%2B%25%2F@db:27018/?authSource=admin&directConnection=true&serverSelectionTimeoutMS=15000": {Host: "db", Port: 27018, User: "u@x", Password: "p +%/"},
		"mongodb+srv://u:p@c.example.net/?authSource=admin&serverSelectionTimeoutMS=15000&tls=true":                     {Host: "mongodb+srv://c.example.net/?tls=true", User: "u", Password: "p"},
		"mongodb://u:p@db/shop?serverSelectionTimeoutMS=15000":                                                          {Host: "mongodb://db/shop", User: "u", Password: "p"},
		"mongodb://%2Ftmp%2Fmongodb-27017.sock/?directConnection=true&serverSelectionTimeoutMS=15000":                   {Socket: "/tmp/mongodb-27017.sock"},
		"mongodb://a:1,b:2/?replicaSet=r&serverSelectionTimeoutMS=15000":                                                {Host: "mongodb://a:1,b:2/?replicaSet=r"},
	} {
		if got, err := (&mongo{conn: c}).uri(); err != nil || got != want {
			t.Errorf("got %s, %v, want %s", got, err, want)
		}
	}
	for _, host := range []string{"http://x", "mongodb://u:p@x"} {
		if got, err := (&mongo{conn: Conn{Host: host}}).uri(); err == nil {
			t.Errorf("%s: got %s", host, got)
		}
	}
}

func TestMongoHidesEscapedPassword(t *testing.T) {
	f := &fake{reply: func(call, io.Writer) error {
		return &runner.ExitError{Name: "mongodump", Code: 1, Stderr: "cannot reach mongodb://u:p%20word%2F@db"}
	}}
	err := driver(t, Conn{Type: "mongodb", User: "u", Password: "p word/"}, f).Dump(ctx, "shop", io.Discard)
	if err == nil || strings.Contains(err.Error(), "word") {
		t.Errorf("got %v", err)
	}
}

func rdb(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/dump.rdb")
	noErr(t, err)
	return b
}

func TestRDBCheck(t *testing.T) {
	marked := rdb(t)
	good := marked[:len(marked)-rdbMark]
	for _, in := range []io.Reader{bytes.NewReader(marked), iotest{bytes.NewReader(marked)}, bytes.NewReader(good), iotest{bytes.NewReader(good)}} {
		var out bytes.Buffer
		noErr(t, copyRDB(&out, in))
		if !bytes.Equal(out.Bytes(), good) {
			t.Errorf("got %d bytes instead of %d", out.Len(), len(good))
		}
	}
	noErr(t, copyRDB(io.Discard, bytes.NewReader(append(append([]byte{}, good[:len(good)-8]...), make([]byte, 8)...))))
	bad := bytes.Clone(good)
	bad[20] ^= 1
	for name, b := range map[string][]byte{"changed": bad, "cut": good[:len(good)-3], "short": good[:9], "other": []byte("hello, this is text"), "empty": nil} {
		if copyRDB(io.Discard, bytes.NewReader(b)) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// iotest gives one byte at a time.
type iotest struct{ r io.Reader }

func (o iotest) Read(p []byte) (int, error) { return o.r.Read(p[:1]) }

func TestRedisErrorsInOutput(t *testing.T) {
	f := &fake{reply: func(_ call, out io.Writer) error {
		_, err := io.WriteString(out, "NOAUTH Authentication required.\n")
		return err
	}}
	d := driver(t, Conn{Type: "redis"}, f)
	if err := d.Ping(ctx); err == nil || !strings.Contains(err.Error(), "NOAUTH") {
		t.Errorf("got %v", err)
	}
	if err := d.Dump(ctx, RedisName, io.Discard); err == nil {
		t.Error("an error text was taken for a snapshot")
	}
}

func TestRedisThatCannotStop(t *testing.T) {
	info := "role:master\r\nprocess_id:7\r\ncluster_enabled:0\r\n"
	f := &fake{reply: func(c call, out io.Writer) error {
		text := info
		if i := strings.Index(c.args, "GET "); i >= 0 {
			name := c.args[i+4:]
			text = name + "\n" + map[string]string{"dir": "/data", "dbfilename": "dump.rdb", "appendonly": "no"}[name] + "\n"
		}
		if strings.Contains(c.args, "AutoRemove") {
			text = "true\n"
		}
		_, err := io.WriteString(out, text)
		return err
	}}
	for name, c := range map[string]Conn{"another server": {Host: "10.0.0.9"}, "not a systemd service": {}, "removed when it stops": {Container: "c"}} {
		c.Type = "redis"
		if ok, err := driver(t, c, f).CanCreate(ctx, RedisName); ok || !errors.Is(err, ErrRedisStop) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v, %v", name, ok, err)
		}
	}
	info = "role:slave\r\n"
	if ok, err := driver(t, Conn{Type: "redis"}, f).CanCreate(ctx, RedisName); ok || !strings.Contains(err.Error(), "replica") {
		t.Errorf("got %v, %v", ok, err)
	}
}

func sqliteFile(t *testing.T, name, sql string) string {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 is not installed")
	}
	path := filepath.Join(t.TempDir(), name)
	out, err := exec.Command("sqlite3", path, sql).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return path
}

func rows(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("sqlite3", path, "SELECT * FROM item ORDER BY 1").CombinedOutput()
	noErr(t, err)
	return string(out)
}

const items = "CREATE TABLE item (id INTEGER, name TEXT); INSERT INTO item VALUES (1, 'বাংলা'), (2, 'x');"

func TestSQLite(t *testing.T) {
	path := sqliteFile(t, `my "app" data.db`, "PRAGMA journal_mode=WAL; "+items)
	noErr(t, os.Chmod(path, 0o640))
	want := rows(t, path)
	link := filepath.Join(t.TempDir(), "link.db")
	noErr(t, os.Symlink(path, link))
	d, err := Open(Conn{Type: "sqlite", TempDir: t.TempDir(), Known: []string{path, link, "/nowhere/x.db"}}, runner.New(runner.NewRedactor()))
	noErr(t, err)
	noErr(t, d.Tools())
	noErr(t, d.Ping(ctx))
	if list, _ := d.List(ctx); !reflect.DeepEqual(list, []string{path, link}) {
		t.Errorf("got %q", list)
	}
	meta, err := d.Inspect(ctx, path)
	noErr(t, err)
	var dump bytes.Buffer
	noErr(t, d.Dump(ctx, path, &dump))

	to := filepath.Join(t.TempDir(), "copy.db")
	noErr(t, d.Create(ctx, to, meta))
	noErr(t, d.Load(ctx, to, bytes.NewReader(dump.Bytes())))
	if st, _ := os.Stat(to); rows(t, to) != want || st.Mode().Perm() != 0o640 {
		t.Errorf("got %s, %v", rows(t, to), st.Mode())
	}
	if d.Create(ctx, to, meta) == nil {
		t.Error("a file was replaced without Drop")
	}

	noErr(t, os.Chmod(path, 0o600))
	noErr(t, os.WriteFile(path+"-wal", []byte("old"), 0o600))
	noErr(t, d.Drop(ctx, link))
	if ok, err := d.Exists(ctx, link); ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	noErr(t, d.Create(ctx, link, meta))
	noErr(t, d.Load(ctx, link, bytes.NewReader(dump.Bytes())))
	st, _ := os.Lstat(link)
	if real, _ := os.Stat(path); st.Mode()&os.ModeSymlink == 0 || rows(t, path) != want || real.Mode().Perm() != 0o600 {
		t.Error("the link, its target or the mode is wrong")
	}
	if err := d.Load(ctx, link, bytes.NewReader(dump.Bytes()[:5000])); err == nil {
		t.Error("half a file was accepted")
	}
}

func TestSQLiteRefuses(t *testing.T) {
	d, err := Open(Conn{Type: "sqlite", TempDir: t.TempDir()}, runner.New(runner.NewRedactor()))
	noErr(t, err)
	text := filepath.Join(t.TempDir(), "notes.txt")
	noErr(t, os.WriteFile(text, []byte("these are my notes, not a database"), 0o600))
	for _, db := range []string{text, filepath.Dir(text), "relative.db"} {
		if ok, err := d.Exists(ctx, db); ok || err == nil {
			t.Errorf("%s: got %v, %v", db, ok, err)
		}
	}
	if _, err := d.Inspect(ctx, filepath.Join(t.TempDir(), "none.db")); err == nil {
		t.Error("a missing file was accepted")
	}
	if ok, err := d.CanCreate(ctx, "/nowhere/x.db"); ok || err == nil {
		t.Errorf("got %v, %v", ok, err)
	}
}

// redisFake is a Redis in a container that runs with one persistence setting and starts with another.
type redisFake struct {
	running, atStart string
	disk             string
	failOn           map[string]error
	did              []string
}

func (r *redisFake) reply(c call, out io.Writer) error {
	say := func(s string) error { _, err := io.WriteString(out, s+"\n"); return err }
	if f := strings.Fields(c.args); c.name == "docker" && (f[0] == "stop" || f[0] == "start" || f[0] == "cp") {
		r.did = append(r.did, f[0])
		if f[0] == "start" {
			r.running = r.atStart
		}
		return r.failOn[f[0]]
	}
	switch {
	case strings.Contains(c.args, "AutoRemove"):
		return say("false")
	case strings.Contains(c.args, "PING"):
		return say("PONG")
	case strings.Contains(c.args, "INFO"):
		return say("role:master\ncluster_enabled:0")
	case strings.Contains(c.args, "stat -f"):
		return say(r.disk)
	case strings.Contains(c.args, "stat"):
		return say("999 999")
	}
	for name, value := range map[string]string{"dir": "/data", "dbfilename": "dump.rdb", "appendonly": r.running, "appendfilename": "a.aof", "appenddirname": "aofdir"} {
		if strings.HasSuffix(c.args, "GET "+name) {
			return say(name + "\n" + value)
		}
	}
	return say("true")
}

func TestRedisIsStartedAgainWhateverHappens(t *testing.T) {
	r := &redisFake{running: "no", atStart: "no", failOn: map[string]error{"cp": errors.New("disk is full")}}
	d := driver(t, Conn{Type: "redis", Container: "c"}, &fake{reply: r.reply})
	err := d.Load(ctx, RedisName, bytes.NewReader(rdb(t)))
	if err == nil || errors.Is(err, ErrUntouched) || !reflect.DeepEqual(r.did, []string{"stop", "cp", "start"}) {
		t.Errorf("got %v, %v", r.did, err)
	}
}

func TestRedisInMemoryOnly(t *testing.T) {
	r := &redisFake{running: "no", atStart: "no", disk: "tmpfs"}
	err := driver(t, Conn{Type: "redis", Container: "c"}, &fake{reply: r.reply}).Load(ctx, RedisName, bytes.NewReader(rdb(t)))
	if !errors.Is(err, ErrRedisStop) || r.did != nil {
		t.Errorf("got %v, %v", r.did, err)
	}
}

func TestRedisThatWasNotTouched(t *testing.T) {
	r := &redisFake{running: "no", atStart: "no"}
	d := driver(t, Conn{Type: "redis", Container: "c"}, &fake{reply: r.reply})
	if err := d.Load(ctx, RedisName, strings.NewReader("no snapshot")); !errors.Is(err, ErrUntouched) || r.did != nil {
		t.Errorf("got %v, %v", r.did, err)
	}
}

func TestRedisThatStartsWithOtherSettings(t *testing.T) {
	r := &redisFake{running: "no", atStart: "yes"}
	f := &fake{reply: r.reply}
	noErr(t, driver(t, Conn{Type: "redis", Container: "c"}, f).Load(ctx, RedisName, bytes.NewReader(rdb(t))))
	if !reflect.DeepEqual(r.did, []string{"stop", "cp", "start", "stop", "cp", "start"}) {
		t.Fatalf("got %v", r.did)
	}
	var last string
	for _, c := range f.calls {
		if strings.HasPrefix(c.args, "cp ") {
			last = c.stdin
		}
	}
	if !strings.Contains(last, "a.aof.manifest") {
		t.Error("the append-only file was not replaced")
	}
}

func TestSQLiteThatIsAlwaysBusy(t *testing.T) {
	path := sqliteFile(t, "busy.db", "PRAGMA journal_mode=WAL; CREATE TABLE t (x); WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<40000) INSERT INTO t SELECT randomblob(1000) FROM n;")
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = exec.Command("sqlite3", path, ".timeout 5000", "INSERT INTO t VALUES (1);").Run()
			}
		}
	}()
	defer func() { close(stop); <-done }()
	d, err := Open(Conn{Type: "sqlite", TempDir: t.TempDir()}, runner.New(runner.NewRedactor()))
	noErr(t, err)
	limited, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	noErr(t, d.Dump(limited, path, io.Discard))
}

func TestSQLiteEmptyFileExists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	noErr(t, os.WriteFile(path, nil, 0o600))
	d, err := Open(Conn{Type: "sqlite", TempDir: t.TempDir(), Known: []string{path}}, runner.New(runner.NewRedactor()))
	noErr(t, err)
	ok, err := d.Exists(ctx, path)
	if list, _ := d.List(ctx); !ok || err != nil || len(list) != 1 {
		t.Errorf("got %v, %v, %v", ok, err, list)
	}
}
