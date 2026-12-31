package ui

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/manage"
)

func secretName(key bool) string {
	if key {
		return "private key"
	}
	return "password"
}

// proof asks for a password or key that the person has saved.
func proof(title string, typed *string, wrong func(string) string) []huh.Field {
	return []huh.Field{secret(title, "", typed, func(s string) error {
		if problem := wrong(strings.TrimSpace(s)); problem != "" {
			return errors.New(problem)
		}
		return nil
	})}
}

// newSecret shows a new password or private key once, and goes on after it was typed back.
func newSecret(u *env, name, text string, key bool, wrong func(string) string, confirm func(proof string) job, then func() tea.Cmd) *form {
	what, about := "Backup password", "Save it now, away from this server. If the server is lost, you need it to open the backups."
	if key {
		what, about = "Private key", "Save it now, away from this server. It is not kept here and cannot be shown again. Without it nobody can ever open these backups."
	}
	var typed string
	f := newForm(u, name+" › "+what, new(string), []page{{
		busy:   "Saving…",
		info:   func() string { return what + " of job " + name + ":\n\n" + bold.Render(text) + "\n\n" + about },
		fields: func() []huh.Field { return proof("Type or paste it back from where you saved it", &typed, wrong) },
		check:  func() job { return confirm(strings.TrimSpace(typed)) },
	}}, then)
	f.leave = "Job " + name + " stays disabled until you confirm the " + secretName(key) + ". Leave?"
	return f
}

// notice keeps an error that came after the settings were saved, to show it on the next screen.
type notice struct{ err error }

// saving runs f. Settings that were saved are a success, even if the schedule could not be written.
func saving(n *notice, f func(context.Context) error) job {
	return func(ctx context.Context) (func(), error) {
		err := f(ctx)
		if !manage.Saved(err) {
			return nil, err
		}
		return func() { n.err = err }, nil
	}
}

func (n *notice) warnings() []string {
	if n.err == nil {
		return nil
	}
	return []string{n.err.Error()}
}

// back leaves the screen and says what still went wrong.
func (n *notice) back(u *env) tea.Cmd {
	if n.err == nil {
		return pop()
	}
	return tea.Sequence(pop(), tell(u.text(n.err)))
}

// enableAfter shows the secret of a job that was saved disabled.
func enableAfter(u *env, name, text string, e config.Encryption) screen {
	n := &notice{}
	return newSecret(u, name, text, e.Mode == "key", wrongFor(e, text), func(proof string) job {
		return saving(n, func(ctx context.Context) error { return u.m.EnableJob(ctx, name, proof) })
	}, func() tea.Cmd { return replace(newChecks(u, name, n.warnings())) })
}

func wrongFor(e config.Encryption, text string) func(string) string {
	if e.Mode == "key" {
		return func(got string) string { return manage.WrongKey(e.Recipient, got) }
	}
	return func(got string) string { return manage.WrongPassword(text, got) }
}

// generate makes a new password or key and puts it into the change. The private key is only in the returned text.
func generate(ch *manage.JobChange, mode string) (string, error) {
	ch.Job.Encryption = config.Encryption{Mode: mode}
	if mode == "key" {
		private, public, err := crypt.GenerateKey()
		ch.Job.Encryption.Recipient = public
		return private, err
	}
	text, err := crypt.GeneratePassword()
	ch.BackupPassword = text
	return text, err
}

// renew gives an existing job a new password or key. Until it was typed back, the job stays as it is.
func renew(u *env, name, mode string, enable bool) screen {
	c, _, _, err := u.m.Settings()
	old := c.Jobs[name]
	ch := manage.JobChange{Job: old, Base: &old}
	var text string
	if err == nil {
		text, err = generate(&ch, mode)
	}
	if err != nil {
		return newRun(u, name, "", func(context.Context) (outcome, error) { return outcome{}, err })
	}
	wrong := wrongFor(ch.Job.Encryption, text)
	ch.Job.Encryption.Saved = true
	ch.Job.Enabled = ch.Job.Enabled || enable
	n := &notice{}
	f := newSecret(u, name, text, mode == "key", wrong, func(string) job {
		return saving(n, func(ctx context.Context) error { return u.m.SaveJob(ctx, name, ch, false) })
	}, func() tea.Cmd {
		if enable {
			return replace(newChecks(u, name, n.warnings()))
		}
		return n.back(u)
	})
	if !enable {
		f.leave = "The " + c.Jobs[name].Encryption.Mode + " stays as it was. Leave?"
	}
	return f
}

// newProof lets a job run whose password or key was not confirmed yet.
func newProof(u *env, name string) screen {
	c, _, _, _ := u.m.Settings()
	key := c.Jobs[name].Encryption.Mode == "key"
	wrong, err := u.m.Wrong(name)
	if err != nil {
		wrong = func(string) string { return err.Error() }
	}
	what, n := secretName(key), &notice{}
	v := &struct{ Choice, Typed string }{Choice: "have"}
	return newForm(u, name+" › Enable", v, []page{
		{info: func() string {
			return "Job " + name + " waits until you confirm that you saved its " + what + " away from this server."
		}, fields: one(func() huh.Field {
			return pick("Do you have it?", "", &v.Choice, huh.NewOption("I have the "+what, "have"), huh.NewOption("Make a new "+what, "new"))
		})},
		{skip: func() bool { return v.Choice == "new" }, busy: "Saving…",
			fields: func() []huh.Field { return proof("Type or paste the "+what, &v.Typed, wrong) },
			check: func() job {
				typed := strings.TrimSpace(v.Typed)
				return saving(n, func(ctx context.Context) error { return u.m.EnableJob(ctx, name, typed) })
			}},
	}, func() tea.Cmd {
		if v.Choice == "new" {
			return replace(renew(u, name, c.Jobs[name].Encryption.Mode, true))
		}
		return replace(newChecks(u, name, n.warnings()))
	})
}

// newChecks shows whether a new job works, and offers its first backup.
func newChecks(u *env, name string, warnings []string) screen {
	return newRun(u, name+" › Checks", "", func(ctx context.Context) (outcome, error) {
		o, _ := checks(ctx, u, name)
		o.Lines = append([]string{good("Job " + name + " is saved and enabled"), ""}, o.Lines...)
		o.Warnings = warnings
		o.Next = []choice{{"b", "Run the first backup", replace(newBackup(u, name))}}
		return o, nil
	})
}

func checks(ctx context.Context, u *env, name string) (o outcome, passed bool) {
	passed = true
	for _, c := range u.m.Eng.TestJob(ctx, name) {
		if c.Err != nil {
			passed = false
			o.Lines = append(o.Lines, bad(clean(c.Name)+": "+u.text(c.Err)))
		} else {
			o.Lines = append(o.Lines, good(clean(c.Name)))
		}
	}
	return o, passed
}
