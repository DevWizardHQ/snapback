package dbdump

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
)

var (
	eventsBegin = []byte("/*!50106 SET @save_time_zone= @@TIME_ZONE */")
	eventsEnd   = []byte("/*!50106 SET TIME_ZONE= @save_time_zone */")
)

// lineFilter changes a dump line by line. A line longer than the buffer comes in pieces, of which only the first has start.
type lineFilter struct {
	in      *bufio.Reader
	change  func(piece []byte, start bool) []byte
	end     func() error
	rest    []byte
	midLine bool
}

func (w *lineFilter) Read(p []byte) (int, error) {
	for len(w.rest) == 0 {
		piece, err := w.in.ReadSlice('\n')
		if len(piece) == 0 && err != nil {
			if err == io.EOF && w.end() != nil {
				err = w.end()
			}
			return 0, err
		}
		start := !w.midLine
		w.midLine = errors.Is(err, bufio.ErrBufferFull)
		if err != nil && !w.midLine && err != io.EOF {
			return 0, err
		}
		w.rest = w.change(piece, start)
	}
	n := copy(p, w.rest)
	w.rest = w.rest[n:]
	return n, nil
}

// WithoutEvents leaves the scheduled events out of a MySQL dump, so that loading a test copy never runs one.
func WithoutEvents(r io.Reader) io.Reader {
	inside := false
	return &lineFilter{in: bufio.NewReaderSize(r, 64<<10), change: func(piece []byte, start bool) []byte {
		if start && bytes.HasPrefix(piece, eventsBegin) {
			inside = true
		}
		out := piece
		if inside {
			out = nil
		}
		if start && bytes.HasPrefix(piece, eventsEnd) {
			inside = false
		}
		return out
	}, end: func() error {
		if inside {
			return errors.New("the events in this dump have no end")
		}
		return nil
	}}
}

// mysqldump writes this line around routines and triggers, with the name of the database that was dumped.
var alterDatabase = regexp.MustCompile("^ALTER DATABASE `(?:[^`]|``)+` (CHARACTER SET \\w+ COLLATE \\w+ *;+\\s*)$")

// intoDatabase makes a MySQL dump change only the database it is loaded into.
func intoDatabase(r io.Reader, ident string) io.Reader {
	return &lineFilter{in: bufio.NewReaderSize(r, 64<<10), change: func(piece []byte, start bool) []byte {
		if start && bytes.HasPrefix(piece, []byte("ALTER DATABASE ")) {
			if m := alterDatabase.FindSubmatch(piece); m != nil {
				return append([]byte("ALTER DATABASE "+ident+" "), m[1]...)
			}
		}
		return piece
	}, end: func() error { return nil }}
}

// CheckSnapshot reads a whole Redis snapshot and compares its checksum.
func CheckSnapshot(r io.Reader) error { return copyRDB(io.Discard, r) }

// DropCopy removes a database that a restore test made.
func DropCopy(ctx context.Context, d Driver, db string) error {
	if p, ok := d.(*postgres); ok {
		if err := p.dropSubscriptions(ctx, db); err != nil {
			return err
		}
	}
	return d.Drop(ctx, db)
}

// Family names the servers that can load each other's dumps.
func Family(kind string) string {
	if kind == "mariadb" {
		return "mysql"
	}
	return kind
}
