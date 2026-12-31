package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
)

// page is one step of a form. Its fields write into the form's values.
type page struct {
	title  string
	skip   func() bool
	fields func() []huh.Field
	warn   func() string // a question before going on
	check  func() job    // reads the values, then runs apart from them; the form stays here when it fails
	forget *string       // a secret that is emptied when the check fails
	busy   string
	info   func() string              // stands above the fields
	open   func(next tea.Msg) tea.Cmd // may show something else first; next goes on with the page
	again  func() bool                // shows the page once more, with its last field active
}

// job may take long. What it finds goes into the values by the returned function.
type job func(context.Context) (func(), error)

func only(f func(context.Context) error) job {
	return func(ctx context.Context) (func(), error) { return nil, f(ctx) }
}

type form struct {
	u       *env
	title   string
	values  any // pointer to what the fields write
	before  string
	pages   []page
	done    func() tea.Cmd
	save    func() job // after the last page; nil when there is nothing to save
	saving  bool
	at      int
	visited []int
	huh     *huh.Form
	err     string
	loading int
	busy    bool
	toLast  bool
	tried   bool   // the person wanted to go on
	leave   string // the question before leaving, whatever was changed
	width   int
	height  int
}

type nextPageMsg struct {
	f  *form
	at int
}

func newForm(u *env, title string, values any, pages []page, done func() tea.Cmd) *form {
	f := &form{u: u, title: title, values: values, before: fmt.Sprintf("%v", values), pages: pages, done: done, at: -1}
	f.at = f.next()
	return f
}

func (f *form) saveWith(save func() job) *form {
	f.save = save
	return f
}

func (f *form) next() int {
	for i := f.at + 1; i < len(f.pages); i++ {
		if f.pages[i].skip == nil || !f.pages[i].skip() {
			return i
		}
	}
	return len(f.pages)
}

func (f *form) Title() string {
	if t := f.pages[f.at].title; t != "" {
		return f.title + " › " + t
	}
	return f.title
}

func (f *form) typing() bool { return true }

func (f *form) Leave() string {
	if f.leave != "" {
		return f.leave
	}
	if fmt.Sprintf("%v", f.values) != f.before {
		return "Discard the changes?"
	}
	return ""
}

func (f *form) Init() tea.Cmd { return f.build() }

// build makes the fields new from the values, because a completed huh form cannot be used again.
func (f *form) build() tea.Cmd {
	f.busy, f.saving, f.tried = false, false, false
	fields := f.pages[f.at].fields()
	f.huh = huh.NewForm(huh.NewGroup(fields...)).WithTheme(huh.ThemeFunc(func(bool) *huh.Styles { return formTheme() })).WithShowHelp(false).WithShowErrors(false)
	cmds := []tea.Cmd{f.huh.Init()}
	f.size()
	if f.toLast {
		f.toLast = false
		for range len(fields) - 1 {
			_, cmd := f.huh.Update(huh.NextField())
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

func (f *form) size() {
	if f.huh != nil && f.width > 0 {
		f.huh.WithWidth(f.width - 4).WithHeight(f.height)
	}
}

func (f *form) esc() (tea.Cmd, bool) {
	switch {
	case f.busy:
		f.u.tasks.cancelLoads()
		f.loading = 0
		return f.build(), true
	case slices.ContainsFunc(f.keys(), func(b key.Binding) bool { return b.Enabled() && slices.Contains(b.Keys(), "esc") }):
		return f.update(tea.KeyPressMsg{Code: tea.KeyEscape}), true
	case len(f.visited) > 0:
		last := len(f.visited) - 1
		f.at, f.visited, f.err = f.visited[last], f.visited[:last], ""
		return f.build(), true
	}
	return nil, false
}

func (f *form) keys() []key.Binding {
	if f.huh == nil || f.huh.GetFocusedField() == nil {
		return nil
	}
	return f.huh.GetFocusedField().KeyBinds()
}

func (f *form) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case nextPageMsg:
		if msg.f == f && msg.at == f.at {
			return f, f.proceed()
		}
		return f, nil
	case loaded[func()]:
		if msg.ID != f.loading {
			return f, nil
		}
		f.loading = 0
		if msg.Err != nil {
			if secret := f.pages[f.at].forget; secret != nil {
				*secret = ""
			}
			if !errors.Is(msg.Err, context.Canceled) {
				f.err = f.u.text(msg.Err)
			}
			return f, f.build()
		}
		if msg.Value != nil {
			msg.Value()
		}
		if f.saving {
			return f, f.done()
		}
		return f, f.advance()
	case tea.KeyPressMsg, tea.PasteMsg:
		if f.busy {
			return f, nil
		}
		k, ok := msg.(tea.KeyPressMsg)
		f.err, f.tried = "", ok && (k.Code == tea.KeyEnter || k.Code == tea.KeyTab)
	}
	return f, f.update(msg)
}

func (f *form) update(msg tea.Msg) tea.Cmd {
	m, cmd := f.huh.Update(msg)
	f.huh = m.(*huh.Form)
	if f.huh.State != huh.StateCompleted {
		return cmd
	}
	rebuilt := f.build()
	if f.pages[f.at].warn != nil {
		if question := f.pages[f.at].warn(); question != "" {
			next := nextPageMsg{f, f.at}
			return tea.Batch(rebuilt, ask(question, "Go on", func() tea.Msg { return next }))
		}
	}
	return tea.Batch(rebuilt, f.proceed())
}

func (f *form) proceed() tea.Cmd {
	p := f.pages[f.at]
	if p.open != nil {
		if cmd := p.open(nextPageMsg{f, f.at}); cmd != nil {
			return cmd
		}
	}
	if p.again != nil && p.again() {
		f.toLast = true
		return f.build()
	}
	check := p.check
	if check == nil {
		return f.advance()
	}
	return f.run(check())
}

func (f *form) run(j job) (cmd tea.Cmd) {
	f.busy, f.err = true, ""
	f.loading, cmd = load(f.u.tasks, j)
	return cmd
}

func (f *form) advance() tea.Cmd {
	next := f.next()
	if next == len(f.pages) {
		if f.save != nil {
			if j := f.save(); j != nil {
				f.saving = true
				return f.run(j)
			}
		}
		return f.done()
	}
	f.visited = append(f.visited, f.at)
	f.at, f.err = next, ""
	return f.build()
}

func (f *form) View(width, height int) string {
	p := f.pages[f.at]
	var above, below []string
	if p.info != nil {
		above = append(strings.Split(wrap(p.info(), width, "  "), "\n"), "")
	}
	switch {
	case f.busy:
		text := p.busy
		if text == "" {
			text = "Working…"
		}
		below = []string{"", "  " + accent.Render("▸ "+text)}
	case f.err != "":
		below = strings.Split(wrap(bad(f.err), width, "  "), "\n")
	case f.tried: // a list says "choose one" before the person could
		for _, err := range f.huh.Errors() {
			below = append(below, strings.Split(wrap(bad(cleanLines(err.Error())), width, "  "), "\n")...)
		}
	}
	if len(below) > height/2 {
		below = append(below[:height/2-1], "  …")
	}
	if len(below) > 0 && below[0] != "" {
		below = append([]string{""}, below...)
	}
	h := height - 1 - len(above) - len(below)
	if f.width != width || f.height != h {
		f.width, f.height = width, h
		f.size()
	}
	body := strings.Split(strings.TrimRight(f.huh.View(), "\n "), "\n")
	for i := range body {
		body[i] = "  " + body[i]
	}
	return "\n" + strings.Join(slices.Concat(above, body, below), "\n")
}

func (f *form) Keys() []key.Binding {
	if f.busy {
		return []key.Binding{bind("esc", "Stop")}
	}
	next, back := bind("enter", "Next"), bind("esc", "Back")
	switch field := f.huh.GetFocusedField().(type) {
	case *huh.Select[string]:
		if field.GetFiltering() {
			return []key.Binding{bind("enter", "Choose"), bind("esc", "End filter")}
		}
		return []key.Binding{bind("↑/↓", "Choose"), next, bind("/", "Filter"), back}
	case *huh.MultiSelect[string]:
		if field.GetFiltering() {
			return []key.Binding{bind("enter", "Go to the list"), bind("esc", "End filter")}
		}
		return []key.Binding{bind("↑/↓", "Move"), bind("space", "Select"), bind("ctrl+a", "All"), next, bind("/", "Filter"), back}
	case *huh.Confirm:
		return []key.Binding{bind("←/→", "Choose"), next, back}
	case *huh.Select[bool]:
		return []key.Binding{bind("↑/↓", "Choose"), next, back}
	case *huh.Note:
		return []key.Binding{next, back}
	}
	return []key.Binding{next, bind("shift+tab", "Previous field"), back}
}

// huh asks for the theme each time it draws.
var formTheme = sync.OnceValue(func() *huh.Styles {
	t := huh.ThemeBase(true)
	for _, s := range []*huh.FieldStyles{&t.Focused, &t.Blurred} {
		s.Title = bold
		s.Description = faint
		s.ErrorIndicator = lipgloss.NewStyle()
		s.SelectSelector = accent.SetString("▸ ")
		s.MultiSelectSelector = accent.SetString("▸ ")
		s.SelectedOption = accent
		s.SelectedPrefix = green.SetString("[✓] ")
		s.UnselectedPrefix = lipgloss.NewStyle().SetString("[ ] ")
		s.TextInput.Prompt = accent
		s.FocusedButton = s.FocusedButton.Foreground(lipgloss.Color("0")).Background(lipgloss.Color("6"))
		s.BlurredButton = lipgloss.NewStyle().Padding(0, 2).MarginRight(1)
	}
	t.Focused.Base = t.Focused.Base.BorderForeground(lipgloss.Color("6"))
	t.Focused.Card = t.Focused.Base
	t.Focused.Title = accent.Bold(true)
	t.Focused.NoteTitle = t.Focused.Title
	t.Focused.Next = accent.Bold(true).Reverse(true).Padding(0, 2)
	t.Blurred.SelectSelector = lipgloss.NewStyle().SetString("  ")
	t.Blurred.MultiSelectSelector = lipgloss.NewStyle().SetString("  ")
	return t
})

func input(title, description string, value *string, validate func(string) error) *huh.Input {
	i := huh.NewInput().Title(title).Description(description).Value(value)
	if validate != nil {
		i.Validate(validate)
	}
	return i
}

func secret(title, description string, value *string, validate func(string) error) *huh.Input {
	return input(title, description, value, validate).EchoMode(huh.EchoModePassword)
}

func pick(title, description string, value *string, options ...huh.Option[string]) *huh.Select[string] {
	return huh.NewSelect[string]().Title(title).Description(description).Options(options...).Value(value)
}

func one(f func() huh.Field) func() []huh.Field {
	return func() []huh.Field { return []huh.Field{f()} }
}

func required(what string) func(string) error {
	return func(s string) error {
		if strings.TrimSpace(s) == "" {
			return errors.New(what + " is empty")
		}
		return nil
	}
}

// newName checks a name that must not be in use yet.
func newName(taken func(string) bool) func(string) error {
	return func(s string) error {
		switch {
		case !config.ValidName(s):
			return errors.New("use 1 to 40 small letters, numbers and dashes")
		case taken != nil && taken(s):
			return errors.New(s + " exists already")
		}
		return nil
	}
}

// typeName goes on only after the person typed the name of what will change.
func typeName(u *env, title, text, name string, then func() tea.Cmd) screen {
	return typeNames(u, title, text, []string{name}, then)
}

func typeNames(u *env, title, text string, names []string, then func() tea.Cmd) screen {
	typed := make([]string, len(names))
	return newForm(u, title, new(string), []page{{info: func() string { return warn(text) }, fields: func() []huh.Field {
		var out []huh.Field
		for i, name := range names {
			out = append(out, typeField(name, &typed[i]))
		}
		return out
	}}}, then)
}

func typeField(name string, typed *string) huh.Field {
	name = clean(name)
	return input("Type "+name+" to go on", "", typed, func(s string) error {
		if s != name {
			return errors.New("Type " + name + " to go on, or press esc")
		}
		return nil
	})
}

// chooseMany is a list with check boxes.
func chooseMany(title string, picked *[]string, options []huh.Option[string]) *huh.MultiSelect[string] {
	return huh.NewMultiSelect[string]().Title(title).Options(options...).Value(picked).
		Height(len(options) + 1). // huh forgets the title when it sizes the list itself
		Validate(func(s []string) error {
			if len(s) == 0 {
				return errors.New("choose at least one with the space key")
			}
			return nil
		})
}
