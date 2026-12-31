package dbdump

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

var (
	eventsBegin = []byte("/*!50106 SET @save_time_zone= @@TIME_ZONE */")
	eventsEnd   = []byte("/*!50106 SET TIME_ZONE= @save_time_zone */")
)

// withoutEvents leaves the scheduled events out of a MySQL dump, so that loading a test copy never runs one.
type withoutEvents struct {
	in      *bufio.Reader
	rest    []byte
	inside  bool
	midLine bool
}

func WithoutEvents(r io.Reader) io.Reader {
	return &withoutEvents{in: bufio.NewReaderSize(r, 64<<10)}
}

func (w *withoutEvents) Read(p []byte) (int, error) {
	for len(w.rest) == 0 {
		piece, err := w.in.ReadSlice('\n')
		if len(piece) == 0 && err != nil {
			if err == io.EOF && w.inside {
				err = errors.New("the events in this dump have no end")
			}
			return 0, err
		}
		start := !w.midLine
		w.midLine = errors.Is(err, bufio.ErrBufferFull)
		if err != nil && !w.midLine && err != io.EOF {
			return 0, err
		}
		if start && bytes.HasPrefix(piece, eventsBegin) {
			w.inside = true
		}
		if !w.inside {
			w.rest = piece
		}
		if start && bytes.HasPrefix(piece, eventsEnd) {
			w.inside = false
		}
	}
	n := copy(p, w.rest)
	w.rest = w.rest[n:]
	return n, nil
}

// CheckSnapshot reads a whole Redis snapshot and compares its checksum.
func CheckSnapshot(r io.Reader) error { return copyRDB(io.Discard, r) }

// Family names the servers that can load each other's dumps.
func Family(kind string) string {
	if kind == "mariadb" {
		return "mysql"
	}
	return kind
}
