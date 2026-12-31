package crypt

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"

	"filippo.io/age"
)

func seal(t *testing.T, l Locker, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := l.Wrap(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func open(o Opener, b []byte) (string, error) {
	r, err := o.Open(bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	out, err := io.ReadAll(r)
	return string(out), err
}

func passwordLocker(t *testing.T, pw string) Locker {
	t.Helper()
	l, err := PasswordLocker(pw)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func keyLocker(t *testing.T) (Locker, string, string) {
	t.Helper()
	private, public, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	l, err := KeyLocker(public)
	if err != nil {
		t.Fatal(err)
	}
	return l, private, public
}

func TestPasswordRoundTripWithOlderPassword(t *testing.T) {
	t.Parallel()
	b := seal(t, passwordLocker(t, "second"), "hello")
	o, err := PasswordOpener("first", "second", "third")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := open(o, b); err != nil || got != "hello" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestWrongPasswordAndKey(t *testing.T) {
	t.Parallel()
	o, _ := PasswordOpener("wrong")
	if _, err := open(o, seal(t, passwordLocker(t, "right"), "x")); !errors.Is(err, ErrWrongKey) {
		t.Errorf("password: got %v", err)
	}
	l, _, _ := keyLocker(t)
	_, other, _ := keyLocker(t)
	ko, err := KeyOpener(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(ko, seal(t, l, "x")); !errors.Is(err, ErrWrongKey) {
		t.Errorf("key: got %v", err)
	}
	if _, err := open(o, seal(t, l, "x")); !errors.Is(err, ErrWrongKey) {
		t.Errorf("password on a key backup: got %v", err)
	}
}

func TestEmptyPasswordRefused(t *testing.T) {
	t.Parallel()
	if _, err := PasswordLocker(""); err == nil {
		t.Error("locker accepted an empty password")
	}
	if _, err := PasswordOpener(); err == nil {
		t.Error("opener accepted no password")
	}
}

func TestTruncatedBackupIsAnError(t *testing.T) {
	t.Parallel()
	l, private, _ := keyLocker(t)
	b := seal(t, l, strings.Repeat("data", 50_000))
	o, _ := KeyOpener(private)
	for _, cut := range []int{len(b) - 1, len(b) - 70_000, len(b) / 2} {
		if _, err := open(o, b[:cut]); err == nil {
			t.Errorf("cut at %d gave no error", cut)
		}
	}
}

func TestKeyOpenerAcceptsKeyFile(t *testing.T) {
	t.Parallel()
	l, private, public := keyLocker(t)
	b := seal(t, l, "hello")
	file := "# created: 2026-12-31T00:00:00Z\r\n# public key: " + public + "\r\n" + private + "\r\n"
	for _, text := range []string{private, "  " + private + "\n", file} {
		o, err := KeyOpener(text)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := open(o, b); err != nil || got != "hello" {
			t.Errorf("got %q, %v", got, err)
		}
	}
	if _, err := KeyOpener(public); err == nil {
		t.Error("accepted a public key")
	}
}

func TestMatches(t *testing.T) {
	t.Parallel()
	_, private, public := keyLocker(t)
	_, _, other := keyLocker(t)
	if !Matches(private+"\n", public) || Matches(private, other) || Matches(public, public) {
		t.Error("Matches is wrong")
	}
}

func TestPostQuantumKeys(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	public := id.Recipient().String()
	if err := ValidRecipient(public); err != nil {
		t.Error(err)
	}
	if !Matches(id.String(), public) {
		t.Error("post-quantum pair does not match")
	}
}

func TestValidRecipient(t *testing.T) {
	t.Parallel()
	_, private, public := keyLocker(t)
	if err := ValidRecipient(public); err != nil {
		t.Error(err)
	}
	if err := ValidRecipient("age1nonsense"); err == nil {
		t.Error("accepted nonsense")
	}
	if err := ValidRecipient(private); err == nil || !strings.Contains(err.Error(), "this is the private key, enter the public key") {
		t.Errorf("got %v", err)
	} else if strings.Contains(err.Error(), private) {
		t.Error("the error repeats the private key")
	}
}

func TestGeneratePassword(t *testing.T) {
	t.Parallel()
	a, err := GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := GeneratePassword()
	if a == b || !regexp.MustCompile(`^([a-km-zA-HJ-NP-Z2-9]{6}-){3}[a-km-zA-HJ-NP-Z2-9]{6}$`).MatchString(a) {
		t.Errorf("got %q and %q", a, b)
	}
}

func TestPublic(t *testing.T) {
	private, public, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Public(private); err != nil || got != public {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := Public(public); err == nil {
		t.Error("accepted a public key")
	}
}
