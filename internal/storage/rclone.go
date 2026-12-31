package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

const (
	exitDirNotFound  = 3
	exitFileNotFound = 4
)

type rclone struct {
	run  runner.Runner
	env  []string
	args []string
	base string
}

func Open(d config.Destination, k config.S3Keys, r runner.Runner) (Store, error) {
	where := d.Bucket
	if d.Path != "" {
		where = strings.TrimSuffix(where, "/") + "/" + d.Path
	}
	if d.Type == "rclone" {
		return &rclone{run: r, base: d.Remote + ":" + where}, nil
	}
	if d.Type != "s3" {
		return nil, fmt.Errorf("unknown destination type %q", d.Type)
	}
	if k.AccessKeyID == "" || k.SecretAccessKey == "" {
		return nil, errors.New("the storage access key is missing")
	}
	const prefix = "RCLONE_CONFIG_SNAPBACK_"
	env := []string{
		prefix + "TYPE=s3",
		prefix + "PROVIDER=" + d.Provider,
		prefix + "ACCESS_KEY_ID=" + k.AccessKeyID,
		prefix + "SECRET_ACCESS_KEY=" + k.SecretAccessKey,
		prefix + "ACL=private",
	}
	if d.Region != "" {
		env = append(env, prefix+"REGION="+d.Region)
	}
	if d.Endpoint != "" {
		env = append(env, prefix+"ENDPOINT="+d.Endpoint)
	}
	if d.Provider != "AWS" {
		env = append(env, prefix+"NO_CHECK_BUCKET=true")
	}
	return &rclone{run: r, env: env, args: []string{"--config="}, base: "snapback:" + where}, nil
}

var lowMemory = []string{"GOGC=25", "RCLONE_BUFFER_SIZE=0", "RCLONE_S3_UPLOAD_CONCURRENCY=2"}

func (s *rclone) at(name string) string {
	if name == "" {
		return s.base
	}
	return s.base + "/" + name
}

func (s *rclone) exec(ctx context.Context, c runner.Cmd) error {
	c.Name, c.Env, c.Args = "rclone", append(slices.Clone(lowMemory), s.env...), append(c.Args, s.args...)
	err := s.run.Run(ctx, c)
	var ee *runner.ExitError
	if errors.As(err, &ee) {
		if ee.Code == exitDirNotFound || ee.Code == exitFileNotFound {
			return ErrNotFound
		}
		return fmt.Errorf("storage: %s", lastMessage(ee.Stderr))
	}
	return err
}

func lastMessage(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var entry struct{ Level, Msg string }
		if json.Unmarshal([]byte(lines[i]), &entry) != nil {
			return lines[i]
		}
		if entry.Level != "info" && entry.Msg != "" {
			return entry.Msg
		}
	}
	return "rclone failed"
}

type entry struct {
	Name    string
	Size    int64
	ModTime time.Time
	IsDir   bool
	Hashes  map[string]string
}

func (e entry) object() Object {
	return Object{Name: e.Name, Size: e.Size, ModTime: e.ModTime, MD5: e.Hashes["md5"]}
}

func (s *rclone) json(ctx context.Context, into any, args ...string) error {
	var out bytes.Buffer
	if err := s.exec(ctx, runner.Cmd{Args: append([]string{"lsjson"}, args...), Stdout: &out}); err != nil {
		return err
	}
	if err := json.Unmarshal(out.Bytes(), into); err != nil {
		return fmt.Errorf("storage listing could not be read: %w", err)
	}
	return nil
}

func (s *rclone) list(ctx context.Context, dir, kind string) ([]entry, error) {
	var entries []entry
	err := s.json(ctx, &entries, kind, s.at(dir))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return entries, err
}

func (s *rclone) Dirs(ctx context.Context, dir string) ([]string, error) {
	entries, err := s.list(ctx, dir, "--dirs-only")
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names, err
}

func (s *rclone) List(ctx context.Context, dir string) ([]Object, error) {
	entries, err := s.list(ctx, dir, "--files-only")
	var objects []Object
	for _, e := range entries {
		objects = append(objects, e.object())
	}
	return objects, err
}

func (s *rclone) Stat(ctx context.Context, name string) (Object, error) {
	var e *entry
	if err := s.json(ctx, &e, "--stat", "--hash", "--hash-type", "md5", s.at(name)); err != nil {
		return Object{}, err
	}
	if e == nil || e.IsDir {
		return Object{}, ErrNotFound
	}
	return e.object(), nil
}

func (s *rclone) Upload(ctx context.Context, local, name string, p Progress) error {
	return s.transfer(ctx, local, s.at(name), p)
}

func (s *rclone) Download(ctx context.Context, name, local string, p Progress) error {
	return s.transfer(ctx, s.at(name), local, p)
}

func (s *rclone) transfer(ctx context.Context, from, to string, p Progress) error {
	c := runner.Cmd{Args: []string{"copyto", from, to}}
	if p != nil {
		c.Args = append(c.Args, "--use-json-log", "--stats=1s", "--stats-log-level=NOTICE")
		c.Stderr = &progressWriter{report: p}
	}
	return s.exec(ctx, c)
}

type progressWriter struct {
	report Progress
	line   []byte
}

func (w *progressWriter) Write(p []byte) (int, error) {
	w.line = append(w.line, p...)
	for {
		i := bytes.IndexByte(w.line, '\n')
		if i < 0 {
			return len(p), nil
		}
		var msg struct {
			Stats *struct{ Bytes, TotalBytes int64 }
		}
		if json.Unmarshal(w.line[:i], &msg) == nil && msg.Stats != nil {
			w.report(msg.Stats.Bytes, msg.Stats.TotalBytes)
		}
		w.line = w.line[i+1:]
	}
}

func (s *rclone) Sync(ctx context.Context, dir, pattern, localDir string) error {
	err := s.exec(ctx, runner.Cmd{Args: []string{"sync", "--include", "/" + pattern, "--retries=1", s.at(dir), localDir}})
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	stale, err := filepath.Glob(filepath.Join(localDir, pattern))
	if err != nil {
		return err
	}
	for _, f := range stale {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	return nil
}

func (s *rclone) Put(ctx context.Context, name string, b []byte) error {
	return s.exec(ctx, runner.Cmd{Args: []string{"rcat", s.at(name)}, Stdin: bytes.NewReader(b)})
}

func (s *rclone) Delete(ctx context.Context, name string) error {
	if name == "" || path.Clean(name) != name {
		return fmt.Errorf("refusing to delete %q", name)
	}
	err := s.exec(ctx, runner.Cmd{Args: []string{"deletefile", "--retries=1", s.at(name)}})
	if err != nil && ctx.Err() == nil {
		// Older versions of rclone do not say that the file was already gone.
		if _, statErr := s.Stat(ctx, name); errors.Is(statErr, ErrNotFound) {
			return nil
		}
	}
	return err
}

// OldestRclone is the first version that knows how to look at a single file.
const OldestRclone = "1.57.0"

var rcloneVersion = regexp.MustCompile(`^rclone v(\d+\.\d+\.\d+)`)

var versionTime = 10 * time.Second

// CheckTool tells what is wrong with the installed rclone.
func CheckTool(ctx context.Context, r runner.Runner) error {
	if r.Look("rclone") != nil {
		return errors.New("rclone is not installed")
	}
	limited, cancel := context.WithTimeout(ctx, versionTime)
	defer cancel()
	var out bytes.Buffer
	if err := r.Run(limited, runner.Cmd{Name: "rclone", Args: []string{"version"}, Stdout: &out}); err != nil {
		// No answer in time means a busy server, not a missing rclone.
		if limited.Err() != nil && ctx.Err() == nil {
			return nil
		}
		return err
	}
	if v := rcloneVersion.FindStringSubmatch(out.String()); v != nil && semver.Compare("v"+v[1], "v"+OldestRclone) < 0 {
		return fmt.Errorf("rclone %s is too old; Snapback needs %s or newer", v[1], OldestRclone)
	}
	return nil
}

func (s *rclone) Check(ctx context.Context) error {
	if err := CheckTool(ctx, s.run); err != nil {
		return err
	}
	name := ".snapback-check-" + strings.ToLower(rand.Text())
	if err := s.Put(ctx, name, []byte("test\n")); err != nil {
		return fmt.Errorf("write test: %w", err)
	}
	if _, err := s.Stat(ctx, name); err != nil {
		return fmt.Errorf("read test: %w", err)
	}
	if err := s.Delete(ctx, name); err != nil {
		return fmt.Errorf("delete test: %w", err)
	}
	return nil
}
