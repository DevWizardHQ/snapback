package dbdump

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/runner"
)

var ctx = context.Background()

type call struct {
	name, args, env, stdin, optionFile string
	argv                               []string
	mode                               os.FileMode
	optionPath                         string
}

type fake struct {
	calls   []call
	missing map[string]bool
	reply   func(c call, out io.Writer) error
}

func (f *fake) Look(name string) error {
	if f.missing[name] {
		return errors.New("not found")
	}
	return nil
}

func (f *fake) Run(_ context.Context, c runner.Cmd) error {
	k := call{name: c.Name, argv: c.Args, args: strings.Join(c.Args, " "), env: strings.Join(c.Env, "\n")}
	if c.Stdin != nil {
		b, _ := io.ReadAll(c.Stdin)
		k.stdin = string(b)
	}
	for _, a := range c.Args {
		if p, ok := strings.CutPrefix(a, "--defaults-file="); ok {
			b, _ := os.ReadFile(p)
			st, err := os.Stat(p)
			if err == nil {
				k.mode = st.Mode().Perm()
			}
			k.optionFile, k.optionPath = string(b), p
		}
	}
	f.calls = append(f.calls, k)
	out := c.Stdout
	if out == nil {
		out = &bytes.Buffer{}
	}
	if f.reply == nil {
		return nil
	}
	return f.reply(k, out)
}

func (f *fake) last() call { return f.calls[len(f.calls)-1] }

func driver(t *testing.T, c Conn, f *fake) Driver {
	t.Helper()
	if c.TempDir == "" {
		c.TempDir = t.TempDir()
	}
	d, err := Open(c, f)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
