package dbdump

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/archive"
)

func pgConn() Conn {
	return Conn{Type: "postgresql", Host: "db1", Port: 5433, User: "bob", Password: nasty}
}

func pgReply(answers map[string]string) func(call, io.Writer) error {
	return func(c call, out io.Writer) error {
		for key, text := range answers {
			if strings.Contains(c.stdin+c.args, key) {
				_, _ = io.WriteString(out, text)
			}
		}
		return nil
	}
}

func TestPostgresPasswordOnlyInEnv(t *testing.T) {
	f := &fake{}
	d := driver(t, pgConn(), f)
	noErr(t, d.Dump(ctx, "shop", io.Discard))
	noErr(t, d.Load(ctx, "shop", strings.NewReader("x")))
	for _, c := range f.calls {
		if strings.Contains(c.args, nasty) || !strings.Contains(c.env, "PGPASSWORD="+nasty) {
			t.Errorf("%s %s", c.name, c.args)
		}
	}
}

func TestPostgresOptions(t *testing.T) {
	f := &fake{}
	d := driver(t, pgConn(), f)
	noErr(t, d.Dump(ctx, `we'ird=\x`, io.Discard))
	c := f.last()
	if c.name != "pg_dump" || !strings.Contains(c.args, "--format=plain") || !strings.Contains(c.args, "--no-password") ||
		!strings.Contains(c.args, `--dbname=dbname='we\'ird=\\x'`) {
		t.Errorf("got %s %s", c.name, c.args)
	}
	noErr(t, d.Load(ctx, "shop", strings.NewReader("x")))
	if a := f.last().args; !strings.Contains(a, "--no-psqlrc") || !strings.Contains(a, "ON_ERROR_STOP=1") {
		t.Errorf("got %s", a)
	}
}

func TestPostgresIdentifierQuoting(t *testing.T) {
	f := &fake{}
	noErr(t, driver(t, pgConn(), f).Create(ctx, `a"b`, archive.DBMeta{Charset: "UTF8", Collation: "C'x", Ctype: "C", Owner: "o\"w",
		Grants: []string{"CONNECT\t\tf", "CREATE\tjoe\tt"}}))
	got := ""
	for _, c := range f.calls {
		got += c.stdin
	}
	for _, want := range []string{`CREATE DATABASE "a""b" TEMPLATE template0 ENCODING 'UTF8' LC_COLLATE 'C''x' LC_CTYPE 'C';`,
		`ALTER DATABASE "a""b" OWNER TO "o""w";`, `REVOKE ALL ON DATABASE "a""b" FROM PUBLIC;`,
		`GRANT CONNECT ON DATABASE "a""b" TO PUBLIC;`, `GRANT CREATE ON DATABASE "a""b" TO "joe" WITH GRANT OPTION;`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	if err := driver(t, pgConn(), f).Create(ctx, "x", archive.DBMeta{Grants: []string{"ALL; DROP\tx\tf"}}); err == nil {
		t.Error("accepted SQL in a grant from a backup")
	}
}

func TestPostgresList(t *testing.T) {
	for hasTables, want := range map[string][]string{"f\n": {"blog", "shop"}, "t\n": {"blog", "postgres", "shop"}} {
		f := &fake{reply: pgReply(map[string]string{"FROM pg_database": "blog\npostgres\nshop\nrdsadmin\n", "FROM pg_class": hasTables})}
		got, err := driver(t, pgConn(), f).List(ctx)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %q, %v", got, err)
		}
	}
}

func TestPostgresOldDumpTool(t *testing.T) {
	f := &fake{reply: pgReply(map[string]string{"server_version_num": "170002\n", "--version": "pg_dump (PostgreSQL) 14.9\n"})}
	err := driver(t, pgConn(), f).Ping(ctx)
	if err == nil || err.Error() != "server is PostgreSQL 17 but pg_dump is 14; install postgresql-client-17" {
		t.Errorf("got %v", err)
	}
	f = &fake{reply: pgReply(map[string]string{"server_version_num": "140002\n", "--version": "pg_dump (PostgreSQL) 17.1\n"})}
	noErr(t, driver(t, pgConn(), f).Ping(ctx))
}

func TestPostgresDrop(t *testing.T) {
	for version, want := range map[string]string{"170002\n": "WITH (FORCE)", "120000\n": "pg_terminate_backend"} {
		f := &fake{reply: pgReply(map[string]string{"server_version_num": version})}
		noErr(t, driver(t, pgConn(), f).Drop(ctx, "shop"))
		if !strings.Contains(f.last().stdin, want) {
			t.Errorf("version %s: %s", version, f.last().stdin)
		}
	}
}

func TestPostgresMissingRoles(t *testing.T) {
	f := &fake{reply: pgReply(map[string]string{"FROM pg_roles": "bob\nadmin\n"})}
	got, err := driver(t, pgConn(), f).MissingRoles(ctx, archive.DBMeta{Owner: "bob", Roles: []string{"admin", "joe", "bob"}})
	if err != nil || !reflect.DeepEqual(got, []string{"joe"}) {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestPostgresRemovesHalfMadeDatabase(t *testing.T) {
	f := &fake{reply: func(c call, out io.Writer) error {
		if strings.Contains(c.stdin, "OWNER TO") {
			return errors.New("must be member of role")
		}
		if strings.Contains(c.stdin, "server_version_num") {
			_, _ = io.WriteString(out, "160000\n")
		}
		return nil
	}}
	err := driver(t, pgConn(), f).Create(ctx, "shop", archive.DBMeta{Owner: "joe"})
	if err == nil || !strings.Contains(err.Error(), "must be member") || !strings.Contains(f.last().stdin, `DROP DATABASE IF EXISTS "shop"`) {
		t.Errorf("got %v, last %q", err, f.last().stdin)
	}
}
