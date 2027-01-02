package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// stateHome gives a test a state directory of its own.
func stateHome(t *testing.T) {
	t.Helper()
	// A relative path doesn't count, and the user's own files would be used.
	dir, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", dir)
}

func passkeyPath() (string, error) {
	dir, err := stateDir()
	return filepath.Join(dir, passkeyFile), err
}

func passkeyFileContent(t *testing.T) string {
	t.Helper()
	path, err := passkeyPath()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// Only the user can read the files, and no temporary file stays.
func TestPasskeyFileMode(t *testing.T) {
	stateHome(t)
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	createTestLink(t, "phone")
	createTestLink(t, "tablet")

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != 0o600 {
			t.Errorf("%s has the mode %v", entry.Name(), info.Mode())
		}
	}
	if strings.Join(names, " ") != "passkeys.json passkeys.lock" {
		t.Errorf("the directory has %q", names)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("the directory has the mode %v", info.Mode())
	}
}

// A passkey doesn't count if another user can have put it there, and the file
// stays as it is.
func TestPasskeysOthersCanChange(t *testing.T) {
	stateHome(t)
	site := testSite(t)
	phone := enrolTestDevice(t, site, "phone")
	path, err := passkeyPath()
	if err != nil {
		t.Fatal(err)
	}
	before := passkeyFileContent(t)

	for _, open := range []struct {
		path            string
		mode, closeMode os.FileMode
	}{
		{filepath.Dir(path), 0o777, 0o700},
		{filepath.Dir(path), 0o770, 0o700},
		{path, 0o620, 0o600},
		{path, 0o602, 0o600},
	} {
		if err := os.Chmod(open.path, open.mode); err != nil {
			t.Fatal(err)
		}
		_, signInErr := site.finishSignIn(phone.sign(t, beginTestSignIn(t, site)))
		_, enrolledErr := isEnrolled(phone.id)
		_, linkErr := createEnrolmentLink("tablet")
		want := "other users can write to " + open.path + ","
		for _, err := range []error{signInErr, enrolledErr, linkErr} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s with the mode %v: got the error %v", open.path, open.mode, err)
			}
		}
		if err := os.Chmod(open.path, open.closeMode); err != nil {
			t.Fatal(err)
		}
	}
	if after := passkeyFileContent(t); after != before {
		t.Errorf("the file changed to %s", after)
	}
	if _, err := site.finishSignIn(phone.sign(t, beginTestSignIn(t, site))); err != nil {
		t.Errorf("with the modes of this program: %v", err)
	}
}

// A change is refused, and doesn't wait for a lock that another user can hold.
func TestLockOthersCanHold(t *testing.T) {
	stateHome(t)
	createTestLink(t, "phone")
	path, err := passkeyPath()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := openOwnDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	lock, err := lockFile(dir, "passkeys.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := os.Chmod(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}

	expectOthersCanWrite(t, func() error { return revokePasskey("phone") })
}

// expectOthersCanWrite checks that read refuses the file or directory, and
// doesn't wait for another user.
func expectOthersCanWrite(t *testing.T, read func() error) {
	t.Helper()
	refused := make(chan error, 1)
	go func() { refused <- read() }()
	select {
	case err := <-refused:
		if err == nil || !strings.Contains(err.Error(), "other users can write to") {
			t.Errorf("got the error %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it still waits")
	}
}

// Errors name the directory, also where the file is opened relative to it.
func TestPasskeyFileErrorsNameDirectory(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("this user can open all files")
	}
	for title, modes := range map[string]struct{ dir, file, lock os.FileMode }{
		"write": {0o500, 0o600, 0o600},
		"read":  {0o700, 0, 0o600},
		"lock":  {0o700, 0o600, 0},
	} {
		t.Run(title, func(t *testing.T) {
			stateHome(t)
			createTestLink(t, "phone")
			path, err := passkeyPath()
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Dir(path)
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			if err := errors.Join(
				os.Chmod(path, modes.file),
				os.Chmod(filepath.Join(dir, "passkeys.lock"), modes.lock),
				os.Chmod(dir, modes.dir),
			); err != nil {
				t.Fatal(err)
			}
			_, err = createEnrolmentLink("tablet")
			if !errors.Is(err, os.ErrPermission) || !strings.HasPrefix(err.Error(), title+" ") ||
				!strings.Contains(err.Error(), dir+": ") {
				t.Errorf("got the error %v", err)
			}
		})
	}
}

// A pipe of another user in place of the file is refused.
func TestPipeAsPasskeyFile(t *testing.T) {
	stateHome(t)
	createTestLink(t, "phone")
	path, err := passkeyPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(path), unix.Mkfifo(path, 0o600), os.Chmod(path, 0o666)); err != nil {
		t.Fatal(err)
	}
	expectOthersCanWrite(t, func() error {
		_, err := readPasskeys()
		return err
	})
}

// A change is made in the directory that was checked and locked, also if another
// one takes its place meanwhile.
func TestSwappedDirectory(t *testing.T) {
	stateHome(t)
	enrolTestDevice(t, testSite(t), "phone")
	before := passkeyFileContent(t)
	path, err := passkeyPath()
	if err != nil {
		t.Fatal(err)
	}
	dir, moved := filepath.Dir(path), filepath.Dir(path)+"-moved"

	err = changePasskeys(func(data *passkeyData) error {
		data.Passkeys = nil
		return errors.Join(os.Rename(dir, moved), os.Mkdir(dir, 0o700), os.WriteFile(path, []byte(before), 0o600))
	})
	if err != nil {
		t.Fatal(err)
	}
	expectPasskeys(t, "phone")
	if err := errors.Join(os.RemoveAll(dir), os.Rename(moved, dir)); err != nil {
		t.Fatal(err)
	}
	expectPasskeys(t)
}

// The files of another user don't count. Each system has some at its root.
func TestFilesOfAnotherUser(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the root directory belongs to this user")
	}
	if _, err := openOwnDir("/"); err == nil || !strings.Contains(err.Error(), "belongs to another user") {
		t.Errorf("got the error %v", err)
	}
}

// Names are unique and can be typed and printed. A refused one leaves the
// pending link alone.
func TestPasskeyNames(t *testing.T) {
	stateHome(t)
	enrolTestDevice(t, testSite(t), "phone")
	token := createTestLink(t, "my tablet")

	for _, name := range []string{"phone", "", " ", " phone", "phone ", "a\nb", "a\x1b[31m", "a\xff"} {
		if token, err := createEnrolmentLink(name); err == nil || token != "" {
			t.Errorf("a link for the name %q: %q, %v", name, token, err)
		}
	}
	beginTestEnrolment(t, testSite(t), token)
}

// A damaged file is an error, and is never replaced.
func TestDamagedPasskeyFile(t *testing.T) {
	for _, content := range []string{"", "{", "not JSON", `{"passkeys":{}}`, `{"passkeys":[]}{}`} {
		stateHome(t)
		createTestLink(t, "phone")
		path, err := passkeyPath()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		_, readErr := readPasskeys()
		_, linkErr := createEnrolmentLink("tablet")
		for _, err := range []error{readErr, linkErr, revokePasskey("phone")} {
			if err == nil || !strings.Contains(err.Error(), "parse "+path) {
				t.Errorf("%q: got the error %v", content, err)
			}
		}
		if after := passkeyFileContent(t); after != content {
			t.Errorf("%q became %q", content, after)
		}
	}
}

// writesPerProcess is how many passkeys each process of TestPasskeyWriters adds.
const writesPerProcess = 20

// addTestPasskeys adds passkeys whose names start with prefix, one at a time.
func addTestPasskeys(prefix string) error {
	for i := range writesPerProcess {
		err := changePasskeys(func(data *passkeyData) error {
			data.Passkeys = append(data.Passkeys, passkey{Name: fmt.Sprintf("%s-%d", prefix, i)})
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Processes that change the file at the same time don't lose each other's changes.
func TestPasskeyWriters(t *testing.T) {
	stateHome(t)
	// macOS can refuse to open a file that several processes create at the same moment.
	if err := changePasskeys(func(*passkeyData) error { return nil }); err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var writers []*exec.Cmd
	var outputs []*strings.Builder
	for i := range 4 {
		output := &strings.Builder{}
		writer := exec.Command(program, "add-passkeys", fmt.Sprintf("writer-%d", i))
		writer.Env = append(os.Environ(), standInVariable+"=1")
		writer.Stdout, writer.Stderr = output, output
		if err := writer.Start(); err != nil {
			t.Error(err)
			break
		}
		writers, outputs = append(writers, writer), append(outputs, output)
	}
	for i, writer := range writers {
		if err := writer.Wait(); err != nil || outputs[i].Len() > 0 {
			t.Errorf("writer %d: %v\n%s", i, err, outputs[i])
		}
	}

	data, err := readPasskeys()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, key := range data.Passkeys {
		names[key.Name] = true
	}
	if want := len(writers) * writesPerProcess; len(names) != want {
		t.Errorf("%d of %d passkeys are in the file", len(names), want)
	}
}
