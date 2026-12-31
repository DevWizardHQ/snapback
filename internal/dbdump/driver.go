// Package dbdump dumps and restores databases with each server's own programs.
package dbdump

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

type Conn struct {
	Type, Host string
	Port       int
	Socket     string
	User       string
	Password   string
	TempDir    string
	Container  string   // a Docker container the server runs in, or empty
	Known      []string // names from the settings, for databases that no server can list
}

type Driver interface {
	Tools() error
	Ping(ctx context.Context) error
	List(ctx context.Context) ([]string, error)
	Size(ctx context.Context, db string) (int64, error)
	Inspect(ctx context.Context, db string) (archive.DBMeta, error)
	// Tables names what a dump must hold, or nothing when the dump proves itself.
	Tables(ctx context.Context, db string) ([]string, error)
	Dump(ctx context.Context, db string, w io.Writer) error
	Exists(ctx context.Context, db string) (bool, error)
	CanCreate(ctx context.Context, db string) (bool, error)
	MissingRoles(ctx context.Context, m archive.DBMeta) ([]string, error)
	CreateRoles(ctx context.Context, roles []string) error
	Create(ctx context.Context, db string, m archive.DBMeta) error
	Drop(ctx context.Context, db string) error
	Load(ctx context.Context, db string, r io.Reader) error
	// Settings comes after Load, since a setting such as read-only would stop the loading.
	Settings(ctx context.Context, db string, m archive.DBMeta) error
}

func Open(c Conn, r runner.Runner) (Driver, error) {
	t := &tools{run: r, container: c.Container, tempDir: c.TempDir}
	switch c.Type {
	case "mysql", "mariadb":
		return &mysql{conn: c, run: t}, nil
	case "postgresql":
		return &postgres{conn: c, run: t}, nil
	case "mongodb":
		return &mongo{conn: c, run: t}, nil
	case "redis":
		return &redis{conn: c, run: t}, nil
	case "sqlite":
		if c.Container != "" {
			return nil, errors.New("a SQLite database is a file; give its path on this server")
		}
		return &sqlite{conn: c, run: t}, nil
	}
	return nil, fmt.Errorf("unknown database type %q", c.Type)
}

func lines(b *bytes.Buffer) []string {
	var out []string
	for _, l := range strings.Split(b.String(), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}
