package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

var event = Event{Server: "web", Job: "shop", Result: "failed", Message: "disk full", Time: time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)}

func TestPayloads(t *testing.T) {
	want := map[string]map[string]string{
		"slack":   {"text": "[failed] Snapback on web, job shop: disk full (2026-12-31 02:00:00)"},
		"discord": {"content": "[failed] Snapback on web, job shop: disk full (2026-12-31 02:00:00)"},
		"webhook": {"status": "failed", "message": "disk full", "hostname": "web", "timestamp": "2026-12-31 02:00:00", "tool": "snapback", "job": "shop"},
	}
	for kind, fields := range want {
		var got map[string]string
		var contentType string
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			contentType = r.Header.Get("Content-Type")
			_ = json.Unmarshal(b, &got)
		}))
		err := Send(context.Background(), []config.Channel{{Name: "c", Type: kind}}, map[string]string{"c": srv.URL}, event)
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if contentType != "application/json" || len(got) != len(fields) {
			t.Errorf("%s: got %v", kind, got)
		}
		for k, v := range fields {
			if got[k] != v {
				t.Errorf("%s: %s is %q, want %q", kind, k, got[k], v)
			}
		}
	}
}

func TestDiscordMessageIsCut(t *testing.T) {
	long := event
	long.Message = strings.Repeat("বা", 3000)
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { _ = json.NewDecoder(r.Body).Decode(&got) }))
	defer srv.Close()
	if err := Send(context.Background(), []config.Channel{{Name: "c", Type: "discord"}}, map[string]string{"c": srv.URL}, long); err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(got["content"])); n == 0 || n > 2000 {
		t.Errorf("%d characters", n)
	}
}

func TestSendErrorHidesURLAndTriesAll(t *testing.T) {
	reached := false
	good := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer good.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }))
	defer bad.Close()
	channels := []config.Channel{{Name: "ops", Type: "slack"}, {Name: "gone", Type: "slack"}, {Name: "nourl", Type: "slack"}, {Name: "ok", Type: "slack"}}
	urls := map[string]string{"ops": bad.URL + "/TOKEN", "gone": "http://127.0.0.1:1/TOKEN", "ok": good.URL}
	err := Send(context.Background(), channels, urls, event)
	if err == nil || strings.Contains(err.Error(), "TOKEN") || !strings.Contains(err.Error(), "ops") || !strings.Contains(err.Error(), "nourl") {
		t.Errorf("got %v", err)
	}
	if !reached {
		t.Error("one broken channel stopped the others")
	}
}
