package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manifest"
)

const barWidth = 24

// outcome is what the person reads when an operation has ended.
type outcome struct {
	Lines    []string // coloured, already clean
	Warnings []string
	Next     []choice
}

// choice is a key a result offers.
type choice struct {
	key, label string
	cmd        tea.Cmd
}

type tickMsg struct{ id int }

var ticks int

// every sends one tick; the screen compares the ID, so a screen never has two clocks.
func every(d time.Duration) (int, tea.Cmd) {
	ticks++
	id := ticks
	return id, tea.Tick(d, func(time.Time) tea.Msg { return tickMsg{id} })
}

// runScreen shows one engine operation from start to result.
type runScreen struct {
	u        *env
	title    string
	question string
	f        func(context.Context) (outcome, error)
	after    func(error) tea.Cmd // may take over instead of the result
	begun    bool
	stopping bool
	done     bool
	started  time.Time
	took     time.Duration
	clock    int
	out      outcome
	lines    []string
	scroll   int
	page     int
}

func newRun(u *env, title, question string, f func(context.Context) (outcome, error)) *runScreen {
	return &runScreen{u: u, title: title, question: question, f: f}
}

func (s *runScreen) Title() string { return s.title }
func (s *runScreen) Leave() string { return "" }

func (s *runScreen) Init() tea.Cmd {
	if s.begun {
		return nil
	}
	s.begun, s.started = true, time.Now()
	var tick tea.Cmd
	s.clock, tick = every(200 * time.Millisecond)
	return tea.Batch(tick, s.u.tasks.start(func(ctx context.Context) (err error) {
		s.out, err = s.f(ctx)
		return err
	}))
}

func (s *runScreen) esc() (tea.Cmd, bool) {
	switch {
	case s.done:
		return pop(), true
	case s.stopping:
		return nil, true
	}
	question := s.question
	if question == "" {
		question = "Stop it?"
	}
	return ask(question, "Stop", func() tea.Msg { return stopMsg{s} }), true
}

type stopMsg struct{ s *runScreen }

func (s *runScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		if msg.id == s.clock && !s.done {
			var tick tea.Cmd
			s.clock, tick = every(200 * time.Millisecond)
			return s, tick
		}
	case stopMsg:
		if msg.s == s && !s.done {
			s.stopping = true
			s.u.tasks.stop()
		}
	case doneMsg:
		s.done, s.took = true, time.Since(s.started)
		clear(s.u.kept)
		if s.after != nil && !s.stopping {
			if cmd := s.after(msg.Err); cmd != nil {
				return s, cmd
			}
		}
		s.finish(msg.Err)
	case tea.KeyPressMsg:
		if s.done {
			return s, s.key(msg.String())
		}
	}
	return s, nil
}

func (s *runScreen) key(k string) tea.Cmd {
	for _, c := range s.out.Next {
		if c.key == k {
			return c.cmd
		}
	}
	switch k {
	case "enter", "space":
		return pop()
	case "up", "k":
		s.scroll--
	case "down", "j":
		s.scroll++
	case "pgup":
		s.scroll -= s.page
	case "pgdown":
		s.scroll += s.page
	case "home":
		s.scroll = 0
	case "end":
		s.scroll = len(s.lines)
	}
	return nil
}

// finish writes the result, for the screen and the log.
func (s *runScreen) finish(err error) {
	lines := s.out.Lines
	if err != nil {
		text := s.u.text(err)
		if s.stopping {
			lines = append(lines, warn("stopped"))
			if text != "stopped" {
				lines = append(lines, "  "+text)
			}
		} else {
			lines = append(lines, bad(text))
		}
	}
	_, seen, n := s.u.tasks.progress()
	warnings := append(s.out.Warnings, seen...)
	total := len(s.out.Warnings) + n
	for i, w := range warnings {
		w = clean(s.u.m.Eng.Redactor.String(w))
		s.u.m.Log.Write("Warning: " + w)
		if i < shownWarnings {
			lines = append(lines, warn(w))
		}
	}
	if total > shownWarnings {
		lines = append(lines, warn(fmt.Sprintf("and %d more, see the log", total-shownWarnings)))
	}
	s.lines = lines
	s.u.m.Log.Write(s.title + ": " + ansi.Strip(strings.Join(s.out.Lines, "\n")))
	if err != nil {
		s.u.m.Log.Write("error: " + s.u.text(err))
	}
}

func (s *runScreen) Keys() []key.Binding {
	if !s.done {
		return []key.Binding{bind("esc", "Stop")}
	}
	var out []key.Binding
	for _, c := range s.out.Next {
		out = append(out, bind(c.key, c.label))
	}
	return append(out, bind("enter", "Back"), bind("q", "Quit"))
}

func (s *runScreen) View(width, height int) string {
	steps, warnings, _ := s.u.tasks.progress()
	if !s.done {
		out := stepLines(steps, true, width)
		out = out[max(0, len(out)-height+4):]
		out = append(out, "", faint.Render("   "+clock(time.Since(s.started))))
		if n := len(warnings); n > 0 {
			out = append(out, " "+cut(warn(clean(warnings[n-1])), width-2))
		}
		if s.stopping {
			out = append(out, " "+warn("Stopping and cleaning up…"))
		}
		return strings.Join(out, "\n")
	}
	var lines []string
	for _, l := range s.lines {
		lines = append(lines, strings.Split(wrap(l, width, "   "), "\n")...)
	}
	above := stepLines(steps, false, width)
	if len(above)+len(lines)+3 <= height {
		return strings.Join(append(append(above, "", faint.Render("   "+clock(s.took)), ""), lines...), "\n")
	}
	s.page = height
	s.scroll = max(0, min(s.scroll, len(lines)-height))
	return strings.Join(lines[s.scroll:min(s.scroll+height, len(lines))], "\n")
}

func clock(d time.Duration) string {
	n := int(d.Seconds())
	if n >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", n/3600, n/60%60, n%60)
	}
	return fmt.Sprintf("%02d:%02d", n/60, n%60)
}

const waiting = "waiting for another run to finish"

// stepLines puts neighbouring steps of one phase on one line.
func stepLines(steps []engine.Step, running bool, width int) []string {
	var out []string
	for i := 0; i < len(steps); {
		last := i
		var items []string
		for ; last < len(steps) && steps[last].Phase == steps[i].Phase; last++ {
			if item := clean(steps[last].Item); item != "" && (item != waiting || last == len(steps)-1) {
				items = append(items, item)
			}
		}
		s := steps[last-1]
		bytes := s.Total > 0 && (s.Phase == "upload" || s.Phase == "download")
		mark := green.Render("✓")
		if last == len(steps) && (running || bytes && s.Done < s.Total) {
			mark = accent.Render("▸")
		}
		out = append(out, cut("   "+mark+" "+pad(s.Phase, 10)+faint.Render(strings.Join(items, ", ")), width))
		if last == len(steps) && bytes && s.Done < s.Total {
			full := int(barWidth * s.Done / s.Total)
			out = append(out, fmt.Sprintf("               %s%s  %d%%   %s of %s", accent.Render(strings.Repeat("█", full)),
				faint.Render(strings.Repeat("░", barWidth-full)), 100*s.Done/s.Total, engine.SizeText(s.Done), engine.SizeText(s.Total)))
		}
		i = last
	}
	return out
}

func newBackup(u *env, job string) screen {
	return newRun(u, job+" › Backup", "Stop this backup?", func(ctx context.Context) (outcome, error) {
		m, err := u.m.Eng.Backup(ctx, job, engine.BackupOptions{})
		var o outcome
		if m.Result == manifest.Complete {
			o.Lines = append(o.Lines, good("complete backup "+m.ID+", "+engine.SizeText(m.Size)))
		} else if m.Result == manifest.Partial {
			o.Lines = append(o.Lines, warn("partial backup "+m.ID+", "+engine.SizeText(m.Size)))
			o.Lines = append(o.Lines, missing(m.Missing)...)
		}
		o.Warnings = m.Warnings
		if errors.Is(err, engine.ErrPartial) {
			err = nil
		}
		return o, err
	})
}

func missing(list []manifest.Failure) []string {
	var out []string
	for _, f := range list {
		out = append(out, bad(clean(f.Source+"/"+f.Name)+": "+clean(f.Reason)))
	}
	return out
}
