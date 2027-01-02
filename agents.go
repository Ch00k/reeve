package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"syscall"
	"time"
)

// The limits of the waits for a shell, for an agent that starts and for one that
// ends, and for the lock of its conversation, which the system can release a
// moment later.
var (
	shellLimit, startLimit = 3 * time.Second, 5 * time.Second
	closeLimit, lockLimit  = 5 * time.Second, 500 * time.Millisecond
)

const (
	shellBusy refusal = "Nothing was started: this shell is not idle any more. " +
		"Check what runs in the pane, then try again."
	otherDirectory refusal = "Nothing was started: the shell is in another directory now. " +
		"Check it here, then try again."
	shellNotBack refusal = "Nothing was started: the shell did not come back to its prompt. " +
		"Check it in the terminal."
	notStarted refusal = "The command was typed, but no agent showed within 5 seconds. " +
		"If none appears, check the pane in the terminal."

	stillRuns  refusal = "The agent was asked to close, but still ran after 5 seconds. Check its screen."
	daemonRuns refusal = "Codex is closed here, but its daemon still has the conversation " +
		"and may go on working in the background."
)

// agentPrograms are the agents that can be started, by the names of their programs.
var agentPrograms = []string{"claude", "codex"}

// startCommands are the commands that start the agents, by the names of their
// programs, if the user has set them.
type startCommands map[string]string

// of returns the command that starts an agent. Codex works without its daemon, so
// that its work ends with it, and has the id of its thread in the title.
func (c startCommands) of(agent string) string {
	defaults := map[string]string{
		"claude": "claude",
		"codex":  `codex --no-daemon -c 'tui.terminal_title=["activity","thread-name","project-name","thread-id"]'`,
	}
	return cmp.Or(c[agent], defaults[agent])
}

// available returns the agents that can be started. The user's own command can be
// an alias, so its program need not be found.
func (c startCommands) available(missing map[string]bool) []string {
	return slices.DeleteFunc(slices.Clone(agentPrograms), func(agent string) bool {
		return c[agent] == "" && missing[agent]
	})
}

// agentLabel is the short name of an agent.
func agentLabel(program string) string {
	if program == "codex" {
		return "Codex"
	}
	return "Claude"
}

// shownShell is an idle shell as a page showed it: the pane's own process, in a
// directory.
type shownShell struct {
	pane      string
	process   int
	directory string
}

// check refuses if the shell is not at its prompt, or no longer as it was shown.
func (s shownShell) check() error {
	pane, err := livePane(s.pane)
	switch {
	case err != nil:
		return err
	case !pane.isIdleShell() || pane.pid != s.process:
		return shellBusy
	case pane.synchronized:
		return synchronizedPane
	case pane.directory != s.directory:
		return otherDirectory
	}
	return nil
}

// interrupt presses Ctrl-C and waits until the shell has its prompt back.
func (s shownShell) interrupt() error {
	before, err := readScreen(s.pane)
	if err != nil {
		return err
	}
	// Right before the key, which would end a command.
	if err := s.check(); err != nil {
		return err
	}
	if err := pressKey(s.pane, "C-c"); err != nil {
		return err
	}

	begin, last := time.Now(), before
	for time.Since(begin) < shellLimit {
		time.Sleep(50 * time.Millisecond)
		screen, err := readScreen(s.pane)
		if err != nil {
			return err
		}
		// fish leaves the screen as it is if there was no line.
		isHandled := !screen.looksLike(before) || time.Since(begin) > shellLimit/6
		if isHandled && screen.looksLike(last) {
			if err := s.check(); !errors.Is(err, shellBusy) {
				return err
			}
		}
		last = screen
	}
	return shellNotBack
}

// start drops a half-typed line in the shell, then starts an agent with a command.
func (s shownShell) start(agent, command string) error {
	if err := s.check(); err != nil {
		return err
	}
	// Ctrl-C drops a half-typed line, but the first one can end only what the
	// shell does with it, such as a completion menu.
	for range 2 {
		if err := s.interrupt(); err != nil {
			return err
		}
	}
	return typeCommand(s.pane, agent, command)
}

// typeCommand types a command at the prompt of the shell in a pane and presses Enter,
// then waits until an agent shows. The screen is cleared first, so that it doesn't
// show the end of an earlier conversation above the new one.
func typeCommand(pane, agent, command string) error {
	if err := typeLineOnClearScreen(pane, command); err != nil {
		return err
	}

	for deadline := time.Now().Add(startLimit); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if current, err := livePane(pane); err == nil && current.showsAgent() {
			log.Printf("started %s in pane %s", agent, pane)
			return nil
		}
	}
	log.Printf("typed the command for %s into pane %s, but no agent shows", agent, pane)
	return notStarted
}

// close ends the agent with SIGTERM. Claude Code cleans up on it, while it just
// kills Codex, whose conversation is saved by then. A launcher that started the
// agent ends with it. It reports whether the agent is gone, also if it returns an
// error. It also works while the sessions of Claude Code can't be listed, and in
// synchronised panes, as it types nothing.
func (a shownAgent) close() (closed bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), refreshInterval)
	defer cancel()
	if _, err := a.checkClaude(ctx); errors.As(err, new(refusal)) {
		return false, err
	}
	// On Linux, this stays the same process if its id goes to another one.
	agent, err := os.FindProcess(a.process)
	if err != nil {
		return false, err
	}
	if _, err := a.checkShown(); err != nil {
		return false, err
	}
	if err := agent.Signal(syscall.SIGTERM); err != nil {
		return false, fmt.Errorf("signal pid %d: %w", a.process, err)
	}
	log.Printf("sent SIGTERM to the agent in pane %s", a.pane)

	for deadline := time.Now().Add(closeLimit); ; time.Sleep(50 * time.Millisecond) {
		processes, err := terminalProcesses()
		if err != nil {
			return false, err
		}
		if !slices.ContainsFunc(processes, func(p process) bool { return p.pid == a.process }) {
			break
		}
		if time.Now().After(deadline) {
			return false, stillRuns
		}
	}

	if a.session.SessionID == "" || !a.session.Codex {
		return true, nil
	}
	for deadline := time.Now().Add(lockLimit); ; time.Sleep(50 * time.Millisecond) {
		isLoaded, err := codexThreadLoaded(a.session.ConfigDir, a.session.SessionID)
		if err != nil || !isLoaded {
			return true, err
		}
		if time.Now().After(deadline) {
			return true, daemonRuns
		}
	}
}
