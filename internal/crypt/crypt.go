// Package crypt locks and opens backups in the age format.
package crypt

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"runtime/debug"
	"strings"

	"filippo.io/age"
)

var ErrWrongKey = errors.New("the password or key does not open this backup")

const passwordAlphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func GeneratePassword() (string, error) {
	var sb strings.Builder
	for i := 0; i < 24; i++ {
		if i > 0 && i%6 == 0 {
			sb.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(passwordAlphabet))))
		if err != nil {
			return "", err
		}
		sb.WriteByte(passwordAlphabet[n.Int64()])
	}
	return sb.String(), nil
}

var generated = regexp.MustCompile(`^[a-zA-Z2-9]{6}(-[a-zA-Z2-9]{6}){3}$`)

// Unlocking takes 2^cost KB of memory. Generated passwords are too long to guess, so they need no slow start.
const (
	generatedCost = 12
	chosenCost    = 17
	highestCost   = 18
)

// GenerateKey uses X25519, which older packaged versions of age can open.
func GenerateKey() (private, public string, err error) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return "", "", err
	}
	return id.String(), id.Recipient().String(), nil
}

func ValidRecipient(s string) error {
	_, err := parseRecipient(s)
	return err
}

func parseRecipient(s string) (age.Recipient, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToUpper(s), "AGE-SECRET-KEY-") {
		return nil, errors.New("this is the private key, enter the public key")
	}
	list, err := age.ParseRecipients(strings.NewReader(s))
	if err != nil || len(list) != 1 {
		return nil, errors.New("not a valid age public key")
	}
	return list[0], nil
}

func parseIdentities(text string) ([]age.Identity, error) {
	ids, err := age.ParseIdentities(strings.NewReader(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))))
	if err != nil {
		return nil, errors.New("not a valid age private key")
	}
	return ids, nil
}

func Matches(private, public string) bool {
	ids, err := parseIdentities(private)
	if err != nil {
		return false
	}
	for _, id := range ids {
		var got string
		switch k := id.(type) {
		case *age.X25519Identity:
			got = k.Recipient().String()
		case *age.HybridIdentity:
			got = k.Recipient().String()
		}
		if got != "" && got == strings.TrimSpace(public) {
			return true
		}
	}
	return false
}

type Locker struct{ recipient age.Recipient }

func PasswordLocker(password string) (Locker, error) {
	r, err := age.NewScryptRecipient(password)
	if err != nil {
		return Locker{}, fmt.Errorf("backup password: %w", err)
	}
	r.SetWorkFactor(chosenCost)
	if generated.MatchString(password) {
		r.SetWorkFactor(generatedCost)
	}
	return Locker{recipient: r}, nil
}

func KeyLocker(public string) (Locker, error) {
	r, err := parseRecipient(public)
	return Locker{recipient: r}, err
}

func (l Locker) Wrap(w io.Writer) (io.WriteCloser, error) {
	if l.recipient == nil {
		return nil, errors.New("no encryption key set")
	}
	defer debug.FreeOSMemory()
	return age.Encrypt(w, l.recipient)
}

type Opener struct{ identities []age.Identity }

func PasswordOpener(passwords ...string) (Opener, error) {
	if len(passwords) == 0 {
		return Opener{}, errors.New("no backup password given")
	}
	var o Opener
	for _, p := range passwords {
		id, err := age.NewScryptIdentity(p)
		if err != nil {
			return Opener{}, fmt.Errorf("backup password: %w", err)
		}
		id.SetMaxWorkFactor(highestCost)
		o.identities = append(o.identities, id)
	}
	return o, nil
}

// Public returns the public key of a private key made by GenerateKey.
func Public(private string) (string, error) {
	id, err := age.ParseX25519Identity(private)
	if err != nil {
		return "", errors.New("not a valid private key")
	}
	return id.Recipient().String(), nil
}

func KeyOpener(text string) (Opener, error) {
	ids, err := parseIdentities(text)
	return Opener{identities: ids}, err
}

func (o Opener) Open(r io.Reader) (io.Reader, error) {
	if len(o.identities) == 0 {
		return nil, errors.New("no password or key given")
	}
	out, err := age.Decrypt(r, o.identities...)
	debug.FreeOSMemory()
	var noMatch *age.NoIdentityMatchError
	if errors.As(err, &noMatch) {
		return nil, ErrWrongKey
	}
	return out, err
}
