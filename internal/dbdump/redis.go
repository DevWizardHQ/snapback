package dbdump

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

// RedisName is the one item a Redis server has, because it is saved and restored as a whole.
const RedisName = "redis"

const redisPowerTime = 10 * time.Minute

var (
	ErrRedisStop = errors.New("Snapback cannot stop and start this Redis")
	ErrUntouched = errors.New("the data in Redis was not changed")

	redisError   = regexp.MustCompile(`^(\(error\) )?(ERR|NOAUTH|WRONGPASS|NOPERM|LOADING|MASTERDOWN|MISCONF|DENIED|READONLY)\b`)
	serviceUnit  = regexp.MustCompile(`([^/]+\.service)\s*$`)
	redisProgram = regexp.MustCompile(`^(redis|valkey)-server`)
	procDir      = "/proc"
)

type redis struct {
	conn Conn
	run  *tools
	plan *redisPlan
}

// redisPlan is what a restore must know before Redis is stopped.
type redisPlan struct {
	unit           string // systemd service on this server; empty in a container
	dir, file      string
	appendOnly     bool
	appendDir, aof string // appendDir is empty before Redis 7
	uid, gid       int
}

func (r *redis) client() (string, error) {
	for _, n := range []string{"redis-cli", "valkey-cli"} {
		if r.run.Look(n) == nil {
			return n, nil
		}
	}
	return "", errors.New("redis-cli is not installed; install the redis-tools package")
}

func (r *redis) Tools() error {
	if err := r.run.ready(); err != nil {
		return err
	}
	_, err := r.client()
	return err
}

func (r *redis) cli(ctx context.Context, out io.Writer, args ...string) error {
	name, err := r.client()
	if err != nil {
		return err
	}
	var at []string
	switch host, tls := strings.CutPrefix(r.conn.Host, "rediss://"); {
	case r.conn.Socket != "":
		at = append(at, "-s", r.conn.Socket)
	default:
		if host != "" {
			at = append(at, "-h", host)
		}
		if tls {
			at = append(at, "--tls")
		}
	}
	if r.conn.Port != 0 {
		at = append(at, "-p", strconv.Itoa(r.conn.Port))
	}
	if r.conn.User != "" {
		at = append(at, "--user", r.conn.User)
	}
	var env []string
	if r.conn.Password != "" {
		env = []string{"REDISCLI_AUTH=" + r.conn.Password}
	}
	return r.run.Run(ctx, runner.Cmd{Name: name, Args: append(at, args...), Env: env, Stdout: out})
}

// ask sends one command. An older redis-cli ends well although the server refused it.
func (r *redis) ask(ctx context.Context, args ...string) (string, error) {
	var out bytes.Buffer
	if err := r.cli(ctx, &out, args...); err != nil {
		return "", err
	}
	text := strings.TrimSpace(strings.ReplaceAll(out.String(), "\r", ""))
	if redisError.MatchString(text) {
		return "", fmt.Errorf("Redis says: %s", text)
	}
	return text, nil
}

func (r *redis) info(ctx context.Context) (map[string]string, error) {
	text, err := r.ask(ctx, "INFO")
	out := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok {
			out[k] = v
		}
	}
	return out, err
}

func (r *redis) setting(ctx context.Context, name string) (string, error) {
	text, err := r.ask(ctx, "CONFIG", "GET", name)
	_, value, _ := strings.Cut(text, "\n")
	return value, err
}

func (r *redis) Ping(ctx context.Context) error {
	got, err := r.ask(ctx, "PING")
	if err == nil && got != "PONG" {
		err = fmt.Errorf("Redis answered %q", got)
	}
	return err
}

func (r *redis) List(context.Context) ([]string, error) { return []string{RedisName}, nil }

func (r *redis) Size(ctx context.Context, _ string) (int64, error) {
	info, err := r.info(ctx)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(info["used_memory"], 10, 64)
}

func (r *redis) Inspect(context.Context, string) (archive.DBMeta, error) {
	return archive.DBMeta{Name: RedisName, Type: "redis"}, nil
}

func (r *redis) Dump(ctx context.Context, _ string, w io.Writer) error {
	snapshot := &rdbWriter{out: w}
	if err := r.cli(ctx, snapshot, "--rdb", "-"); err != nil {
		return err
	}
	return snapshot.finish()
}

func (r *redis) Exists(_ context.Context, db string) (bool, error) {
	if db != RedisName {
		return false, errors.New("Redis can only be restored as a whole, under its own name")
	}
	return true, nil
}

func (r *redis) CanCreate(ctx context.Context, _ string) (bool, error) {
	_, err := r.prepare(ctx)
	return err == nil, err
}

func (r *redis) MissingRoles(context.Context, archive.DBMeta) ([]string, error) { return nil, nil }
func (r *redis) CreateRoles(context.Context, []string) error                    { return nil }
func (r *redis) Create(context.Context, string, archive.DBMeta) error           { return nil }

// Drop does nothing: Load replaces everything while Redis is stopped.
func (r *redis) Drop(context.Context, string) error                     { return nil }
func (r *redis) Settings(context.Context, string, archive.DBMeta) error { return nil }

func (r *redis) prepare(ctx context.Context) (*redisPlan, error) {
	if r.plan != nil {
		return r.plan, nil
	}
	info, err := r.info(ctx)
	if err != nil {
		return nil, err
	}
	if info["role"] != "master" {
		return nil, errors.New("this Redis is a replica; restore on its master")
	}
	if info["cluster_enabled"] == "1" {
		return nil, errors.New("this Redis is part of a cluster, which Snapback cannot restore")
	}
	p := &redisPlan{}
	if err := r.readSettings(ctx, p); err != nil {
		return nil, err
	}
	if r.conn.Container != "" {
		err = r.prepareContainer(ctx, p)
	} else {
		err = r.prepareService(p, info)
	}
	if err != nil {
		return nil, err
	}
	r.plan = p
	return p, nil
}

func (r *redis) readSettings(ctx context.Context, p *redisPlan) (err error) {
	for name, to := range map[string]*string{"dir": &p.dir, "dbfilename": &p.file, "appendfilename": &p.aof, "appenddirname": &p.appendDir} {
		if *to, err = r.setting(ctx, name); err != nil {
			return err
		}
	}
	appendOnly, err := r.setting(ctx, "appendonly")
	if err != nil {
		return err
	}
	p.appendOnly = appendOnly == "yes"
	if !path.IsAbs(p.dir) || p.file == "" || p.appendOnly && p.aof == "" {
		return errors.New("Redis does not tell where its data is")
	}
	return nil
}

func (r *redis) docker(ctx context.Context, in io.Reader, args ...string) (string, error) {
	var out bytes.Buffer
	err := r.run.run.Run(ctx, runner.Cmd{Name: Docker, Args: args, Stdin: in, Stdout: &out})
	return strings.TrimSpace(out.String()), err
}

func (r *redis) prepareContainer(ctx context.Context, p *redisPlan) error {
	auto, err := r.docker(ctx, nil, "container", "inspect", "--format", "{{.HostConfig.AutoRemove}}", r.conn.Container)
	if err != nil {
		return err
	}
	if auto == "true" {
		return fmt.Errorf("%w: container %s is removed when it stops", ErrRedisStop, r.conn.Container)
	}
	var kind, out bytes.Buffer
	if err := r.run.Run(ctx, runner.Cmd{Name: "stat", Args: []string{"-f", "-c", "%T", p.dir}, Stdout: &kind}); err != nil {
		return err
	}
	if strings.TrimSpace(kind.String()) == "tmpfs" {
		return fmt.Errorf("%w: its data folder %s is in memory and gets lost", ErrRedisStop, p.dir)
	}
	if err := r.run.Run(ctx, runner.Cmd{Name: "stat", Args: []string{"-c", "%u %g", p.dir}, Stdout: &out}); err != nil {
		return err
	}
	_, err = fmt.Sscan(out.String(), &p.uid, &p.gid)
	return err
}

func (r *redis) prepareService(p *redisPlan, info map[string]string) error {
	host := strings.TrimPrefix(r.conn.Host, "rediss://")
	if ip := net.ParseIP(host); host != "" && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("%w, because it is on another server", ErrRedisStop)
	}
	program, _ := os.ReadFile(filepath.Join(procDir, info["process_id"], "comm"))
	group, _ := os.ReadFile(filepath.Join(procDir, info["process_id"], "cgroup"))
	unit := serviceUnit.FindStringSubmatch(string(group))
	if !redisProgram.Match(program) || unit == nil || r.run.Look("systemctl") != nil {
		return fmt.Errorf("%w: it is not a systemd service of this server", ErrRedisStop)
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("%w without root", ErrRedisStop)
	}
	st, err := os.Stat(p.dir)
	if err != nil {
		return err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return ErrRedisStop
	}
	p.unit, p.uid, p.gid = unit[1], int(sys.Uid), int(sys.Gid)
	return nil
}

// file is one file of Redis's data folder. The snapshot itself has no text.
type redisFile struct {
	name     string
	text     string
	snapshot bool
}

// files are what Redis reads at its start. With append-only persistence it ignores the snapshot file, so the snapshot
// becomes the base of the append-only one, under numbers that no old file has.
func (p *redisPlan) files(now time.Time) []redisFile {
	out := []redisFile{{name: p.file, snapshot: true}}
	switch {
	case !p.appendOnly:
	case p.appendDir == "":
		out = append(out, redisFile{name: p.aof, snapshot: true})
	default:
		n := now.Unix()
		base, incr := fmt.Sprintf("%s.%d.base.rdb", p.aof, n), fmt.Sprintf("%s.%d.incr.aof", p.aof, n)
		out = append(out, redisFile{name: path.Join(p.appendDir, base), snapshot: true}, redisFile{name: path.Join(p.appendDir, incr)},
			redisFile{name: path.Join(p.appendDir, p.aof+".manifest"), text: fmt.Sprintf("file %s seq %d type b\nfile %s seq %d type i\n", base, n, incr, n)})
	}
	return out
}

func (r *redis) Load(ctx context.Context, _ string, in io.Reader) error {
	f, err := os.CreateTemp(r.conn.TempDir, "redis-*.rdb")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	err = copyRDB(f, in)
	var p *redisPlan
	if err == nil {
		p, err = r.prepare(ctx)
	}
	if err = errors.Join(err, ctx.Err()); err != nil {
		return fmt.Errorf("%w; %w", err, ErrUntouched)
	}
	// From here on Redis is stopped, so it must be started again whatever happens.
	ctx = context.WithoutCancel(ctx)
	if err := r.replaceData(ctx, p, f); err != nil {
		return err
	}
	// A setting changed while Redis ran is gone after a start, and then Redis may have read its old files.
	now := *p
	if err := r.readSettings(ctx, &now); err != nil || now == *p {
		return err
	}
	r.plan = &now
	return r.replaceData(ctx, r.plan, f)
}

func (r *redis) replaceData(ctx context.Context, p *redisPlan, f *os.File) error {
	if err := r.power(ctx, p, "stop"); err != nil {
		return errors.Join(err, r.power(ctx, p, "start"))
	}
	files, err := p.files(time.Now()), error(nil)
	if p.unit != "" {
		err = p.replace(files, f)
	} else {
		err = r.send(ctx, p, files, f)
	}
	if serr := r.power(ctx, p, "start"); err == nil {
		err = serr
	}
	if err == nil {
		err = r.wait(ctx)
	}
	if err == nil && p.unit == "" && p.appendDir != "" && p.appendOnly {
		r.tidy(ctx, p, files)
	}
	return err
}

func (r *redis) power(ctx context.Context, p *redisPlan, what string) error {
	ctx, cancel := context.WithTimeout(ctx, redisPowerTime)
	defer cancel()
	if p.unit == "" {
		_, err := r.docker(ctx, nil, what, r.conn.Container)
		return err
	}
	return r.run.Run(ctx, runner.Cmd{Name: "systemctl", Args: []string{what, p.unit}})
}

// replace writes into the data folder of a service that is stopped.
func (p *redisPlan) replace(files []redisFile, snapshot *os.File) error {
	if p.appendOnly && p.appendDir != "" {
		if err := os.RemoveAll(filepath.Join(p.dir, p.appendDir)); err != nil {
			return err
		}
		if err := os.Mkdir(filepath.Join(p.dir, p.appendDir), 0o750); err != nil {
			return err
		}
		if err := os.Chown(filepath.Join(p.dir, p.appendDir), p.uid, p.gid); err != nil {
			return err
		}
	}
	for _, file := range files {
		name := filepath.Join(p.dir, file.name)
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			return err
		}
		var from io.Reader = strings.NewReader(file.text)
		if file.snapshot {
			if _, err := snapshot.Seek(0, io.SeekStart); err != nil {
				_ = f.Close()
				return err
			}
			from = snapshot
		}
		_, err = io.Copy(f, from)
		if err = errors.Join(err, f.Chown(p.uid, p.gid), f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return nil
}

// send puts the files into a container that is stopped, which works for volumes too.
func (r *redis) send(ctx context.Context, p *redisPlan, files []redisFile, snapshot *os.File) error {
	st, err := snapshot.Stat()
	if err != nil {
		return err
	}
	read, write := io.Pipe()
	go func() {
		w := tar.NewWriter(write)
		write.CloseWithError(func() error {
			if p.appendOnly && p.appendDir != "" {
				if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: p.appendDir + "/", Mode: 0o755, Uid: p.uid, Gid: p.gid}); err != nil {
					return err
				}
			}
			for _, file := range files {
				h := &tar.Header{Name: file.name, Mode: 0o644, Uid: p.uid, Gid: p.gid, Size: int64(len(file.text)), ModTime: time.Now()}
				var from io.Reader = strings.NewReader(file.text)
				if file.snapshot {
					if _, err := snapshot.Seek(0, io.SeekStart); err != nil {
						return err
					}
					from, h.Size = snapshot, st.Size()
				}
				if err := w.WriteHeader(h); err != nil {
					return err
				}
				if _, err := io.Copy(w, from); err != nil {
					return err
				}
			}
			return w.Close()
		}())
	}()
	defer read.Close()
	_, err = r.docker(ctx, read, "cp", "-", r.conn.Container+":"+p.dir)
	return err
}

// wait lasts until Redis has read its data, however long that is.
func (r *redis) wait(ctx context.Context) error {
	silent := time.Now()
	for {
		ping, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := r.Ping(ping)
		cancel()
		if err == nil {
			return nil
		}
		if strings.Contains(err.Error(), "LOADING") {
			silent = time.Now()
		}
		if time.Since(silent) > 45*time.Second {
			return fmt.Errorf("Redis does not start with the restored data: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Redis is still reading the restored data: %w", err)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// tidy removes the old append-only files, which only take space. It may fail.
func (r *redis) tidy(ctx context.Context, p *redisPlan, files []redisFile) {
	args := []string{path.Join(p.dir, p.appendDir), "-type", "f"}
	for _, f := range files {
		if dir, name := path.Split(f.name); strings.TrimSuffix(dir, "/") == p.appendDir {
			args = append(args, "!", "-name", name)
		}
	}
	_ = r.run.Run(ctx, runner.Cmd{Name: "find", Args: append(slices.Clip(args), "-delete"), Stdout: io.Discard})
}

func (r *redis) Tables(context.Context, string) ([]string, error) { return nil, nil }
