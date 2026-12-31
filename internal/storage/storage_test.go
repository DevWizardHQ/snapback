package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

var ctx = context.Background()

type fakeRunner struct {
	calls []runner.Cmd
	reply func(runner.Cmd) error
}

func (f *fakeRunner) Look(string) error { return nil }
func (f *fakeRunner) Run(_ context.Context, c runner.Cmd) error {
	f.calls = append(f.calls, c)
	if f.reply == nil {
		return nil
	}
	return f.reply(c)
}

func s3(t *testing.T, provider string, f *fakeRunner) Store {
	t.Helper()
	s, err := Open(config.Destination{Type: "s3", Provider: provider, Region: "r", Endpoint: "e", Bucket: "b", Path: "p/q"},
		config.S3Keys{AccessKeyID: "AKID", SecretAccessKey: "TOPSECRET"}, f)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestS3SecretsOnlyInEnv(t *testing.T) {
	f := &fakeRunner{}
	if err := s3(t, "Minio", f).Delete(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	c := f.calls[0]
	args, env := strings.Join(c.Args, " "), strings.Join(c.Env, "\n")
	if strings.Contains(args, "TOPSECRET") {
		t.Error("secret in arguments")
	}
	for _, want := range []string{"RCLONE_CONFIG_SNAPBACK_SECRET_ACCESS_KEY=TOPSECRET", "RCLONE_CONFIG_SNAPBACK_ACCESS_KEY_ID=AKID",
		"RCLONE_CONFIG_SNAPBACK_TYPE=s3", "RCLONE_CONFIG_SNAPBACK_NO_CHECK_BUCKET=true", "RCLONE_CONFIG_SNAPBACK_ENDPOINT=e"} {
		if !strings.Contains(env, want) {
			t.Errorf("%s missing", want)
		}
	}
	if !strings.Contains(args, "snapback:b/p/q/x") {
		t.Errorf("got %s", args)
	}
	f = &fakeRunner{}
	_ = s3(t, "AWS", f).Delete(ctx, "x")
	if strings.Contains(strings.Join(f.calls[0].Env, " "), "NO_CHECK_BUCKET") {
		t.Error("AWS must check the bucket")
	}
}

func TestExistingRemoteUsesUserConfig(t *testing.T) {
	f := &fakeRunner{}
	s, err := Open(config.Destination{Type: "rclone", Remote: "myremote", Bucket: "bucket", Path: "path"}, config.S3Keys{}, f)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Delete(ctx, "x")
	c := f.calls[0]
	if strings.Contains(strings.Join(c.Env, " "), "RCLONE_CONFIG") || !strings.Contains(strings.Join(c.Args, " "), "myremote:bucket/path/x") || strings.Contains(strings.Join(c.Args, " "), "--config") {
		t.Errorf("got %+v", c)
	}
}

func TestListMissingDirectory(t *testing.T) {
	f := &fakeRunner{reply: func(runner.Cmd) error { return &runner.ExitError{Code: 3} }}
	if l, err := s3(t, "AWS", f).List(ctx, "d"); err != nil || len(l) != 0 {
		t.Errorf("got %v, %v", l, err)
	}
	f.reply = func(runner.Cmd) error { return &runner.ExitError{Code: 1} }
	if _, err := s3(t, "AWS", f).List(ctx, "d"); err == nil {
		t.Error("a failed listing looks like an empty one")
	}
}

func TestListRejectsGarbage(t *testing.T) {
	f := &fakeRunner{reply: func(c runner.Cmd) error { fmt.Fprint(c.Stdout, "not json"); return nil }}
	if _, err := s3(t, "AWS", f).List(ctx, "d"); err == nil {
		t.Error("no error")
	}
}

func TestDeleteUsesDeletefile(t *testing.T) {
	f := &fakeRunner{}
	_ = s3(t, "AWS", f).Delete(ctx, "x")
	if f.calls[0].Args[0] != "deletefile" {
		t.Errorf("got %v", f.calls[0].Args)
	}
	if err := s3(t, "AWS", f).Delete(ctx, ""); err == nil {
		t.Error("deleting an empty name must fail")
	}
}

func TestDeleteOfMissingFileWithOldRclone(t *testing.T) {
	code := exitFileNotFound
	f := &fakeRunner{reply: func(c runner.Cmd) error {
		if c.Args[0] == "deletefile" {
			return &runner.ExitError{Code: 1, Stderr: "x is a directory or doesn't exist"}
		}
		return &runner.ExitError{Code: code}
	}}
	if err := s3(t, "AWS", f).Delete(ctx, "x"); err != nil {
		t.Errorf("missing: %v", err)
	}
	code = 1
	if err := s3(t, "AWS", f).Delete(ctx, "x"); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("no answer: %v", err)
	}
}

type stuckRunner struct{ fakeRunner }

func (*stuckRunner) Run(ctx context.Context, _ runner.Cmd) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestSlowRcloneIsNotMissing(t *testing.T) {
	old := versionTime
	defer func() { versionTime = old }()
	versionTime = 10 * time.Millisecond
	if err := CheckTool(context.Background(), &stuckRunner{}); err != nil {
		t.Errorf("a busy server: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CheckTool(ctx, &stuckRunner{}); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped by the person: %v", err)
	}
}

func TestDir(t *testing.T) {
	if got := Dir(config.Server{Name: "web", ID: "a1b2c3"}, "shop"); got != "web-a1b2c3/shop" {
		t.Errorf("got %s", got)
	}
}

func TestRealRclone(t *testing.T) {
	if _, err := exec.LookPath("rclone"); err != nil {
		t.Skip("rclone is not installed")
	}
	base := t.TempDir()
	t.Setenv("RCLONE_CONFIG", filepath.Join(base, "rclone.conf"))
	t.Setenv("RCLONE_CONFIG_DISK_TYPE", "local")
	bucket := filepath.Join(base, "bucket")
	t.Run("disk", func(t *testing.T) {
		realRclone(t, config.Destination{Type: "rclone", Remote: "disk", Bucket: bucket, Path: "p"}, config.S3Keys{})
		if left, _ := os.ReadDir(filepath.Join(bucket, "p")); len(left) != 1 {
			t.Errorf("Check left files behind: %v", left)
		}
	})
	t.Run("s3", func(t *testing.T) {
		u, err := url.Parse(os.Getenv("SNAPBACK_TEST_S3"))
		if err != nil || u.Host == "" {
			t.Skip("SNAPBACK_TEST_S3 is not set")
		}
		secret, _ := u.User.Password()
		name := "storage-" + strings.ToLower(rand.Text())
		cmd := exec.Command("rclone", "mkdir", "new:"+name)
		cmd.Env = append(os.Environ(), "RCLONE_CONFIG_NEW_TYPE=s3", "RCLONE_CONFIG_NEW_PROVIDER=Other", "RCLONE_CONFIG_NEW_ENDPOINT="+u.Scheme+"://"+u.Host,
			"RCLONE_CONFIG_NEW_ACCESS_KEY_ID="+u.User.Username(), "RCLONE_CONFIG_NEW_SECRET_ACCESS_KEY="+secret)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		realRclone(t, config.Destination{Type: "s3", Provider: "Other", Region: "us-east-1", Endpoint: u.Scheme + "://" + u.Host, Bucket: name, Path: "p"},
			config.S3Keys{AccessKeyID: u.User.Username(), SecretAccessKey: secret})
	})
}

func realRclone(t *testing.T, d config.Destination, k config.S3Keys) {
	base := t.TempDir()
	s, err := Open(d, k, runner.New(runner.NewRedactor()))
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if l, err := s.List(ctx, "web/shop"); err != nil || len(l) != 0 {
		t.Fatalf("missing folder: %v, %v", l, err)
	}
	must(s.Check(ctx))
	local := filepath.Join(base, "up")
	must(os.WriteFile(local, []byte("hello"), 0o600))
	must(s.Upload(ctx, local, "web/shop/a.tar", nil))
	must(s.Put(ctx, "web/shop/a.json", []byte("{}")))
	o, err := s.Stat(ctx, "web/shop/a.tar")
	must(err)
	if o.Size != 5 || o.MD5 != "5d41402abc4b2a76b9719d911017c592" {
		t.Errorf("got %+v", o)
	}
	l, err := s.List(ctx, "web/shop")
	must(err)
	if len(l) != 2 {
		t.Errorf("got %+v", l)
	}
	dirs, err := s.Dirs(ctx, "")
	must(err)
	if !reflect.DeepEqual(dirs, []string{"web"}) {
		t.Errorf("got %v", dirs)
	}
	cache := filepath.Join(base, "cache")
	must(os.MkdirAll(cache, 0o700))
	must(os.WriteFile(filepath.Join(cache, "old.json"), []byte("{}"), 0o600))
	must(s.Sync(ctx, "web/shop", "*.json", cache))
	entries, _ := os.ReadDir(cache)
	if len(entries) != 1 || entries[0].Name() != "a.json" {
		t.Errorf("cache has %v", entries)
	}
	down := filepath.Join(base, "down")
	must(s.Download(ctx, "web/shop/a.tar", down, nil))
	if b, _ := os.ReadFile(down); string(b) != "hello" {
		t.Errorf("got %q", b)
	}
	must(s.Delete(ctx, "web/shop/a.tar"))
	must(s.Delete(ctx, "web/shop/a.tar"))
	if _, err := s.Stat(ctx, "web/shop/a.tar"); err == nil {
		t.Error("deleted file still found")
	}
	must(s.Sync(ctx, "nowhere", "*.json", cache))
	if entries, _ := os.ReadDir(cache); len(entries) != 0 {
		t.Error("cache of a missing folder must become empty")
	}
}

func TestProgressAndErrorMessage(t *testing.T) {
	var done, total int64
	f := &fakeRunner{reply: func(c runner.Cmd) error {
		fmt.Fprint(c.Stderr, `{"level":"notice","msg":"x","stats":{"bytes":5,`)
		fmt.Fprintln(c.Stderr, `"totalBytes":9}}`)
		return &runner.ExitError{Code: 1, Stderr: `{"level":"error","msg":"AccessDenied"}` + "\n" + `{"level":"info","msg":"x"}`}
	}}
	err := s3(t, "AWS", f).Upload(ctx, "/l", "n", func(d, t int64) { done, total = d, t })
	if done != 5 || total != 9 {
		t.Errorf("progress %d/%d", done, total)
	}
	if err == nil || err.Error() != "storage: AccessDenied" {
		t.Errorf("got %v", err)
	}
}
