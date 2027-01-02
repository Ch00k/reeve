package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startupFiles are the files that a shell reads as an interactive login shell, by its
// name, with a line for them that sets a variable for the programs it starts.
var startupFiles = map[string]struct{ path, export string }{
	"bash": {".bash_profile", "export %s=%s"},
	"zsh":  {".zshrc", "export %s=%s"},
	"fish": {".config/fish/config.fish", "set -gx %s %s"},
}

// useLoginShell makes a shell the login shell of the user, with lines in its startup
// file. It needs isolateTmux first, which sets a home directory for the test.
func useLoginShell(t *testing.T, name string, lines ...string) {
	t.Helper()
	requireProgram(t, name)
	shell, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("ZDOTDIR", os.Getenv("HOME"))

	path := filepath.Join(os.Getenv("HOME"), startupFiles[name].path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// makeDirectories creates directories with these names and returns their paths.
func makeDirectories(t *testing.T, names ...string) []string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, name := range names {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

// projectSessionsOf returns the sessions for projects directories, without those
// that tmux has.
func projectSessionsOf(t *testing.T, directories ...string) *projectSessions {
	t.Helper()
	sessions, err := newProjectSessions(directories)
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

// requireSessions fails unless each session is in tmux with its mark, and with one
// window in its directory. It returns their tmux IDs by their names.
func requireSessions(t *testing.T, sessions *projectSessions) map[string]string {
	t.Helper()
	ids := make(map[string]string)
	for _, session := range sessions.all {
		id, err := session.find()
		if err != nil || id == "" {
			t.Fatalf("session %s: %q, %v", session.name, id, err)
		}
		ids[session.name] = id

		directory, err := filepath.EvalSymlinks(session.directory)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the window of "+session.name+" in "+directory, func() bool {
			panes := runTmux(t, "list-panes", "-s", "-t", id, "-F", "#{pane_current_path}")
			return panes == directory
		})
	}
	return ids
}

// TestProjectSessionNames names a session after each directory and has the one for
// temporary projects last. Characters with a meaning for tmux or a shell are replaced.
func TestProjectSessionNames(t *testing.T) {
	directories := makeDirectories(t, "personal", "a.b:c d", "Café_2-x", "#{pid}';")
	t.Chdir(directories[0])
	sessions := projectSessionsOf(t, ".", directories[1]+"/", directories[2], directories[3])

	want := []projectSession{
		{"reeve-personal", directories[0]},
		{"reeve-a_b_c_d", directories[1]},
		{"reeve-Café_2-x", directories[2]},
		{"reeve-__pid___", directories[3]},
		{"reeve-tmp", "/tmp"},
	}
	if fmt.Sprint(sessions.all) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", sessions.all, want)
	}
}

// TestProjectsOption takes several directories, and refuses a path that is none and
// directories whose sessions would have the same name.
func TestProjectsOption(t *testing.T) {
	directories := makeDirectories(t, "work", "a.b", "a_b", "tmp")
	file := filepath.Join(directories[0], "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		directories []string
		want        string
	}{
		{nil, ""},
		{directories[:2], ""},
		{[]string{file}, "not a directory"},
		{[]string{directories[0] + "/none"}, "no such file or directory"},
		{[]string{""}, "the path is empty"},
		{directories[1:3], "would have the same tmux session, reeve-a_b"},
		{[]string{directories[0], directories[0]}, "would have the same tmux session, reeve-work"},
		{directories[3:], "would have the same tmux session, reeve-tmp"},
	} {
		arguments := []string{"-local"}
		for _, directory := range test.directories {
			arguments = append(arguments, "-projects", directory)
		}
		settings, err := parseWebSettings(arguments)
		if test.want == "" {
			if err != nil || len(settings.projects.all) != len(test.directories)+1 {
				t.Errorf("%q: %+v, %v", test.directories, settings.projects, err)
			}
		} else if err == nil || !strings.HasPrefix(err.Error(), "-projects: ") ||
			!strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: error %v, want %q", test.directories, err, test.want)
		}
	}
}

// TestProjectsOptionNeedsAccess refuses a directory that the user can't enter.
func TestProjectsOptionNeedsAccess(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can enter every directory")
	}
	closed := makeDirectories(t, "closed")[0]
	if err := os.Chmod(closed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newProjectSessions([]string{closed}); !errors.Is(err, os.ErrPermission) {
		t.Errorf("error %v", err)
	}
}

// TestEnsureInRunningServer makes a session for each directory, whatever its name has
// in it. Their programs get the PATH and the SSH_AUTH_SOCK of the server, not those of
// Reeve.
func TestEnsureInRunningServer(t *testing.T) {
	startTmux(t, "-s", "work", "cat")
	serverPath := "/server/bin:" + os.Getenv("PATH")
	runTmux(t, "set-environment", "-g", "PATH", serverPath)
	runTmux(t, "set-environment", "-g", "SSH_AUTH_SOCK", "/server/agent")
	runTmux(t, "set-option", "-g", "default-command", `echo "<$PATH><$SSH_AUTH_SOCK>"; exec cat`)
	t.Setenv("SSH_AUTH_SOCK", "")
	if err := os.Unsetenv("SSH_AUTH_SOCK"); err != nil {
		t.Fatal(err)
	}
	logged := captureLog(t)

	sessions := projectSessionsOf(t, makeDirectories(
		t, "plain", "two words", "c#", "#{pid} ##", "b#[red]", "b2##[", "c3#(date)", "it's $(id) $1", `"quoted"`,
		"ends;", `ends too\;`, "%H",
	)...)
	sessions.ensureAll()

	for name, id := range requireSessions(t, sessions) {
		waitFor(t, "the variables in "+name, func() bool {
			screen, err := capturePane(id + ":")
			return err == nil && strings.HasPrefix(screen, "<"+serverPath+"></server/agent>\n")
		})
	}
	if logged.Len() > 0 {
		t.Errorf("logged %s", logged)
	}
}

// TestEnsureKeepsSessions keeps the sessions that exist, also for a Reeve that has
// started again, makes only those that are missing, and leaves alone one with the name
// that Reeve didn't make.
func TestEnsureKeepsSessions(t *testing.T) {
	directories := makeDirectories(t, "one", "two", "three")
	foreignPane := startTmux(t, "-s", "reeve-two", "cat")
	// Only the whole name counts.
	runTmux(t, "new-session", "-d", "-s", "reeve-one-more", "cat")
	logged := captureLog(t)
	sessions := projectSessionsOf(t, directories...)
	sessions.ensureAll()

	const foreign = "Reeve did not make the tmux session reeve-two, but needs that name for a session of its own. " +
		"Rename it."
	if strings.Count(logged.String(), "\n") != 1 ||
		!strings.HasSuffix(logged.String(), "session reeve-two: "+foreign+"\n") {
		t.Errorf("logged %q", logged)
	}
	if id, err := sessions.ensure(sessions.all[1]); id != "" || err != refusal(foreign) {
		t.Errorf("got %q, %v", id, err)
	}
	if panes := runTmux(t, "list-panes", "-s", "-t", "=reeve-two", "-F", "#{pane_id}"); panes != foreignPane {
		t.Errorf("reeve-two has the panes %q, want %s", panes, foreignPane)
	}

	own := projectSessionsOf(t, directories[0], directories[2])
	before := requireSessions(t, own)
	runTmux(t, "new-window", "-d", "-t", before["reeve-three"]+":", "cat")
	runTmux(t, "kill-session", "-t", before["reeve-one"])
	logged.Reset()
	projectSessionsOf(t, directories[0], directories[2]).ensureAll()

	after := make(map[string]string)
	for _, session := range own.all {
		id, err := session.find()
		if err != nil {
			t.Fatal(err)
		}
		after[session.name] = id
	}
	if after["reeve-three"] != before["reeve-three"] || after["reeve-tmp"] != before["reeve-tmp"] {
		t.Errorf("other sessions: %v, before %v", after, before)
	}
	if after["reeve-one"] == "" || after["reeve-one"] == before["reeve-one"] {
		t.Errorf("reeve-one is %q, before %q", after["reeve-one"], before["reeve-one"])
	}
	if logged.Len() > 0 {
		t.Errorf("logged %s", logged)
	}
}

// TestEnsureInServerWithoutSessions makes the sessions in a server that outlives its
// last session.
func TestEnsureInServerWithoutSessions(t *testing.T) {
	startTmux(t, "cat")
	runTmux(t, "set-option", "-g", "exit-empty", "off")
	pid := runTmux(t, "display-message", "-p", "#{pid}")
	runTmux(t, "kill-session")

	sessions := projectSessionsOf(t, makeDirectories(t, "one")...)
	sessions.ensureAll()
	requireSessions(t, sessions)
	if after := runTmux(t, "display-message", "-p", "#{pid}"); after != pid {
		t.Errorf("server %s, before %s", after, pid)
	}
}

// TestServerPathStartsNoServer fails without a server and starts none, which would
// have the environment of this program.
func TestServerPathStartsNoServer(t *testing.T) {
	startTmux(t, "cat")
	command := projectSessionsOf(t).all[0].creation("/tmp")
	runTmux(t, "kill-server")
	waitFor(t, "the end of the server", func() bool {
		_, err := tmuxOutput("list-sessions")
		return noTmuxSessions(err)
	})

	if _, err := tmuxWithServerPath(command...); !noTmuxSessions(err) {
		t.Errorf("error %v", err)
	}
	if _, err := tmuxRun("", nil, append([]string{"-N"}, command...)...); !noTmuxSessions(err) {
		t.Errorf("with -N: %v", err)
	}
}

// TestEnsureReportsEndedSession reports a session whose shell ends at once, as with
// a default command that fails.
func TestEnsureReportsEndedSession(t *testing.T) {
	startTmux(t, "cat")
	runTmux(t, "set-option", "-g", "default-command", "exit")
	sessions := projectSessionsOf(t)
	waitFor(t, "the error", func() bool {
		// The session can still be there for a moment.
		_, err := sessions.ensure(sessions.all[0])
		return err != nil && err.Error() == "it ended at once"
	})
}

// TestStartServer starts the tmux server through each login shell. The server has what
// the startup files set, on the socket that Reeve uses, although they lead to another
// tmux and another socket. They run in the home directory.
func TestStartServer(t *testing.T) {
	for name, file := range startupFiles {
		t.Run(name, func(t *testing.T) {
			isolateTmux(t)
			home := os.Getenv("HOME")
			otherBin, otherSockets := makeDirectories(t, "bin")[0], makeSocketDirectory(t)
			failing := "#!/bin/sh\necho another tmux\nexit 1\n"
			if err := os.WriteFile(filepath.Join(otherBin, "tmux"), []byte(failing), 0o700); err != nil {
				t.Fatal(err)
			}
			useLoginShell(
				t, name,
				"pwd >> $HOME/started-in",
				fmt.Sprintf(file.export, "FROM_STARTUP", "yes"),
				fmt.Sprintf(file.export, "PATH", `"`+otherBin+`:$PATH"`),
				fmt.Sprintf(file.export, "TMUX_TMPDIR", otherSockets),
			)
			logged := captureLog(t)

			sessions := projectSessionsOf(t, makeDirectories(t, "#{pid} it's $(id) $1;", "second")...)
			sessions.ensureAll()

			if logged.Len() > 0 {
				t.Fatalf("logged %s", logged)
			}
			requireSessions(t, sessions)
			environment := "\n" + runTmux(t, "show-environment", "-g") + "\n"
			if !strings.Contains(environment, "\nFROM_STARTUP=yes\n") ||
				!strings.Contains(environment, "\nPATH="+otherBin+":") || startVariables.MatchString(environment) {
				t.Errorf("environment of the server:%s", environment)
			}
			if sockets, err := os.ReadDir(otherSockets); err != nil || len(sockets) > 0 {
				t.Errorf("sockets in another directory: %v, %v", sockets, err)
			}
			startedIn, err := os.ReadFile(filepath.Join(home, "started-in"))
			if err != nil {
				t.Fatal(err)
			}
			if got, want := firstLine(string(startedIn)), home; resolve(t, got) != resolve(t, want) {
				t.Errorf("the startup files ran in %s, want %s", got, want)
			}
		})
	}
}

// startVariables matches the variables that are only for the command in the login shell.
var startVariables = regexp.MustCompile(`\nREEVE_(TMUX|DIRECTORY|SOCKETS)=`)

// firstLine returns the line of the shell that starts the server, as those in its
// windows read the same startup file later.
func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

// resolve returns a path without symbolic links, which macOS has in its temporary
// directories.
func resolve(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// TestStartServerOnDefaultSocket lets tmux choose the directory of its socket if Reeve
// has none set, also if the startup files set one. A stand-in for tmux records its
// environment, as a real one would use the server of the user.
func TestStartServerOnDefaultSocket(t *testing.T) {
	isolateTmux(t)
	record := filepath.Join(t.TempDir(), "environment")
	bin := makeDirectories(t, "bin")[0]
	script := "#!/bin/sh\nenv > '" + record + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	useLoginShell(t, "bash", "export TMUX_TMPDIR=/startup")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMUX_TMPDIR", "")

	if err := projectSessionsOf(t).all[0].startServer(); err != nil {
		t.Fatal(err)
	}
	environment, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	got := "\n" + string(environment)
	if strings.Contains(got, "\nTMUX_TMPDIR=") || startVariables.MatchString(got) {
		t.Errorf("environment of tmux:%s", got)
	}
}

// TestStartServerBesideBackgroundProgram starts the server although the startup files
// leave a program in the background that keeps the output open. That one runs on.
func TestStartServerBesideBackgroundProgram(t *testing.T) {
	isolateTmux(t)
	useLoginShell(t, "bash", `if [ -n "$REEVE_TMUX" ]; then sleep 1000 & echo $! > background; fi`)

	sessions := projectSessionsOf(t)
	_, err := sessions.ensure(sessions.all[0])
	background := readPID(t, filepath.Join(os.Getenv("HOME"), "background"))
	if !processExists(background) {
		t.Error("the program in the background has ended")
	}
	_ = syscall.Kill(background, syscall.SIGKILL)
	if err != nil {
		t.Error(err)
	}
}

// TestHangingStartupFile ends startup files that hang together with what they run, and
// reports what they printed.
func TestHangingStartupFile(t *testing.T) {
	limit := loginShellLimit
	loginShellLimit = 3 * time.Second
	t.Cleanup(func() { loginShellLimit = limit })

	for name := range startupFiles {
		t.Run(name, func(t *testing.T) {
			isolateTmux(t)
			useLoginShell(t, name, "echo needs a while", "sh -c 'echo $$ > hanging; exec sleep 1000'")

			sessions := projectSessionsOf(t)
			_, err := sessions.ensure(sessions.all[0])
			if err == nil || !strings.Contains(err.Error(), "deadline exceeded") ||
				!strings.Contains(err.Error(), "needs a while") {
				t.Errorf("error %v", err)
			}
			hanging := readPID(t, filepath.Join(os.Getenv("HOME"), "hanging"))
			waitFor(t, "the end of the program", func() bool { return !processExists(hanging) })
			if _, err := sessions.all[0].find(); !noTmuxSessions(err) {
				t.Errorf("tmux: %v", err)
			}
		})
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// processExists reports whether a process runs, also without a terminal.
func processExists(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// TestLoginShell takes the shell in SHELL, or else the one in the user database.
func TestLoginShell(t *testing.T) {
	t.Setenv("SHELL", "/some/shell")
	if shell := loginShell(t.Context()); shell != "/some/shell" {
		t.Errorf("got %q", shell)
	}
	t.Setenv("SHELL", "")
	if shell := loginShell(t.Context()); !filepath.IsAbs(shell) || strings.ContainsAny(shell, ":\n") {
		t.Errorf("without SHELL: %q", shell)
	}
}

// TestStopWebInTerminal runs the web mode in a terminal where no tmux server runs for
// it. It makes its sessions through the login shell, and Ctrl-C still stops it. The
// sessions stay.
func TestStopWebInTerminal(t *testing.T) {
	shell := startBash(t)
	useLoginShell(t, "bash")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	terminal, sockets := os.Getenv("TMUX_TMPDIR"), makeSocketDirectory(t)
	directory := makeDirectories(t, "work")[0]
	runTmux(t, "send-keys", "-t", shell.pane, fmt.Sprintf(
		"clear; env -u TMUX -u TMUX_PANE TMUX_TMPDIR='%s' SHELL='%s' %s=1 '%s' web -local -listen 127.0.0.1:0 -projects '%s'",
		sockets,
		os.Getenv("SHELL"),
		standInVariable,
		binary,
		directory,
	), "Enter")

	sessions := projectSessionsOf(t, directory)
	t.Setenv("TMUX_TMPDIR", sockets)
	waitFor(t, "the sessions", func() bool {
		id, err := sessions.all[1].find()
		return err == nil && id != ""
	})
	requireSessions(t, sessions)

	t.Setenv("TMUX_TMPDIR", terminal)
	waitFor(t, "the address", func() bool { return strings.Contains(screenText(t, shell.pane), "listening on") })
	runTmux(t, "send-keys", "-t", shell.pane, "C-c")
	waitFor(t, "the end of the web mode", func() bool {
		return foregroundOf(t, findPane(t, shell.pane)).pid == shell.process
	})

	t.Setenv("TMUX_TMPDIR", sockets)
	requireSessions(t, sessions)
}

// makeSocketDirectory creates a directory for the socket of another tmux server, which
// ends with the test.
func makeSocketDirectory(t *testing.T) string {
	t.Helper()
	dir, err := shortTempDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd := tmuxCommand(context.Background(), "kill-server")
		cmd.Env = append(os.Environ(), "TMUX_TMPDIR="+dir)
		_ = cmd.Run()
		_ = os.RemoveAll(dir)
	})
	return dir
}
