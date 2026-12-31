package dbdump

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

var (
	mysqlSystem   = []string{"information_schema", "performance_schema", "mysql", "sys", "ndbinfo"}
	mysqlWord     = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	mysqlGrant    = regexp.MustCompile("^GRANT (.+) ON (\\*|`(?:[^`]|``)*`)\\.\\* TO ")
	mysqlOptional = [][2]string{{"--events", "--events"}, {"--set-gtid-purged", "--set-gtid-purged=OFF"},
		{"--no-tablespaces", "--no-tablespaces"}, {"--column-statistics", "--column-statistics=0"}}
)

type mysql struct {
	conn Conn
	run  runner.Runner
}

func (m *mysql) tool(kind string) (string, error) {
	names := map[string][]string{"dump": {"mysqldump", "mariadb-dump"}, "client": {"mysql", "mariadb"}}[kind]
	hint := "mysql-client"
	if m.conn.Type == "mariadb" {
		slices.Reverse(names)
		hint = "mariadb-client"
	}
	for _, n := range names {
		if m.run.Look(n) == nil {
			return n, nil
		}
	}
	return "", fmt.Errorf("%s is not installed; install the %s package", names[0], hint)
}

func (m *mysql) Tools() error {
	_, dumpErr := m.tool("dump")
	_, clientErr := m.tool("client")
	return errors.Join(dumpErr, clientErr)
}

func mysqlQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s) + `"`
}

func (m *mysql) optionFile() (string, error) {
	f, err := os.CreateTemp(m.conn.TempDir, ".snapback-my-*")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("[client]\ndefault-character-set=utf8mb4\n")
	if m.conn.Socket != "" {
		fmt.Fprintf(&b, "socket=%s\n", mysqlQuote(m.conn.Socket))
	} else {
		fmt.Fprintf(&b, "host=%s\n", mysqlQuote(m.conn.Host))
	}
	if m.conn.Port != 0 {
		fmt.Fprintf(&b, "port=%d\n", m.conn.Port)
	}
	fmt.Fprintf(&b, "user=%s\npassword=%s\n", mysqlQuote(m.conn.User), mysqlQuote(m.conn.Password))
	_, err = f.WriteString(b.String())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return f.Name(), err
}

func (m *mysql) exec(ctx context.Context, kind string, in io.Reader, out io.Writer, args ...string) error {
	name, err := m.tool(kind)
	if err != nil {
		return err
	}
	file, err := m.optionFile()
	if err != nil {
		return err
	}
	defer os.Remove(file)
	return m.run.Run(ctx, runner.Cmd{Name: name, Args: append([]string{"--defaults-file=" + file}, args...), Stdin: in, Stdout: out})
}

func (m *mysql) query(ctx context.Context, sql string) ([]string, error) {
	var out bytes.Buffer
	err := m.exec(ctx, "client", strings.NewReader(sql+";\n"), &out, "--batch", "--raw", "--skip-column-names")
	if err != nil {
		return nil, err
	}
	return lines(&out), nil
}

// text writes a string as hex, which needs no escaping in any SQL mode.
func (m *mysql) text(s string) string { return fmt.Sprintf("CONVERT(X'%x' USING utf8mb4)", s) }

func (m *mysql) ident(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }

func (m *mysql) Ping(ctx context.Context) error {
	_, err := m.query(ctx, "SELECT 1")
	return err
}

func (m *mysql) List(ctx context.Context) ([]string, error) {
	all, err := m.query(ctx, "SELECT schema_name FROM information_schema.schemata ORDER BY schema_name")
	return slices.DeleteFunc(all, func(n string) bool { return slices.Contains(mysqlSystem, strings.ToLower(n)) }), err
}

func (m *mysql) Size(ctx context.Context, db string) (int64, error) {
	rows, err := m.query(ctx, "SELECT CAST(COALESCE(SUM(data_length + index_length), 0) AS UNSIGNED) FROM information_schema.tables WHERE table_schema = "+m.text(db))
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return strconv.ParseInt(rows[0], 10, 64)
}

func (m *mysql) Exists(ctx context.Context, db string) (bool, error) {
	rows, err := m.query(ctx, "SELECT 1 FROM information_schema.schemata WHERE schema_name = "+m.text(db))
	return len(rows) > 0, err
}

func (m *mysql) Inspect(ctx context.Context, db string) (archive.DBMeta, error) {
	meta := archive.DBMeta{Name: db, Type: m.conn.Type}
	rows, err := m.query(ctx, "SELECT CONCAT(default_character_set_name, ' ', default_collation_name) FROM information_schema.schemata WHERE schema_name = "+m.text(db))
	if err != nil {
		return meta, err
	}
	if len(rows) == 0 {
		return meta, fmt.Errorf("database %q does not exist", db)
	}
	meta.Charset, meta.Collation, _ = strings.Cut(rows[0], " ")
	return meta, nil
}

func (m *mysql) Dump(ctx context.Context, db string, w io.Writer) error {
	name, err := m.tool("dump")
	if err != nil {
		return err
	}
	var help bytes.Buffer
	if err := m.run.Run(ctx, runner.Cmd{Name: name, Args: []string{"--no-defaults", "--help"}, Stdout: &help}); err != nil {
		return err
	}
	args := []string{"--single-transaction", "--quick", "--routines", "--triggers", "--hex-blob", "--default-character-set=utf8mb4"}
	for _, o := range mysqlOptional {
		if strings.Contains(help.String(), o[0]) {
			args = append(args, o[1])
		}
	}
	return m.exec(ctx, "dump", nil, w, append(args, "--", db)...)
}

func (m *mysql) CanCreate(ctx context.Context, db string) (bool, error) {
	rows, err := m.query(ctx, "SHOW GRANTS")
	for _, row := range rows {
		g := mysqlGrant.FindStringSubmatch(row)
		if g == nil || g[2] != "*" && !likeMatch(strings.ReplaceAll(strings.Trim(g[2], "`"), "``", "`"), db) {
			continue
		}
		rights := strings.Split(g[1], ", ")
		if slices.Contains(rights, "ALL PRIVILEGES") || slices.Contains(rights, "CREATE") && slices.Contains(rights, "DROP") {
			return true, nil
		}
	}
	return false, err
}

func likeMatch(pattern, s string) bool {
	var re strings.Builder
	escaped := false
	for _, r := range pattern {
		switch {
		case !escaped && r == '\\':
			escaped = true
			continue
		case !escaped && r == '%':
			re.WriteString(".*")
		case !escaped && r == '_':
			re.WriteString(".")
		default:
			re.WriteString(regexp.QuoteMeta(string(r)))
		}
		escaped = false
	}
	ok, _ := regexp.MatchString("(?s)^"+re.String()+"$", s)
	return ok
}

func (m *mysql) MissingRoles(context.Context, archive.DBMeta) ([]string, error) { return nil, nil }
func (m *mysql) CreateRoles(context.Context, []string) error                    { return nil }

func (m *mysql) Create(ctx context.Context, db string, meta archive.DBMeta) error {
	sql := "CREATE DATABASE " + m.ident(db)
	for _, part := range [][2]string{{" CHARACTER SET ", meta.Charset}, {" COLLATE ", meta.Collation}} {
		if part[1] == "" {
			continue
		}
		if !mysqlWord.MatchString(part[1]) {
			return fmt.Errorf("the backup has an invalid character set %q", part[1])
		}
		sql += part[0] + part[1]
	}
	_, err := m.query(ctx, sql)
	return err
}

func (m *mysql) Drop(ctx context.Context, db string) error {
	ids, err := m.query(ctx, "SELECT id FROM information_schema.processlist WHERE id <> CONNECTION_ID() AND db = "+m.text(db))
	if err != nil {
		return err
	}
	for _, id := range ids {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			// A session may end by itself or belong to a user we cannot stop; DROP then waits or fails.
			_, _ = m.query(ctx, fmt.Sprintf("KILL %d", n))
		}
	}
	_, err = m.query(ctx, "DROP DATABASE IF EXISTS "+m.ident(db))
	return err
}

func (m *mysql) Load(ctx context.Context, db string, r io.Reader) error {
	br := bufio.NewReader(r)
	// Older clients cannot read the sandbox marker that newer MariaDB dumps start with.
	if head, _ := br.Peek(64); bytes.HasPrefix(head, []byte("/*")) && bytes.Contains(head, []byte("enable the sandbox mode")) {
		if _, err := br.ReadString('\n'); err != nil {
			return err
		}
	}
	return m.exec(ctx, "client", br, nil, "--binary-mode", "--database="+db)
}

func (m *mysql) Settings(context.Context, string, archive.DBMeta) error { return nil }
