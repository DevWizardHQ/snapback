package manifest

import (
	"encoding/json"
	"regexp"
	"testing"
	"time"
)

func good() Manifest {
	id := NewID("shop", time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC))
	return Manifest{
		Format: 1, Snapback: "2.0.0", ID: id, ServerName: "web", ServerID: "a1b2c3", Job: "shop",
		Started: time.Now().UTC(), Finished: time.Now().UTC(), Result: Complete,
		Archive: id + ".tar.zst.age", Size: 10, SHA256: "ab", Encryption: "password",
	}
}

func TestNewID(t *testing.T) {
	dhaka := time.FixedZone("+06", 6*3600)
	id := NewID("shop", time.Date(2026, 12, 31, 8, 0, 0, 0, dhaka))
	if !regexp.MustCompile(`^shop_2026-12-31T020000Z_[0-9a-f]{6}$`).MatchString(id) {
		t.Errorf("got %s", id)
	}
}

func TestParseAcceptsOwnOutput(t *testing.T) {
	b, err := json.Marshal(good())
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(b)
	if err != nil || m.Size != 10 {
		t.Errorf("got %+v, %v", m, err)
	}
}

func TestParseRejects(t *testing.T) {
	for name, change := range map[string]func(*Manifest){
		"newer format":    func(m *Manifest) { m.Format = 2 },
		"traversal":       func(m *Manifest) { m.ID = "../x"; m.Archive = "../x.tar.zst.age" },
		"other archive":   func(m *Manifest) { m.Archive = "other.tar.zst.age" },
		"bad job":         func(m *Manifest) { m.Job = "a/b" },
		"job not in id":   func(m *Manifest) { m.Job = "blog" },
		"negative size":   func(m *Manifest) { m.Size = -1 },
		"unknown result":  func(m *Manifest) { m.Result = "great" },
		"no start time":   func(m *Manifest) { m.Started = time.Time{} },
		"bad server name": func(m *Manifest) { m.ServerName = "../a" },
	} {
		m := good()
		change(&m)
		b, _ := json.Marshal(m)
		if _, err := Parse(b); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := Parse([]byte("{")); err == nil {
		t.Error("broken JSON was accepted")
	}
}
