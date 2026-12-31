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

// every sends one tick, and stops the clock before it.
func (t *tasks) every(d time.Duration) (int, tea.Cmd) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopClock != nil {
		t.stopClock()
	}
	ctx, cancel := context.WithCancel(t.ctx)
	t.stopClock = cancel
	t.next++
	id := t.next
	return id, func() tea.Msg {
		defer cancel()
		select {
		case <-time.After(d):
			return tickMsg{id}
		case <-ctx.Done():
			return nil
		}
	}
}

// runScreen shows one engine operation from start to result.
type runScreen struct {
	u        *env
	title    string
	question string
	f        func(context.Context) (outcome, error)
	after    func(error) tea.Cmd // may ask for what is missing
	begun    bool
	stopping bool
	done     bool
	started  time.Time
	took     time.Duration
	clock    int
	run      int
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
	s.clock, tick = s.u.tasks.every(200 * time.Millisecond)
	var run tea.Cmd
	s.run, run = s.u.tasks.start(func(ctx context.Context) (err error) {
		s.out, err = s.f(ctx)
		return err
	})
	return tea.Batch(tick, run)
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
			s.clock, tick = s.u.tasks.every(200 * time.Millisecond)
			return s, tick
		}
	case stopMsg:
		if msg.s == s && !s.done {
			s.stopping = true
			s.u.tasks.stop()
		}
	case doneMsg:
		if msg.run != s.run {
			return s, nil
		}
		s.done, s.took = true, time.Since(s.started)
		s.u.changed()
		s.finish(msg.Err)
		if s.after != nil && !s.stopping {
			return s, s.after(msg.Err)
		}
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
	}
	scrollBy(&s.scroll, k, s.page)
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
	for _, w := range s.out.Warnings {
		s.u.logWarning(w)
	}
	warnings := append(s.out.Warnings, seen...)
	total := len(s.out.Warnings) + n
	for _, w := range warnings[:min(len(warnings), shownWarnings)] {
		lines = append(lines, warn(clean(s.u.m.Eng.Redactor.String(w))))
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

func (s *runScreen) View(width, height int) string { return "\n" + s.view(width, height-1) }

func (s *runScreen) view(width, height int) string {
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

// stepLines puts neighbouring steps of one phase on one line.
func stepLines(steps []engine.Step, running bool, width int) []string {
	var out []string
	for i := 0; i < len(steps); {
		last := i
		var items []string
		for ; last < len(steps) && steps[last].Phase == steps[i].Phase; last++ {
			if item := clean(steps[last].Item); item != "" && (item != engine.Waiting || last == len(steps)-1) {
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
		switch m.Result {
		case manifest.Complete:
			o.Lines = append(o.Lines, good("complete backup "+m.ID+", "+engine.SizeText(m.Size)))
		case manifest.Partial:
			o.Lines = append(o.Lines, warn("partial backup "+m.ID+", "+engine.SizeText(m.Size)))
			o.Lines = append(o.Lines, missing(m.Missing)...)
		}
		o.Warnings = m.Warnings
		switch {
		case errors.Is(err, engine.ErrPartial):
			err = nil
		case errors.Is(err, engine.ErrCopy):
			o.Warnings, err = append(o.Warnings, err.Error()), nil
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
