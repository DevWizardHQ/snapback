//go:build integration

package dbdump

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

func mongoRoundTrip(t *testing.T, c Conn) {
	t.Helper()
	d := open(t, c)
	m := d.(*mongo)
	from, to := "Snapback-Test_src", "snapback-test_dst"
	noErr(t, d.Drop(ctx, from))
	noErr(t, d.Drop(ctx, to))
	t.Cleanup(func() { noErr(t, d.Drop(ctx, from)); noErr(t, d.Drop(ctx, to)) })
	var n int
	noErr(t, m.ask(ctx, &n, `var d = c.getSiblingDB(a[0]); d.item.insertMany([{_id: 1, name: "বাংলা 😀"}, {_id: 2, n: Long("9007199254740993")}]);
		d.item.createIndex({name: 1}, {unique: true}); d.createView("names", "item", [{$project: {name: 1}}]); d.other.insertOne({x: 1}); out = 1`, from))
	fingerprint := func(db string) string {
		var got string
		noErr(t, m.ask(ctx, &got, `var d = c.getSiblingDB(a[0]); out = EJSON.stringify([d.item.find().sort({_id: 1}).toArray(), d.item.getIndexes().map(i => i.name).sort(),
			d.names.countDocuments({}), d.getCollectionNames().sort()], {relaxed: false})`, db))
		return got
	}
	roundTrip(t, d, from, to, fingerprint)
	if !strings.Contains(fingerprint(to), "9007199254740993") {
		t.Errorf("got %s", fingerprint(to))
	}
	list, err := d.List(ctx)
	noErr(t, err)
	if !slices.Contains(list, from) || slices.Contains(list, "admin") {
		t.Errorf("got %q", list)
	}
	if size, err := d.Size(ctx, from); err != nil || size == 0 {
		t.Errorf("size %d, %v", size, err)
	}
	if ok, err := d.CanCreate(ctx, to); err != nil || !ok {
		t.Errorf("got %v, %v", ok, err)
	}
	if _, err := d.Inspect(ctx, "snapback-none"); err == nil {
		t.Error("a missing database was accepted")
	}
	if err := d.Load(ctx, to, strings.NewReader("this is no archive")); err == nil {
		t.Error("broken data gave no error")
	}
	wrong := c
	wrong.User, wrong.Password = "nobody", nasty
	w, err := Open(wrong, runner.New(runner.NewRedactor(nasty)))
	noErr(t, err)
	if err := w.Ping(ctx); err == nil || strings.Contains(err.Error(), nasty) || strings.Contains(err.Error(), mongoEscape(nasty)) {
		t.Errorf("got %v", err)
	}
}

func TestMongo(t *testing.T) {
	c := server(t, "SNAPBACK_TEST_MONGODB")
	mongoRoundTrip(t, c)
	if c.User == "" {
		return
	}
	d := open(t, c).(*mongo)
	var n int
	noErr(t, d.ask(ctx, &n, `var d = c.getSiblingDB("admin"); try { d.dropUser("snapback_reader") } catch (e) {};
		d.createUser({user: "snapback_reader", pwd: a[0], roles: ["readAnyDatabase", "clusterMonitor"]}); out = 1`, nasty))
	c.User, c.Password = "snapback_reader", nasty
	if ok, err := open(t, c).CanCreate(ctx, "x"); err != nil || ok {
		t.Errorf("got %v, %v", ok, err)
	}
}

func fillRedis(t *testing.T, r *redis, value string) {
	t.Helper()
	for _, c := range [][]string{{"FLUSHALL"}, {"SET", "greeting", value}, {"RPUSH", "list", "a", "b"}, {"SELECT", "0"}} {
		_, err := r.ask(ctx, c...)
		noErr(t, err)
	}
}

func redisHas(t *testing.T, r *redis, value string) {
	t.Helper()
	got, err := r.ask(ctx, "GET", "greeting")
	noErr(t, err)
	size, err := r.ask(ctx, "DBSIZE")
	noErr(t, err)
	if got != value || !strings.HasSuffix(size, "2") {
		t.Errorf("got %q and %s keys, want %q", got, size, value)
	}
}

// redisRoundTrip restores twice, so that the second one meets files of the first. restart shows that the data stays.
func redisRoundTrip(t *testing.T, r *redis, restart func()) {
	t.Helper()
	fillRedis(t, r, "first বাংলা")
	var dump bytes.Buffer
	noErr(t, r.Dump(ctx, RedisName, &dump))
	for range 2 {
		fillRedis(t, r, "second")
		noErr(t, r.Load(ctx, RedisName, bytes.NewReader(dump.Bytes())))
		redisHas(t, r, "first বাংলা")
	}
	_, err := r.ask(ctx, "SET", "greeting", "third")
	noErr(t, err)
	_, err = r.ask(ctx, "SAVE")
	noErr(t, err)
	restart()
	noErr(t, r.wait(ctx))
	redisHas(t, r, "third")
	if err := r.Load(ctx, RedisName, strings.NewReader("no snapshot")); err == nil {
		t.Error("broken data gave no error")
	}
	redisHas(t, r, "third")
}

// A script stands in for systemctl, because a test cannot make a service everywhere.
func TestRedisService(t *testing.T) {
	program := os.Getenv("SNAPBACK_TEST_REDIS_SERVER")
	if program == "" {
		t.Skip("SNAPBACK_TEST_REDIS_SERVER is not set")
	}
	for _, appendOnly := range []string{"no", "yes"} {
		t.Run("appendonly "+appendOnly, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			noErr(t, err)
			port := l.Addr().(*net.TCPAddr).Port
			noErr(t, l.Close())
			dir, bin := t.TempDir(), t.TempDir()
			script := fmt.Sprintf(`#!/bin/sh
case $1 in
start) exec %q --port %d --dir %q --appendonly %s --save "" --daemonize yes --pidfile %q --logfile log ;;
stop) kill "$(cat %q)"; while kill -0 "$(cat %q)" 2>/dev/null; do sleep 0.1; done; rm -f %q ;;
esac
`, program, port, dir, appendOnly, bin+"/pid", bin+"/pid", bin+"/pid", bin+"/pid")
			noErr(t, os.WriteFile(filepath.Join(bin, "systemctl"), []byte(script), 0o700))
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			system := func(what string) {
				if out, err := exec.Command("systemctl", what).CombinedOutput(); err != nil && what != "stop" {
					t.Fatalf("%v: %s", err, out)
				}
			}
			system("start")
			t.Cleanup(func() { system("stop") })
			d, err := Open(Conn{Type: "redis", Host: "127.0.0.1", Port: port, TempDir: t.TempDir()}, runner.New(runner.NewRedactor()))
			noErr(t, err)
			r := d.(*redis)
			noErr(t, r.wait(ctx))
			p := &redisPlan{unit: "redis.service", dir: dir, file: "dump.rdb", uid: os.Getuid(), gid: os.Getgid(), appendOnly: appendOnly == "yes", aof: "appendonly.aof"}
			p.appendDir, err = r.setting(ctx, "appenddirname")
			noErr(t, err)
			r.plan = p
			redisRoundTrip(t, r, func() { system("stop"); system("start") })

			var dump bytes.Buffer
			noErr(t, r.Dump(ctx, RedisName, &dump))
			fillRedis(t, r, "newer")
			other := map[string]string{"no": "yes", "yes": "no"}[appendOnly]
			_, err = r.ask(ctx, "CONFIG", "SET", "appendonly", other)
			noErr(t, err)
			r.plan.appendOnly = other == "yes"
			noErr(t, r.Load(ctx, RedisName, &dump))
			redisHas(t, r, "third")
		})
	}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestInContainers(t *testing.T) {
	if os.Getenv("SNAPBACK_TEST_DOCKER") == "" {
		t.Skip("SNAPBACK_TEST_DOCKER is not set")
	}
	const pw = `p"a's $x %41`
	const plain = "p-$x %41" // these images themselves do not take a password with quotes
	aof := []string{"--appendonly", "yes", "--requirepass", pw}
	for i, c := range []struct {
		image string
		env   []string
		args  []string
	}{
		{"mysql:8.4", []string{"MYSQL_ROOT_PASSWORD=" + plain}, nil},
		{"mariadb:11", []string{"MARIADB_ROOT_PASSWORD=" + pw}, nil},
		{"postgres:17-alpine", []string{"POSTGRES_PASSWORD=" + pw, "POSTGRES_USER=owner"}, nil},
		{"mongo:8", []string{"MONGO_INITDB_ROOT_USERNAME=root", "MONGO_INITDB_ROOT_PASSWORD=" + plain}, nil},
		{"redis:6-alpine", nil, aof},
		{"redis:7-alpine", nil, []string{"--requirepass", pw}},
		{"redis:8", nil, aof},
		{"valkey/valkey:8-alpine", nil, append([]string{"valkey-server"}, aof...)},
	} {
		t.Run(c.image, func(t *testing.T) {
			t.Parallel()
			name := "snapback-test-" + strconv.Itoa(os.Getpid()) + "-" + strconv.Itoa(i)
			run := []string{"run", "-d", "--name", name}
			for _, e := range c.env {
				run = append(run, "-e", e)
			}
			docker(t, append(append(run, c.image), c.args...)...)
			t.Cleanup(func() { docker(t, "rm", "-fv", name) })
			all, err := Containers(ctx, runner.New(runner.NewRedactor()))
			noErr(t, err)
			at := slices.IndexFunc(all, func(f Container) bool { return f.Name == name })
			if at < 0 || all[at].Password != pw && all[at].Password != plain {
				t.Fatalf("got %+v", all)
			}
			conn := Conn{Type: all[at].Type, Container: name, User: all[at].User, Password: all[at].Password, TempDir: t.TempDir()}
			d, err := Open(conn, runner.New(runner.NewRedactor(pw, plain)))
			noErr(t, err)
			t.Cleanup(func() {
				if t.Failed() {
					out, _ := exec.Command("docker", "logs", "--tail", "30", name).CombinedOutput()
					t.Logf("the log of %s:\n%s", c.image, out)
				}
			})
			noErr(t, d.Tools())
			for stop := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
				if err = d.Ping(ctx); err == nil {
					// The first start of an image has a temporary server, which ends again.
					time.Sleep(4 * time.Second)
					if err = d.Ping(ctx); err == nil {
						break
					}
				}
				if time.Now().After(stop) {
					t.Fatal(err)
				}
			}
			switch v := d.(type) {
			case *redis:
				if ok, err := d.CanCreate(ctx, RedisName); err != nil || !ok {
					t.Fatalf("got %v, %v", ok, err)
				}
				redisRoundTrip(t, v, func() { docker(t, "restart", name) })
			case *mongo:
				mongoRoundTrip(t, conn)
			default:
				const from, to = "snap src", "snap dst"
				noErr(t, d.Create(ctx, from, archive.DBMeta{}))
				noErr(t, d.Load(ctx, from, strings.NewReader("CREATE TABLE item (id INT, name VARCHAR(50)); INSERT INTO item VALUES (1, 'বাংলা'), (2, 'x');\n")))
				roundTrip(t, d, from, to, func(db string) string {
					var rows []string
					var err error
					switch v := d.(type) {
					case *mysql:
						rows, err = v.query(ctx, "SELECT * FROM "+v.ident(db)+".item ORDER BY id")
					case *postgres:
						rows, err = v.query(ctx, db, "SELECT * FROM item ORDER BY id;")
					}
					noErr(t, err)
					return strings.Join(rows, "\n")
				})
				noErr(t, d.Drop(ctx, to))
			}
			docker(t, "stop", name)
			if err := d.Tools(); err == nil || !strings.Contains(err.Error(), "not running") {
				t.Errorf("got %v", err)
			}
		})
	}
}
