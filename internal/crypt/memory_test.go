package crypt

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"filippo.io/age"
)

func TestPasswordMemory(t *testing.T) {
	made, err := GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	for password, cost := range map[string]string{made: "12", "my own password": "17"} {
		l, err := PasswordLocker(password)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		w, err := l.Wrap(&b)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		stanza := strings.Split(b.String(), "\n")[1]
		if !strings.HasPrefix(stanza, "-> scrypt ") || !strings.HasSuffix(stanza, " "+cost) {
			t.Errorf("got %q, want cost %s", stanza, cost)
		}
	}
}

func TestOpensFilesOfTheAgeTool(t *testing.T) {
	r, err := age.NewScryptRecipient("pw")
	if err != nil {
		t.Fatal(err)
	}
	for cost, opens := range map[int]bool{18: true, 19: false} {
		r.SetWorkFactor(cost)
		var b bytes.Buffer
		w, err := age.Encrypt(&b, r)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, "x")
		_ = w.Close()
		o, err := PasswordOpener("pw")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := o.Open(&b); (err == nil) != opens {
			t.Errorf("cost %d: %v", cost, err)
		}
	}
}
