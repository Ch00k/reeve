package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stateHome gives a test a state directory of its own.
func stateHome(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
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

// Only the user can read the files, also in a directory that was open to others,
// and no temporary file stays.
func TestPasskeyFileMode(t *testing.T) {
	stateHome(t)
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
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

// Names are unique and can be typed and printed. A refused one leaves the
// pending link alone.
func TestPasskeyNames(t *testing.T) {
	stateHome(t)
	enrolTestDevice(t, testSite(t), "phone")
	token := createTestLink(t, "my tablet")

	for _, name := range []string{"phone", "", " ", " phone", "phone ", "a\nb", "a\x1b[31m"} {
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
			t.Fatal(err)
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
	left, err := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "*", "passkeys.json.*"))
	if err != nil || len(left) > 0 {
		t.Errorf("temporary files: %q, %v", left, err)
	}
}
