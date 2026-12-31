//go:build integration

package dbdump

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

func server(t *testing.T, env string) Conn {
	t.Helper()
	raw := os.Getenv(env)
	if raw == "" {
		t.Skip(env + " is not set")
	}
	u, err := url.Parse(raw)
	noErr(t, err)
	port, _ := strconv.Atoi(u.Port())
	pw, _ := u.User.Password()
	return Conn{Type: u.Scheme, Host: u.Hostname(), Port: port, User: u.User.Username(), Password: pw, TempDir: t.TempDir()}
}

func open(t *testing.T, c Conn) Driver {
	t.Helper()
	d, err := Open(c, runner.New(runner.NewRedactor(c.Password)))
	noErr(t, err)
	noErr(t, d.Tools())
	noErr(t, d.Ping(ctx))
	return d
}

func sameTables(t *testing.T, d Driver, from, to string) {
	t.Helper()
	want, err := d.Tables(ctx, from)
	noErr(t, err)
	got, err := d.Tables(ctx, to)
	noErr(t, err)
	if !slices.Equal(want, got) {
		t.Errorf("the tables are %q, not %q", got, want)
	}
	switch d.(type) {
	case *mysql, *postgres, *mongo:
		if len(got) == 0 {
			t.Error("no tables were found")
		}
	}
}

func roundTrip(t *testing.T, d Driver, from, to string, fingerprint func(db string) string) archive.DBMeta {
	t.Helper()
	meta, err := d.Inspect(ctx, from)
	noErr(t, err)
	var dump bytes.Buffer
	noErr(t, d.Dump(ctx, from, &dump))
	noErr(t, d.Create(ctx, to, meta))
	noErr(t, d.Load(ctx, to, &dump))
	noErr(t, d.Settings(ctx, to, meta))
	sameTables(t, d, from, to)
	want, got := fingerprint(from), fingerprint(to)
	if want == "" || got != want {
		t.Errorf("restored data differs\nwant %s\ngot  %s", want, got)
	}
	return meta
}

const (
	srcDB = "Snapback-Test src"
	dstDB = "Snapback-Test `dst\"'"
)

func TestMySQLFamily(t *testing.T) {
	for _, env := range []string{"SNAPBACK_TEST_MYSQL", "SNAPBACK_TEST_MARIADB"} {
		t.Run(env, func(t *testing.T) {
			c := server(t, env)
			root := open(t, c)
			m := root.(*mysql)
			srcDB, dstDB := srcDB, dstDB
			if rows, err := m.query(ctx, "SELECT @@lower_case_table_names"); err != nil || rows[0] != "0" {
				noErr(t, err)
				srcDB, dstDB = strings.ToLower(srcDB), strings.ToLower(dstDB)
			}
			clean := func() {
				noErr(t, root.Drop(ctx, srcDB))
				noErr(t, root.Drop(ctx, dstDB))
				_, err := m.query(ctx, "DROP USER IF EXISTS snapback_test@'%'")
				noErr(t, err)
			}
			clean()
			t.Cleanup(clean)
			noErr(t, root.Create(ctx, srcDB, archive.DBMeta{Charset: "utf8mb4", Collation: "utf8mb4_unicode_ci"}))
			noErr(t, root.Load(ctx, srcDB, strings.NewReader(`
CREATE TABLE item (id INT PRIMARY KEY AUTO_INCREMENT, name VARCHAR(99), data BLOB, price DECIMAL(9,2)) ENGINE=InnoDB;
INSERT INTO item (name, data, price) VALUES ('বাংলা 😀', X'00FF0A5C27', 1.50), ('quote '' \\ "', NULL, NULL);
CREATE VIEW cheap AS SELECT id, name FROM item WHERE price < 5;
CREATE TABLE log (n INT);
DELIMITER //
CREATE TRIGGER item_ai AFTER INSERT ON item FOR EACH ROW BEGIN INSERT INTO log VALUES (NEW.id); END//
CREATE PROCEDURE two() BEGIN SELECT 2; END//
CREATE EVENT later ON SCHEDULE EVERY 1 DAY STARTS '2099-01-01 00:00:00' DO BEGIN DELETE FROM log; END//
DELIMITER ;
INSERT INTO item (name) VALUES ('after trigger');
`)))
			_, err := m.query(ctx, "CREATE USER snapback_test@'%' IDENTIFIED BY '"+strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(nasty)+"'")
			noErr(t, err)
			_, err = m.query(ctx, "GRANT ALL PRIVILEGES ON *.* TO snapback_test@'%' WITH GRANT OPTION")
			noErr(t, err)
			c.User, c.Password = "snapback_test", nasty
			d := open(t, c)

			fingerprint := func(db string) string {
				var out []string
				for _, q := range []string{
					"SELECT CONCAT_WS('|', id, HEX(name), COALESCE(HEX(data), '-'), COALESCE(price, '-')) FROM " + m.ident(db) + ".item ORDER BY id",
					"SELECT n FROM " + m.ident(db) + ".log",
					"SELECT CONCAT(table_name, table_type) FROM information_schema.tables WHERE table_schema = " + m.text(db) + " ORDER BY 1",
					"SELECT routine_name FROM information_schema.routines WHERE routine_schema = " + m.text(db),
					"SELECT trigger_name FROM information_schema.triggers WHERE trigger_schema = " + m.text(db),
					"SELECT event_name FROM information_schema.events WHERE event_schema = " + m.text(db),
				} {
					rows, err := m.query(ctx, q)
					noErr(t, err)
					if len(rows) == 0 {
						t.Errorf("no rows for %s", q)
					}
					out = append(out, rows...)
				}
				return strings.Join(out, "\n")
			}
			meta := roundTrip(t, d, srcDB, dstDB, fingerprint)
			var dump bytes.Buffer
			noErr(t, d.Dump(ctx, srcDB, &dump))
			noErr(t, d.Drop(ctx, dstDB))
			noErr(t, d.Create(ctx, dstDB, meta))
			noErr(t, d.Load(ctx, dstDB, WithoutEvents(&dump)))
			sameTables(t, d, srcDB, dstDB)
			for table, want := range map[string]string{"events WHERE event_schema": "0", "routines WHERE routine_schema": "1"} {
				if rows, err := m.query(ctx, "SELECT COUNT(*) FROM information_schema."+table+" = "+m.text(dstDB)); err != nil || rows[0] != want {
					t.Errorf("%s: %v, %v", table, rows, err)
				}
			}
			if meta.Collation != "utf8mb4_unicode_ci" {
				t.Errorf("got %+v", meta)
			}
			list, err := d.List(ctx)
			noErr(t, err)
			if !slices.Contains(list, srcDB) || !slices.Contains(list, dstDB) || slices.Contains(list, "mysql") {
				t.Errorf("got %q", list)
			}
			size, err := d.Size(ctx, srcDB)
			if err != nil || size == 0 {
				t.Errorf("size %d, %v", size, err)
			}
			if ok, err := d.CanCreate(ctx, "anything"); err != nil || !ok {
				t.Errorf("CanCreate %v, %v", ok, err)
			}
			if ok, err := d.Exists(ctx, dstDB); err != nil || !ok {
				t.Errorf("Exists %v, %v", ok, err)
			}
			if err := d.Load(ctx, dstDB, strings.NewReader("SELECT 1;\nBROKEN SQL;\n")); err == nil {
				t.Error("broken SQL gave no error")
			}
			if n := FreeSpace(ctx, d); n == 0 {
				t.Error("no space where the data is")
			}

			_, err = m.query(ctx, "ALTER DATABASE "+m.ident(srcDB)+" CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci")
			noErr(t, err)
			dump.Reset()
			noErr(t, d.Dump(ctx, srcDB, &dump))
			if !strings.Contains(dump.String(), "\nALTER DATABASE "+m.ident(srcDB)) {
				t.Error("the dump does not change its database, so this proves nothing")
			}
			noErr(t, d.Drop(ctx, srcDB))
			noErr(t, d.Drop(ctx, dstDB))
			noErr(t, d.Create(ctx, dstDB, meta))
			noErr(t, d.Load(ctx, dstDB, &dump))
		})
	}
}

// The publisher does not exist: like pg_dump, the subscription is made without a connection.
func TestPostgresCopyWithSubscription(t *testing.T) {
	d := open(t, server(t, "SNAPBACK_TEST_POSTGRES"))
	name := "snapback_test_sub'\"x"
	drop := func() { noErr(t, DropCopy(ctx, d, name)) }
	drop()
	t.Cleanup(drop)
	noErr(t, d.Create(ctx, name, archive.DBMeta{}))
	noErr(t, d.Load(ctx, name, strings.NewReader(`CREATE SUBSCRIPTION "my sub" CONNECTION 'host=127.0.0.1 port=1 dbname=x' PUBLICATION p WITH (connect = false, slot_name = 'live');`)))
	if d.Drop(ctx, name) == nil {
		t.Error("a plain drop works, so this proves nothing")
	}
	drop()
	if ok, err := d.Exists(ctx, name); err != nil || ok {
		t.Errorf("there %v, %v", ok, err)
	}
}

func TestPostgres(t *testing.T) {
	c := server(t, "SNAPBACK_TEST_POSTGRES")
	d := open(t, c)
	p := d.(*postgres)
	exec1 := func(db, sql string) []string {
		t.Helper()
		rows, err := p.query(ctx, db, sql)
		noErr(t, err)
		return rows
	}
	roles := []string{"Snapback Test-owner", "snapback_test_reader"}
	clean := func() {
		noErr(t, d.Drop(ctx, srcDB))
		noErr(t, d.Drop(ctx, dstDB))
		for _, r := range append([]string{"snapback_test_login"}, roles...) {
			exec1(pgMaintenance, "DROP ROLE IF EXISTS "+pgIdent(r)+";")
		}
	}
	clean()
	t.Cleanup(clean)
	noErr(t, d.CreateRoles(ctx, roles))
	noErr(t, d.Create(ctx, srcDB, archive.DBMeta{Charset: "UTF8", Owner: roles[0]}))
	exec1(pgMaintenance, "GRANT CONNECT ON DATABASE "+pgIdent(srcDB)+" TO "+roles[1]+";")
	noErr(t, d.Load(ctx, srcDB, strings.NewReader(`
CREATE TABLE item (id serial PRIMARY KEY, name text, data bytea);
INSERT INTO item (name, data) VALUES ('বাংলা 😀', '\x00ff0a5c27'), (E'quote '' \\ tab\t', NULL);
SELECT setval('item_id_seq', 41);
ALTER TABLE item OWNER TO "Snapback Test-owner";
CREATE VIEW names AS SELECT name FROM item;
CREATE FUNCTION two() RETURNS int LANGUAGE sql AS 'SELECT 2';
GRANT SELECT ON item TO snapback_test_reader;
`)))
	exec1(pgMaintenance, "ALTER DATABASE "+pgIdent(srcDB)+` SET search_path TO "$user", extra, public;`)
	exec1(pgMaintenance, "ALTER DATABASE "+pgIdent(srcDB)+` SET default_transaction_read_only = on;`)
	exec1(pgMaintenance, "ALTER DATABASE "+pgIdent(srcDB)+` SET app.motto = E'it''s\ttwo\nlines';`)
	exec1(pgMaintenance, "ALTER ROLE snapback_test_reader IN DATABASE "+pgIdent(srcDB)+` SET work_mem = '8MB';`)
	if n := FreeSpace(ctx, d); n == 0 {
		t.Error("no space where the data is")
	}
	fingerprint := func(db string) string {
		var out []string
		for _, q := range []string{
			"SELECT setrole::regrole, encode(convert_to(c, 'UTF8'), 'hex') FROM pg_db_role_setting, unnest(setconfig) c WHERE setdatabase = (SELECT oid FROM pg_database WHERE datname = current_database()) ORDER BY 1, 2;",
			"SELECT id, encode(convert_to(name, 'UTF8'), 'hex'), encode(data, 'hex') FROM item ORDER BY id;",
			"SELECT last_value FROM item_id_seq;", "SELECT count(*) FROM names;", "SELECT two();",
			"SELECT tableowner FROM pg_tables WHERE tablename = 'item';",
			"SELECT has_table_privilege('snapback_test_reader', 'item', 'SELECT');",
			"SELECT pg_get_userbyid(datdba), pg_encoding_to_char(encoding), datcollate FROM pg_database WHERE datname = current_database();",
			"SELECT has_database_privilege('snapback_test_reader', current_database(), 'CONNECT');",
		} {
			out = append(out, exec1(db, q)...)
		}
		return strings.Join(out, "\n")
	}
	meta := roundTrip(t, d, srcDB, dstDB, fingerprint)
	for _, r := range append([]string{c.User}, roles...) {
		if !slices.Contains(meta.Roles, r) {
			t.Errorf("role %s missing in %q", r, meta.Roles)
		}
	}

	var dump bytes.Buffer
	noErr(t, d.Dump(ctx, srcDB, &dump))
	hold, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = p.psql(hold, dstDB, strings.NewReader("SELECT pg_sleep(60);"), &bytes.Buffer{}) }()
	for i := 0; i < 100 && exec1(pgMaintenance, "SELECT count(*) FROM pg_stat_activity WHERE datname = "+pgText(dstDB)+";")[0] == "0"; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	noErr(t, d.Drop(ctx, dstDB))
	noErr(t, d.Drop(ctx, srcDB))
	for _, r := range roles {
		exec1(pgMaintenance, "DROP ROLE "+pgIdent(r)+";")
	}
	missing, err := d.MissingRoles(ctx, meta)
	noErr(t, err)
	if !reflect.DeepEqual(missing, roles) {
		t.Fatalf("missing roles %q", missing)
	}
	noErr(t, d.CreateRoles(ctx, missing))
	noErr(t, d.Create(ctx, dstDB, meta))
	noErr(t, d.Load(ctx, dstDB, &dump))

	exec1(pgMaintenance, "CREATE ROLE snapback_test_login LOGIN PASSWORD "+pgText(nasty)+";")
	c.User, c.Password = "snapback_test_login", nasty
	limited := open(t, c)
	if ok, err := limited.CanCreate(ctx, "x"); err != nil || ok {
		t.Errorf("CanCreate %v, %v", ok, err)
	}
	if ok, err := d.CanCreate(ctx, dstDB); err != nil || !ok {
		t.Errorf("superuser CanCreate %v, %v", ok, err)
	}
	if size, err := d.Size(ctx, dstDB); err != nil || size == 0 {
		t.Errorf("size %d, %v", size, err)
	}
	if err := d.Load(ctx, dstDB, strings.NewReader("SELECT 1;\nBROKEN SQL;\n")); err == nil {
		t.Error("broken SQL gave no error")
	}
}
