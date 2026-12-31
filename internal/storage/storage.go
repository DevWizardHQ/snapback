// Package storage keeps backups in one destination, through rclone.
package storage

import (
	"context"
	"errors"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

var ErrNotFound = errors.New("not found in storage")

type Object struct {
	Name    string
	Size    int64
	ModTime time.Time
	MD5     string
}

type Progress func(done, total int64)

// Store names are relative to the destination's path.
type Store interface {
	Check(ctx context.Context) error
	Dirs(ctx context.Context, dir string) ([]string, error)
	List(ctx context.Context, dir string) ([]Object, error)
	Stat(ctx context.Context, name string) (Object, error)
	Upload(ctx context.Context, local, name string, p Progress) error
	Download(ctx context.Context, name, local string, p Progress) error
	Sync(ctx context.Context, dir, pattern, localDir string) error
	Put(ctx context.Context, name string, b []byte) error
	Delete(ctx context.Context, name string) error
}

func ServerDir(s config.Server) string { return s.Name + "-" + s.ID }

func Dir(s config.Server, job string) string { return ServerDir(s) + "/" + job }
