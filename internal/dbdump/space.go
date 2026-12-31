package dbdump

import (
	"bytes"
	"context"
	"regexp"
	"strconv"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

var dfFree = regexp.MustCompile(`\s(\d+)\s+\d+%`)

// FreeSpace is the room where a server on this machine keeps its data. It is -1 when nobody can tell.
func FreeSpace(ctx context.Context, d Driver) int64 {
	var c Conn
	var t *tools
	var folder string
	switch d := d.(type) {
	case *mysql:
		c, t = d.conn, d.run
		if rows, err := d.query(ctx, "SELECT @@datadir"); err == nil && len(rows) > 0 {
			folder = rows[0]
		}
	case *postgres:
		c, t = d.conn, d.run
		if rows, err := d.query(ctx, pgMaintenance, "SHOW data_directory;"); err == nil && len(rows) > 0 {
			folder = rows[0]
		}
	case *mongo:
		c, t = d.conn, d.run
		_ = d.ask(ctx, &folder, `var p = c.getSiblingDB("admin").runCommand({getCmdLineOpts: 1}).parsed; out = p && p.storage && p.storage.dbPath || "/data/db"`)
	}
	if folder == "" || c.Container == "" && c.Socket == "" && c.Host != "" && !config.LocalHost(c.Host) {
		return -1
	}
	var out bytes.Buffer
	if t.Run(ctx, runner.Cmd{Name: "df", Args: []string{"-Pk", folder}, Stdout: &out}) != nil {
		return -1
	}
	m := dfFree.FindSubmatch(out.Bytes())
	if m == nil {
		return -1
	}
	n, err := strconv.ParseInt(string(m[1]), 10, 64)
	if err != nil {
		return -1
	}
	return n * 1024
}
