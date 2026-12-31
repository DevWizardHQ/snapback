package dbdump

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

const pgMaintenance = "postgres"

var (
	pgProvider = []string{"rdsadmin", "azure_maintenance", "azure_sys", "cloudsqladmin"}
	pgMajor    = regexp.MustCompile(`\) (\d+)`)
	pgRight    = regexp.MustCompile(`^(CREATE|CONNECT|TEMPORARY)$`)
)

type postgres struct {
	conn Conn
	run  *tools
}

func (p *postgres) Tools() error {
	if err := p.run.ready(); err != nil {
		return err
	}
	for _, n := range []string{"pg_dump", "psql"} {
		if p.run.Look(n) != nil {
			return fmt.Errorf("%s is not installed; install the postgresql-client package", n)
		}
	}
	return nil
}

func (p *postgres) exec(ctx context.Context, name, db string, in io.Reader, out io.Writer, args ...string) error {
	host := p.conn.Host
	if p.conn.Socket != "" {
		host = p.conn.Socket
	}
	base := []string{"--no-password"}
	if host != "" {
		base = append(base, "--host="+host)
	}
	if p.conn.Port != 0 {
		base = append(base, "--port="+strconv.Itoa(p.conn.Port))
	}
	if p.conn.User != "" {
		base = append(base, "--username="+p.conn.User)
	}
	quoted := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(db)
	base = append(base, "--dbname=dbname='"+quoted+"'")
	return p.run.Run(ctx, runner.Cmd{
		Name: name, Args: append(base, args...), Stdin: in, Stdout: out,
		Env: []string{"PGPASSWORD=" + p.conn.Password, "PGOPTIONS=-c client_min_messages=warning", "PGCLIENTENCODING=UTF8"},
	})
}

func (p *postgres) psql(ctx context.Context, db string, in io.Reader, out io.Writer) error {
	return p.exec(ctx, "psql", db, in, out, "--no-psqlrc", "--set=ON_ERROR_STOP=1", "--quiet", "--no-align", "--tuples-only", "--field-separator=\t")
}

func (p *postgres) query(ctx context.Context, db, sql string) ([]string, error) {
	var out bytes.Buffer
	if err := p.psql(ctx, db, strings.NewReader(sql+"\n"), &out); err != nil {
		return nil, err
	}
	return lines(&out), nil
}

func (p *postgres) yes(ctx context.Context, db, sql string) (bool, error) {
	rows, err := p.query(ctx, db, sql)
	return len(rows) > 0 && rows[0] == "t", err
}

func pgText(s string) string  { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
func pgIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (p *postgres) version(ctx context.Context) (int, error) {
	rows, err := p.query(ctx, pgMaintenance, "SHOW server_version_num;")
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	n, err := strconv.Atoi(rows[0])
	return n / 10000, err
}

func (p *postgres) Ping(ctx context.Context) error {
	server, err := p.version(ctx)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err := p.run.Run(ctx, runner.Cmd{Name: "pg_dump", Args: []string{"--version"}, Stdout: &out}); err != nil {
		return err
	}
	if m := pgMajor.FindStringSubmatch(out.String()); m != nil {
		if tool, _ := strconv.Atoi(m[1]); tool < server {
			return fmt.Errorf("server is PostgreSQL %d but pg_dump is %d; install postgresql-client-%d", server, tool, server)
		}
	}
	return nil
}

func (p *postgres) List(ctx context.Context) ([]string, error) {
	all, err := p.query(ctx, pgMaintenance, "SELECT datname FROM pg_database WHERE NOT datistemplate AND datallowconn ORDER BY datname;")
	if err != nil {
		return nil, err
	}
	used := true
	if slices.Contains(all, pgMaintenance) {
		used, err = p.yes(ctx, pgMaintenance, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relkind IN ('r', 'p') AND n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%');`)
	}
	return slices.DeleteFunc(all, func(n string) bool {
		return slices.Contains(pgProvider, n) || n == pgMaintenance && !used
	}), err
}

func (p *postgres) Size(ctx context.Context, db string) (int64, error) {
	rows, err := p.query(ctx, pgMaintenance, "SELECT pg_database_size("+pgText(db)+"::name);")
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return strconv.ParseInt(rows[0], 10, 64)
}

func (p *postgres) Exists(ctx context.Context, db string) (bool, error) {
	return p.yes(ctx, pgMaintenance, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = "+pgText(db)+");")
}

func (p *postgres) Inspect(ctx context.Context, db string) (archive.DBMeta, error) {
	m := archive.DBMeta{Name: db, Type: p.conn.Type}
	where := " FROM pg_database d WHERE d.datname = " + pgText(db)
	rows, err := p.query(ctx, pgMaintenance, "SELECT pg_encoding_to_char(encoding), datcollate, datctype, pg_get_userbyid(datdba)"+where+";")
	if err != nil {
		return m, err
	}
	if len(rows) == 0 {
		return m, fmt.Errorf("database %q does not exist", db)
	}
	f := strings.SplitN(rows[0], "\t", 4)
	if len(f) != 4 {
		return m, errors.New("unexpected answer from psql")
	}
	m.Charset, m.Collation, m.Ctype, m.Owner = f[0], f[1], f[2], f[3]

	m.Grants, err = p.query(ctx, pgMaintenance, `SELECT a.privilege_type, COALESCE(r.rolname, ''), a.is_grantable
		FROM pg_database d CROSS JOIN LATERAL aclexplode(COALESCE(d.datacl, acldefault('d', d.datdba))) a
		LEFT JOIN pg_roles r ON r.oid = a.grantee WHERE d.datname = `+pgText(db)+" ORDER BY 1, 2;")
	if err != nil {
		return m, err
	}
	// The built-in superuser is not in pg_shdepend, so owners are also read from the objects.
	m.Roles, err = p.query(ctx, db, `SELECT rolname FROM pg_roles WHERE rolname NOT LIKE 'pg\_%' AND oid IN (
		SELECT refobjid FROM pg_shdepend WHERE refclassid = 'pg_authid'::regclass
			AND (dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
				OR classid = 'pg_database'::regclass AND objid = (SELECT oid FROM pg_database WHERE datname = current_database()))
		UNION SELECT relowner FROM pg_class WHERE oid >= 16384
		UNION SELECT nspowner FROM pg_namespace WHERE oid >= 16384
		UNION SELECT proowner FROM pg_proc WHERE oid >= 16384
		UNION SELECT datdba FROM pg_database WHERE datname = current_database()) ORDER BY 1;`)
	if err != nil {
		return m, err
	}
	m.Settings, err = p.settings(ctx, db)
	return m, err
}

// settings reads names and values as hex, because a value may hold tabs and new lines.
func (p *postgres) settings(ctx context.Context, db string) ([][3]string, error) {
	rows, err := p.query(ctx, pgMaintenance, `SELECT encode(convert_to(COALESCE(r.rolname, ''), 'UTF8'), 'hex'), encode(convert_to(c, 'UTF8'), 'hex')
		FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase LEFT JOIN pg_roles r ON r.oid = s.setrole
		CROSS JOIN LATERAL unnest(s.setconfig) c WHERE d.datname = `+pgText(db)+" ORDER BY 1, 2;")
	if err != nil {
		return nil, err
	}
	var out [][3]string
	for _, row := range rows {
		role, setting, _ := strings.Cut(row, "\t")
		r, rerr := hex.DecodeString(role)
		s, serr := hex.DecodeString(setting)
		name, value, ok := strings.Cut(string(s), "=")
		if rerr != nil || serr != nil || !ok {
			return nil, errors.New("unexpected answer from psql")
		}
		out = append(out, [3]string{string(r), name, value})
	}
	return out, nil
}

// Settings goes through set_config, which takes lists such as search_path in the form they are stored.
func (p *postgres) Settings(ctx context.Context, db string, m archive.DBMeta) error {
	var failed []error
	for _, s := range m.Settings {
		parts := strings.Split(s[1], ".")
		for i := range parts {
			parts[i] = pgIdent(parts[i])
		}
		target := "DATABASE " + pgIdent(db)
		if s[0] != "" {
			target = "ROLE " + pgIdent(s[0]) + " IN " + target
		}
		sql := "BEGIN;\nSELECT set_config(" + pgText(s[1]) + ", " + pgText(s[2]) + ", true);\nALTER " + target + " SET " +
			strings.Join(parts, ".") + " FROM CURRENT;\nCOMMIT;"
		if _, err := p.query(ctx, pgMaintenance, sql); err != nil {
			failed = append(failed, fmt.Errorf("setting %s: %w", s[1], err))
		}
	}
	return errors.Join(failed...)
}

func (p *postgres) Dump(ctx context.Context, db string, w io.Writer) error {
	return p.exec(ctx, "pg_dump", db, nil, w, "--format=plain")
}

func (p *postgres) CanCreate(ctx context.Context, db string) (bool, error) {
	return p.yes(ctx, pgMaintenance, `SELECT rolsuper OR rolcreatedb AND NOT EXISTS (
		SELECT 1 FROM pg_database WHERE datname = `+pgText(db)+` AND NOT pg_has_role(datdba, 'USAGE'))
		FROM pg_roles WHERE rolname = current_user;`)
}

func (p *postgres) MissingRoles(ctx context.Context, m archive.DBMeta) ([]string, error) {
	have, err := p.query(ctx, pgMaintenance, "SELECT rolname FROM pg_roles;")
	if err != nil {
		return nil, err
	}
	want := append([]string{}, m.Roles...)
	if m.Owner != "" {
		want = append(want, m.Owner)
	}
	for _, g := range m.Grants {
		if f := strings.Split(g, "\t"); len(f) == 3 && f[1] != "" {
			want = append(want, f[1])
		}
	}
	slices.Sort(want)
	return slices.DeleteFunc(slices.Compact(want), func(r string) bool { return slices.Contains(have, r) }), nil
}

func (p *postgres) CreateRoles(ctx context.Context, roles []string) error {
	for _, r := range roles {
		if _, err := p.query(ctx, pgMaintenance, "CREATE ROLE "+pgIdent(r)+" NOLOGIN;"); err != nil {
			return err
		}
	}
	return nil
}

func (p *postgres) Create(ctx context.Context, db string, m archive.DBMeta) error {
	name := pgIdent(db)
	create := "CREATE DATABASE " + name + " TEMPLATE template0"
	for _, part := range [][2]string{{" ENCODING ", m.Charset}, {" LC_COLLATE ", m.Collation}, {" LC_CTYPE ", m.Ctype}} {
		if part[1] != "" {
			create += part[0] + pgText(part[1])
		}
	}
	var sql strings.Builder
	if m.Owner != "" {
		sql.WriteString("ALTER DATABASE " + name + " OWNER TO " + pgIdent(m.Owner) + ";\n")
	}
	if len(m.Grants) > 0 {
		sql.WriteString("REVOKE ALL ON DATABASE " + name + " FROM PUBLIC;\n")
	}
	for _, g := range m.Grants {
		f := strings.Split(g, "\t")
		if len(f) != 3 || !pgRight.MatchString(f[0]) {
			return errors.New("the backup has an invalid database permission")
		}
		to := "PUBLIC"
		if f[1] != "" {
			to = pgIdent(f[1])
		}
		sql.WriteString("GRANT " + f[0] + " ON DATABASE " + name + " TO " + to)
		if f[2] == "t" {
			sql.WriteString(" WITH GRANT OPTION")
		}
		sql.WriteString(";\n")
	}
	if _, err := p.query(ctx, pgMaintenance, create+";"); err != nil {
		return err
	}
	if sql.Len() == 0 {
		return nil
	}
	_, err := p.query(ctx, pgMaintenance, sql.String())
	if err != nil {
		err = errors.Join(err, p.Drop(context.WithoutCancel(ctx), db))
	}
	return err
}

func (p *postgres) Drop(ctx context.Context, db string) error {
	version, err := p.version(ctx)
	if err != nil {
		return err
	}
	sql := "DROP DATABASE IF EXISTS " + pgIdent(db)
	if version >= 13 {
		sql += " WITH (FORCE);"
	} else {
		sql = "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE pid <> pg_backend_pid() AND datname = " + pgText(db) + ";\n" + sql + ";"
	}
	_, err = p.query(ctx, pgMaintenance, sql)
	return err
}

// dropSubscriptions lets a copy of a replicating database be dropped. The slot belongs to the original, so it stays.
func (p *postgres) dropSubscriptions(ctx context.Context, db string) error {
	version, err := p.version(ctx)
	if err != nil || version < 10 {
		return err
	}
	if ok, err := p.Exists(ctx, db); err != nil || !ok {
		return err
	}
	names, err := p.query(ctx, db, "SELECT s.subname FROM pg_subscription s JOIN pg_database d ON d.oid = s.subdbid WHERE d.datname = current_database();")
	for _, n := range names {
		sub := "SUBSCRIPTION " + pgIdent(n)
		_, derr := p.query(ctx, db, "ALTER "+sub+" DISABLE;\nALTER "+sub+" SET (slot_name = NONE);\nDROP "+sub+";")
		err = errors.Join(err, derr)
	}
	return err
}

func (p *postgres) Load(ctx context.Context, db string, r io.Reader) error {
	return p.psql(ctx, db, r, io.Discard)
}

func (p *postgres) Tables(ctx context.Context, db string) ([]string, error) {
	return p.query(ctx, db, `SELECT n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%'
		AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e') ORDER BY 1;`)
}
