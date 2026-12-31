package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/DevWizardHQ/snapback/internal/crypt"
)

var isTerminal = func(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func sorted[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func (a *app) ask(ctx context.Context, prompt string, hidden bool) (string, error) {
	fmt.Fprint(a.errOut, prompt+": ")
	type answer struct {
		text string
		err  error
	}
	got := make(chan answer, 1)
	f, real := a.in.(*os.File)
	restore := func() {}
	if hidden && real {
		if old, err := term.GetState(int(f.Fd())); err == nil {
			restore = func() { _ = term.Restore(int(f.Fd()), old) }
		}
	}
	go func() {
		if hidden && real {
			b, err := term.ReadPassword(int(f.Fd()))
			got <- answer{string(b), err}
			return
		}
		text, err := a.lines.ReadString('\n')
		if err == io.EOF && text != "" {
			err = nil
		}
		got <- answer{text, err}
	}()
	select {
	case <-ctx.Done():
		restore()
		fmt.Fprintln(a.errOut)
		return "", errCancelled
	case r := <-got:
		if hidden {
			fmt.Fprintln(a.errOut)
		}
		if r.err != nil {
			return "", errCancelled
		}
		return strings.TrimRight(r.text, "\r\n"), nil
	}
}

func (a *app) confirm(ctx context.Context, yes bool, question string) error {
	if yes {
		return nil
	}
	if !a.tty {
		return usage("%s Add --yes to go on without a terminal", question)
	}
	text, err := a.ask(ctx, question+" [y/N]", false)
	if err == nil && !strings.EqualFold(text, "y") && !strings.EqualFold(text, "yes") {
		err = errCancelled
	}
	return err
}

// secretFlags reads one secret from a file, from standard input or from a hidden prompt.
type secretFlags struct {
	name, what string
	file       string
	stdin      bool
}

func (s *secretFlags) add(c *cobra.Command) *secretFlags {
	c.Flags().StringVar(&s.file, s.name+"-file", "", "read the "+s.what+" from this file")
	c.Flags().BoolVar(&s.stdin, s.name+"-stdin", false, "read the "+s.what+" from standard input")
	return s
}

func (s *secretFlags) given() bool { return s.file != "" || s.stdin }

func (s *secretFlags) read(a *app) (string, error) {
	var text string
	if s.file != "" {
		b, err := os.ReadFile(s.file)
		if err != nil {
			return "", err
		}
		text = string(b)
	} else if s.name == "key" {
		b, err := io.ReadAll(a.lines)
		if err != nil {
			return "", err
		}
		text = string(b)
	} else {
		line, err := a.lines.ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("no %s on standard input", s.what)
		}
		text = line
	}
	text = strings.TrimRight(text, "\r\n")
	a.eng.Redactor.Add(text)
	return text, nil
}

func (s *secretFlags) get(ctx context.Context, a *app) (string, error) {
	if s.given() {
		return s.read(a)
	}
	if !a.tty {
		return "", usage("the %s is missing; use --%s-file or --%s-stdin", s.what, s.name, s.name)
	}
	text, err := a.ask(ctx, strings.ToUpper(s.what[:1])+s.what[1:], true)
	a.eng.Redactor.Add(text)
	return text, err
}

// show prints a secret once, to the terminal only.
func (a *app) show(title, secret, advice string) {
	a.eng.Redactor.Add(secret)
	fmt.Fprintf(a.out, "%s\n\n    %s\n\n%s\n", title, secret, advice)
}

const proofTries = 3

func (a *app) prove(ctx context.Context, prompt string, wrong func(string) string) (bool, error) {
	for range proofTries {
		text, err := a.ask(ctx, prompt, true)
		if err != nil {
			return false, err
		}
		problem := wrong(strings.TrimSpace(text))
		if problem == "" {
			return true, nil
		}
		fmt.Fprintln(a.errOut, problem)
	}
	return false, nil
}

func wrongPassword(want string) func(string) string {
	return func(got string) string {
		if got == want {
			return ""
		}
		return "That is not the password."
	}
}

func wrongKey(public string) func(string) string {
	return func(got string) string {
		switch {
		case crypt.Matches(got, public):
			return ""
		case strings.HasPrefix(got, "age1"):
			return "That is the public key. The private key starts with AGE-SECRET-KEY-."
		}
		return "That is not the private key of this job."
	}
}
