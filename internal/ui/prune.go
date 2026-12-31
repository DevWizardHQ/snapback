package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/retention"
)

var pruneFields = []struct{ before, after string }{
	{"Last", ""}, {"Daily", ""}, {"Weekly", ""}, {"Monthly", ""}, {"Yearly", ""}, {"Every backup of", "days"}, {"At most", "GB"},
}

const sizeField = 6

// pruneScreen shows what other numbers would delete, before anything is deleted.
type pruneScreen struct {
	u       *env
	at      engine.Location
	numbers [7]string
	field   int
	saved   config.Retention
	pruner  *engine.Pruner
	plan    retention.Plan
	invalid error
	err     error
	copied  bool
	changes int
	loading int
	table   table
}

func newPrune(u *env, at engine.Location) screen { return &pruneScreen{u: u, at: at} }

func (s *pruneScreen) Title() string { return place(s.at) + " › Prune" }

func (s *pruneScreen) Leave() string {
	if s.pruner != nil && s.changed() {
		return "The new numbers are not saved. Leave?"
	}
	return ""
}

func (s *pruneScreen) Init() (cmd tea.Cmd) {
	c, _, _, err := s.u.m.Settings()
	if s.err, s.copied = err, s.u.m.Eng.IdentityChanged(c); err != nil || s.copied || s.pruner != nil && s.changes == s.u.changes {
		return nil
	}
	s.changes = s.u.changes
	s.loading, cmd = load(s.u.tasks, func(ctx context.Context) (*engine.Pruner, error) { return s.u.m.Eng.Pruner(ctx, s.at) })
	return cmd
}

func (s *pruneScreen) rules() (config.Retention, error) {
	mb, err := sizeMB(s.numbers[sizeField])
	n := func(i int) int { return toInt(s.numbers[i]) }
	return config.Retention{Last: n(0), Daily: n(1), Weekly: n(2), Monthly: n(3), Yearly: n(4), KeepAllDays: n(5), MaxSizeMB: mb}, err
}

func (s *pruneScreen) changed() bool {
	r, err := s.rules()
	return err != nil || r != s.saved
}

func (s *pruneScreen) update() {
	r, err := s.rules()
	if err != nil {
		err = errors.New("the size limit is not a number")
	} else {
		s.plan, err = s.pruner.Plan(r)
	}
	if s.invalid = err; err != nil {
		s.table.set(nil)
		return
	}
	var rows []row
	for _, d := range s.plan.Decisions {
		what := green.Render("KEEP")
		if !d.Keep {
			what = red.Render("DELETE")
		}
		made := clean(d.Backup.ID)
		if !d.Backup.Time.IsZero() {
			made = when(d.Backup.Time, s.u.now())
		}
		why := strings.Join(d.Reasons, ", ")
		if why == "" {
			why = "no rule keeps it"
		}
		rows = append(rows, row{id: d.Backup.ID, cells: []string{what, made, engine.SizeText(d.Backup.Size), clean(why)}})
	}
	s.table.set(rows)
}

func (s *pruneScreen) count() (keep, drop int, kept, freed int64) {
	for _, d := range s.plan.Decisions {
		if d.Keep {
			keep, kept = keep+1, kept+d.Backup.Size
		} else {
			drop, freed = drop+1, freed+d.Backup.Size
		}
	}
	return keep, drop, kept, freed
}

func (s *pruneScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case loaded[*engine.Pruner]:
		if msg.ID != s.loading {
			return s, nil
		}
		if s.err = msg.Err; s.err != nil {
			return s, nil
		}
		first := s.pruner == nil
		s.pruner, s.saved = msg.Value, msg.Value.Rules()
		if first {
			r := s.saved
			for i, n := range []int{r.Last, r.Daily, r.Weekly, r.Monthly, r.Yearly, r.KeepAllDays} {
				s.numbers[i] = strconv.Itoa(n)
			}
			if r.MaxSizeMB > 0 {
				s.numbers[sizeField] = gigabytes(r.MaxSizeMB)
			}
		}
		s.update()
	case tea.KeyPressMsg:
		return s, s.key(msg.String())
	}
	return s, nil
}

func (s *pruneScreen) key(k string) tea.Cmd {
	if s.copied && k == "i" {
		return replace(newServer(s.u))
	}
	if s.pruner == nil || s.copied || s.err != nil {
		return nil
	}
	n := &s.numbers[s.field]
	switch {
	case k == "tab" || k == "right":
		s.field = (s.field + 1) % len(s.numbers)
		return nil
	case k == "shift+tab" || k == "left":
		s.field = (s.field + len(s.numbers) - 1) % len(s.numbers)
		return nil
	case k == "enter":
		return s.prune()
	case k == "backspace" && *n != "":
		*n = (*n)[:len(*n)-1]
	case len(k) == 1 && k >= "0" && k <= "9" && len(*n) < 8:
		*n = strings.TrimPrefix(*n, "0") + k
		if s.field == sizeField && strings.HasPrefix(*n, ".") {
			*n = "0" + *n
		}
	case k == "." && s.field == sizeField && !strings.Contains(*n, "."):
		*n += k
	case (k == "+" || k == "-") && s.field != sizeField:
		by := map[string]int{"+": 1, "-": -1}[k]
		*n = strconv.Itoa(max(0, min(toInt(*n)+by, 99999)))
	default:
		s.table.key(k)
		return nil
	}
	s.update()
	return nil
}

func (s *pruneScreen) save(ctx context.Context, r config.Retention) error {
	c, _, _, err := s.u.m.Settings()
	if err != nil {
		return err
	}
	old := c.Jobs[s.at.Job]
	j := old.WithRules(s.at.Destination, r)
	return s.u.m.SaveJob(ctx, s.at.Job, manage.JobChange{Job: j, Base: &old}, false)
}

func (s *pruneScreen) prune() tea.Cmd {
	if s.invalid != nil {
		return nil
	}
	r, _ := s.rules()
	_, drop, _, freed := s.count()
	if drop == 0 {
		if !s.changed() {
			return tell("There is nothing to delete.")
		}
		return ask("Nothing would be deleted now. Save these numbers for job "+s.at.Job+"?", "Save", act(s.u, "Saving…", func(ctx context.Context) (string, error) {
			return "The numbers are saved", s.save(ctx, r)
		}, nil))
	}
	what := plural(drop, "backup")
	run := func(save bool) tea.Cmd {
		plan := s.plan
		plan.Decisions = slices.Clone(plan.Decisions)
		return ask(fmt.Sprintf("Delete %s (%s)? They cannot be brought back.", what, engine.SizeText(freed)), "Delete",
			push(newRun(s.u, s.Title(), "Stop pruning? What is deleted stays deleted.", func(ctx context.Context) (outcome, error) {
				var o outcome
				if save {
					if err := s.save(ctx, r); !manage.Saved(err) {
						return o, err
					} else if err != nil {
						o.Warnings = append(o.Warnings, err.Error())
					}
				}
				n, err := s.u.m.Eng.Prune(ctx, s.at, plan)
				if n > 0 || err == nil {
					were := " were deleted"
					if n == 1 {
						were = " was deleted"
					}
					o.Lines = append(o.Lines, good(plural(n, "backup")+were))
				}
				return o, err
			})))
	}
	if !s.changed() {
		return run(false)
	}
	return func() tea.Msg {
		return question{text: "The numbers were changed.", choices: []choice{{"s", "Prune and save the numbers", run(true)}, {"o", "Prune once with them", run(false)}}}
	}
}

func (s *pruneScreen) Keys() []key.Binding {
	switch {
	case s.copied:
		return []key.Binding{bind("i", "Server"), bind("esc", "Back")}
	case s.pruner == nil || s.err != nil:
		return []key.Binding{bind("esc", "Back")}
	}
	out := []key.Binding{bind("tab", "Next number"), bind("0-9 + -", "Change"), bind("↑/↓", "Scroll")}
	if s.invalid == nil {
		out = append(out, bind("enter", "Prune"))
	}
	return append(out, bind("esc", "Back"))
}

func (s *pruneScreen) View(width, height int) string { return "\n" + s.view(width, height-1) }

func (s *pruneScreen) view(width, height int) string {
	switch {
	case s.err != nil:
		return "\n" + wrap(bad(s.u.text(s.err)), width, "   ")
	case s.copied:
		return "\n" + wrap(warn("Nothing is pruned, because this is another machine than before. If it is a copy, pruning here could delete the backups of the first one."), width, "   ")
	case s.pruner == nil:
		return "\n   Reading the backup list…"
	}
	lines := []string{"  ", "  "}
	for i, f := range pruneFields {
		value := s.numbers[i]
		if value == "" {
			value = "0"
			if i == sizeField {
				value = "–"
			}
		}
		box := "[" + value + "]"
		if i == s.field {
			box = accent.Bold(true).Reverse(true).Render(box)
		}
		at := i / 5
		lines[at] += " " + f.before + " " + box + " "
		if f.after != "" {
			lines[at] += f.after + "  "
		}
	}
	out := []string{lines[0], lines[1], ""}
	if s.invalid != nil {
		return strings.Join(append(out, wrap(bad(s.invalid.Error()), width, "   ")), "\n")
	}
	keep, drop, kept, freed := s.count()
	total := fmt.Sprintf("   Keep %d (%s) · ", keep, engine.SizeText(kept))
	if drop == 0 {
		total += "Nothing to delete"
	} else {
		total += red.Render(fmt.Sprintf("Delete %d (%s)", drop, engine.SizeText(freed)))
	}
	bottom := []string{"", total}
	if s.plan.OverLimitBytes > 0 {
		bottom = append(bottom, "   "+warn("still "+engine.SizeText(s.plan.OverLimitBytes)+" over the size limit; the newest and the pinned ones stay"))
	}
	out = append(out, s.table.view(width, height-len(out)-len(bottom)))
	return strings.Join(append(out, bottom...), "\n")
}
