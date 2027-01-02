package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// tmuxTimeout limits a tmux command, as a server that hangs never answers.
const tmuxTimeout = 3 * time.Second

// tmuxCommand prepares a tmux command. Without -u and without a UTF-8 locale,
// tmux replaces tabs and accented letters in its output.
func tmuxCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "tmux", append([]string{"-u"}, args...)...)
	cmd.WaitDelay = time.Second
	return cmd
}

// tmuxOutput runs a tmux command and returns its output. An error includes
// what tmux says about it.
func tmuxOutput(args ...string) (string, error) {
	return tmuxFilter("", args...)
}

// tmuxFilter is tmuxOutput for a command that reads input.
func tmuxFilter(input string, args ...string) (string, error) {
	return tmuxRun(input, nil, args...)
}

// tmuxWithServerPath is tmuxOutput for a command that makes a session or a window.
// tmux gives those the PATH of the client, and that of a service is often short.
func tmuxWithServerPath(args ...string) (string, error) {
	path, err := tmuxOutput("show-environment", "-g", "PATH")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(path, "PATH=") {
		return "", fmt.Errorf("unexpected PATH from tmux: %q", path)
	}
	return tmuxRun("", append(os.Environ(), strings.TrimSuffix(path, "\n")), args...)
}

// tmuxRun runs a tmux command with an input and an environment, which is that of
// this program if it is nil. With -N, it never starts a server, which would have that
// environment.
func tmuxRun(input string, environment []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()

	cmd := tmuxCommand(ctx, append([]string{"-N"}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	cmd.Env = environment
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("tmux %s: %w", args[0], ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", fmt.Errorf("tmux %s: %w", args[0], err)
	}
	return string(out), nil
}

// escapeLastSemicolon prepares a text as an argument for tmux, which takes a
// semicolon at its end for the end of the command.
func escapeLastSemicolon(text string) string {
	if start, ends := strings.CutSuffix(text, ";"); ends {
		return start + `\;`
	}
	return text
}

// numberSigns matches the number signs in a tmux format and a bracket after them.
var numberSigns = regexp.MustCompile(`#+\[?`)

// literalArgument prepares a text as an argument in which tmux expands formats, such
// as a directory or the name of a window. tmux takes two number signs for one, but
// leaves any number of them as they are before a bracket, which starts a style.
func literalArgument(text string) string {
	return escapeLastSemicolon(numberSigns.ReplaceAllStringFunc(text, func(signs string) string {
		if strings.HasSuffix(signs, "[") {
			return signs
		}
		return signs + signs
	}))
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
	// mark says what Reeve made the pane for, such as projectPane. It is "" for
	// all other panes.
	mark string
}

// paneFields describe a pane, its window and its session. The directory comes
// last, as its name can contain tabs and line breaks.
var paneFields = []string{
	"#{session_id}", "#{session_name}",
	"#{window_id}", "#{window_index}", "#{window_name}", "#{window_activity}",
	"#{pane_id}", "#{pane_index}", "#{pane_title}",
	"#{pane_tty}", "#{?pane_dead,,#{pane_pid}}", "#{pane_in_mode}", "#{pane_synchronized}",
	"#{?" + markCounts + ",#{" + paneMark + "},}",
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
			directory:    fields[14],
		}
		if mark := strings.SplitN(fields[13], " ", 3); len(mark) == 3 {
			pane.mark = mark[2]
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

// paneScreen is what a pane shows at one moment.
type paneScreen struct {
	title     string
	width     int
	cursorRow int
	// cursorColumn counts cells, of which a wide character takes two.
	cursorColumn  int
	cursorVisible bool
	// rows are the lines of the screen, with the escape sequences of their
	// styles and without the spaces at their ends.
	rows []string
	// joined is the screen as capturePane returns it.
	joined string
}

// readScreen reads a pane's screen together with its cursor and its title. In a
// tmux mode, screen and cursor are those behind the mode.
func readScreen(pane string) (paneScreen, error) {
	out, err := tmuxOutput(
		"display-message", "-p", "-t", pane,
		"#{pane_height}\t#{pane_width}\t#{cursor_x}\t#{cursor_y}\t#{cursor_flag}\t#{pane_title}", ";",
		"capture-pane", "-p", "-e", "-t", pane, ";",
		"capture-pane", "-p", "-J", "-t", pane,
	)
	if err != nil {
		return paneScreen{}, err
	}

	head, content, _ := strings.Cut(out, "\n")
	fields := strings.SplitN(head, "\t", 6)
	if len(fields) < 6 {
		return paneScreen{}, fmt.Errorf("unexpected screen from tmux: %q", head)
	}
	height, heightErr := strconv.Atoi(fields[0])
	width, widthErr := strconv.Atoi(fields[1])
	column, columnErr := strconv.Atoi(fields[2])
	row, rowErr := strconv.Atoi(fields[3])
	if err := errors.Join(heightErr, widthErr, columnErr, rowErr); err != nil {
		return paneScreen{}, fmt.Errorf("unexpected screen from tmux: %w", err)
	}
	lines := strings.SplitN(content, "\n", height+1)
	if len(lines) <= height {
		return paneScreen{}, fmt.Errorf("%d lines from tmux for a screen of %d", len(lines)-1, height)
	}
	return paneScreen{
		title:         fields[5],
		width:         width,
		cursorRow:     row,
		cursorColumn:  column,
		cursorVisible: fields[4] == "1",
		rows:          lines[:height],
		joined:        lines[height],
	}, nil
}

// pressKey gives a key to the program in a pane. A tmux mode would take it, so
// it ends first.
func pressKey(pane, key string) error {
	_, err := tmuxOutput("copy-mode", "-q", "-t", pane, ";", "send-keys", "-t", pane, key)
	return err
}

// typeLineOnClearScreen types a text into the program in a pane and presses Enter,
// after it has ended any tmux mode and moved what the screen shows to the history.
// It leaves the clearing to tmux, as not every shell has a key for it.
func typeLineOnClearScreen(pane, text string) error {
	_, err := tmuxOutput(
		"copy-mode", "-q", "-t", pane, ";",
		"send-keys", "-R", "-t", pane, ";",
		"send-keys", "-t", pane, "-l", "--", escapeLastSemicolon(text), ";",
		"send-keys", "-t", pane, "Enter",
	)
	return err
}

// pasteFlag is "1" if the program in a pane asks for bracketed paste, which marks
// a pasted text, so that its line breaks don't act as Enter. In a tmux mode it is
// "0". It is empty before tmux 3.7, which doesn't know it.
const pasteFlag = "#{bracket_paste_flag}"

// The conditions for a paste: that the program asks for bracketed paste, or that
// it does as far as tmux knows.
const (
	ifBracketed = "#{==:" + pasteFlag + ",1}"
	unlessPlain = "#{!=:" + pasteFlag + ",0}"
)

// canPasteBracketed reports whether ifBracketed can hold for a pane, which shows
// only after any tmux mode. The server can be too old for that, also if the tmux
// command is not.
func canPasteBracketed(pane string) (bool, error) {
	out, err := tmuxOutput(
		"display-message", "-p", "-t", pane, "#{&&:#{!=:"+pasteFlag+",},#{||:#{pane_in_mode},"+pasteFlag+"}}",
	)
	return strings.TrimSpace(out) == "1", err
}

// pasteText pastes a text into the program in a pane, with its line breaks as
// line feeds, if a condition holds once the pane has left any tmux mode. Its tmux
// buffer has a name of its own and does not outlive the paste, as every program of
// the user can read it.
func pasteText(pane, text, condition string) (pasted bool, err error) {
	buffer := "reeve-" + rand.Text()
	out, err := tmuxFilter(
		text,
		"load-buffer", "-b", buffer, "-", ";",
		"copy-mode", "-q", "-t", pane, ";",
		"if-shell", "-F", "-t", pane, condition,
		fmt.Sprintf("paste-buffer -d -p -r -b %s -t '%s' ; display-message -p pasted", buffer, pane),
		"delete-buffer -b "+buffer,
	)
	if err != nil {
		_, deleteErr := tmuxOutput("delete-buffer", "-b", buffer)
		if deleteErr != nil && !noTmuxSessions(deleteErr) && !strings.Contains(deleteErr.Error(), "unknown buffer") {
			log.Printf("buffer %s can still have a prompt: %v", buffer, deleteErr)
		}
	}
	return strings.TrimSpace(out) == "pasted", err
}

// isPaneGone recognises the errors of tmux for a pane that has closed, which the
// server ends with if it was the last one.
func isPaneGone(err error) bool {
	return noTmuxSessions(err) || err != nil && strings.Contains(err.Error(), "can't find pane")
}

// looksLike reports whether two screens have the same text and cursor.
func (s paneScreen) looksLike(other paneScreen) bool {
	return slices.Equal(s.rows, other.rows) && s.cursorRow == other.cursorRow && s.cursorColumn == other.cursorColumn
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

// insideTmux reports whether this program runs in a tmux pane.
func insideTmux() bool {
	return os.Getenv("TMUX") != ""
}

// switchToPane moves the tmux client this program runs in to a pane, making
// its session, window and pane current.
func switchToPane(pane string) error {
	_, err := tmuxOutput("switch-client", "-t", pane)
	return err
}
