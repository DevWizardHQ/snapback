package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDefaultRetention(t *testing.T) {
	want := Retention{Last: 3, Daily: 7, Weekly: 4, Monthly: 12, Yearly: 3}
	if DefaultRetention() != want {
		t.Errorf("got %+v", DefaultRetention())
	}
}

func TestValidateAcceptsGoodConfig(t *testing.T) {
	if err := validConfig().Validate(); err != nil {
		t.Error(err)
	}
	if err := (Config{Version: 1}).Validate(); err != nil {
		t.Errorf("a new empty config must be valid: %v", err)
	}
}

func TestValidate(t *testing.T) {
	edit := func(fn func(*Job)) func(*Config) {
		return func(c *Config) { j := c.Jobs["shop"]; fn(&j); c.Jobs["shop"] = j }
	}
	rename := func(name string) func(*Config) {
		return func(c *Config) { c.Jobs = map[string]Job{name: c.Jobs["shop"]} }
	}
	tests := []struct {
		name, want string
		change     func(*Config)
	}{
		{"upper case job", "job name", rename("Shop")},
		{"traversal job", "job name", rename("../x")},
		{"slash job", "job name", rename("a/b")},
		{"empty job", "job name", rename("")},
		{"server name", "server name", func(c *Config) { c.Server.Name = "a/b" }},
		{"destination type", "type", func(c *Config) { c.Destinations["main"] = Destination{Type: "ftp"} }},
		{"destination bucket", "bucket", func(c *Config) { c.Destinations["main"] = Destination{Type: "s3"} }},
		{"destination remote", "remote", func(c *Config) { c.Destinations["main"] = Destination{Type: "rclone", Bucket: "b"} }},
		{"destination path", "path", func(c *Config) {
			c.Destinations["main"] = Destination{Type: "s3", Bucket: "b", Path: "a/../b"}
		}},
		{"no sources", "source", edit(func(j *Job) { j.Sources = nil })},
		{"unknown destination", "destination", edit(func(j *Job) { j.Destinations = []string{"nope"} })},
		{"no destination", "destination", edit(func(j *Job) { j.Destinations = nil })},
		{"same destination twice", "twice", edit(func(j *Job) { j.Destinations = []string{"main", "main"} })},
		{"rules of no destination", "copy_retention", edit(func(j *Job) { j.CopyRetention = map[string]Retention{"main": {Last: 1}} })},
		{"no databases", "databases", edit(func(j *Job) { j.Sources[0].Databases = nil })},
		{"container name", "container", edit(func(j *Job) { j.Sources[0].Container = "-v" })},
		{"part of redis", "as a whole", edit(func(j *Job) { j.Sources = []Source{{Name: "r", Type: "redis", Databases: []string{"0"}}} })},
		{"sqlite without path", "full path", edit(func(j *Job) { j.Sources = []Source{{Name: "s", Type: "sqlite", Databases: []string{"x.db"}}} })},
		{"all of sqlite", "full paths", edit(func(j *Job) { j.Sources = []Source{{Name: "s", Type: "sqlite", All: true}} })},
		{"mongodb without databases", "databases", edit(func(j *Job) { j.Sources = []Source{{Name: "m", Type: "mongodb"}} })},
		{"unknown source type", "type", edit(func(j *Job) { j.Sources[0].Type = "oracle" })},
		{"duplicate source", "twice", edit(func(j *Job) { j.Sources = append(j.Sources, j.Sources[0]) })},
		{"files without paths", "paths", edit(func(j *Job) { j.Sources = []Source{{Name: "f", Type: "files"}} })},
		{"relative path", "absolute", edit(func(j *Job) { j.Sources = []Source{{Name: "f", Type: "files", Paths: []string{"www"}}} })},
		{"no encryption", "encryption", edit(func(j *Job) { j.Encryption.Mode = "none" })},
		{"bad recipient", "public key", edit(func(j *Job) { j.Encryption = Encryption{Mode: "key", Recipient: "x"} })},
		{"empty retention", "retention", edit(func(j *Job) { j.Retention = Retention{} })},
		{"negative retention", "retention", edit(func(j *Job) { j.Retention.Daily = -1 })},
		{"bad schedule", "schedule", edit(func(j *Job) { j.Schedule = "99 * * * *" })},
		{"same place", "the same place", func(c *Config) {
			d := c.Destinations["main"]
			d.Provider, d.Path = "", ""
			c.Destinations["main"], c.Destinations["twin"] = d, d
			j := c.Jobs["shop"]
			j.Destinations = []string{"main", "twin"}
			c.Jobs["shop"] = j
		}},
		{"test server of another type", "job of its own", edit(func(j *Job) { j.Test.Server = &Source{Type: "mongodb", Host: "x"} })},
		{"channel type", "notification", func(c *Config) { c.Notify = []Channel{{Name: "x", Type: "fax"}} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validConfig()
			tt.change(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want text %q", err, tt.want)
			}
		})
	}
}

func TestValidateNewKinds(t *testing.T) {
	for _, s := range []Source{{Type: "redis", All: true}, {Type: "redis", All: true, Container: "cache-1"}, {Type: "sqlite", Databases: []string{"/srv/a b.db"}},
		{Type: "mongodb", All: true, Host: "mongodb+srv://x"}} {
		c := validConfig()
		s.Name = "x"
		for name, j := range c.Jobs {
			j.Sources = []Source{s}
			c.Jobs[name] = j
		}
		if err := c.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
}

func TestParseSchedule(t *testing.T) {
	sunday := time.Date(2026, 6, 7, 0, 0, 0, 0, time.UTC)
	for spec, want := range map[string]string{
		"0 4 * * 7": "2026-06-07 04:00", "0 4 * * 5-7": "2026-06-07 04:00", "0 4 * * 1,7": "2026-06-07 04:00",
		"0 4 * * 1-7/3": "2026-06-07 04:00", "0 4 * * sun": "2026-06-07 04:00", "*/15 2-4 1 jan *": "2027-01-01 02:00",
	} {
		s, err := ParseSchedule(spec)
		if err != nil {
			t.Errorf("%s: %v", spec, err)
			continue
		}
		if got := s.Next(sunday).Format("2006-01-02 15:04"); got != want {
			t.Errorf("%s: got %s, want %s", spec, got, want)
		}
	}
	for _, spec := range []string{"0 2 ? * *", "5/15 * * * *", "0 4 * * 8", "0 4 * * 6-8", "0 7 * * 1#2", "@daily", "0 2 * *", "0 2 */0 * *", "0 2 * * 7-5"} {
		if _, err := ParseSchedule(spec); err == nil {
			t.Errorf("accepted %q, which cron may refuse", spec)
		}
	}
}

func TestRefusesDatabaseTwice(t *testing.T) {
	s := Source{Name: "db", Type: "mysql", Databases: []string{"a", "b", "a"}}
	if err := s.validate(); err == nil {
		t.Error("accepted the same database twice")
	}
}

func TestDestinationsKeepTheirRules(t *testing.T) {
	j := Job{Destinations: []string{"main", "off"}, Retention: Retention{Last: 1}, CopyRetention: map[string]Retention{"off": {Last: 9}}}
	for _, names := range [][]string{{"off", "main"}, {"off"}, {"off", "main", "new"}, {"main", "off"}} {
		got := j.WithDestinations(names)
		for name, want := range map[string]int{"main": 1, "off": 9} {
			if slices.Contains(names, name) && got.Rules(name).Last != want {
				t.Errorf("%v: %s keeps %+v", names, name, got.Rules(name))
			}
		}
	}
	if j.WithDestinations([]string{"new"}).Rules("new").Last != 1 || j.CopyRetention["off"].Last != 9 {
		t.Error("the rules of the main destination do not go to its replacement")
	}
}
