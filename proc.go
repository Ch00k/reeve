package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// process is a running process that has a terminal.
type process struct {
	pid    int
	parent int
	group  int
	// session is the id of the process's session. A terminal belongs to one
	// session, so the processes on a tmux pane's terminal are those whose
	// session is the pane's pid.
	session int
	// foreground is set for each process of the group that has the terminal.
	foreground bool
	// suspended is set for a process that a signal stopped, as after Ctrl-Z.
	suspended bool
	// name is the program's name, "claude" and "codex" for the two agents.
	name string
}

// isAgent reports whether the process is Claude Code or Codex.
func (p process) isAgent() bool {
	return p.name == "claude" || p.name == "codex"
}

// programName derives a program's name from the command it was started with,
// or from the kernel's name for it when the command is unknown. The kernel
// names Claude Code by its file, which is called after its version.
func programName(command, kernelName string) string {
	if command == "" {
		return kernelName
	}
	if strings.HasSuffix("/"+filepath.Dir(command), "/claude/versions") {
		return "claude"
	}
	// A login shell's name starts with a dash.
	return strings.TrimPrefix(filepath.Base(command), "-")
}

// foregroundProcess finds the program in the foreground of a session's
// terminal. The foreground is a process group. An agent stands for its group,
// also when a launcher started it or when it runs the other agent as a tool.
// Any other group is represented by its leader or, once that has exited, by
// the process with the lowest pid.
func foregroundProcess(processes []process, session int) (process, bool) {
	group := make(map[int]process)
	for _, p := range processes {
		if p.session == session && p.foreground {
			group[p.pid] = p
		}
	}

	var found process
	var foundRank int
	for _, p := range group {
		rank := 1
		if p.pid == p.group {
			rank = 2
		}
		if p.isAgent() && !startedByAgent(p, group) {
			rank = 3
		}
		if rank > foundRank || rank == foundRank && p.pid < found.pid {
			found, foundRank = p, rank
		}
	}
	return found, foundRank > 0
}

func startedByAgent(p process, group map[int]process) bool {
	for parent, ok := group[p.parent]; ok; parent, ok = group[parent.parent] {
		if parent.isAgent() {
			return true
		}
	}
	return false
}

// canonicalMode reports whether a terminal hands its input to programs line
// by line. A shell that edits its command line turns this off at its prompt
// and on again while a command runs. Builtins that edit a line themselves, such
// as read in fish and read -e in bash, turn it off too.
func canonicalMode(terminal string) (bool, error) {
	f, err := os.OpenFile(terminal, os.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	termios, err := unix.IoctlGetTermios(int(f.Fd()), getTermios)
	if err != nil {
		return false, fmt.Errorf("terminal mode of %s: %w", terminal, err)
	}
	return termios.Lflag&unix.ICANON != 0, nil
}
