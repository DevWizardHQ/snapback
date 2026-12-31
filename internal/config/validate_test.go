package config

import (
	"strings"
	"testing"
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
		{"two destinations", "one destination", edit(func(j *Job) { j.Destinations = []string{"main", "main"} })},
		{"no databases", "databases", edit(func(j *Job) { j.Sources[0].Databases = nil })},
		{"unknown source type", "type", edit(func(j *Job) { j.Sources[0].Type = "oracle" })},
		{"duplicate source", "twice", edit(func(j *Job) { j.Sources = append(j.Sources, j.Sources[0]) })},
		{"files without paths", "paths", edit(func(j *Job) { j.Sources = []Source{{Name: "f", Type: "files"}} })},
		{"relative path", "absolute", edit(func(j *Job) { j.Sources = []Source{{Name: "f", Type: "files", Paths: []string{"www"}}} })},
		{"no encryption", "encryption", edit(func(j *Job) { j.Encryption.Mode = "none" })},
		{"bad recipient", "public key", edit(func(j *Job) { j.Encryption = Encryption{Mode: "key", Recipient: "x"} })},
		{"empty retention", "retention", edit(func(j *Job) { j.Retention = Retention{} })},
		{"negative retention", "retention", edit(func(j *Job) { j.Retention.Daily = -1 })},
		{"bad schedule", "schedule", edit(func(j *Job) { j.Schedule = "99 * * * *" })},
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
