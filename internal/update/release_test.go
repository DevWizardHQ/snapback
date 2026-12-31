package update

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/testkit"
)

var (
	must = testkit.Must
	ctx  = context.Background()
)

func client(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &Client{API: s.URL, Site: s.URL, HTTP: New().HTTP, OS: "linux", Arch: "amd64"}
}

// releases answers like GitHub; a "!" before the tag makes a draft, a "?" one without files.
func releases(t *testing.T, tags ...string) *Client {
	t.Helper()
	var list []map[string]any
	for _, tag := range tags {
		name := strings.TrimLeft(tag, "!?")
		r := map[string]any{"tag_name": name, "draft": tag[0] == '!', "body": "notes of " + name, "published_at": "2027-01-12T10:00:00Z", "assets": []any{}}
		if tag[0] != '?' {
			r["assets"] = []any{map[string]any{"name": "snapback_" + strings.TrimPrefix(name, "v") + "_linux_amd64.tar.gz"}}
		}
		list = append(list, r)
	}
	b, err := json.Marshal(list)
	must(t, err)
	return client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases" || r.Header.Get("User-Agent") == "" {
			t.Errorf("asked for %s as %q", r.URL, r.Header.Get("User-Agent"))
		}
		_, _ = w.Write(b)
	})
}

func TestNewest(t *testing.T) {
	for _, c := range []struct {
		installed string
		tags      []string
		want      string
	}{
		{"2.0.0", []string{"v2.1.0-beta.1", "v2.0.1"}, "2.0.1"},
		{"2.0.0-beta.2", []string{"v2.0.0-beta.9", "v2.0.0-beta.10"}, "2.0.0-beta.10"},
		{"2.0.0-beta.2", []string{"v2.0.0"}, "2.0.0"},
		{"2.0.1", []string{"v2.0.1", "v2.0.0", "v1.0.2", "V1.0.0"}, ""},
		{"2.0.0", []string{"!v2.0.1", "nightly"}, ""},
		{"2.0.0", []string{"?v2.0.2", "v2.0.1"}, "2.0.1"},
		{"2.0.0", nil, ""},
	} {
		got, err := releases(t, c.tags...).Newest(ctx, c.installed)
		must(t, err)
		if c.want == "" && got != nil || c.want != "" && (got == nil || got.Version != c.want) {
			t.Errorf("%s with %v: got %+v, want %q", c.installed, c.tags, got, c.want)
		}
	}
}

func TestNotesOfSkippedVersions(t *testing.T) {
	r, err := releases(t, "v2.0.1", "v2.0.2", "v2.0.0", "v2.0.2-beta.1").Newest(ctx, "2.0.0")
	must(t, err)
	if r.Version != "2.0.2" || r.Notes != "2.0.2\n\nnotes of v2.0.2\n\n2.0.1\n\nnotes of v2.0.1" || r.Published.Format(time.DateOnly) != "2027-01-12" {
		t.Errorf("got %+v", r)
	}
}

func TestNewestErrors(t *testing.T) {
	status := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}
	}
	for want, h := range map[string]http.HandlerFunc{
		"try again in an hour": status(403, `{"message":"API rate limit exceeded"}`),
		"answered 500":         status(500, "<html>"),
		"cannot read":          status(200, "<html>"),
		"cannot  read":         status(200, "["+strings.Repeat(" ", 5<<20)+"]"),
	} {
		if _, err := client(t, h).Newest(ctx, "2.0.0"); err == nil || !strings.Contains(err.Error(), strings.ReplaceAll(want, "  ", " ")) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	c := client(t, nil)
	c.API = "http://127.0.0.1:1"
	if _, err := c.Newest(ctx, "2.0.0"); err == nil || !strings.Contains(err.Error(), "internet connection") {
		t.Errorf("got %v", err)
	}
}

// GitHub limits its API per address, which many servers may share, but not its downloads.
func TestNewestWithoutAPI(t *testing.T) {
	latest := "2.1.0"
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/checksums.txt":
			_, _ = w.Write([]byte("00  snapback_" + latest + "_darwin_arm64.tar.gz\n00  snapback_" + latest + "_linux_amd64.tar.gz\n"))
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	})
	r, err := c.Newest(ctx, "2.0.0")
	must(t, err)
	if r == nil || r.Version != "2.1.0" || !strings.Contains(r.Notes, c.Site+"/releases") {
		t.Errorf("got %+v", r)
	}
	if r, err := c.Newest(ctx, "2.1.0"); r != nil || err != nil {
		t.Errorf("got %+v, %v", r, err)
	}
	latest = "x"
	if r, err := c.Newest(ctx, "2.0.0"); r != nil || err == nil || !strings.Contains(err.Error(), "no more requests") {
		t.Errorf("got %+v, %v", r, err)
	}
}

func TestSilentServer(t *testing.T) {
	old := answerTime
	answerTime = 50 * time.Millisecond
	defer func() { answerTime = old }()
	end := make(chan struct{})
	c := client(t, func(http.ResponseWriter, *http.Request) { <-end })
	defer close(end)
	if _, err := c.Newest(ctx, "2.0.0"); err == nil || !strings.Contains(err.Error(), "internet connection") {
		t.Errorf("got %v", err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Newest(stopped, "2.0.0"); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestOwnBuild(t *testing.T) {
	c := client(t, func(http.ResponseWriter, *http.Request) { t.Error("sent a request") })
	for _, v := range []string{"2.0.0-dev", "", "abc"} {
		if _, err := c.Newest(ctx, v); !errors.Is(err, ErrOwnBuild) {
			t.Errorf("%q: got %v", v, err)
		}
	}
}

func TestInstallTextIsLeftOut(t *testing.T) {
	g := testkit.NewGitHub(t, testkit.Release{Version: "2.0.1", Notes: "* better\n\n<!-- install -->\n## Install"})
	c := New()
	c.API = g.URL
	r, err := c.Newest(context.Background(), "2.0.0")
	if err != nil || r == nil || r.Notes != "2.0.1\n\n* better" {
		t.Errorf("got %+v, %v", r, err)
	}
}
