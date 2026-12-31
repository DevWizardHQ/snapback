package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunReturnsRedactedStderr(t *testing.T) {
	err := New(NewRedactor("s3cr3t")).Run(context.Background(), Cmd{Name: "sh", Args: []string{"-c", `echo "bad s3cr3t" >&2; exit 4`}})
	var ee *ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("got %v", err)
	}
	if ee.Code != 4 || ee.Stderr != "bad ***" {
		t.Errorf("got code %d, stderr %q", ee.Code, ee.Stderr)
	}
}

func TestRunPassesStdinEnvAndStdout(t *testing.T) {
	var out bytes.Buffer
	err := New(NewRedactor()).Run(context.Background(), Cmd{
		Name: "sh", Args: []string{"-c", `cat; printf "$X"`}, Env: []string{"X=env"}, Stdin: strings.NewReader("in-"), Stdout: &out})
	if err != nil || out.String() != "in-env" {
		t.Errorf("got %q, %v", out.String(), err)
	}
}

func TestRunCancelKillsChildGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 200; i++ {
			if b, _ := os.ReadFile(pidFile); strings.HasSuffix(string(b), "\n") {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	err := New(NewRedactor()).Run(ctx, Cmd{Name: "sh", Args: []string{"-c", `sleep 60 & echo $! > "$0"; wait`, pidFile}})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("took too long to stop")
	}
	b, _ := os.ReadFile(pidFile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid == 0 {
		t.Fatal("child never started")
	}
	for i := 0; i < 100; i++ {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("grandchild is still running")
}

func TestLook(t *testing.T) {
	r := New(NewRedactor())
	if r.Look("sh") != nil || r.Look("no-such-program-x") == nil {
		t.Error("Look is wrong")
	}
}

func TestRedactorIgnoresShortValues(t *testing.T) {
	if got := NewRedactor("abc", "").String("xabcx"); got != "xabcx" {
		t.Errorf("got %q", got)
	}
}

func TestRedactorLongestFirst(t *testing.T) {
	r := NewRedactor("abcd")
	r.Add("abcdef")
	if got := r.String("xabcdefx"); got != "x***x" {
		t.Errorf("got %q", got)
	}
}

func TestRedactorDoesNotGrow(t *testing.T) {
	r := NewRedactor()
	for range 100 {
		r.Add("secret-one", "secret-two")
	}
	if len(r.secrets) != 2 {
		t.Errorf("holds %d secrets", len(r.secrets))
	}
}
