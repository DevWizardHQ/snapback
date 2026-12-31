package ui

import (
	"context"

	"github.com/DevWizardHQ/snapback/internal/manage"
)

func newDoctor(u *env) screen {
	return newRun(u, "Doctor", "", func(ctx context.Context) (o outcome, err error) {
		wrong := 0
		u.m.Doctor(ctx, func(f manage.Finding) {
			line := clean(f.Name)
			if f.Detail != "" {
				line += ": " + clean(f.Detail)
			}
			switch f.Level {
			case manage.Bad:
				line = bad(line)
			case manage.Warning:
				line = warn(line)
			default:
				line = good(line)
			}
			o.Lines = append(o.Lines, line)
			if f.Fix != "" {
				o.Lines = append(o.Lines, "  Fix: "+bold.Render(clean(f.Fix)))
			}
			if f.Level != manage.Fine {
				wrong++
			}
		})
		if err := ctx.Err(); err != nil {
			return o, err
		}
		if wrong == 0 {
			o.Lines = append(o.Lines, "", "Everything is in order")
		}
		return o, nil
	})
}
