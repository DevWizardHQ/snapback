package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolve(t *testing.T) {
	root := Resolve(0, "/root")
	user := Resolve(501, "/home/a")
	for got, want := range map[string]string{
		root.Config():  "/etc/snapback/config.toml",
		root.Work():    "/var/lib/snapback/work",
		root.Safety():  "/var/lib/snapback/safety",
		root.LogDir:    "/var/log/snapback",
		user.Secrets(): "/home/a/.snapback/secrets.toml",
		user.StateDir:  "/home/a/.snapback/state",
		user.LogDir:    "/home/a/.snapback/logs",
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	if !root.Root || user.Root {
		t.Error("Root flag is wrong")
	}
}

func TestEnsureTightensLooseDirectory(t *testing.T) {
	p := Resolve(501, t.TempDir())
	if err := os.MkdirAll(p.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.ConfigDir, p.StateDir, p.LogDir, p.Safety()} {
		st, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o700 {
			t.Errorf("%s has mode %o", filepath.Base(d), st.Mode().Perm())
		}
	}
}
