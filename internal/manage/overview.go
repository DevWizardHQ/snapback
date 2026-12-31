package manage

import (
	"slices"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/schedule"
	"github.com/DevWizardHQ/snapback/internal/state"
)

type Status struct {
	Name    string
	Job     config.Job
	Last    *state.Run // newest run, nil when it never ran
	Good    *state.Run // newest complete one
	Next    time.Time  // zero without a schedule or when disabled
	Overdue bool
}

// Silent tells whether the schedule itself does not run, rather than the runs fail.
func (s Status) Silent(now time.Time) bool {
	return s.Overdue && (s.Last == nil || s.Last.Result == manifest.Complete || schedule.Overdue(s.Job.Schedule, s.Last.Started, now))
}

// chosen tells whether the last run misses only what the person left out.
func (s Status) chosen() bool {
	return s.Last != nil && s.Last.Result == manifest.Partial &&
		!slices.ContainsFunc(s.Last.Missing, func(f manifest.Failure) bool { return f.Reason != engine.NotSelected })
}

const allRuns = 1 << 20

// Overview reads only local files, so it works while storage does not.
func (m *Manager) Overview(now time.Time) ([]Status, error) {
	c, _, _, err := m.Settings()
	if err != nil {
		return nil, err
	}
	runs, err := state.Last(m.Eng.Paths, "", allRuns)
	if err != nil {
		return nil, err
	}
	var out []Status
	for _, name := range Sorted(c.Jobs) {
		s := Status{Name: name, Job: c.Jobs[name]}
		var oldest time.Time
		for i := range runs {
			r := &runs[i]
			if r.Job != name {
				continue
			}
			if s.Last == nil {
				s.Last = r
			}
			if s.Good == nil && r.Result == manifest.Complete {
				s.Good = r
			}
			oldest = r.Started
		}
		if s.Job.Enabled && s.Job.Schedule != "" {
			if plan, err := config.ParseSchedule(s.Job.Schedule); err == nil {
				s.Next = plan.Next(now)
			}
			since := s.Job.Since
			if s.Good != nil && s.Good.Started.After(since) {
				since = s.Good.Started
			}
			if since.IsZero() {
				since = oldest
			}
			s.Overdue = !since.IsZero() && schedule.Overdue(s.Job.Schedule, since.In(now.Location()), now)
		}
		out = append(out, s)
	}
	return out, nil
}
