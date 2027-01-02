package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// standInVariable makes this test binary run as a stand-in for another
// program instead of running the tests.
const standInVariable = "REEVE_TEST_STAND_IN"

// TestMain keeps the tests away from the tmux server they may run in: they
// see no server unless they start their own with startTmux. It also keeps them
// away from what the user's status line stored.
func TestMain(m *testing.M) {
	if os.Getenv(standInVariable) != "" {
		runStandIn()
		return
	}

	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	dir, err := shortTempDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()

	for _, err := range []error{
		os.Unsetenv("TMUX"),
		os.Unsetenv("TMUX_PANE"),
		os.Setenv("TMUX_TMPDIR", dir),
		os.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state")),
	} {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

// shortTempDir creates a directory for a tmux socket, whose path is limited
// to about 100 characters. The default directory of macOS is too long.
func shortTempDir() (string, error) {
	return os.MkdirTemp("/tmp", "reeve")
}

func TestUsageNamesCommands(t *testing.T) {
	names := slices.AppendSeq([]string{"statusline"}, maps.Keys(commands))
	for _, name := range names {
		if !strings.Contains(commandUsage, "\n  reeve "+name+" ") {
			t.Errorf("the usage does not have %q", name)
		}
	}
}

// runStandIn shows a prompt if its first argument is "prompt", adds passkeys if it
// is "add-passkeys", serves the web mode if it is "web", or else runs the command in
// its arguments, if any. Without one, it handles each key itself, as the interface of
// an agent does, and waits until its terminal closes. If it has options instead, it
// also prints them.
func runStandIn() {
	command := os.Args[1:]
	if len(command) > 0 && command[0] == "prompt" {
		runPrompt(command[1:])
		return
	}
	if len(command) > 1 && command[0] == "add-passkeys" {
		if err := addTestPasskeys(command[1]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(command) > 0 && command[0] == "web" {
		if err := serveWeb(command[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	isInterface := len(command) == 0 || strings.HasPrefix(command[0], "-")
	if isInterface {
		for _, option := range command {
			fmt.Printf("option %s\n", option)
		}
		command = []string{"stty", "-icanon"}
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		os.Exit(1)
	}
	if !isInterface {
		return
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}
