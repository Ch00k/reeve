package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// listProcesses returns the processes that have a terminal.
func listProcesses(t *testing.T) []process {
	t.Helper()
	processes, err := terminalProcesses()
	if err != nil {
		t.Fatal(err)
	}
	return processes
}

// foregroundOf returns the program in the foreground of a pane.
func foregroundOf(t *testing.T, pane tmuxPane) process {
	t.Helper()
	p, _ := foregroundProcess(listProcesses(t), pane.pid)
	return p
}

// isCanonical returns whether a pane's terminal is in canonical mode.
func isCanonical(t *testing.T, pane tmuxPane) bool {
	t.Helper()
	canonical, err := canonicalMode(pane.terminal)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

// TestShellProcesses follows an interactive shell from its prompt through a
// half-typed line, a running command, a job suspended by Ctrl-Z and a script's
// read, without a UTF-8 locale.
func TestShellProcesses(t *testing.T) {
	for _, shell := range [][]string{
		{"bash", "--norc", "--noprofile"},
		{"zsh", "-f"},
		{"fish", "--no-config", "--private"},
	} {
		t.Run(shell[0], func(t *testing.T) {
			requireProgram(t, shell[0])
			t.Setenv("LC_ALL", "C")
			id := startTmux(t, shell...)
			pane := findPane(t, id)
			atPrompt := func() bool {
				p := foregroundOf(t, pane)
				return p.pid == pane.pid && p.name == shell[0] && !p.suspended && !isCanonical(t, pane)
			}
			waitFor(t, "the prompt", atPrompt)

			runTmux(t, "send-keys", "-t", id, "-l", "sleep 1000")
			waitFor(t, "the half-typed line", func() bool {
				screen, err := capturePane(id)
				if err != nil {
					t.Fatal(err)
				}
				return strings.Contains(screen, "sleep 1000")
			})
			if !atPrompt() {
				t.Errorf("with a half-typed line: %+v", foregroundOf(t, pane))
			}

			runTmux(t, "send-keys", "-t", id, "Enter")
			waitFor(t, "the command", func() bool {
				return foregroundOf(t, pane).name == "sleep" && isCanonical(t, pane)
			})
			command := foregroundOf(t, pane)
			if command.pid == pane.pid || command.session != pane.pid || command.suspended {
				t.Errorf("running command: %+v", command)
			}

			runTmux(t, "send-keys", "-t", id, "C-z")
			waitFor(t, "the prompt after Ctrl-Z", atPrompt)
			var suspended process
			for _, p := range listProcesses(t) {
				if p.pid == command.pid {
					suspended = p
				}
			}
			if !suspended.suspended || suspended.foreground || suspended.session != pane.pid {
				t.Errorf("suspended command: %+v", suspended)
			}

			runTmux(t, "send-keys", "-t", id, "sh -c 'read answer'", "Enter")
			waitFor(t, "read in a script", func() bool {
				p := foregroundOf(t, pane)
				return p.name == "sh" && p.pid != pane.pid && isCanonical(t, pane)
			})
			runTmux(t, "send-keys", "-t", id, "Enter")
			waitFor(t, "the prompt after the script", atPrompt)

			// fish edits the line of its own read as it does at the prompt.
			if shell[0] == "fish" {
				return
			}
			runTmux(t, "send-keys", "-t", id, "read answer", "Enter")
			waitFor(t, "read in the shell", func() bool {
				return foregroundOf(t, pane).pid == pane.pid && isCanonical(t, pane)
			})
		})
	}
}

// installStandIns creates a directory with stand-ins for the programs in it:
// Claude Code as its installer sets it up, a link to a file named by the
// version, and Codex behind a launcher that runs in node.
func installStandIns(t *testing.T) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(standInVariable, "1")

	dir := t.TempDir()
	versions := filepath.Join(dir, "claude", "versions")
	if err := os.MkdirAll(versions, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(versions, "9.8.7"), data, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "codex", "node"} {
		if err := os.Symlink(filepath.Join(versions, "9.8.7"), filepath.Join(dir, "bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestAgentProcesses recognises Claude Code by its command and by its file,
// and Codex behind its launcher. Of two agents in a group, the one that
// started the other counts.
func TestAgentProcesses(t *testing.T) {
	dir := installStandIns(t)
	claude, codex := filepath.Join(dir, "bin", "claude"), filepath.Join(dir, "bin", "codex")
	node := filepath.Join(dir, "bin", "node")

	for _, test := range []struct {
		title   string
		command []string
		name    string
		child   bool
	}{
		{"claude", []string{claude}, "claude", false},
		{"claude by its file", []string{filepath.Join(dir, "claude", "versions", "9.8.7")}, "claude", false},
		{"codex behind node", []string{node, codex}, "codex", true},
		{"codex run by claude", []string{claude, codex}, "claude", false},
		{"claude run by codex behind node", []string{node, codex, claude}, "codex", true},
		{"another program", []string{node, node}, "node", false},
	} {
		t.Run(test.title, func(t *testing.T) {
			// With env, tmux gets two arguments and so runs them without a shell.
			pane := findPane(t, startTmux(t, append([]string{"env"}, test.command...)...))
			var found process
			waitFor(t, "the program", func() bool {
				var members int
				processes := listProcesses(t)
				for _, p := range processes {
					if p.session == pane.pid && p.foreground {
						members++
					}
				}
				found, _ = foregroundProcess(processes, pane.pid)
				return members == len(test.command) && found.name == test.name
			})
			if (found.pid != pane.pid) != test.child {
				t.Errorf("got %+v in a pane with pid %d", found, pane.pid)
			}
		})
	}
}
