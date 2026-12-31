package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const widestCell = 44

type row struct {
	id      string
	cells   []string // may hold colours; text from outside must be clean
	checked bool
}

// table is a list with a cursor that scrolls.
type table struct {
	head   []string
	rows   []row
	checks bool
	at     int
	first  int
	page   int
}

// set replaces the rows and stays on the selected one.
func (t *table) set(rows []row) {
	if old := t.selected(); old != nil {
		if i := slices.IndexFunc(rows, func(r row) bool { return r.id == old.id }); i >= 0 {
			t.at = i
		}
	}
	t.rows = rows
	t.move(0)
}

func (t *table) selected() *row {
	if t.at < 0 || t.at >= len(t.rows) {
		return nil
	}
	return &t.rows[t.at]
}

func (t *table) move(by int) { t.at = max(0, min(t.at+by, len(t.rows)-1)) }

func (t *table) key(k string) bool {
	switch k {
	case "up", "k":
		t.move(-1)
	case "down", "j":
		t.move(1)
	case "pgup", "ctrl+u":
		t.move(-max(t.page, 1))
	case "pgdown", "ctrl+d":
		t.move(max(t.page, 1))
	case "home", "g":
		t.at = 0
	case "end", "G":
		t.move(len(t.rows))
	default:
		return false
	}
	return true
}

// toggle handles the keys of check boxes.
func (t *table) toggle(k string) bool {
	switch {
	case k == "space" && t.selected() != nil:
		t.rows[t.at].checked = !t.rows[t.at].checked
	case k == "ctrl+a":
		all := !slices.ContainsFunc(t.rows, func(r row) bool { return !r.checked })
		for i := range t.rows {
			t.rows[i].checked = !all
		}
	default:
		return false
	}
	return true
}

func (t *table) view(width, height int) string {
	if len(t.rows) == 0 {
		return ""
	}
	widths := make([]int, len(t.head))
	for _, cells := range append([][]string{t.head}, cellsOf(t.rows)...) {
		for i, c := range cells {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], min(ansi.StringWidth(c), widestCell))
		}
	}
	line := func(prefix string, cells []string) string {
		for i, c := range cells {
			if i < len(cells)-1 {
				c = pad(cut(c, widths[i]), widths[i]) + "  "
			}
			prefix += c
		}
		return cut(prefix, width)
	}
	var out []string
	if len(t.head) > 0 {
		box := ""
		if t.checks {
			box = "    "
		}
		out = append(out, faint.Render(line("   "+box, t.head)))
		height--
	}
	more := len(t.rows) > height
	if more {
		height--
	}
	t.page = max(height, 1)
	t.first = max(0, min(t.first, len(t.rows)-t.page))
	if t.at < t.first {
		t.first = t.at
	} else if t.at >= t.first+t.page {
		t.first = t.at - t.page + 1
	}
	for i, r := range t.rows[t.first:min(t.first+t.page, len(t.rows))] {
		prefix := "   "
		if i+t.first == t.at {
			prefix = " " + accent.Render("▸") + " "
		}
		if t.checks && r.checked {
			prefix += green.Render("[✓]") + " "
		} else if t.checks {
			prefix += "[ ] "
		}
		out = append(out, line(prefix, r.cells))
	}
	if more {
		out = append(out, faint.Render(fmt.Sprintf("   %d of %d", t.at+1, len(t.rows))))
	}
	return strings.Join(out, "\n")
}

func cellsOf(rows []row) [][]string {
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = r.cells
	}
	return out
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
