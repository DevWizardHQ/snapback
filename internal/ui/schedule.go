package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

// Cron cannot space other numbers of hours evenly.
var evenHours = []int{1, 2, 3, 4, 6, 8, 12}

// plan is a schedule the way people think of it.
type plan struct {
	Kind         string // daily, weekly, monthly, hours, custom or none
	Hour, Minute int
	Day          int // of the week from Sunday, or of the month
	Every        int // hours
	Custom       string
}

func (p plan) Cron() string {
	switch p.Kind {
	case "daily":
		return fmt.Sprintf("%d %d * * *", p.Minute, p.Hour)
	case "weekly":
		return fmt.Sprintf("%d %d * * %d", p.Minute, p.Hour, p.Day)
	case "monthly":
		return fmt.Sprintf("%d %d %d * *", p.Minute, p.Hour, p.Day)
	case "hours":
		if p.Every == 1 {
			return "0 * * * *"
		}
		return fmt.Sprintf("0 */%d * * *", p.Every)
	}
	return p.Custom
}

func readPlan(cron string) plan {
	if cron == "" {
		return plan{Kind: "none"}
	}
	custom := plan{Kind: "custom", Custom: cron}
	f := strings.Fields(cron)
	if len(f) != 5 || f[3] != "*" {
		return custom
	}
	if f[0] == "0" && f[2] == "*" && f[4] == "*" {
		every, err := strconv.Atoi(strings.TrimPrefix(f[1], "*/"))
		if f[1] == "*" {
			return plan{Kind: "hours", Every: 1}
		}
		if strings.HasPrefix(f[1], "*/") && err == nil && every > 1 && slices.Contains(evenHours, every) {
			return plan{Kind: "hours", Every: every}
		}
	}
	minute, err1 := strconv.Atoi(f[0])
	hour, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || minute < 0 || minute > 59 || hour < 0 || hour > 23 {
		return custom
	}
	p := plan{Hour: hour, Minute: minute}
	monthDay, err1 := strconv.Atoi(f[2])
	weekDay, err2 := strconv.Atoi(f[4])
	switch {
	case f[2] == "*" && f[4] == "*":
		p.Kind = "daily"
	case f[2] == "*" && err2 == nil && weekDay >= 0 && weekDay <= 7:
		p.Kind, p.Day = "weekly", weekDay%7
	case f[4] == "*" && err1 == nil && monthDay >= 1 && monthDay <= 28:
		p.Kind, p.Day = "monthly", monthDay
	default:
		return custom
	}
	return p
}

// scheduleText says when a job runs.
func scheduleText(cron string) string {
	p := readPlan(cron)
	at := fmt.Sprintf("%02d:%02d", p.Hour, p.Minute)
	switch p.Kind {
	case "none":
		return "only by hand"
	case "daily":
		return "every day at " + at
	case "weekly":
		return "every " + time.Weekday(p.Day).String() + " at " + at
	case "monthly":
		return fmt.Sprintf("on day %d of each month at %s", p.Day, at)
	case "hours":
		if p.Every == 1 {
			return "every hour"
		}
		return fmt.Sprintf("every %d hours", p.Every)
	}
	return "cron: " + clean(cron)
}

func retentionText(r config.Retention) string {
	var out []string
	for _, p := range []struct {
		n    int
		what string
	}{{r.Last, "newest"}, {r.Daily, "daily"}, {r.Weekly, "weekly"}, {r.Monthly, "monthly"}, {r.Yearly, "yearly"}} {
		if p.n > 0 {
			out = append(out, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	if r.KeepAllDays > 0 {
		out = append(out, "all of "+plural(r.KeepAllDays, "day"))
	}
	if r.MaxSizeMB > 0 {
		out = append(out, "at most "+gigabytes(r.MaxSizeMB)+" GB")
	}
	return strings.Join(out, ", ")
}

func gigabytes(mb int64) string { return strconv.FormatFloat(float64(mb)/1024, 'f', -1, 64) }
