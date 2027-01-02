package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

const (
	// sessionPrefix starts the name of each tmux session that Reeve makes.
	sessionPrefix = "reeve-"
	// temporaryDirectory has the projects of temporarySession.
	temporaryDirectory = "/tmp"
	temporarySession   = sessionPrefix + "tmp"
	// sessionMark is the tmux option of a session that Reeve made.
	sessionMark = "@reeve-session"
)

// loginShellLimit is how long the startup files of the user's shell and the start
// of a tmux server can take.
var loginShellLimit = 15 * time.Second

// projectSession is a tmux session for the projects in a directory.
type projectSession struct {
	name      string
	directory string
}

// projectSessions are the tmux sessions of Reeve's own: one for each projects
// directory, and temporarySession as the last one.
type projectSessions struct {
	all []projectSession
	// making is held while a session is looked for and made.
	making sync.Mutex
}

// newProjectSessions names the sessions for the projects directories of the user.
func newProjectSessions(directories []string) (*projectSessions, error) {
	temporary := projectSession{temporarySession, temporaryDirectory}
	byName := map[string]projectSession{temporary.name: temporary}
	sessions := &projectSessions{}

	for _, directory := range directories {
		if directory == "" {
			return nil, errors.New("the path is empty")
		}
		directory, err := filepath.Abs(directory)
		if err != nil {
			return nil, err
		}
		// With the dot, this also fails for a file and for a directory that the user
		// can't enter, in place of which tmux takes another one.
		if _, err := os.Stat(directory + "/."); err != nil {
			return nil, err
		}

		session := projectSession{sessionName(directory), directory}
		if other, taken := byName[session.name]; taken {
			return nil, fmt.Errorf(
				"%s and %s would have the same tmux session, %s", other.directory, directory, session.name,
			)
		}
		byName[session.name] = session
		sessions.all = append(sessions.all, session)
	}

	sessions.all = append(sessions.all, temporary)
	return sessions, nil
}

// sessionName returns the name of the session for a projects directory. It has only
// characters that neither tmux nor a shell treats specially. Marks, such as the vowel
// signs of Hindi, are parts of letters.
func sessionName(directory string) string {
	return sessionPrefix + strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, filepath.Base(directory))
}

// configured returns the sessions for the projects directories of the user.
func (s *projectSessions) configured() []projectSession {
	return s.all[:len(s.all)-1]
}

// findProject returns the session of a projects directory, by its name, if it lists the
// project. Otherwise it refuses.
func (s *projectSessions) findProject(name, project string) (projectSession, error) {
	for _, session := range s.configured() {
		if session.name != name {
			continue
		}
		projects, err := session.projects()
		if err != nil {
			return projectSession{}, err
		}
		if slices.Contains(projects, project) {
			return session, nil
		}
	}
	return projectSession{}, unknownProject
}

// projects lists the subdirectories of the session's directory, also those behind
// links, without the hidden ones. Those that changed last come first. Git changes the
// index of a repository for a commit or a checkout.
func (s projectSession) projects() ([]string, error) {
	entries, err := os.ReadDir(s.directory)
	if err != nil {
		return nil, err
	}

	var names []string
	changed := make(map[string]time.Time)
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(s.directory, name)
		// With the dot, this also fails for a directory that the user can't enter.
		info, err := os.Stat(path + "/.")
		if strings.HasPrefix(name, ".") || err != nil || !info.IsDir() {
			continue
		}
		names = append(names, name)
		changed[name] = info.ModTime()
		if index, err := os.Stat(
			filepath.Join(path, ".git", "index"),
		); err == nil &&
			index.ModTime().After(info.ModTime()) {
			changed[name] = index.ModTime()
		}
	}
	slices.SortStableFunc(names, func(a, b string) int { return changed[b].Compare(changed[a]) })
	return names, nil
}

// ensureAll makes the sessions that don't exist. It logs what fails.
func (s *projectSessions) ensureAll() {
	for _, session := range s.all {
		if _, err := s.ensure(session); err != nil {
			log.Printf("session %s: %v", session.name, err)
		}
	}
}

// ensure returns the tmux ID of a session, which it makes if there is none. It
// refuses if a session with the name isn't Reeve's.
func (s *projectSessions) ensure(session projectSession) (id string, err error) {
	s.making.Lock()
	defer s.making.Unlock()

	id, err = session.find()
	if id != "" || err != nil && !noTmuxSessions(err) {
		return id, err
	}
	if err != nil {
		err = session.startServer()
	} else {
		_, err = tmuxWithServerPath(session.creation(literalArgument(session.directory))...)
	}
	if err != nil {
		return "", err
	}

	id, err = session.find()
	if err == nil && id == "" {
		err = errors.New("it ended at once")
	}
	return id, err
}

// find returns the tmux ID of the session, or "" if there is none. If no server
// runs, the error is one that noTmuxSessions recognises.
func (s projectSession) find() (id string, err error) {
	out, err := tmuxOutput("list-sessions", "-F", "#{session_id}\t#{"+sessionMark+"}\t#{session_name}")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 3)
		if len(fields) < 3 {
			return "", fmt.Errorf("unexpected session from tmux: %q", line)
		}
		if fields[2] != s.name {
			continue
		}
		if fields[1] == "" {
			return "", refusal("Reeve did not make the tmux session " + s.name +
				", but needs that name for a session of its own. Rename it.")
		}
		return fields[0], nil
	}
	return "", nil
}

// creation returns the tmux command that makes the session with its mark, in a
// directory as tmux has to get it. With -E, the session keeps the variables of the
// server that the client lacks, such as SSH_AUTH_SOCK.
func (s projectSession) creation(directory string) []string {
	return []string{
		"new-session", "-d", "-E", "-s", s.name, "-c", directory, ";",
		"set-option", "-t", "=" + s.name + ":", sessionMark, "1",
	}
}

// startServer makes the session in a tmux server that it starts through the user's
// login shell, as all programs in tmux get the environment of the server, and that
// of a service has little in it.
func (s projectSession) startServer() error {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}

	// The startup files can lead to another tmux or another socket. Shells differ in
	// how they quote, so what can have any character goes along in variables.
	variables := []string{"REEVE_TMUX=" + tmux, "REEVE_DIRECTORY=" + literalArgument(s.directory)}
	socket := "-u TMUX_TMPDIR"
	if directory := os.Getenv("TMUX_TMPDIR"); directory != "" {
		variables = append(variables, "REEVE_SOCKETS="+directory)
		socket = `TMUX_TMPDIR="$REEVE_SOCKETS"`
	}
	command := "exec env -u REEVE_TMUX -u REEVE_DIRECTORY -u REEVE_SOCKETS " + socket +
		` "$REEVE_TMUX" -u "` + strings.Join(s.creation("$REEVE_DIRECTORY"), `" "`) + `"`
	return runInLoginShell(command, variables)
}

// runInLoginShell runs a command in the user's login shell, which reads the same
// startup files as in a terminal. It runs in the home directory, as at a login,
// since startup files can write to the directory that they start in. An interactive
// shell takes the terminal from the program that started it, so it gets a session
// without one.
func runInLoginShell(command string, variables []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), loginShellLimit)
	defer cancel()

	shell := loginShell(ctx)
	cmd := exec.CommandContext(ctx, shell, "-lic", command)
	cmd.Dir = home
	cmd.Env = append(cmd.Environ(), variables...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output

	err = cmd.Run()
	// A program that the startup files left in the background can keep the output open.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return fmt.Errorf("start tmux through %s: %w: %q", shell, err, strings.TrimSpace(output.String()))
}

// loginShell returns the user's login shell. A service can lack SHELL, which the
// user database then has as the last field.
func loginShell(ctx context.Context) string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	lookup := exec.CommandContext(ctx, "getent", "passwd", strconv.Itoa(os.Getuid()))
	if runtime.GOOS == "darwin" {
		lookup = exec.CommandContext(ctx, "id", "-P")
	}
	entry, _ := lookup.Output() // without an entry, /bin/sh has to do
	shell := strings.TrimSpace(string(entry[bytes.LastIndexByte(entry, ':')+1:]))
	return cmp.Or(shell, "/bin/sh")
}
