package dbdump

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc64"
	"io"
	"regexp"
)

const (
	rdbSum  = 8
	rdbMark = 40
)

var (
	redisCRC = crc64.MakeTable(0x95ac9329ac4bc9b5) // Jones, as in Redis's crc64.c
	rdbEnd   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// rdbWriter passes a Redis snapshot on, and checks how it starts and the checksum at its end. redis-cli leaves a mark of
// 40 characters behind a snapshot that it writes to its output; the mark is left out.
type rdbWriter struct {
	out  io.Writer
	head []byte
	tail []byte
	sum  uint64
}

func (w *rdbWriter) Write(p []byte) (int, error) {
	if missing := 9 - len(w.head); missing > 0 {
		w.head = append(w.head, p[:min(missing, len(p))]...)
	}
	w.tail = append(w.tail, p...)
	if extra := len(w.tail) - rdbSum - rdbMark; extra > 0 {
		if err := w.pass(extra); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (w *rdbWriter) pass(n int) error {
	w.sum = ^crc64.Update(^w.sum, redisCRC, w.tail[:n])
	_, err := w.out.Write(w.tail[:n])
	w.tail = append(w.tail[:0], w.tail[n:]...)
	return err
}

func (w *rdbWriter) finish() error {
	if !bytes.HasPrefix(w.head, []byte("REDIS")) && !bytes.HasPrefix(w.head, []byte("VALKEY")) {
		return errors.New("this is not a Redis snapshot")
	}
	if n := len(w.tail) - rdbMark; n >= rdbSum && rdbEnd.Match(w.tail[n:]) {
		w.tail = w.tail[:n]
	}
	if len(w.tail) < rdbSum {
		return errors.New("the Redis snapshot is not complete")
	}
	if err := w.pass(len(w.tail) - rdbSum); err != nil {
		return err
	}
	// Zero means that the server has checksums turned off.
	if want := binary.LittleEndian.Uint64(w.tail); want != 0 && want != w.sum {
		return errors.New("the Redis snapshot is damaged or not complete")
	}
	_, err := w.out.Write(w.tail)
	return err
}

func copyRDB(out io.Writer, in io.Reader) error {
	w := &rdbWriter{out: out}
	if _, err := io.Copy(w, in); err != nil {
		return err
	}
	return w.finish()
}
