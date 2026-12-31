package retention

import (
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

const mb = 1 << 20

var now = at("2026-12-31 12:00")

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func backups(times ...string) []Backup {
	var out []Backup
	for _, s := range times {
		out = append(out, Backup{ID: s, Time: at(s), Size: mb})
	}
	return out
}

func kept(p Plan) []string {
	out := []string{}
	for _, d := range p.Decisions {
		if d.Keep {
			out = append(out, d.Backup.ID)
		}
	}
	slices.Sort(out)
	return out
}

func reasons(p Plan, id string) string {
	for _, d := range p.Decisions {
		if d.Backup.ID == id {
			return strings.Join(d.Reasons, ",")
		}
	}
	return "absent"
}

func expect(t *testing.T, p Plan, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := kept(p); !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Errorf("kept %v, want %v", got, want)
	}
}

func TestSpecExample(t *testing.T) {
	var all []string
	for d := 20; d <= 31; d++ {
		all = append(all, fmt.Sprintf("2026-12-%02d 02:00", d))
	}
	p := Decide(backups(all...), config.Retention{Last: 3, Daily: 7}, now, time.UTC)
	expect(t, p, all[5:]...)
	if got := reasons(p, "2026-12-31 02:00"); got != "last,daily" {
		t.Errorf("got %s", got)
	}
	if got := reasons(p, "2026-12-24 02:00"); got != "no rule keeps it" {
		t.Errorf("got %s", got)
	}
	if p.Decisions[0].Backup.ID != "2026-12-31 02:00" {
		t.Error("not newest first")
	}
}

func TestNoBackupOnFirstOfMonth(t *testing.T) {
	p := Decide(backups("2026-11-03 02:00", "2026-11-28 02:00", "2026-12-15 02:00"), config.Retention{Monthly: 2}, now, time.UTC)
	expect(t, p, "2026-11-28 02:00", "2026-12-15 02:00")
}

func TestGapsDoNotUseUpSlots(t *testing.T) {
	p := Decide(backups("2026-03-01 02:00", "2026-03-05 02:00", "2026-03-20 02:00"), config.Retention{Daily: 3}, now, time.UTC)
	expect(t, p, "2026-03-01 02:00", "2026-03-05 02:00", "2026-03-20 02:00")
}

func TestSeveralPerDay(t *testing.T) {
	p := Decide(backups("2026-12-31 02:00", "2026-12-31 08:00", "2026-12-31 11:00"), config.Retention{Daily: 1}, now, time.UTC)
	expect(t, p, "2026-12-31 11:00")
}

func TestWeekStartsMondayAcrossNewYear(t *testing.T) {
	p := Decide(backups("2026-12-28 02:00", "2027-01-03 02:00", "2027-01-04 02:00"), config.Retention{Weekly: 5}, at("2027-01-05 00:00"), time.UTC)
	expect(t, p, "2027-01-03 02:00", "2027-01-04 02:00")
}

func TestUsesServerTimeZone(t *testing.T) {
	dhaka := time.FixedZone("+06", 6*3600)
	b := backups("2026-12-31 10:00", "2026-12-31 19:00")
	expect(t, Decide(b, config.Retention{Yearly: 2}, at("2027-01-02 00:00"), dhaka), "2026-12-31 10:00", "2026-12-31 19:00")
	expect(t, Decide(b, config.Retention{Yearly: 2}, at("2027-01-02 00:00"), time.UTC), "2026-12-31 19:00")
}

func TestZeroTurnsRuleOff(t *testing.T) {
	p := Decide(backups("2025-01-01 02:00", "2026-12-30 02:00", "2026-12-31 02:00"), config.Retention{Last: 1}, now, time.UTC)
	expect(t, p, "2026-12-31 02:00")
}

func TestKeepAllDays(t *testing.T) {
	p := Decide(backups("2026-12-24 11:00", "2026-12-24 13:00", "2026-12-31 02:00"), config.Retention{Last: 1, KeepAllDays: 7}, now, time.UTC)
	expect(t, p, "2026-12-24 13:00", "2026-12-31 02:00")
	if got := reasons(p, "2026-12-24 13:00"); got != "within 7 days" {
		t.Errorf("got %s", got)
	}
}

func TestPartialFillsNoSlot(t *testing.T) {
	b := backups("2026-12-30 02:00", "2026-12-31 02:00")
	b[1].Partial = true
	p := Decide(b, config.Retention{Last: 1}, now, time.UTC)
	expect(t, p, "2026-12-30 02:00", "2026-12-31 02:00")
	if got := reasons(p, "2026-12-30 02:00"); got != "last" {
		t.Errorf("got %s", got)
	}
	if got := reasons(p, "2026-12-31 02:00"); got != "recent partial" {
		t.Errorf("got %s", got)
	}
}

func TestPartialExpiry(t *testing.T) {
	b := backups("2026-12-01 02:00", "2026-12-02 02:00")
	b[1].Partial = true
	expect(t, Decide(b, config.Retention{Last: 1}, now, time.UTC), "2026-12-01 02:00", "2026-12-02 02:00")
	b = append(b, backups("2026-12-31 02:00")...)
	p := Decide(b, config.Retention{Last: 5}, now, time.UTC)
	expect(t, p, "2026-12-01 02:00", "2026-12-31 02:00")
	if got := reasons(p, "2026-12-02 02:00"); got != "old partial" {
		t.Errorf("got %s", got)
	}
}

func TestPinnedKeptAndUsesNoSlot(t *testing.T) {
	b := backups("2026-01-01 02:00", "2026-12-30 02:00", "2026-12-31 02:00")
	b[0].Pinned, b[2].Pinned = true, true
	p := Decide(b, config.Retention{Last: 1}, now, time.UTC)
	expect(t, p, "2026-01-01 02:00", "2026-12-30 02:00", "2026-12-31 02:00")
	if got := reasons(p, "2026-01-01 02:00"); got != "pinned" {
		t.Errorf("got %s", got)
	}
}

func TestSizeLimit(t *testing.T) {
	b := backups("2026-12-27 02:00", "2026-12-28 02:00", "2026-12-29 02:00", "2026-12-30 02:00", "2026-12-31 02:00")
	b[0].Pinned = true
	p := Decide(b, config.Retention{Last: 2, Daily: 9, MaxSizeMB: 4}, now, time.UTC)
	expect(t, p, "2026-12-27 02:00", "2026-12-29 02:00", "2026-12-30 02:00", "2026-12-31 02:00")
	if got := reasons(p, "2026-12-28 02:00"); got != "size limit" || p.OverLimitBytes != 0 {
		t.Errorf("got %s, over %d", got, p.OverLimitBytes)
	}
	p = Decide(b, config.Retention{Last: 2, Daily: 9, MaxSizeMB: 1}, now, time.UTC)
	expect(t, p, "2026-12-27 02:00", "2026-12-30 02:00", "2026-12-31 02:00")
	if p.OverLimitBytes != 2*mb {
		t.Errorf("over %d", p.OverLimitBytes)
	}
	p = Decide(b, config.Retention{Daily: 9, MaxSizeMB: 1}, now, time.UTC)
	expect(t, p, "2026-12-27 02:00", "2026-12-31 02:00")
}

func TestSizeLimitRemovesPartialFirst(t *testing.T) {
	b := backups("2026-12-29 02:00", "2026-12-30 02:00", "2026-12-31 02:00")
	b[1].Partial = true
	p := Decide(b, config.Retention{Last: 1, Daily: 9, MaxSizeMB: 2}, now, time.UTC)
	expect(t, p, "2026-12-29 02:00", "2026-12-31 02:00")
}

func TestNewestCompleteAlwaysKept(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < 2000; i++ {
		var b []Backup
		newest := -1
		for j := range rnd.Intn(12) {
			b = append(b, Backup{ID: fmt.Sprint(j), Time: now.Add(time.Duration(rnd.Intn(2000)-1500) * time.Hour),
				Size: int64(rnd.Intn(9)) * mb, Partial: rnd.Intn(3) == 0, Pinned: rnd.Intn(5) == 0})
			if !b[j].Partial && (newest < 0 || b[j].Time.After(b[newest].Time)) {
				newest = j
			}
		}
		r := config.Retention{Last: rnd.Intn(2), Daily: rnd.Intn(3), Weekly: rnd.Intn(2), Monthly: rnd.Intn(2),
			Yearly: rnd.Intn(2), KeepAllDays: rnd.Intn(2), MaxSizeMB: int64(rnd.Intn(5))}
		p := Decide(b, r, now, time.UTC)
		if len(p.Decisions) != len(b) {
			t.Fatal("lost a backup")
		}
		for _, d := range p.Decisions {
			if len(d.Reasons) == 0 {
				t.Fatalf("no reason for %+v", d)
			}
			if !d.Keep && (d.Backup.Pinned || newest >= 0 && !d.Backup.Partial && d.Backup.Time.Equal(b[newest].Time) && d.Backup.ID == b[newest].ID) {
				t.Fatalf("deletes %+v under %+v", d, r)
			}
		}
	}
}
