// Package ui is the terminal UI: one program that shows a stack of screens.
package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

const (
	leastWidth, leastHeight = 60, 15
	tooSmall                = "Make this window larger (at least 60×15)"
)

// ErrRestart asks the caller to start the program again, because it was replaced.
var ErrRestart = errors.New("restart")

var errInternal = errors.New("Snapback has a defect and stopped; the log has the details: snapback logs")

type screen interface {
	Init() tea.Cmd // also called when it becomes visible again
	Update(msg tea.Msg) (screen, tea.Cmd)
	View(width, height int) string
	Title() string
	Keys() []key.Binding // most important first
	Leave() string       // the question before leaving, or ""
}

// typing screens get every letter, so q does not quit there.
type typing interface{ typing() bool }

// escaping screens may use esc themselves.
type escaping interface {
	esc() (cmd tea.Cmd, used bool)
}

// env is what every screen shares.
type env struct {
	m         *manage.Manager
	tasks     *tasks
	now       func() time.Time
	kept      map[string]kept
	installed string    // the version that replaced this one while it ran
	looked    time.Time // when a newer version was last looked for
	changes   int       // grows when backups may have changed
	made      string    // a new job, which the dashboard selects
}

type (
	pushMsg    struct{ s screen }
	openMsg    func() screen
	popMsg     struct{}
	replaceMsg struct{ s screen }
	homeMsg    struct{ next bool }
	restartMsg struct{}
	question   struct {
		text, yes string // without yes it is only a message, gone with the next key
		then      tea.Cmd
		busy      bool     // keys wait
		choices   []choice // more than one way to go on
	}
	actedMsg struct {
		text string
		err  error
		then tea.Cmd
	}
)

func push(s screen) tea.Cmd { return func() tea.Msg { return pushMsg{s} } }

// open makes the screen when the key is pressed, so that a second visit starts anew.
func open(f func() screen) tea.Cmd { return func() tea.Msg { return openMsg(f) } }

func pop() tea.Cmd             { return func() tea.Msg { return popMsg{} } }
func replace(s screen) tea.Cmd { return func() tea.Msg { return replaceMsg{s} } }

// home goes back to the first screen.
func home() tea.Cmd { return func() tea.Msg { return homeMsg{} } }

// ask shows a question at the bottom of the present screen.
func ask(text, yes string, then tea.Cmd) tea.Cmd {
	return func() tea.Msg { return question{text: text, yes: yes, then: then} }
}

func tell(text string) tea.Cmd { return func() tea.Msg { return question{text: text} } }

// act does something short while the keys wait. Then it goes on with then, or reads the present screen again.
func act(u *env, doing string, f func(context.Context) (done string, err error), then tea.Cmd) tea.Cmd {
	return tea.Batch(func() tea.Msg { return question{text: doing, busy: true} }, func() tea.Msg {
		u.tasks.cancelLoads()
		_, cmd := load(u.tasks, f)
		got := cmd().(loaded[string])
		return actedMsg{text: got.Value, err: got.Err, then: then}
	})
}

func bind(k, help string) key.Binding {
	return key.NewBinding(key.WithKeys(k), key.WithHelp(k, help))
}

type root struct {
	env           *env
	stack         []screen
	width, height int
	server        string
	asking        *question
	err           error
	quit          func()
	restart       bool
	overflow      func(string) // set by tests
}

func newRoot(ctx context.Context, m *manage.Manager) *root {
	r := &root{env: &env{m: m, tasks: newTasks(ctx), now: m.Eng.Now, kept: map[string]kept{}}}
	m.Eng.Progress = r.env.tasks.step
	r.env.tasks.report, r.env.tasks.log = r.defect, r.env.logWarning
	r.stack = firstScreens(r.env, true)
	return r
}

// defect writes a panic to the log and gives the error to show.
func (r *root) defect(what string) error {
	r.env.m.Log.Write("defect: " + r.env.m.Eng.Redactor.String(what))
	return errInternal
}

func (r *root) guard(quit func()) {
	if p := recover(); p != nil {
		r.err = r.defect(fmt.Sprintf("%v\n%s", p, debug.Stack()))
		quit()
	}
}

func (r *root) top() screen { return r.stack[len(r.stack)-1] }

func (r *root) Init() tea.Cmd { return r.enter() }

// enter starts the screen that is now on top.
func (r *root) enter() tea.Cmd {
	r.env.tasks.cancelLoads()
	r.asking = nil
	c, _, _, err := r.env.m.Settings()
	r.server = ""
	if err == nil && c.Server.Name != "" {
		r.server = storage.ServerDir(c.Server)
	}
	return r.top().Init()
}

func (r *root) Update(msg tea.Msg) (m tea.Model, cmd tea.Cmd) {
	defer r.guard(func() { m, cmd = r, tea.Quit })
	if r.err != nil {
		return r, tea.Quit
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		r.width, r.height = msg.Width, msg.Height
		return r, nil
	case openMsg:
		return r.Update(pushMsg{msg()})
	case pushMsg:
		if r.twice(msg.s) {
			return r, nil
		}
		r.stack = append(r.stack, msg.s)
		return r, r.enter()
	case replaceMsg:
		if r.twice(msg.s) {
			return r, nil
		}
		r.stack[len(r.stack)-1] = msg.s
		return r, r.enter()
	case popMsg:
		if len(r.stack) > 1 {
			r.stack = slices.Delete(r.stack, len(r.stack)-1, len(r.stack))
			return r, r.enter()
		}
		return r, nil
	case homeMsg:
		r.stack = firstScreens(r.env, msg.next)
		return r, r.enter()
	case restartMsg:
		r.restart = true
		return r, tea.Quit
	case question:
		r.asking = &msg
		return r, nil
	case actedMsg:
		return r, r.acted(msg)
	case doneMsg:
		r.asking = nil
	case tea.KeyPressMsg:
		if handled, cmd := r.key(msg.String()); handled {
			return r, cmd
		}
	case tea.PasteMsg:
		if r.asking != nil {
			return r, nil
		}
	}
	s, cmd := r.top().Update(msg)
	r.stack[len(r.stack)-1] = s
	return r, cmd
}

// twice tells that a key was pressed again before the operation it started was on the screen.
func (r *root) twice(s screen) bool {
	_, ok := s.(*runScreen)
	return ok && r.env.tasks.busy()
}

// changed makes screens read the backups again.
func (u *env) changed() {
	u.changes++
	clear(u.kept)
}

func (r *root) acted(msg actedMsg) tea.Cmd {
	r.env.changed()
	r.asking = nil
	text := msg.text
	if msg.err != nil {
		text = r.env.text(msg.err)
	}
	if text != "" {
		r.env.m.Log.Write(text)
	}
	if msg.err != nil && !manage.Saved(msg.err) {
		return tell(text)
	}
	cmd := msg.then
	if cmd == nil {
		cmd = r.enter()
	}
	if text == "" {
		return cmd
	}
	return tea.Sequence(cmd, tell(text))
}

func (u *env) logWarning(w string) {
	u.m.Log.Write("Warning: " + clean(u.m.Eng.Redactor.String(w)))
}

// text is an error as people may see it.
func (u *env) text(err error) string {
	if errors.Is(err, context.Canceled) && err.Error() == context.Canceled.Error() {
		return "stopped"
	}
	return cleanLines(u.m.Eng.Redactor.String(err.Error()))
}

func (r *root) key(k string) (bool, tea.Cmd) {
	if q := r.asking; q != nil && q.yes == "" && !q.busy && len(q.choices) == 0 {
		r.asking = nil
	}
	if q := r.asking; q != nil {
		if q.busy && k == "esc" {
			r.env.tasks.cancelLoads()
			return true, nil
		}
		if q.busy && k != "ctrl+c" {
			return true, nil
		}
		for _, c := range q.choices {
			if c.key == k {
				r.asking = nil
				return true, c.cmd
			}
		}
		switch k {
		case "y", "Y":
			if q.yes == "" {
				return true, nil
			}
			r.asking = nil
			return true, q.then
		case "n", "N", "esc":
			r.asking = nil
		case "ctrl+c":
			return true, r.leave()
		}
		return true, nil
	}
	t, ok := r.top().(typing)
	switch {
	case k == "ctrl+c", k == "q" && (!ok || !t.typing()):
		return true, r.leave()
	case k == "esc":
		if e, ok := r.top().(escaping); ok {
			if cmd, used := e.esc(); used {
				return true, cmd
			}
		}
		if len(r.stack) == 1 {
			return true, nil
		}
		if q := r.top().Leave(); q != "" {
			return true, ask(q, "Yes", pop())
		}
		return true, pop()
	}
	return false, nil
}

func (r *root) leave() tea.Cmd {
	if r.env.tasks.busy() {
		return ask("Stop it and quit?", "Stop and quit", tea.Quit)
	}
	if q := r.top().Leave(); q != "" {
		return ask(q, "Quit", tea.Quit)
	}
	return tea.Quit
}

func (r *root) View() (v tea.View) {
	v.AltScreen = true
	defer r.guard(func() { go r.quit() })
	switch {
	case r.width == 0 || r.err != nil:
	case r.width < leastWidth || r.height < leastHeight:
		v.Content = cut(tooSmall, r.width)
	default:
		v.Content = r.draw()
	}
	return v
}

func (r *root) draw() string {
	title := " " + bold.Render(cut(clean(r.top().Title()), r.width/2)) + " "
	server := ""
	if r.server != "" {
		server = " " + r.server + " "
	}
	line := strings.Repeat("─", max(0, r.width-ansi.StringWidth(title)-ansi.StringWidth(server)-1))
	head := title + faint.Render(line+server)

	foot := r.footer()
	height := r.height - 2 - len(foot)
	body := strings.Split(strings.TrimRight(r.top().View(r.width, height), "\n"), "\n")
	if len(body) > height {
		if r.overflow != nil {
			r.overflow(fmt.Sprintf("%d lines of %d:\n%s", len(body), height, strings.Join(body, "\n")))
		}
		body = body[:height]
	}
	for i, l := range body {
		if ansi.StringWidth(l) > r.width && r.overflow != nil {
			r.overflow("a line of " + r.top().Title() + " is too wide: " + l)
		}
		body[i] = cut(l, r.width)
	}
	for len(body) < height {
		body = append(body, "")
	}
	return strings.Join(slices.Concat([]string{head}, body, []string{""}, foot), "\n")
}

func (r *root) footer() []string {
	keys := r.top().Keys()
	if q := r.asking; q != nil {
		text := yellow.Render(wrap(cleanLines(q.text), r.width, " "))
		if q.yes != "" {
			keys = []key.Binding{bind("y", q.yes), bind("n", "No")}
		} else if len(q.choices) > 0 {
			keys = nil
			for _, c := range q.choices {
				keys = append(keys, bind(c.key, c.label))
			}
			keys = append(keys, bind("esc", "Back"))
		} else if q.busy {
			keys = []key.Binding{bind("esc", "Stop")}
		}
		lines := strings.Split(text, "\n")
		if most := r.height / 2; len(lines) > most {
			lines = append(lines[:most-1], yellow.Render(" …"))
		}
		return append(lines, footLines(keys, r.width)...)
	}
	return footLines(keys, r.width)
}

func footLines(keys []key.Binding, width int) []string {
	lines := []string{""}
	for _, k := range keys {
		h := k.Help()
		text := " " + accent.Render(h.Key) + " " + faint.Render(h.Desc) + " "
		last := len(lines) - 1
		if ansi.StringWidth(lines[last]+text) > width {
			lines, last = append(lines, ""), last+1
		}
		lines[last] += text
	}
	return lines
}

// Run shows the UI until the person quits or ctx ends, and returns after everything it started has stopped.
func Run(ctx context.Context, m *manage.Manager, in io.Reader, out io.Writer) error {
	return run(ctx, newRoot(ctx, m), in, out)
}

func run(ctx context.Context, r *root, in io.Reader, out io.Writer, options ...tea.ProgramOption) error {
	p := tea.NewProgram(r, append(options, tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithInput(in), tea.WithOutput(out))...)
	r.quit = p.Quit
	_, err := p.Run()
	if r.env.tasks.busy() {
		fmt.Fprintln(out, "Stopping and cleaning up…")
	}
	r.env.tasks.close()
	switch {
	case r.err != nil:
		return r.err
	case ctx.Err() != nil:
		return errors.New("stopped")
	case r.restart:
		return ErrRestart
	}
	return err
}
