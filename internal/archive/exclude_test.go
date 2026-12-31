package archive

import "testing"

func TestExcluder(t *testing.T) {
	tests := []struct {
		pattern, path string
		want          bool
	}{
		{"node_modules", "/a/node_modules", true},
		{"node_modules", "/a/b/node_modules", true},
		{"node_modules", "/a/node_modules2", false},
		{"*/vendor", "/a/b/vendor", true},
		{"*/vendor", "/a/b/vendors", false},
		{"/var/www/cache", "/var/www/cache", true},
		{"/var/www/cache", "/var/www/cache/x/y", true},
		{"/var/www/cache", "/var/www/cache2", false},
		{"/var/www/cache/", "/var/www/cache", true},
		{"*.log", "/a/b/x.log", true},
		{"*.log", "/a/b/x.log.gz", false},
		{"a.b", "/x/aXb", false},
		{"file?.txt", "/x/file1.txt", true},
	}
	for _, tt := range tests {
		e, err := NewExcluder([]string{tt.pattern})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.Match(tt.path); got != tt.want {
			t.Errorf("%q on %q: got %v", tt.pattern, tt.path, got)
		}
	}
	if _, err := NewExcluder([]string{" "}); err == nil {
		t.Error("accepted an empty pattern")
	}
}
