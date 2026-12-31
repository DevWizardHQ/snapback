// Package dbdump dumps and restores databases with each server's own programs.
package dbdump

import (
	"bytes"
	"context"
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
}

type Driver interface {
	Tools() error
	Ping(ctx context.Context) error
	List(ctx context.Context) ([]string, error)
	Size(ctx context.Context, db string) (int64, error)
	Inspect(ctx context.Context, db string) (archive.DBMeta, error)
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
	switch c.Type {
	case "mysql", "mariadb":
		return &mysql{conn: c, run: r}, nil
	case "postgresql":
		return &postgres{conn: c, run: r}, nil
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
