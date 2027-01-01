package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/sys/unix"
)

// passkeyFile is the name of the passkey file in the state directory.
const passkeyFile = "passkeys.json"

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

// readPasskeys reads the passkey file. Without one, there are no passkeys.
func readPasskeys() (passkeyData, error) {
	path, err := stateDir()
	if err != nil {
		return passkeyData{}, err
	}
	dir, err := openOwnDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return passkeyData{}, nil
	}
	if err != nil {
		return passkeyData{}, err
	}
	defer func() { _ = dir.Close() }()
	return readPasskeysIn(dir)
}

func readPasskeysIn(dir *os.Root) (passkeyData, error) {
	// Opening a pipe would wait for a writer, before its owner is checked.
	f, err := dir.OpenFile(passkeyFile, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return passkeyData{}, nil
	}
	if err != nil {
		return passkeyData{}, fmt.Errorf("read in %s: %w", dir.Name(), err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return passkeyData{}, err
	}
	if err := checkOwner(f.Name(), info); err != nil {
		return passkeyData{}, err
	}
	content, err := io.ReadAll(f)
	if err != nil {
		return passkeyData{}, err
	}

	var data passkeyData
	if err := json.Unmarshal(content, &data); err != nil {
		return passkeyData{}, fmt.Errorf("parse %s: %w", f.Name(), err)
	}
	return data, nil
}

// openOwnDir opens a directory if no other user can change what is in it. Whoever
// uses it stays in it, even if another one is at its path a moment later.
func openOwnDir(path string) (*os.Root, error) {
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat(".")
	if err == nil {
		err = checkOwner(path, info)
	}
	if err != nil {
		_ = dir.Close()
		return nil, err
	}
	return dir, nil
}

// checkOwner refuses a file or directory that another user can write to or owns,
// and so can have put a passkey of their own there. It can't see access that an
// access control list of macOS gives.
func checkOwner(path string, info fs.FileInfo) error {
	if int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user, so its passkeys don't count", path)
	}
	if info.Mode()&0o022 != 0 {
		return fmt.Errorf("other users can write to %s, so its passkeys don't count", path)
	}
	return nil
}

// changePasskeys changes the passkey file while no other process or goroutine
// does. If change returns an error, the file stays as it is.
func changePasskeys(change func(*passkeyData) error) error {
	path, err := stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	dir, err := openOwnDir(path)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	lock, err := lockFile(dir, "passkeys.lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	data, err := readPasskeysIn(dir)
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
	return writeAtomically(dir, passkeyFile, content, true)
}

// lockFile waits until it has the only lock on a file in dir, which it creates if
// needed. Closing the file releases the lock.
func lockFile(dir *os.Root, name string) (*os.File, error) {
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock in %s: %w", dir.Name(), err)
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return f, nil
}
