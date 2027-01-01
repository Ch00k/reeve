package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/sys/unix"
)

// linkLifetime is how long a link to enrol a passkey works.
const linkLifetime = 10 * time.Minute

// errLinkInvalid is the refusal of a link that is unknown, used, expired or
// replaced by a later one.
var errLinkInvalid = errors.New("the link has expired or was already used")

// passkeyData is what the passkey file holds. None of it is secret, but whoever
// can change it can sign in.
type passkeyData struct {
	// URL is the public address that the web mode last started with. Links to
	// enrol a passkey lead there.
	URL      string         `json:"url,omitempty"`
	Passkeys []passkey      `json:"passkeys"`
	Link     *enrolmentLink `json:"link,omitempty"`
}

// passkey is an enrolled passkey. Each has a user ID of its own: a device keeps
// only one passkey for each user of a site.
type passkey struct {
	Name       string              `json:"name"`
	EnrolledAt time.Time           `json:"enrolled_at"`
	UserID     []byte              `json:"user_id"`
	Credential webauthn.Credential `json:"credential"`
}

// enrolmentLink is the link that can enrol the next passkey, without its token.
type enrolmentLink struct {
	Name      string    `json:"name"`
	TokenHash []byte    `json:"token_hash"`
	ExpiresAt time.Time `json:"expires_at"`
}

// allows reports whether the token with this hash can enrol a passkey now.
func (l *enrolmentLink) allows(tokenHash []byte) bool {
	return l != nil && bytes.Equal(l.TokenHash, tokenHash) && time.Now().Before(l.ExpiresAt)
}

func hashToken(token string) []byte {
	hash := sha256.Sum256([]byte(token))
	return hash[:]
}

// createEnrolmentLink returns the token of a link that enrols one passkey with
// this name. It replaces an earlier link.
func createEnrolmentLink(name string) (token string, err error) {
	if name == "" || !utf8.ValidString(name) || strings.TrimSpace(name) != name ||
		strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", fmt.Errorf("%q can't be the name of a passkey", name)
	}

	token = rand.Text()
	err = changePasskeys(func(data *passkeyData) error {
		if slices.ContainsFunc(data.Passkeys, func(key passkey) bool { return key.Name == name }) {
			return fmt.Errorf("there is already a passkey named %q", name)
		}
		data.Link = &enrolmentLink{
			Name:      name,
			TokenHash: hashToken(token),
			ExpiresAt: time.Now().Add(linkLifetime).UTC(),
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// revokePasskey removes the passkey with this name.
func revokePasskey(name string) error {
	return changePasskeys(func(data *passkeyData) error {
		count := len(data.Passkeys)
		data.Passkeys = slices.DeleteFunc(data.Passkeys, func(key passkey) bool { return key.Name == name })
		if len(data.Passkeys) == count {
			return fmt.Errorf("there is no passkey named %q", name)
		}
		return nil
	})
}

// isEnrolled reports whether the passkey with this credential ID still exists.
func isEnrolled(credentialID []byte) (bool, error) {
	data, err := readPasskeys()
	return err == nil && data.hasCredential(credentialID), err
}

func (d passkeyData) hasCredential(id []byte) bool {
	return slices.ContainsFunc(d.Passkeys, func(key passkey) bool { return bytes.Equal(key.Credential.ID, id) })
}

func passkeyPath() (string, error) {
	dir, err := stateDir()
	return filepath.Join(dir, "passkeys.json"), err
}

// readPasskeys reads the passkey file. Without one, there are no passkeys.
func readPasskeys() (passkeyData, error) {
	path, err := passkeyPath()
	if err != nil {
		return passkeyData{}, err
	}
	err = errors.Join(checkOwner(filepath.Dir(path)), checkOwner(path))
	if err != nil {
		return passkeyData{}, err
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return passkeyData{}, nil
	}
	if err != nil {
		return passkeyData{}, err
	}

	var data passkeyData
	if err := json.Unmarshal(content, &data); err != nil {
		return passkeyData{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return data, nil
}

// checkOwner refuses a file or directory that another user can write to or owns,
// and so can have put a passkey of their own there. A missing one is fine.
func checkOwner(path string) error {
	var info unix.Stat_t
	err := unix.Stat(path, &info)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check %s: %w", path, err)
	}
	if int(info.Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user, so its passkeys don't count", path)
	}
	if info.Mode&0o022 != 0 {
		return fmt.Errorf("other users can write to %s, so its passkeys don't count", path)
	}
	return nil
}

// changePasskeys changes the passkey file while no other process or goroutine
// does. If change returns an error, the file stays as it is.
func changePasskeys(change func(*passkeyData) error) error {
	path, err := passkeyPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := lockFile(filepath.Join(dir, "passkeys.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	data, err := readPasskeys()
	if err != nil {
		return err
	}
	if err := change(&data); err != nil {
		return err
	}
	content, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomically(path, content, true)
}

// lockFile waits until it has the only lock on a file, which it creates if
// needed. Closing the file releases the lock.
func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return f, nil
}
