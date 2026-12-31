package dbdump

import (
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/archive"
)

const nasty = `a"b\c#d'e$f g`

func mysqlConn() Conn {
	return Conn{Type: "mysql", Host: "db1", Port: 3307, User: "bob", Password: nasty}
}

func TestMySQLOptionFile(t *testing.T) {
	for _, fail := range []bool{false, true} {
		f := &fake{}
		if fail {
			f.reply = func(call, io.Writer) error { return errors.New("boom") }
		}
		err := driver(t, mysqlConn(), f).Ping(ctx)
		if (err != nil) != fail {
			t.Fatalf("got %v", err)
		}
		c := f.last()
		if !strings.HasPrefix(c.argv[0], "--defaults-file=") {
			t.Errorf("first argument is %s", c.argv[0])
		}
		if c.mode != 0o600 {
			t.Errorf("mode %o", c.mode)
		}
		for _, want := range []string{"[client]", `password="a\"b\\c#d'e$f g"`, `host="db1"`, "port=3307", `user="bob"`} {
			if !strings.Contains(c.optionFile, want+"\n") {
				t.Errorf("%s missing in\n%s", want, c.optionFile)
			}
		}
		if _, err := os.Stat(c.optionPath); err == nil {
			t.Error("the password file is still there")
		}
	}
}

func TestMySQLPasswordNeverInArgs(t *testing.T) {
	f := &fake{}
	d := driver(t, mysqlConn(), f)
	_ = d.Ping(ctx)
	_ = d.Dump(ctx, "shop", io.Discard)
	_ = d.Load(ctx, "shop", strings.NewReader("x"))
	_ = d.Drop(ctx, "shop")
	for _, c := range f.calls {
		if strings.Contains(c.args+c.env, nasty) {
			t.Errorf("password visible in %s %s", c.name, c.args)
		}
	}
}

func TestMySQLIdentifierQuoting(t *testing.T) {
	f := &fake{}
	d := driver(t, mysqlConn(), f)
	noErr(t, d.Create(ctx, "a`b", archive.DBMeta{Charset: "utf8mb4", Collation: "utf8mb4_bin"}))
	if got := f.last().stdin; !strings.Contains(got, "CREATE DATABASE `a``b` CHARACTER SET utf8mb4 COLLATE utf8mb4_bin") {
		t.Errorf("got %s", got)
	}
	if err := d.Create(ctx, "x", archive.DBMeta{Charset: "utf8; DROP"}); err == nil {
		t.Error("accepted SQL in a charset from a backup")
	}
	noErr(t, d.Dump(ctx, "-x", io.Discard))
	if a := f.last().argv; a[len(a)-2] != "--" || a[len(a)-1] != "-x" {
		t.Errorf("got %q", a)
	}
}

func TestMySQLDumpOptions(t *testing.T) {
	always := []string{"--single-transaction", "--quick", "--routines", "--triggers", "--hex-blob", "--default-character-set=utf8mb4"}
	optional := map[string]string{"--events": "--events", "--set-gtid-purged": "--set-gtid-purged=OFF",
		"--no-tablespaces": "--no-tablespaces", "--column-statistics": "--column-statistics=0"}
	for _, supported := range []bool{true, false} {
		f := &fake{reply: func(c call, out io.Writer) error {
			if strings.Contains(c.args, "--help") && supported {
				for name := range optional {
					_, _ = io.WriteString(out, "  "+name+"  text\n")
				}
			}
			return nil
		}}
		noErr(t, driver(t, mysqlConn(), f).Dump(ctx, "shop", io.Discard))
		args := " " + f.last().args + " "
		for _, o := range always {
			if !strings.Contains(args, " "+o+" ") {
				t.Errorf("%s missing", o)
			}
		}
		for _, o := range optional {
			if strings.Contains(args, " "+o+" ") != supported {
				t.Errorf("%s with support=%v: %s", o, supported, args)
			}
		}
	}
}

func TestMariaDBPrefersNewNames(t *testing.T) {
	c := mysqlConn()
	c.Type = "mariadb"
	f := &fake{}
	noErr(t, driver(t, c, f).Dump(ctx, "shop", io.Discard))
	if f.last().name != "mariadb-dump" {
		t.Errorf("used %s", f.last().name)
	}
	f = &fake{missing: map[string]bool{"mariadb-dump": true, "mariadb": true}}
	noErr(t, driver(t, c, f).Dump(ctx, "shop", io.Discard))
	if f.last().name != "mysqldump" {
		t.Errorf("used %s", f.last().name)
	}
	f = &fake{missing: map[string]bool{"mariadb-dump": true, "mysqldump": true}}
	if err := driver(t, c, f).Tools(); err == nil || !strings.Contains(err.Error(), "mariadb-client") {
		t.Errorf("got %v", err)
	}
}

func TestListErrorIsNotEmptyList(t *testing.T) {
	f := &fake{reply: func(call, io.Writer) error { return errors.New("access denied") }}
	if _, err := driver(t, mysqlConn(), f).List(ctx); err == nil {
		t.Error("no error")
	}
}

func TestMySQLListSkipsSystemDatabases(t *testing.T) {
	f := &fake{reply: func(_ call, out io.Writer) error {
		_, err := io.WriteString(out, "information_schema\nMy Shop\nmysql\nperformance_schema\nsys\nblog\n")
		return err
	}}
	got, err := driver(t, mysqlConn(), f).List(ctx)
	if err != nil || !reflect.DeepEqual(got, []string{"My Shop", "blog"}) {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestMySQLCanCreate(t *testing.T) {
	for grants, want := range map[string]bool{
		"GRANT ALL PRIVILEGES ON *.* TO `root`@`%` WITH GRANT OPTION":                true,
		"GRANT USAGE ON *.* TO `b`@`%`\nGRANT ALL PRIVILEGES ON `shop`.* TO `b`@`%`": true,
		"GRANT USAGE ON *.* TO `b`@`%`\nGRANT ALL PRIVILEGES ON `sh%`.* TO `b`@`%`":  true,
		"GRANT ALL PRIVILEGES ON `blog`.* TO `b`@`%`":                                false,
		"GRANT SELECT, CREATE, DROP ON *.* TO `b`@`%`":                               true,
		"GRANT SELECT, CREATE ROUTINE, DROP ON *.* TO `b`@`%`":                       false,
	} {
		f := &fake{reply: func(_ call, out io.Writer) error { _, err := io.WriteString(out, grants+"\n"); return err }}
		if got, err := driver(t, mysqlConn(), f).CanCreate(ctx, "shop"); err != nil || got != want {
			t.Errorf("%s: got %v, %v", grants, got, err)
		}
	}
}

func TestMySQLLoadSkipsSandboxLine(t *testing.T) {
	f := &fake{}
	noErr(t, driver(t, mysqlConn(), f).Load(ctx, "shop", strings.NewReader("/*M!999999\\- enable the sandbox mode */ \nCREATE")))
	if f.last().stdin != "CREATE" {
		t.Errorf("got %q", f.last().stdin)
	}
	noErr(t, driver(t, mysqlConn(), f).Load(ctx, "shop", strings.NewReader("one line only")))
	if f.last().stdin != "one line only" {
		t.Errorf("got %q", f.last().stdin)
	}
}
