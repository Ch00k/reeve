package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// terminalPane is a tmux pane with the processes on its terminal.
type terminalPane struct {
	tmuxPane
	// location is the pane as session:window.pane.
	location   string
	processes  []process
	foreground process
	// editsInput is set by currentPane while a program handles each key itself.
	editsInput bool
}

// terminalPanes lists the panes of the tmux sessions in which a program runs.
func terminalPanes(sessions []tmuxSession) ([]terminalPane, error) {
	if len(sessions) == 0 {
		return nil, nil
	}
	processes, err := terminalProcesses()
	if err != nil {
		return nil, err
	}
	bySession := make(map[int][]process)
	for _, p := range processes {
		bySession[p.session] = append(bySession[p.session], p)
	}

	var panes []terminalPane
	for _, session := range sessions {
		for _, window := range session.windows {
			for _, pane := range window.panes {
				foreground, ok := foregroundProcess(bySession[pane.pid], pane.pid)
				if pane.pid == 0 || !ok {
					continue
				}
				panes = append(panes, terminalPane{
					tmuxPane:   pane,
					location:   fmt.Sprintf("%s:%d.%d", session.name, window.index, pane.index),
					processes:  bySession[pane.pid],
					foreground: foreground,
				})
			}
		}
	}
	return panes, nil
}

// currentPane reads the processes of a pane, which has none once its program
// has ended, and the mode of its terminal if an agent or the pane's own program
// is in the foreground.
func currentPane(pane tmuxPane) (terminalPane, error) {
	all, err := terminalProcesses()
	current := terminalPane{
		tmuxPane:  pane,
		processes: slices.DeleteFunc(all, func(p process) bool { return p.session != pane.pid }),
	}
	current.foreground, _ = foregroundProcess(current.processes, pane.pid)
	if err == nil && (current.foreground.isAgent() || current.foreground.pid == pane.pid) {
		var canonical bool
		canonical, err = canonicalMode(pane.terminal)
		current.editsInput = err == nil && !canonical
	}
	return current, err
}

// livePane finds a pane in tmux and reads it as currentPane does. It is empty if
// the pane is gone or its program has ended.
func livePane(id string) (terminalPane, error) {
	sessions, err := tmuxSessions()
	if err != nil {
		return terminalPane{}, err
	}
	_, _, pane, _ := snapshot{tmux: sessions}.findPane(id)
	if pane.pid == 0 {
		return terminalPane{}, nil
	}
	return currentPane(pane)
}

// showsAgent reports whether an agent has the screen. Its interface turns
// canonical mode off. One that only prints an answer, such as claude -p, doesn't,
// but a program beside it can.
func (p terminalPane) showsAgent() bool {
	return p.foreground.isAgent() && p.editsInput && !p.runsBesideAgent()
}

// runsBesideAgent reports whether the foreground has a program that neither
// started the agent nor was started by it, such as a pager that gets its output,
// or the editor of a script that runs it in the background. An agent whose parent
// has ended still belongs below the pane's own program.
func (p terminalPane) runsBesideAgent() bool {
	onTerminal := make(map[int]process)
	for _, other := range p.processes {
		onTerminal[other.pid] = other
	}
	above := make(map[int]bool)
	if p.foreground.pid != p.pid {
		above[p.pid] = true
	}
	for parent, ok := onTerminal[p.foreground.parent]; ok; parent, ok = onTerminal[parent.parent] {
		above[parent.pid] = true
	}

	return slices.ContainsFunc(p.processes, func(other process) bool {
		if !other.foreground || above[other.pid] {
			return false
		}
		for ok := true; ok && other.pid != p.foreground.pid; other, ok = onTerminal[other.parent] {
			if above[other.parent] {
				return true
			}
		}
		return false
	})
}

// isIdleShell reports whether the pane's own shell is at its prompt. A script
// or a shell started inside it is another process. A shell that runs a script
// itself shares the foreground with the programs in it, and so does one with a
// program that its startup files left in the background.
func (p terminalPane) isIdleShell() bool {
	return p.foreground.pid == p.pid && isShell(p.foreground.name) && p.editsInput &&
		!slices.ContainsFunc(p.processes, func(other process) bool { return other.foreground && other.pid != p.pid })
}

// isShell reports whether a program is a shell of this system. bash, zsh and
// fish count also if /etc/shells doesn't have them, as with Homebrew. Debian
// lists tmux and screen there too.
func isShell(name string) bool {
	switch name {
	case "bash", "zsh", "fish":
		return true
	case "tmux", "screen":
		return false
	}
	shells, _ := os.ReadFile("/etc/shells") // a system can be without the file
	for line := range strings.Lines(string(shells)) {
		if path := strings.TrimSpace(line); strings.HasPrefix(path, "/") && filepath.Base(path) == name {
			return true
		}
	}
	return false
}

// claudePane finds the pane whose terminal the Claude Code process has. A
// suspended session has none while another agent has the terminal.
func claudePane(panes []terminalPane, pid int) (terminalPane, bool) {
	for _, pane := range panes {
		onTerminal := slices.ContainsFunc(pane.processes, func(p process) bool { return p.pid == pid })
		if onTerminal && (pane.foreground.pid == pid || !pane.foreground.isAgent()) {
			return pane, true
		}
	}
	return terminalPane{}, false
}

// codexPane finds the pane that shows a Codex thread.
func codexPane(panes []terminalPane, thread string) (terminalPane, bool) {
	for _, pane := range panes {
		if pane.showsCodex(thread) {
			return pane, true
		}
	}
	return terminalPane{}, false
}

// showsCodex reports whether the agent in the foreground is Codex with this
// thread.
func (p terminalPane) showsCodex(thread string) bool {
	prefix := p.codexThread()
	return prefix != "" && strings.HasPrefix(thread, prefix)
}

// shows reports whether the agent in the foreground has this session.
func (p terminalPane) shows(s Session) bool {
	if s.Codex {
		return p.showsCodex(s.SessionID)
	}
	return s.Kind == "interactive" && p.foreground.name == "claude" && p.foreground.pid == s.PID
}

// titleSeparator separates the items of Codex's terminal title. While Codex
// works, a spinner of braille characters takes the place of the separator.
var titleSeparator = regexp.MustCompile(` \| |(?:^| )[\x{2800}-\x{28ff}](?: |$)`)

// titleThread matches a thread id, which Codex cuts to its first 29 characters.
var titleThread = regexp.MustCompile(`^([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{5})(?:\.\.\.|[0-9a-f]{7})$`)

// codexThread returns the start of the id of the thread that Codex shows in
// the pane, or "" if it is unknown. Codex keeps the id in the terminal's title
// if its setting tui.terminal_title has thread-id. A suspended Codex leaves its
// title behind, and another one brought back to the foreground does not
// replace it.
func (p terminalPane) codexThread() string {
	if p.foreground.name != "codex" || slices.ContainsFunc(p.processes, func(other process) bool {
		return other.name == "codex" && other.suspended && other.group != p.foreground.group
	}) {
		return ""
	}

	// A thread can be named after the id of another one.
	threads := threadsInTitle(p.title)
	if len(threads) != 1 {
		return ""
	}
	return threads[0]
}

// threadsInTitle returns the starts of the different thread ids in a title.
func threadsInTitle(title string) []string {
	var threads []string
	for _, item := range titleSeparator.Split(title, -1) {
		match := titleThread.FindStringSubmatch(item)
		if match != nil && !slices.Contains(threads, match[1]) {
			threads = append(threads, match[1])
		}
	}
	return threads
}
