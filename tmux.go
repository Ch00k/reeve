package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// tmuxCommand prepares a tmux command. Without -u and without a UTF-8 locale,
// tmux replaces tabs and accented letters in its output.
func tmuxCommand(args ...string) *exec.Cmd {
	return exec.Command("tmux", append([]string{"-u"}, args...)...)
}

// tmuxOutput runs a tmux command and returns its output. An error includes
// what tmux says about it.
func tmuxOutput(args ...string) (string, error) {
	out, err := tmuxCommand(args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", fmt.Errorf("tmux %s: %w", args[0], err)
	}
	return string(out), nil
}

// tmuxSession is a session of the tmux server with its windows.
type tmuxSession struct {
	id      string
	name    string
	windows []tmuxWindow
}

// tmuxWindow is a window at its place in a session. A window linked to
// several places appears at each of them, with the same id and panes.
type tmuxWindow struct {
	id       string
	index    int
	name     string
	activity time.Time
	panes    []tmuxPane
}

// tmuxPane is a pane of a window.
type tmuxPane struct {
	id        string
	index     int
	title     string
	directory string
	// terminal is the path of the pane's terminal, and pid the process that
	// tmux started in it, which leads the terminal's session. pid is 0 when
	// that process has exited or the pane never had one.
	terminal string
	pid      int
	// inMode is set in copy mode and any other tmux mode.
	inMode bool
	// synchronized panes pass their input on to each other.
	synchronized bool
}

// paneFields describe a pane, its window and its session. The directory comes
// last, as its name can contain tabs and line breaks.
var paneFields = []string{
	"#{session_id}", "#{session_name}",
	"#{window_id}", "#{window_index}", "#{window_name}", "#{window_activity}",
	"#{pane_id}", "#{pane_index}", "#{pane_title}",
	"#{pane_tty}", "#{?pane_dead,,#{pane_pid}}", "#{pane_in_mode}", "#{pane_synchronized}",
	"#{pane_current_path}",
}

// tmuxSessions lists the sessions of the tmux server with their windows and
// panes, in tmux's order. It is empty when no tmux server runs or the server
// has no sessions.
func tmuxSessions() ([]tmuxSession, error) {
	// A random mark ends each pane, so that no directory's name can contain it.
	end := rand.Text()
	out, err := tmuxOutput("list-panes", "-a", "-F", strings.Join(paneFields, "\t")+end)
	if noTmuxSessions(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseTmuxSessions(out, end)
}

// noTmuxSessions recognises the errors of tmux for a socket that is missing or
// that no server listens on, and for a server without sessions, which only
// keeps running with the option exit-empty off.
func noTmuxSessions(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	message := strings.TrimSpace(string(exit.Stderr))
	return message == "no current target" || strings.HasPrefix(message, "no server running on ") ||
		strings.HasPrefix(message, "error connecting to ") && strings.HasSuffix(message, "(No such file or directory)")
}

// parseTmuxSessions reads panes described by paneFields, each followed by end
// and a line break.
func parseTmuxSessions(out, end string) ([]tmuxSession, error) {
	var sessions []tmuxSession
	for out != "" {
		line, rest, ended := strings.Cut(out, end+"\n")
		fields := strings.SplitN(line, "\t", len(paneFields))
		if !ended || len(fields) < len(paneFields) {
			return nil, fmt.Errorf("unexpected pane from tmux: %q", out)
		}
		out = rest

		var errs error
		number := func(field string) int {
			if field == "" {
				return 0
			}
			n, err := strconv.Atoi(field)
			errs = errors.Join(errs, err)
			return n
		}

		window := tmuxWindow{
			id:       fields[2],
			index:    number(fields[3]),
			name:     fields[4],
			activity: time.Unix(int64(number(fields[5])), 0),
		}
		pane := tmuxPane{
			id:           fields[6],
			index:        number(fields[7]),
			title:        fields[8],
			terminal:     fields[9],
			pid:          number(fields[10]),
			inMode:       number(fields[11]) > 0,
			synchronized: number(fields[12]) > 0,
			directory:    fields[13],
		}
		if errs != nil {
			return nil, fmt.Errorf("unexpected pane from tmux: %w", errs)
		}

		if len(sessions) == 0 || sessions[len(sessions)-1].id != fields[0] {
			sessions = append(sessions, tmuxSession{id: fields[0], name: fields[1]})
		}
		session := &sessions[len(sessions)-1]
		if len(session.windows) == 0 || session.windows[len(session.windows)-1].index != window.index {
			session.windows = append(session.windows, window)
		}
		last := &session.windows[len(session.windows)-1]
		last.panes = append(last.panes, pane)
	}

	return sessions, nil
}

// capturePane returns the text on a pane's screen, with the lines that tmux
// wrapped joined again. In a tmux mode it is the screen behind the mode.
func capturePane(pane string) (string, error) {
	return tmuxOutput("capture-pane", "-p", "-J", "-t", pane)
}

// withoutBoxLines removes the lines of a screen that hold only box-drawing
// characters, such as the edges of a box.
func withoutBoxLines(screen string) string {
	var kept strings.Builder
	for line := range strings.Lines(screen) {
		text := strings.TrimSpace(line)
		isBox := text != "" && strings.IndexFunc(text, func(r rune) bool {
			return r != ' ' && (r < 0x2500 || r > 0x257f)
		}) < 0
		if !isBox {
			kept.WriteString(line)
		}
	}
	return kept.String()
}

// tmuxPanes maps the id of every pane of the tmux server to its location as
// session:window.pane. It is empty when no tmux server runs.
func tmuxPanes() map[string]string {
	out, err := tmuxCommand("list-panes", "-a", "-F", "#{pane_id} #{session_name}:#{window_index}.#{pane_index}").
		Output()
	if err != nil {
		return nil
	}
	return parseTmuxPanes(string(out))
}

func parseTmuxPanes(out string) map[string]string {
	panes := make(map[string]string)
	for line := range strings.Lines(out) {
		if id, location, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			panes[id] = location
		}
	}
	return panes
}

// recordedTmuxPane returns the id of the tmux pane an interactive session
// started in, as Claude Code records it in the session's file, or "" when it
// did not start inside tmux.
func recordedTmuxPane(configDir string, pid int) string {
	data, err := os.ReadFile(filepath.Join(configDir, "sessions", fmt.Sprintf("%d.json", pid)))
	if err != nil {
		return ""
	}

	var record struct {
		Tmux string `json:"tmux"`
	}
	if json.Unmarshal(data, &record) != nil {
		return ""
	}
	return paneID(record.Tmux)
}

// paneID extracts the pane id from a recorded location such as
// "misc:@87.%263", whose session name can change while the pane id cannot.
func paneID(location string) string {
	i := strings.LastIndex(location, "%")
	if i < 0 {
		return ""
	}
	return location[i:]
}

// insideTmux reports whether this program runs in a tmux pane.
func insideTmux() bool {
	return os.Getenv("TMUX") != ""
}

// switchToPane moves the tmux client this program runs in to a pane, making
// its session, window and pane current.
func switchToPane(pane string) error {
	out, err := tmuxCommand("switch-client", "-t", pane).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux switch-client -t %s: %w: %s", pane, err, strings.TrimSpace(string(out)))
	}
	return nil
}
