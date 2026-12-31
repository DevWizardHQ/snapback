//go:build integration

package e2e

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func out(t *testing.T, name string, args ...string) string {
	t.Helper()
	b, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", name, err, b)
	}
	return strings.TrimSpace(string(b))
}

func TestSQLite(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 is not installed")
	}
	m := newMachine(t)
	db := filepath.Join(t.TempDir(), "my notes.db")
	out(t, "sqlite3", db, "PRAGMA journal_mode=WAL; CREATE TABLE item (name TEXT); INSERT INTO item VALUES ('বাংলা')")
	m.ok("server", "init", "e2e")
	m.addDestination()
	m.ok("job", "add", "notes", "--type", "sqlite", "--database", db, "--backup-password-file", m.secret(backupPassword))
	m.ok("test")
	m.ok("backup")
	m.ok("restore-test", "notes")
	out(t, "sqlite3", db, "DELETE FROM item")
	folder := t.TempDir()
	m.ok("restore", "notes", "--db", db, "--db-to", folder, "--yes")
	m.ok("restore", "notes", "--db", db+":"+db+".copy", "--yes")
	m.ok("restore", "notes", "--db", db, "--overwrite", "--yes")
	for _, file := range []string{db, db + ".copy", filepath.Join(folder, "my notes.db")} {
		if got := out(t, "sqlite3", file, "SELECT * FROM item"); got != "বাংলা" {
			t.Errorf("%s: got %q", file, got)
		}
	}
}

func TestMongoDB(t *testing.T) {
	raw := os.Getenv("SNAPBACK_TEST_MONGODB")
	if raw == "" {
		t.Skip("SNAPBACK_TEST_MONGODB is not set")
	}
	u, err := url.Parse(raw)
	must(t, err)
	m := newMachine(t)
	db := "sb_e2e_" + random(t)
	mongosh := func(name, script string) string {
		return out(t, "mongosh", raw, "--quiet", "--eval", "db = db.getSiblingDB('"+name+"'); "+script)
	}
	mongosh(db, "db.item.insertOne({_id: 1, name: 'বাংলা'})")
	t.Cleanup(func() { mongosh(db, "db.dropDatabase()"); mongosh(db+"_copy", "db.dropDatabase()") })
	m.ok("server", "init", "e2e")
	m.addDestination()
	add := []string{"job", "add", "shop", "--type", "mongodb", "--host", u.Hostname(), "--port", u.Port(), "--database", db, "--backup-password-file", m.secret(backupPassword)}
	if pw, ok := u.User.Password(); ok {
		add = append(add, "--user", u.User.Username(), "--password-file", m.secret(pw))
	}
	m.ok(add...)
	m.ok("test")
	m.ok("backup")
	m.ok("restore-test", "shop")
	if left := mongosh("admin", "print(db.getMongo().getDBNames())"); strings.Contains(left, "snapback_test_") {
		t.Errorf("left behind: %s", left)
	}
	mongosh(db, "db.item.deleteMany({}); db.later.insertOne({})")
	m.ok("restore", "shop", "--db", db+":"+db+"_copy", "--yes")
	m.ok("restore", "shop", "--db", db, "--overwrite", "--yes")
	for _, name := range []string{db, db + "_copy"} {
		if got := mongosh(name, "print(db.item.findOne().name, db.getCollectionNames())"); !strings.HasPrefix(got, "বাংলা") || strings.Contains(got, "later") {
			t.Errorf("%s: got %q", name, got)
		}
	}
}
