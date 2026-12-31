package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
)

func TestRestoreAsFile(t *testing.T) {
	x, m := seeded(t)
	if m.Databases[0].Type == "" {
		t.Error("the manifest does not name the type")
	}
	dir := filepath.Join(t.TempDir(), "dumps")
	for _, want := range []string{"shop.sql", "shop-2.sql"} {
		r, err := x.Restore(ctx, x.request(DBTarget{Database: "shop", Folder: dir}))
		must(t, err)
		b, err := os.ReadFile(filepath.Join(dir, want))
		must(t, err)
		st, err := os.Stat(r.Databases[0].File)
		must(t, err)
		if r.Databases[0].File != filepath.Join(dir, want) || string(b) != "shop data" || st.Mode().Perm() != 0o600 {
			t.Errorf("got %+v, %q, %v", r.Databases, b, st.Mode())
		}
	}
	x.untouched()
	x.workIsEmpty()
}

func TestSafetyNameOfLongPath(t *testing.T) {
	x := newEnv(t)
	dump := filepath.Join(t.TempDir(), "d")
	must(t, os.WriteFile(dump, []byte("data"), 0o600))
	path := "/" + strings.Repeat("folder/", 60) + strings.Repeat("a", 240) + ".db"
	file, err := x.saveSafety(archive.DBMeta{Name: path, Type: "sqlite"}, "db", dump)
	must(t, err)
	if _, err := os.Stat(file); err != nil {
		t.Error(err)
	}
}

func TestSourceConn(t *testing.T) {
	s := config.Source{Name: "db", Type: "sqlite", Databases: []string{"/a.db"}, Container: "c"}
	got := sourceConn(config.Secrets{Databases: map[string]string{"shop/db": "pw"}}, "shop", s, "/work")
	if got.Container != "c" || len(got.Known) != 1 || got.Password != "pw" {
		t.Errorf("got %+v", dbdump.Conn(got))
	}
}
