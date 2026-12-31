package dbdump

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

var mongoSystem = []string{"admin", "config", "local"}

type mongo struct {
	conn Conn
	run  *tools
	from map[string]string // the name in the dump of each database that Create announced
}

func (m *mongo) Tools() error {
	if err := m.run.ready(); err != nil {
		return err
	}
	for _, n := range [][2]string{{"mongodump", "mongodb-database-tools"}, {"mongorestore", "mongodb-database-tools"}, {"mongosh", "mongodb-mongosh"}} {
		if m.run.Look(n[0]) != nil {
			return fmt.Errorf("%s is not installed; install the %s package", n[0], n[1])
		}
	}
	return nil
}

func mongoEscape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// uri also takes a host that is a whole address, as a cluster or TLS needs.
func (m *mongo) uri() (string, error) {
	scheme, host, path, query := "mongodb", m.conn.Host, "/", url.Values{}
	if s, rest, ok := strings.Cut(host, "://"); ok {
		if s != "mongodb" && s != "mongodb+srv" {
			return "", fmt.Errorf("host %s://: use mongodb:// or mongodb+srv://", s)
		}
		scheme = s
		rest, raw, _ := strings.Cut(rest, "?")
		host, path, _ = strings.Cut(rest, "/")
		path = "/" + path
		if strings.Contains(host, "@") {
			return "", errors.New("give the user and the password on their own, not in the address")
		}
		var err error
		if query, err = url.ParseQuery(raw); err != nil {
			return "", errors.New("the options of the address are not valid")
		}
	} else {
		switch {
		case m.conn.Socket != "":
			host = mongoEscape(m.conn.Socket)
		case host == "":
			host = "localhost"
		}
		if m.conn.Port != 0 && m.conn.Socket == "" {
			host = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(m.conn.Port))
		}
		query.Set("directConnection", "true")
	}
	if !query.Has("serverSelectionTimeoutMS") {
		query.Set("serverSelectionTimeoutMS", "15000")
	}
	user := ""
	if m.conn.User != "" {
		user = mongoEscape(m.conn.User) + ":" + mongoEscape(m.conn.Password) + "@"
		if path == "/" && !query.Has("authSource") {
			query.Set("authSource", "admin")
		}
	}
	return scheme + "://" + user + host + path + "?" + query.Encode(), nil
}

// hide takes the escaped password out of an error; the redactor only knows the plain one.
func (m *mongo) hide(err error) error {
	var exit *runner.ExitError
	if p := mongoEscape(m.conn.Password); len(p) > 3 && errors.As(err, &exit) {
		exit.Stderr = strings.ReplaceAll(exit.Stderr, p, "***")
	}
	return err
}

const mongoAnswer = "SNAPBACK "

// ask runs a script with the connection c and the arguments a, and reads the value it leaves in out.
func (m *mongo) ask(ctx context.Context, out any, script string, args ...string) error {
	uri, err := m.uri()
	if err != nil {
		return err
	}
	given, err := json.Marshal(args)
	if err != nil {
		return err
	}
	var said bytes.Buffer
	err = m.run.Run(ctx, runner.Cmd{Name: "mongosh", Stdout: &said, Env: []string{"SNAPBACK_URI=" + uri, "SNAPBACK_ARGS=" + string(given)},
		Args: []string{"--nodb", "--quiet", "--norc", "--eval",
			`var c = connect(process.env.SNAPBACK_URI); var a = JSON.parse(process.env.SNAPBACK_ARGS); var out; ` + script +
				`; print("` + mongoAnswer + `" + JSON.stringify(out))`}})
	if err != nil {
		// mongosh writes its errors to the output.
		var exit *runner.ExitError
		if errors.As(err, &exit) && exit.Stderr == "" {
			exit.Stderr = strings.TrimSpace(said.String())
		}
		return m.hide(err)
	}
	for _, l := range lines(&said) {
		if text, ok := strings.CutPrefix(l, mongoAnswer); ok {
			return json.Unmarshal([]byte(text), out)
		}
	}
	return errors.New("unexpected answer from mongosh")
}

func (m *mongo) Ping(ctx context.Context) error {
	var ok int
	return m.ask(ctx, &ok, `out = Number(c.getSiblingDB("admin").runCommand({ping: 1}).ok)`)
}

func (m *mongo) List(ctx context.Context) ([]string, error) {
	var names []string
	err := m.ask(ctx, &names, `var r = c.getSiblingDB("admin").runCommand({listDatabases: 1, nameOnly: true}); if (!r.ok) throw new Error(r.errmsg); out = r.databases.map(d => d.name)`)
	slices.Sort(names)
	return slices.DeleteFunc(names, func(n string) bool { return slices.Contains(mongoSystem, n) }), err
}

func (m *mongo) Size(ctx context.Context, db string) (int64, error) {
	var n float64
	err := m.ask(ctx, &n, `out = Number(c.getSiblingDB(a[0]).stats().dataSize)`, db)
	return int64(n), err
}

func (m *mongo) Exists(ctx context.Context, db string) (bool, error) {
	var names []string
	err := m.ask(ctx, &names, `var r = c.getSiblingDB("admin").runCommand({listDatabases: 1, nameOnly: true}); if (!r.ok) throw new Error(r.errmsg); out = r.databases.map(d => d.name)`)
	return slices.Contains(names, db), err
}

func (m *mongo) Inspect(ctx context.Context, db string) (archive.DBMeta, error) {
	ok, err := m.Exists(ctx, db)
	if err == nil && !ok {
		err = fmt.Errorf("database %q does not exist", db)
	}
	return archive.DBMeta{Name: db, Type: "mongodb"}, err
}

func (m *mongo) tool(ctx context.Context, name string, in io.Reader, out io.Writer, args ...string) error {
	uri, err := m.uri()
	if err != nil {
		return err
	}
	quoted, err := json.Marshal(uri)
	if err != nil {
		return err
	}
	// "&" would be escaped, which YAML reads the same.
	return m.hide(m.run.RunWithFile(ctx, runner.Cmd{Name: name, Args: args, Stdin: in, Stdout: out}, "--config=", "uri: "+string(quoted)+"\n"))
}

func (m *mongo) Dump(ctx context.Context, db string, w io.Writer) error {
	return m.tool(ctx, "mongodump", nil, w, "--db="+db, "--archive")
}

func (m *mongo) CanCreate(ctx context.Context, db string) (bool, error) {
	var ok bool
	err := m.ask(ctx, &ok, `var s = c.getSiblingDB("admin").runCommand({connectionStatus: 1, showPrivileges: true}).authInfo;
		out = s.authenticatedUsers.length == 0 || ["insert", "createCollection", "createIndex", "dropDatabase"].every(w => s.authenticatedUserPrivileges.some(p =>
			(p.resource.anyResource || (p.resource.db === "" || p.resource.db === a[0]) && p.resource.collection === "") && p.actions.includes(w)))`, db)
	return ok, err
}

func (m *mongo) MissingRoles(context.Context, archive.DBMeta) ([]string, error) { return nil, nil }
func (m *mongo) CreateRoles(context.Context, []string) error                    { return nil }

// Create only remembers the names: MongoDB makes a database with its first collection.
func (m *mongo) Create(_ context.Context, db string, meta archive.DBMeta) error {
	if m.from == nil {
		m.from = map[string]string{}
	}
	m.from[db] = meta.Name
	return nil
}

func (m *mongo) Drop(ctx context.Context, db string) error {
	var ok int
	return m.ask(ctx, &ok, `var r = c.getSiblingDB(a[0]).dropDatabase(); if (!r.ok) throw new Error(r.errmsg); out = Number(r.ok)`, db)
}

func (m *mongo) Load(ctx context.Context, db string, r io.Reader) error {
	pattern := strings.NewReplacer(`\`, `\\`, `*`, `\*`).Replace(m.from[db]) + ".*"
	args := []string{"--archive", "--stopOnError", "--nsInclude=" + pattern}
	if m.from[db] != db {
		args = append(args, "--nsFrom="+pattern, "--nsTo="+db+".*")
	}
	return m.tool(ctx, "mongorestore", r, io.Discard, args...)
}

func (m *mongo) Settings(context.Context, string, archive.DBMeta) error { return nil }

func (m *mongo) Tables(ctx context.Context, db string) (names []string, err error) {
	err = m.ask(ctx, &names, `out = c.getSiblingDB(a[0]).getCollectionInfos({type: "collection"}, {nameOnly: true}).map(i => i.name).filter(n => !n.startsWith("system.")).sort()`, db)
	return names, err
}
