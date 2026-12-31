package ui

import (
	"context"
	"regexp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/update"
)

// updates shows the installed and the newest version, and changes between them.
type updates struct {
	pager
	u       *env
	loading int
}

func newUpdate(u *env) screen { return &updates{u: u, pager: pager{title: "Update"}} }

func (s *updates) Init() (cmd tea.Cmd) {
	if s.u.installed != "" {
		s.show("", runsOld(), "Restart it to use the installed one.")
		s.choices = append(s.choices, restart)
		s.back()
		return nil
	}
	s.show("", "Looking for a newer version…")
	s.loading, cmd = load(s.u.tasks, s.u.m.FindUpdate)
	return cmd
}

func (s *updates) show(lines ...string) {
	installed := s.u.installed
	if installed == "" {
		installed = engine.Version
	}
	s.lines = append([]string{faint.Render(pad("Installed", 12)) + clean(installed)}, lines...)
	s.scroll, s.choices = 0, nil
}

func (s *updates) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case loaded[*update.Release]:
		if msg.ID == s.loading {
			s.found(msg.Value, msg.Err)
		}
		return s, nil
	}
	_, cmd := s.pager.Update(msg)
	return s, cmd
}

func (s *updates) found(r *update.Release, err error) {
	switch {
	case err != nil:
		s.show("", bad(s.u.text(err)))
		s.choices = append(s.choices, choice{"ctrl+r", "Read again", func() tea.Msg { return replaceMsg{newUpdate(s.u)} }})
	case r == nil:
		s.show("", good(clean(engine.Version)+" is the newest version"))
	default:
		s.show(append([]string{faint.Render(pad("New", 12)) + clean(r.Version) + ", published " + r.Published.Format(time.DateOnly), ""}, notes(r.Notes)...)...)
		s.choices = append(s.choices, choice{"enter", "Update", open(func() screen { return newInstall(s.u, r.Version) })})
	}
	s.back()
}

var restart = choice{"r", "Restart", func() tea.Msg { return restartMsg{} }}

func runsOld() string { return "This window still runs version " + clean(engine.Version) + "." }

// back offers the version that is kept.
func (s *updates) back() {
	earlier, err := s.u.m.Previous()
	if err != nil {
		s.lines = append(s.lines, "", warn(s.u.text(err)))
	}
	if earlier == nil {
		return
	}
	s.lines = append(s.lines, "", faint.Render("Version "+clean(earlier.Version)+" is kept, so you can go back to it."))
	s.choices = append(s.choices, choice{"p", "Go back to " + clean(earlier.Version), ask(clean(earlier.Text()), "Go back", open(func() screen {
		return changeVersion(s.u, "Go back to "+earlier.Version, func(ctx context.Context) (string, []string, error) {
			replaced, err := s.u.m.Rollback(ctx)
			var more []string
			if replaced {
				more = append(more, "  The settings of version "+engine.Version+" are kept in "+s.u.m.Eng.Paths.Config()+"."+engine.Version)
			}
			return earlier.Version, more, err
		})
	}))})
}

func newInstall(u *env, version string) screen {
	return changeVersion(u, "Update to "+version, func(ctx context.Context) (string, []string, error) {
		return version, nil, u.m.Update(ctx, version)
	})
}

func changeVersion(u *env, title string, f func(context.Context) (string, []string, error)) screen {
	return newRun(u, clean(title), "Stop the update?", func(ctx context.Context) (outcome, error) {
		version, more, err := f(ctx)
		if err != nil {
			return outcome{}, err
		}
		u.installed = version
		lines := append([]string{good("Snapback " + clean(version) + " is installed")}, more...)
		return outcome{Lines: append(lines, "  "+runsOld()), Next: []choice{restart}}, nil
	})
}

var commitID = regexp.MustCompile(`^[0-9a-f]{7,40}:? `)

// notes makes the Markdown of a release readable.
func notes(text string) []string {
	lines := strings.Split(cleanLines(text), "\n")
	for i, l := range lines {
		if item, ok := strings.CutPrefix(l, "* "); ok {
			lines[i] = "· " + commitID.ReplaceAllString(item, "")
		} else if strings.HasPrefix(l, "#") {
			lines[i] = bold.Render(strings.TrimLeft(l, "# "))
		}
	}
	return lines
}
