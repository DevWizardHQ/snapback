package ui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

const shownLogLines = 200

// logs shows the end of the log. The filter also finds older lines.
type logs struct {
	pager
	all     []string
	filter  string
	editing bool
}

func newLogs(u *env) screen {
	s := &logs{pager: pager{title: "Logs"}}
	lines, err := u.m.Log.Tail(1 << 20)
	if err != nil {
		lines = []string{u.text(err)}
	}
	for _, l := range lines {
		s.all = append(s.all, clean(l))
	}
	s.show()
	return s
}

func (s *logs) show() {
	want := strings.ToLower(s.filter)
	s.lines = slices.DeleteFunc(slices.Clone(s.all), func(l string) bool { return !strings.Contains(strings.ToLower(l), want) })
	s.lines = slices.Clone(s.lines[max(0, len(s.lines)-shownLogLines):])
	s.toEnd = true
}

func (s *logs) typing() bool { return s.editing }

func (s *logs) esc() (tea.Cmd, bool) {
	used := s.editing || s.filter != ""
	if used {
		s.editing, s.filter = false, ""
		s.show()
	}
	return nil, used
}

func (s *logs) Update(msg tea.Msg) (screen, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	switch {
	case ok && !s.editing && k.String() == "/":
		s.editing = true
	case !ok || !s.editing:
		_, cmd := s.pager.Update(msg)
		return s, cmd
	case k.String() == "enter":
		s.editing = false
	case k.String() == "backspace":
		if r := []rune(s.filter); len(r) > 0 {
			s.filter = string(r[:len(r)-1])
		}
		s.show()
	case k.Text != "":
		s.filter += k.Text
		s.show()
	}
	return s, nil
}

func (s *logs) Keys() []key.Binding {
	switch {
	case s.editing:
		return []key.Binding{bind("enter", "Done"), bind("esc", "Clear")}
	case s.filter != "":
		return []key.Binding{bind("/", "Filter"), bind("↑/↓", "Scroll"), bind("esc", "Clear")}
	}
	return []key.Binding{bind("/", "Filter"), bind("↑/↓", "Scroll"), bind("esc", "Back")}
}

func (s *logs) View(width, height int) string {
	if len(s.all) == 0 {
		return "\n   The log is empty."
	}
	if !s.editing && s.filter == "" {
		return s.pager.View(width, height)
	}
	line := "   Filter: " + clean(s.filter)
	if s.editing {
		line += accent.Render("▏")
	}
	body := "\n   No line has this."
	if len(s.lines) > 0 {
		body = s.pager.View(width, height-1)
	}
	return line + "\n" + body
}
