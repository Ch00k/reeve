package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// requireProgram skips a test whose program is not installed. In CI, where
// all of them are, a missing one fails the test.
func requireProgram(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
}

// startTmux gives the test a tmux server of its own, with one session that
// runs command, and returns the id of its pane.
func startTmux(t *testing.T, command ...string) string {
	t.Helper()
	requireProgram(t, "tmux")

	dir, err := shortTempDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("SHELL", "/bin/sh")
	// The shells of the tests leave the user's history and settings alone.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HISTFILE", "")
	t.Setenv("INPUTRC", "/dev/null")
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, "")
	}
	t.Cleanup(func() {
		_ = tmuxCommand("kill-server").Run()
		_ = os.RemoveAll(dir)
	})

	return runTmux(t, append([]string{
		"-f", "/dev/null", "new-session", "-d", "-x", "100", "-y", "30", "-P", "-F", "#{pane_id}",
	}, command...)...)
}

// runTmux runs a tmux command and returns its output without the line break.
func runTmux(t *testing.T, args ...string) string {
	t.Helper()
	out, err := tmuxCommand(args...).CombinedOutput()
	if err != nil {
		t.Fatalf("tmux %q: %v: %s", args, err, out)
	}
	return strings.TrimSuffix(string(out), "\n")
}

// waitFor polls until done returns true, and fails the test if it does not
// within the deadline.
func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// listSessions returns the sessions of the test's tmux server.
func listSessions(t *testing.T) []tmuxSession {
	t.Helper()
	sessions, err := tmuxSessions()
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

// findPane returns the pane with an id as tmux lists it now.
func findPane(t *testing.T, id string) tmuxPane {
	t.Helper()
	for _, session := range listSessions(t) {
		for _, window := range session.windows {
			for _, pane := range window.panes {
				if pane.id == id {
					return pane
				}
			}
		}
	}
	t.Fatalf("no pane %s", id)
	return tmuxPane{}
}

// TestTmuxSessions lists two sessions with several windows and panes in
// tmux's order, with spaces, accents, tabs and line breaks where tmux allows
// them, in a UTF-8 locale and without one.
func TestTmuxSessions(t *testing.T) {
	for _, locale := range []string{"en_US.UTF-8", "C"} {
		t.Run("LC_ALL="+locale, func(t *testing.T) {
			t.Setenv("LC_ALL", locale)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			plain := filepath.Join(root, "un café")
			strange := filepath.Join(root, "tab\tline\n$9\tend\n")
			for _, dir := range []string{plain, strange} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}

			started := time.Now().Add(-time.Second)
			first := startTmux(t, "-s", "my café", "-n", "édition du soir", "-c", plain, "cat")
			second := runTmux(t, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", first, "-c", strange, "cat")
			third := runTmux(
				t,
				"new-window",
				"-d",
				"-P",
				"-F",
				"#{pane_id}",
				"-t",
				"my café:4",
				"-n",
				"logs",
				"-c",
				plain,
				"cat",
			)
			fourth := runTmux(
				t,
				"new-session",
				"-d",
				"-P",
				"-F",
				"#{pane_id}",
				"-s",
				"another",
				"-n",
				"main",
				"-c",
				plain,
				"cat",
			)
			runTmux(t, "select-pane", "-t", first, "-T", "réponse en cours")
			runTmux(t, "select-pane", "-t", second, "-T", "")
			waitFor(t, "the directories", func() bool {
				return findPane(t, first).directory == plain && findPane(t, second).directory == strange &&
					findPane(t, third).directory == plain && findPane(t, fourth).directory == plain
			})

			sessions := listSessions(t)
			var layout []string
			for _, session := range sessions {
				layout = append(layout, session.name)
				for _, window := range session.windows {
					layout = append(layout, " "+strconv.Itoa(window.index)+" "+window.name)
					if window.activity.Before(started) || window.activity.After(time.Now()) {
						t.Errorf("window %q active at %v, started at %v", window.name, window.activity, started)
					}
					for _, pane := range window.panes {
						layout = append(layout, "  "+strconv.Itoa(pane.index)+" "+pane.id)
						if !strings.HasPrefix(pane.terminal, "/dev/") || pane.pid == 0 {
							t.Errorf("pane %s has terminal %q and pid %d", pane.id, pane.terminal, pane.pid)
						}
					}
				}
			}
			want := []string{
				"another", " 0 main", "  0 " + fourth,
				"my café", " 0 édition du soir", "  0 " + first, "  1 " + second, " 4 logs", "  0 " + third,
			}
			if strings.Join(layout, "\n") != strings.Join(want, "\n") {
				t.Errorf("got %q, want %q", layout, want)
			}

			if title := findPane(t, first).title; title != "réponse en cours" {
				t.Errorf("title %q", title)
			}
			if title := findPane(t, second).title; title != "" {
				t.Errorf("title %q, want none", title)
			}
			if location := tmuxPanes()[third]; location != "my café:4.0" {
				t.Errorf("location %q", location)
			}
		})
	}
}

// TestTmuxPaneModes reports copy mode for one pane and synchronised input for
// all panes of a window.
func TestTmuxPaneModes(t *testing.T) {
	first := startTmux(t, "cat")
	second := runTmux(t, "split-window", "-P", "-F", "#{pane_id}", "-t", first, "cat")
	if pane := findPane(t, first); pane.inMode || pane.synchronized {
		t.Errorf("fresh pane: %+v", pane)
	}

	runTmux(t, "copy-mode", "-t", first)
	runTmux(t, "set-option", "-w", "-t", first, "synchronize-panes", "on")
	if pane := findPane(t, first); !pane.inMode || !pane.synchronized {
		t.Errorf("pane in copy mode: %+v", pane)
	}
	if pane := findPane(t, second); pane.inMode || !pane.synchronized {
		t.Errorf("the other pane: %+v", pane)
	}
}

// TestTmuxLinkedWindow lists a window that is linked to two places of a
// session at both of them.
func TestTmuxLinkedWindow(t *testing.T) {
	startTmux(t, "-s", "linked", "cat")
	runTmux(t, "link-window", "-s", "linked:0", "-t", "linked:1")

	windows := listSessions(t)[0].windows
	if len(windows) != 2 || windows[0].id != windows[1].id || windows[0].index != 0 || windows[1].index != 1 ||
		len(windows[0].panes) != 1 || len(windows[1].panes) != 1 {
		t.Errorf("got %+v", windows)
	}
}

// TestTmuxDeadPane gives no pid to a pane whose program has exited.
func TestTmuxDeadPane(t *testing.T) {
	startTmux(t, "cat")
	runTmux(t, "set-option", "-g", "remain-on-exit", "on")
	dead := runTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "true")
	waitFor(t, "the program to exit", func() bool { return findPane(t, dead).pid == 0 })
}

// TestTmuxServerWithoutSessions takes a server that outlives its last session
// as an empty list.
func TestTmuxServerWithoutSessions(t *testing.T) {
	startTmux(t, "cat")
	runTmux(t, "set-option", "-g", "exit-empty", "off")
	runTmux(t, "kill-session")

	sessions, err := tmuxSessions()
	if sessions != nil || err != nil {
		t.Errorf("got %v, %v", sessions, err)
	}
	runTmux(t, "list-sessions")
}

// TestNoTmuxServer takes a missing socket and one that no server listens on
// as an empty list, and reports every other failure.
func TestNoTmuxServer(t *testing.T) {
	requireProgram(t, "tmux")
	dir, err := shortTempDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("TMUX_TMPDIR", dir)

	sessions, err := tmuxSessions()
	if sessions != nil || err != nil {
		t.Errorf("without a socket: %v, %v", sessions, err)
	}

	socketDir := filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()))
	if err := os.MkdirAll(socketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(socketDir, "default"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	sessions, err = tmuxSessions()
	if sessions != nil || err != nil {
		t.Errorf("without a listening server: %v, %v", sessions, err)
	}

	if err := os.Chmod(socketDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := tmuxSessions(); err == nil || !strings.Contains(err.Error(), "unsafe permissions") {
		t.Errorf("with a socket directory open to others: %v", err)
	}

	t.Setenv("PATH", "")
	if _, err := tmuxSessions(); err == nil {
		t.Error("no error without tmux")
	}
}

// TestParseTmuxSessionsRejectsMalformedOutput reports panes that lack fields
// or their end, and wrong numbers.
func TestParseTmuxSessionsRejectsMalformedOutput(t *testing.T) {
	const pane = "$0\ts\t@0\t0\tw\t1700000000\t%0\t0\t\t/dev/tty\t1\t0\t0\t/tmp"
	if sessions, err := parseTmuxSessions(pane+"END\n", "END"); err != nil || len(sessions) != 1 {
		t.Fatalf("well-formed pane: %v, %v", sessions, err)
	}
	for _, out := range []string{
		"nonsenseEND\n",
		pane + "\n",
		pane + "END\n" + pane + "\n",
		strings.Replace(pane, "@0\t0", "@0\tx", 1) + "END\n",
	} {
		if _, err := parseTmuxSessions(out, "END"); err == nil {
			t.Errorf("no error for %q", out)
		}
	}
}

// TestCapturePane reads a screen with accents and a line that tmux wrapped,
// also while the pane is in copy mode and without a UTF-8 locale.
func TestCapturePane(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	long := strings.Repeat("déjà vu ", 20) + "fin"
	pane := startTmux(t, "printf '%s\\n' '"+long+"' '│ box │'; exec cat")

	want := long + "\n│ box │\n"
	var screen string
	waitFor(t, "the text", func() bool {
		var err error
		screen, err = capturePane(pane)
		return err == nil && strings.Contains(screen, "box")
	})
	if !strings.HasPrefix(screen, want) {
		t.Errorf("got %q, want %q", screen, want)
	}

	runTmux(t, "copy-mode", "-t", pane)
	if behind, err := capturePane(pane); err != nil || behind != screen {
		t.Errorf("in copy mode: %q, %v", behind, err)
	}
	if _, err := capturePane("%99"); err == nil || !strings.Contains(err.Error(), "can't find pane") {
		t.Errorf("missing pane: %v", err)
	}
}

// TestWithoutBoxLines drops the edges of boxes and rules, and keeps empty
// lines and lines with any text.
func TestWithoutBoxLines(t *testing.T) {
	screen := "╭────╮\n│ hi │\n╰────╯\n\n  ─── ───  \n── title ──\n- - -\nlast"
	if got, want := withoutBoxLines(screen), "│ hi │\n\n── title ──\n- - -\nlast"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestParseTmuxPanes maps each pane id to its session:window.pane location,
// including session names with spaces.
func TestParseTmuxPanes(t *testing.T) {
	panes := parseTmuxPanes("%263 misc:6.2\n%277 personal:3.1\n%9 my notes:0.0\n")

	want := map[string]string{"%263": "misc:6.2", "%277": "personal:3.1", "%9": "my notes:0.0"}
	if len(panes) != len(want) {
		t.Fatalf("got %v, want %v", panes, want)
	}
	for id, location := range want {
		if panes[id] != location {
			t.Errorf("pane %s at %q, want %q", id, panes[id], location)
		}
	}
}

// TestPaneID extracts the pane id from a recorded tmux location.
func TestPaneID(t *testing.T) {
	for location, want := range map[string]string{
		"misc:@87.%263": "%263",
		"%5":            "%5",
		"":              "",
		"misc:@87":      "",
	} {
		if got := paneID(location); got != want {
			t.Errorf("paneID(%q) = %q, want %q", location, got, want)
		}
	}
}

// TestRecordedTmuxPane reads the pane from a session's file, and returns ""
// for a session that did not start in tmux or has no readable file.
func TestRecordedTmuxPane(t *testing.T) {
	configDir := t.TempDir()
	sessionsDir := filepath.Join(configDir, "sessions")
	if err := os.Mkdir(sessionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"101.json": `{"pid":101,"tmux":"misc:@87.%263","kind":"interactive"}`,
		"102.json": `{"pid":102,"kind":"interactive"}`,
		"103.json": `not json`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(sessionsDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for pid, want := range map[int]string{101: "%263", 102: "", 103: "", 104: ""} {
		if got := recordedTmuxPane(configDir, pid); got != want {
			t.Errorf("pid %d: got %q, want %q", pid, got, want)
		}
	}
}
