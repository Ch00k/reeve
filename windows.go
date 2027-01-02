package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// paneMark is the tmux option of a pane that Reeve made. It has the process of the
	// pane's shell, the window, and what the pane is for. Its name differs from
	// sessionMark, as tmux also finds the options of the session from a pane.
	paneMark = "@reeve-pane"
	// projectPane is for an agent in one of the user's projects.
	projectPane = "project"

	// markCounts is the tmux condition that Reeve made a pane, which has not got
	// another program since, or been moved to another window.
	markCounts = "#{m:#{pane_pid} #{window_id} *,#{" + paneMark + "}}"
)

// windowShellLimit is how long the shell of a new window can take until its prompt.
var windowShellLimit = 10 * time.Second

const (
	shellNotReady refusal = "Nothing was started: the shell of the new window was not at its prompt within 10 seconds."
	windowLost    refusal = "Nothing was started: the new window was closed or changed before the agent could start."
	shellMoved    refusal = "Nothing was started: the shell of the new window is not in the directory of the project."
)

// screenSize is the size of a window, in characters.
type screenSize struct {
	columns, rows int
}

// limited returns the size that is the closest one in which an agent is still usable.
func (s screenSize) limited() screenSize {
	return screenSize{columns: min(max(s.columns, 40), 300), rows: min(max(s.rows, 24), 120)}
}

// startAgent starts an agent with a command in a new window of a session, which it
// makes if it is missing, in the directory of a project. It returns the pane as soon as
// there is one, also with an error.
func (s *projectSessions) startAgent(
	session projectSession,
	project, agent, command string,
	size screenSize,
) (pane string, err error) {
	id, err := s.ensure(session)
	if err != nil {
		return "", err
	}
	directory := filepath.Join(session.directory, project)
	pane, err = makeWindow(id, project, directory, projectPane)
	if err != nil {
		return "", err
	}
	return pane, startInWindow(pane, directory, size, agent, command)
}

// makeWindow opens a window with the user's shell in a session, by its tmux ID, and
// returns its pane with a mark that says what it is for.
func makeWindow(session, name, directory, purpose string) (pane string, err error) {
	out, err := tmuxWithServerPath(
		"new-window", "-d", "-P", "-F", "#{pane_id} #{pane_pid} #{window_id}", "-t", session+":",
		"-n", literalArgument(name), "-c", literalArgument(directory),
	)
	if err != nil {
		return "", err
	}

	pane, identity, _ := strings.Cut(strings.TrimSuffix(out, "\n"), " ")
	if _, err := tmuxOutput("set-option", "-p", "-t", pane, paneMark, identity+" "+purpose); err != nil {
		_, killErr := tmuxOutput("kill-pane", "-t", pane)
		return "", errors.Join(err, killErr)
	}
	return pane, nil
}

// startInWindow starts an agent in a window that makeWindow has just opened. The window
// gets its size first, so that the agent starts with it.
func startInWindow(pane, directory string, size screenSize, agent, command string) error {
	if err := fitWindow(pane, size); err != nil {
		return err
	}
	shell, err := awaitWindowShell(pane)
	switch {
	case err != nil:
		return err
	case shell.synchronized:
		return synchronizedPane
	case !isSameDirectory(shell.directory, directory):
		// tmux silently takes another directory if it can't open the one that it gets.
		return shellMoved
	}
	return typeCommand(pane, agent, command)
}

// fitWindow gives the window of a pane a size if Reeve made the pane, no terminal shows
// the window and it has no other pane. Without the option that resize-window sets, the
// window gets the size of the next terminal that shows it.
func fitWindow(pane string, size screenSize) error {
	condition := fmt.Sprintf(
		"#{&&:%s,#{&&:#{!=:#{window_width}x#{window_height},%dx%d},#{==:#{window_active_clients} #{window_panes},0 1}}}",
		markCounts,
		size.columns,
		size.rows,
	)
	_, err := tmuxOutput("if-shell", "-F", "-t", pane, condition, fmt.Sprintf(
		"resize-window -t '%s' -x %d -y %d ; set-option -uw -t '%s' window-size", pane, size.columns, size.rows, pane,
	))
	return err
}

// awaitWindowShell waits until the shell of a new window is at its prompt. tmux knows
// the directory of a shell only once that runs, so it takes a second look.
func awaitWindowShell(pane string) (shell terminalPane, err error) {
	wasIdle := false
	for deadline := time.Now().Add(windowShellLimit); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		shell, err = livePane(pane)
		switch {
		case err != nil || !shell.isIdleShell() && shell.mark != "":
			continue
		case shell.mark == "":
			return terminalPane{}, windowLost
		case wasIdle && shell.directory != "":
			return shell, nil
		}
		wasIdle = true
	}
	if err == nil {
		err = shellNotReady
	}
	return terminalPane{}, err
}

// isSameDirectory reports whether two paths lead to the same directory, also through
// symbolic links.
func isSameDirectory(path, other string) bool {
	info, err := os.Stat(path)
	otherInfo, otherErr := os.Stat(other)
	return err == nil && otherErr == nil && os.SameFile(info, otherInfo)
}
