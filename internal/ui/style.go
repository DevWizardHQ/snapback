package ui

import (
	"strings"
	"time"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func fg(c string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }

var (
	red    = fg("1")
	green  = fg("2")
	yellow = fg("3")
	accent = fg("6")
	faint  = lipgloss.NewStyle().Faint(true)
	bold   = lipgloss.NewStyle().Bold(true)
)

func good(s string) string { return green.Render("✓ " + s) }
func bad(s string) string  { return red.Render("✗ " + s) }
func warn(s string) string { return yellow.Render("! " + s) }
func off(s string) string  { return faint.Render("– " + s) }

// clean makes text from outside harmless: it cannot move the cursor or start a new line.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' || r == unicode.ReplacementChar {
			return '·'
		}
		return r
	}, s)
}

// cleanLines is clean for text that may have several lines.
func cleanLines(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = clean(lines[i])
	}
	return strings.Join(lines, "\n")
}

func cut(s string, width int) string { return ansi.Truncate(s, max(width, 0), "…") }

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

// wrap breaks text into lines and puts indent before each.
func wrap(s string, width int, indent string) string {
	s = ansi.Wrap(s, max(10, width-ansi.StringWidth(indent)-1), "")
	return indent + strings.ReplaceAll(s, "\n", "\n"+indent)
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// when names a moment the way people do.
func when(t, now time.Time) string {
	t = t.In(now.Location())
	days := int(dayStart(t).Sub(dayStart(now)).Hours() / 24)
	switch {
	case days == 0:
		return "today " + t.Format("15:04")
	case days == -1:
		return "yesterday " + t.Format("15:04")
	case days == 1:
		return "tomorrow " + t.Format("15:04")
	case days < 0 && days > -7:
		return plural(-days, "day") + " ago"
	}
	return t.Format("2006-01-02 15:04")
}
