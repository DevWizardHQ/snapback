package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/DevWizardHQ/snapback/internal/paths"
)

func validConfig() Config {
	return Config{
		Version:      CurrentVersion,
		Server:       Server{Name: "web", ID: "a1b2c3"},
		Destinations: map[string]Destination{"main": {Type: "s3", Provider: "AWS", Region: "us-east-1", Bucket: "b", Path: "p"}},
		Jobs: map[string]Job{"shop": {
			Enabled:      true,
			Sources:      []Source{{Name: "db", Type: "mysql", Host: "localhost", User: "root", Databases: []string{"shop"}}},
			Destinations: []string{"main"},
			Schedule:     "0 2 * * *",
			Encryption:   Encryption{Mode: "password"},
			Retention:    DefaultRetention(),
		}},
	}
}

func newStore(t *testing.T) (*Store, paths.Paths) {
	t.Helper()
	p := paths.Resolve(501, t.TempDir())
	return NewStore(p), p
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

func TestSaveCreatesPrivateFiles(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	s, p := newStore(t)
	if err := s.Save(validConfig(), Secrets{}); err != nil {
		t.Fatal(err)
	}
	if mode(t, p.Config()) != 0o600 || mode(t, p.Secrets()) != 0o600 || mode(t, p.ConfigDir) != 0o700 {
		t.Error("files are not private")
	}
}

func TestLoadTightensLooseModeAndWarns(t *testing.T) {
	s, p := newStore(t)
	if err := s.Save(validConfig(), Secrets{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p.Secrets(), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, warnings, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "secrets.toml") {
		t.Errorf("got warnings %q", warnings)
	}
	if mode(t, p.Secrets()) != 0o600 {
		t.Error("mode was not tightened")
	}
}

func TestSaveIsAtomic(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "f")
	if err := WriteFile(target, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	err := WriteFile(target, []byte("new"))
	_ = os.Chmod(dir, 0o700)
	if err == nil {
		t.Skip("running as a user that ignores directory modes")
	}
	b, _ := os.ReadFile(target)
	entries, _ := os.ReadDir(dir)
	if string(b) != "old" || len(entries) != 1 {
		t.Errorf("content %q, %d entries", b, len(entries))
	}
}

func TestSecretRoundTrip(t *testing.T) {
	for _, pw := range []string{`a"b\c#d'e$f g`, "পাসওয়ার্ড", "line\nbreak", " lead "} {
		s, _ := newStore(t)
		in := Secrets{
			S3:        map[string]S3Keys{"main": {AccessKeyID: "id", SecretAccessKey: pw}},
			Databases: map[string]string{"shop/db": pw},
			Passwords: map[string][]string{"shop": {pw, "older"}},
			SafetyKey: pw,
		}
		if err := s.Save(validConfig(), in); err != nil {
			t.Fatal(err)
		}
		c, out, _, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(in, out) || !reflect.DeepEqual(c, validConfig()) {
			t.Errorf("%q did not survive: %+v", pw, out)
		}
	}
}

func TestLoadMissing(t *testing.T) {
	s, _ := newStore(t)
	if _, _, _, err := s.Load(); !errors.Is(err, ErrNoConfig) {
		t.Errorf("got %v", err)
	}
}

func TestLoadReportsUnknownKeyAndNewerVersion(t *testing.T) {
	for text, want := range map[string]string{
		"Version = 1\nColour = 'red'\n": "Colour",
		"Version = 99\n":                "created by a newer Snapback",
	} {
		s, p := newStore(t)
		if err := p.Ensure(); err != nil {
			t.Fatal(err)
		}
		if err := WriteFile(p.Config(), []byte(text)); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.Load(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

func TestNonRootMeetsRootInstall(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("needs a normal user")
	}
	rootDir := filepath.Join(t.TempDir(), "etc")
	if err := os.Mkdir(rootDir, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(rootDir, 0o700)
	s, _ := newStore(t)
	s.rootDir = rootDir
	_, _, _, err := s.Load()
	if !errors.Is(err, ErrNeedRoot) || !strings.Contains(err.Error(), "sudo snapback") {
		t.Errorf("got %v", err)
	}
	s.program = filepath.Join(filepath.Dir(s.paths.ConfigDir), "bin", "snapback")
	if err := errors.Join(os.Mkdir(filepath.Dir(s.program), 0o755), os.WriteFile(s.program, nil, 0o755)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Load(); !errors.Is(err, ErrNoConfig) {
		t.Errorf("a program of the user's own: %v", err)
	}
}

func TestUpdateStartsEmptyAndPersists(t *testing.T) {
	s, _ := newStore(t)
	err := s.Update(func(c *Config, _ *Secrets) error {
		c.Server = Server{Name: "web", ID: "a1b2c3"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	if err := s.Update(func(c *Config, _ *Secrets) error { c.Server.Name = "other"; return boom }); !errors.Is(err, boom) {
		t.Errorf("got %v", err)
	}
	c, _, _, err := s.Load()
	if err != nil || c.Server.Name != "web" || c.Version != CurrentVersion {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestSecretsAll(t *testing.T) {
	s := Secrets{
		S3: map[string]S3Keys{"m": {"id", "s3"}}, Databases: map[string]string{"a": "db"},
		Passwords: map[string][]string{"a": {"p1", "p2"}}, V1Zip: map[string]string{"a": "zip"},
		Webhooks: map[string]string{"a": "url"}, SafetyKey: "safe",
	}
	got := strings.Join(s.All(), " ")
	for _, want := range []string{"s3", "db", "p1", "p2", "zip", "url", "safe"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s missing from %q", want, got)
		}
	}
}

func TestJobWithoutSinceWritesNoLine(t *testing.T) {
	b, err := toml.Marshal(Job{})
	if err != nil || strings.Contains(string(b), "since") {
		t.Errorf("got %v\n%s", err, b)
	}
	at := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	if b, _ = toml.Marshal(Job{Since: at}); !strings.Contains(string(b), "since = 2026-07-01") {
		t.Errorf("got %s", b)
	}
}
