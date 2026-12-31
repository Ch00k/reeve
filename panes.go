package main

import (
	"fmt"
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

	var thread string
	for _, item := range titleSeparator.Split(p.title, -1) {
		match := titleThread.FindStringSubmatch(item)
		if match == nil {
			continue
		}
		// A thread can be named after the id of another one.
		if thread != "" && thread != match[1] {
			return ""
		}
		thread = match[1]
	}
	return thread
}
