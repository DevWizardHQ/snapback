//go:build integration

// Package install runs the install script against a local copy of the releases.
package install

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"

	"github.com/DevWizardHQ/snapback/internal/testkit"
)

var program string // version 2.0.1, built for these tests

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "snapback-install-")
	if err != nil {
		panic(err)
	}
	file := filepath.Join(dir, "snapback")
	cmd := exec.Command("go", "build", "-ldflags", "-s -w -X github.com/DevWizardHQ/snapback/internal/engine.Version=2.0.1", "-o", file, "../../cmd/snapback")
	if out, err := cmd.CombinedOutput(); err != nil {
		panic(string(out))
	}
	b, err := os.ReadFile(file)
	if err != nil {
		panic(err)
	}
	program = string(b)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, file, text string, mode os.FileMode) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(file), 0o755))
	must(t, os.WriteFile(file, []byte(text), mode))
}

// standIn copies itself, as the program does where nothing is installed yet.
func standIn(version string) testkit.Release {
	return testkit.Release{Version: version, Program: strings.Replace(testkit.Program(version), "case $1 in", `case $1 in self-install) mkdir -p "$2"; cp "$0" "$2/snapback"; echo "$2/snapback";;`, 1)}
}

func realProgram() testkit.Release { return testkit.Release{Version: "2.0.1", Program: program} }

type server struct {
	t                     *testing.T
	home, root, etc, path string
	script                string
	github                *testkit.GitHub
	env                   []string
}

// newServer is an empty home, with a script that uses folders and releases of its own.
func newServer(t *testing.T, releases ...testkit.Release) *server {
	t.Helper()
	dir := t.TempDir()
	s := &server{t: t, home: filepath.Join(dir, "home"), root: filepath.Join(dir, "usr-local-bin"), etc: filepath.Join(dir, "etc"), path: filepath.Join(dir, "path")}
	must(t, os.MkdirAll(s.home, 0o755))
	if releases == nil {
		releases = []testkit.Release{standIn("2.0.1")}
	}
	s.github = testkit.NewGitHub(t, releases...)
	b, err := os.ReadFile("../../scripts/install.sh")
	must(t, err)
	s.script = string(b)
	for _, r := range [][2]string{{"site=https://github.com/DevWizardHQ/snapback", "site=" + s.github.URL}, {"root_folder=/usr/local/bin", "root_folder=" + s.root},
		{"root_settings=/etc/snapback", "root_settings=" + s.etc}, {" --proto '=https'", ""}} {
		if strings.Count(s.script, r[0]) != 1 {
			t.Fatalf("the script has no %q", r[0])
		}
		s.script = strings.Replace(s.script, r[0], r[1], 1)
	}
	s.tools("curl", "sha256sum", "shasum")
	return s
}

// tools makes a PATH with the basic programs and these ones.
func (s *server) tools(extra ...string) {
	s.t.Helper()
	must(s.t, os.RemoveAll(s.path))
	must(s.t, os.MkdirAll(s.path, 0o755))
	for _, name := range append([]string{"sh", "bash", "id", "uname", "tar", "gzip", "mktemp", "mkdir", "rm", "sed", "cut", "perl", "cat", "head", "grep", "cp", "chmod", "realpath", "jq", "tty"}, extra...) {
		if file, err := exec.LookPath(name); err == nil {
			must(s.t, os.Symlink(file, filepath.Join(s.path, name)))
		}
	}
}

func (s *server) fake(name, script string) {
	s.t.Helper()
	file := filepath.Join(s.path, name)
	_ = os.Remove(file)
	write(s.t, file, "#!/bin/sh\n"+script+"\n", 0o755)
}

func (s *server) command(args ...string) *exec.Cmd {
	c := exec.Command("sh", append([]string{"-s", "--"}, args...)...)
	c.Dir = s.home
	c.Env = append([]string{"HOME=" + s.home, "PATH=" + s.path, "TERM=xterm-256color"}, s.env...)
	c.Stdin = strings.NewReader(s.script)
	return c
}

func (s *server) run(args ...string) (string, int) {
	s.t.Helper()
	c := s.command(args...)
	detach(c)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	must(s.t, c.Start())
	timer := time.AfterFunc(20*time.Second, func() { _ = c.Process.Kill() })
	err := c.Wait()
	if !timer.Stop() {
		s.t.Fatalf("did not end:\n%s", out.String())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		s.t.Fatal(err)
	}
	return out.String(), c.ProcessState.ExitCode()
}

func (s *server) ok(want string, args ...string) string {
	s.t.Helper()
	out, code := s.run(args...)
	if code != 0 || !strings.Contains(out, want) {
		s.t.Fatalf("exit %d, want %q in:\n%s", code, want, out)
	}
	return out
}

func (s *server) refuses(want string, args ...string) {
	s.t.Helper()
	out, code := s.run(args...)
	if code != 1 || !strings.Contains(out, want) {
		s.t.Errorf("exit %d, want 1 and %q in:\n%s", code, want, out)
	}
}

func (s *server) has(dir string, want ...string) {
	s.t.Helper()
	list, _ := os.ReadDir(dir)
	var got []string
	for _, e := range list {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		s.t.Errorf("%s has %v, want %v", dir, got, want)
	}
}

func (s *server) bin() string { return filepath.Join(s.home, "bin") }

func (s *server) version(want string) {
	s.t.Helper()
	out, err := exec.Command(filepath.Join(s.bin(), "snapback"), "version").CombinedOutput()
	if err != nil || !strings.Contains(string(out), want) {
		s.t.Errorf("%v: %s, want %s", err, out, want)
	}
}

func TestScriptInstalls(t *testing.T) {
	t.Run("newest", func(t *testing.T) {
		s := newServer(t, realProgram())
		s.ok("Snapback 2.0.1 is installed: " + filepath.Join(s.bin(), "snapback"))
		s.version("2.0.1")
		s.has(s.bin(), "snapback")
		if n := s.github.Count("releases/latest"); n != 1 {
			t.Errorf("%d requests", n)
		}
	})
	t.Run("again", func(t *testing.T) {
		s := newServer(t, realProgram())
		s.ok("is installed")
		write(t, filepath.Join(s.home, ".snapback/config.toml"), "version = 1\n", 0o600)
		s.ok("Your settings stay as they are", "v2.0.1")
		s.has(s.bin(), "snapback")
	})
	t.Run("a beta", func(t *testing.T) {
		s := newServer(t, standIn("2.0.1-beta.1"))
		s.refuses("add its version")
		s.has(s.bin())
		s.ok("Snapback 2.0.1-beta.1 is installed", "2.0.1-beta.1")
	})
	t.Run("wget", func(t *testing.T) {
		if _, err := exec.LookPath("wget"); err != nil {
			t.Skip("wget is not installed")
		}
		s := newServer(t)
		s.tools("wget", "sha256sum", "shasum")
		s.ok("is installed")
		s.version("2.0.1")
	})
	t.Run("beside v1", func(t *testing.T) {
		s := newServer(t, realProgram())
		v1 := "#!/bin/bash\n# Snapback v1.0.2 - Database & Files Backup Tool\n"
		write(t, filepath.Join(s.bin(), "snapback"), v1, 0o755)
		s.ok("Snapback 1 stays in charge")
		if b, _ := os.ReadFile(filepath.Join(s.bin(), "snapback")); string(b) != v1 {
			t.Error("v1 was changed")
		}
		s.has(s.bin(), "snapback", "snapback-v2")
	})
}

func TestScriptRefuses(t *testing.T) {
	old := testkit.Program("2.0.0")
	for name, c := range map[string]struct {
		want   string
		args   []string
		break_ func(*server)
	}{
		"wrong sum":        {"the download is damaged", nil, func(s *server) { s.fake("sha256sum", "echo 0000  x"); s.fake("shasum", "echo 0000  x") }},
		"no such version":  {"version 9.9.9 cannot be downloaded", []string{"9.9.9"}, nil},
		"an odd version":   {"there is no release", []string{"2.0/../x"}, nil},
		"version 1":        {"older than Snapback 2", []string{"v1.0.2"}, nil},
		"unknown option":   {"unknown option --force", []string{"--force"}, nil},
		"unknown system":   {"there is no version for Plan9", nil, func(s *server) { s.fake("uname", "echo Plan9") }},
		"32 bit":           {"there is no version for armv7l processors", nil, func(s *server) { s.fake("uname", `[ "$1" = -s ] && echo Linux || echo armv7l`) }},
		"no download tool": {"it needs curl or wget", nil, func(s *server) { s.tools("sha256sum", "shasum") }},
		"GitHub is down":   {"Check the internet connection", nil, func(s *server) { s.github.Fail(errors.New("down")) }},
		"cut download": {"cannot be downloaded", nil, func(s *server) {
			s.github.Hook(func(_ context.Context, what string) error {
				if strings.HasSuffix(what, ".tar.gz") {
					return errors.New("gone")
				}
				return nil
			})
		}},
		"no rights": {"may not write", nil, func(s *server) { must(s.t, os.Chmod(s.bin(), 0o500)) }},
	} {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			write(t, filepath.Join(s.bin(), "snapback"), old, 0o755)
			t.Cleanup(func() { _ = os.Chmod(s.bin(), 0o755) })
			if c.break_ != nil {
				c.break_(s)
			}
			s.refuses(c.want, c.args...)
			s.has(s.bin(), "snapback")
			s.version("2.0.0")
		})
	}
}

func TestScriptCutAnywhere(t *testing.T) {
	s := newServer(t)
	lines := strings.SplitAfter(strings.TrimSpace(s.script), "\n")
	for i := range len(lines) {
		s.script = strings.Join(lines[:i], "")
		if out, _ := s.run(); strings.Contains(out, "is installed") {
			t.Errorf("cut after line %d it installs:\n%s", i, out)
		}
		s.has(s.home)
	}
	if n := s.github.Count(""); n != 0 {
		t.Errorf("%d requests", n)
	}
}

func TestScriptWithoutTerminal(t *testing.T) {
	s := newServer(t)
	out := s.ok("Next, set it up: " + filepath.Join(s.bin(), "snapback"))
	if !strings.Contains(out, `export PATH="$HOME/bin:$PATH"`) {
		t.Errorf("got %s", out)
	}
	s = newServer(t)
	s.path = s.path + ":" + s.bin()
	if out := s.ok("Next, set it up: snapback\n"); strings.Contains(out, "export PATH") {
		t.Errorf("got %s", out)
	}
}

func TestScriptOpensSetup(t *testing.T) {
	s := newServer(t, realProgram())
	file := filepath.Join(s.home, "install.sh")
	write(t, file, s.script, 0o644)
	c := s.command()
	c.Args = []string{"sh", "-c", "cat " + file + " | sh"}
	c.Stdin = nil
	f, err := pty.StartWithSize(c, &pty.Winsize{Rows: 40, Cols: 100})
	must(t, err)
	defer f.Close()
	screen := cvt.NewSafeEmulator(100, 40)
	go func() { _, _ = io.Copy(f, screen) }()
	go func() { _, _ = io.Copy(screen, f) }()
	wait := func(text string) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !strings.Contains(ansi.Strip(screen.Render()), text); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				_ = c.Process.Kill()
				t.Fatalf("never saw %q:\n%s", text, ansi.Strip(screen.Render()))
			}
		}
	}
	wait("What is this server?")
	_, err = f.WriteString("\r")
	must(t, err)
	wait("Name of this server")
	_ = c.Process.Kill()
	_ = c.Wait()
	s.has(s.bin(), "snapback")
}

func TestScriptUserAndRoot(t *testing.T) {
	asRoot := func(s *server) {
		s.fake("id", "echo 0")
		s.fake("getent", "echo 'ann:x:1000:1000::"+s.home+":/bin/sh'")
		s.env = []string{"SUDO_USER=ann"}
	}
	t.Run("not root beside root", func(t *testing.T) {
		s := newServer(t)
		must(t, os.MkdirAll(s.etc, 0o700))
		s.refuses("Run the same command with sudo")
		s.has(s.home)
		s.ok("is installed: "+filepath.Join(s.bin(), "snapback"), "--separate")
	})
	for _, settings := range []string{"config.toml", "config.conf"} {
		t.Run("root beside "+settings, func(t *testing.T) {
			s := newServer(t)
			write(t, filepath.Join(s.home, ".snapback", settings), "x", 0o600)
			asRoot(s)
			s.refuses("to update the one of ann, run the same command without sudo")
			s.has(s.root)
		})
	}
	t.Run("root", func(t *testing.T) {
		s := newServer(t)
		asRoot(s)
		s.ok("Next, set it up: sudo " + filepath.Join(s.root, "snapback"))
		s.has(s.root, "snapback")
		s.has(s.home)
	})
}

func TestV1UpdaterFailsSafely(t *testing.T) {
	if runtime.GOOS != "linux" {
		if _, err := exec.LookPath("jq"); err != nil {
			t.Skip("v1 needs jq")
		}
	}
	b, err := os.ReadFile("testdata/v1-install.sh")
	must(t, err)
	_, rest, _ := strings.Cut(string(b), "<< 'MAINSCRIPT'\n")
	v1, _, found := strings.Cut(rest, "\nMAINSCRIPT\n")
	if !found {
		t.Fatal("the script of v1 is not there")
	}
	s := newServer(t)
	file := filepath.Join(s.home, "v1", "snapback")
	write(t, file, v1+"\n", 0o755)
	config, err := os.ReadFile("../../internal/v1/testdata/config.conf")
	must(t, err)
	write(t, filepath.Join(s.home, ".snapback/config.conf"), string(config), 0o600)
	write(t, filepath.Join(s.home, "install.sh"), s.script, 0o644)
	s.fake("curl", `case "$*" in
  *api.github.com*) echo '{"tag_name":"v2.0.0"}' ;;
  *" -o "*) for last; do :; done; cp "$HOME/install.sh" "$last" ;;
  *) cat "$HOME/install.sh" ;;
esac`)
	c := exec.Command(file, "update")
	c.Env, c.Dir, c.Stdin = []string{"HOME=" + s.home, "PATH=" + s.path}, s.home, strings.NewReader("y\n")
	out, err := c.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Invalid script downloaded") {
		t.Errorf("%v:\n%s", err, out)
	}
	if after, _ := os.ReadFile(file); string(after) != v1+"\n" {
		t.Error("v1 was changed")
	}
	c = exec.Command(file, "version")
	c.Env = []string{"HOME=" + s.home, "PATH=" + s.path}
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "1.0.2") {
		t.Errorf("%v:\n%s", err, out)
	}
}
