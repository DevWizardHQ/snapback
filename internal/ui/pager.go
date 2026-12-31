package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

// pager shows text that may be longer than the screen.
type pager struct {
	title   string
	lines   []string
	scroll  int
	page    int
	toEnd   bool // starts at the end
	choices []choice
	read    func() []string // reads the text again
}

func (p *pager) Title() string { return p.title }
func (p *pager) Leave() string { return "" }

func (p *pager) Init() tea.Cmd {
	if p.read != nil {
		p.lines = p.read()
	}
	return nil
}

func (p *pager) Update(msg tea.Msg) (screen, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return p, nil
	}
	for _, c := range p.choices {
		if c.key == k.String() {
			return p, c.cmd
		}
	}
	if scrollBy(&p.scroll, k.String(), p.page) {
		p.toEnd = false
	}
	return p, nil
}

func scrollBy(at *int, k string, page int) bool {
	switch k {
	case "up", "k":
		*at--
	case "down", "j":
		*at++
	case "pgup":
		*at -= page
	case "pgdown", "space":
		*at += page
	case "home", "g":
		*at = 0
	case "end", "G":
		*at = 1 << 30
	default:
		return false
	}
	return true
}

func (p *pager) Keys() []key.Binding {
	var out []key.Binding
	for _, c := range p.choices {
		out = append(out, bind(c.key, c.label))
	}
	return append(out, bind("esc", "Back"))
}

func (p *pager) View(width, height int) string {
	var lines []string
	for _, l := range p.lines {
		lines = append(lines, strings.Split(wrap(l, width, "   "), "\n")...)
	}
	if len(lines) < height {
		return "\n" + strings.Join(lines, "\n")
	}
	p.page = height - 1
	if p.toEnd {
		p.scroll = len(lines)
	}
	p.scroll = max(0, min(p.scroll, len(lines)-p.page))
	end := p.scroll + p.page
	return strings.Join(lines[p.scroll:end], "\n") + "\n" + faint.Render(fmt.Sprintf("   line %d of %d", end, len(lines)))
}
