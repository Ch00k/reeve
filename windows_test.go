package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// programPrompts set a prompt that runs programs each time it shows, by the name of the
// shell.
var programPrompts = map[string]string{
	"bash": `PROMPT_COMMAND='sleep 0.05'; PS1='$(sleep 0.05; echo ready) $ '`,
	"zsh":  `setopt prompt_subst; precmd() { sleep 0.05 }; PS1='$(sleep 0.05; echo ready) $ '`,
	"fish": `function fish_prompt; command sleep 0.05; command echo -n 'ready $ '; end`,
}

// limitWindowShell sets the time that the shell of a new window can take.
func limitWindowShell(t *testing.T, limit time.Duration) {
	t.Helper()
	before := windowShellLimit
	windowShellLimit = limit
	t.Cleanup(func() { windowShellLimit = before })
}

// useProjects gives the test a tmux server with a login shell that finds the stand-ins
// for the agents, and the sessions for a projects directory with these projects in it.
func useProjects(t *testing.T, shell string, startup []string, names ...string) *projectSessions {
	t.Helper()
	limitWaits(t, 10*time.Second)
	isolateTmux(t)
	bin := filepath.Join(installStandIns(t), "bin")
	path := fmt.Sprintf(startupFiles[shell].export, "PATH", `"`+bin+`:$PATH"`)
	useLoginShell(t, shell, append([]string{path}, startup...)...)

	directory := makeDirectories(t, "work")[0]
	for _, name := range names {
		if err := os.Mkdir(filepath.Join(directory, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sessions := projectSessionsOf(t, directory)
	if _, err := sessions.ensure(sessions.all[0]); err != nil {
		t.Fatal(err)
	}
	return sessions
}

// postStart asks for Claude in a project of the first session, as the page does.
func postStart(
	shared *snapshots,
	commands startCommands,
	sessions *projectSessions,
	project string,
) *httptest.ResponseRecorder {
	return post(localWeb(shared, commands, sessions, nil), "/new", url.Values{
		"session": {sessions.all[0].name}, "project": {project}, "agent": {"claude"},
		"columns": {"57"}, "rows": {"33"},
	})
}

// requireStarted returns the pane to which an answer leads the browser.
func requireStarted(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	number, leads := strings.CutPrefix(w.Header().Get("HX-Redirect"), "/panes/")
	if w.Code != http.StatusNoContent || !leads {
		t.Fatalf("status %d, headers %v, %s", w.Code, w.Header(), w.Body)
	}
	return "%" + number
}

// windowNames lists the windows of a session.
func windowNames(t *testing.T, session string) string {
	t.Helper()
	return runTmux(t, "list-windows", "-t", "="+session, "-F", "#{window_name}")
}

// TestStartInNewWindow starts an agent in each shell, in the directory of its project
// and at the size of the browser, also while the window of the agent before is the active
// one. Each window has the name of the project and a mark, and takes the size of a
// terminal later. The startup files and the prompt run programs.
func TestStartInNewWindow(t *testing.T) {
	for shell, prompt := range programPrompts {
		for title, startup := range map[string][]string{
			"a plain prompt":              nil,
			"a prompt that runs programs": {"sleep 0.1", prompt},
		} {
			t.Run(shell+" with "+title, func(t *testing.T) {
				sessions := useProjects(t, shell, startup, "plain", "c#", "#{pid} [x]", "ends;")
				elsewhere := makeDirectories(t, "elsewhere")[0]
				directory := sessions.all[0].directory
				if err := os.Symlink(elsewhere, filepath.Join(directory, "link")); err != nil {
					t.Fatal(err)
				}
				record := filepath.Join(t.TempDir(), "started")
				command := fmt.Sprintf("pwd -P > '%s'; stty size >> '%s'; claude", record, record)
				shared := &snapshots{}

				for _, project := range []string{"plain", "c#", "#{pid} [x]", "ends;", "link"} {
					logged := captureLog(t)
					pane := requireStarted(t, postStart(shared, startCommands{"claude": command}, sessions, project))
					waitForAgent(t, pane, "claude", 0)
					started, err := os.ReadFile(record)
					if err != nil {
						t.Fatal(err)
					}
					if want := resolve(t, filepath.Join(directory, project)) + "\n33 57\n"; string(started) != want {
						t.Errorf("%s: started in %q, want %q", project, started, want)
					}
					if got := runTmux(t, "display-message", "-p", "-t", pane, "#{session_name} #{window_name}"); got !=
						"reeve-work "+project {
						t.Errorf("%s: window %q", project, got)
					}
					if mark := findPane(t, pane).mark; mark != projectPane {
						t.Errorf("%s: mark %q", project, mark)
					}
					if option := runTmux(t, "show-options", "-w", "-t", pane, "window-size"); option != "" {
						t.Errorf("%s: the window keeps its size: %s", project, option)
					}
					if want := "started claude in pane " + pane + "\n"; !strings.HasSuffix(logged.String(), want) {
						t.Errorf("%s: logged %q", project, logged)
					}
					runTmux(t, "select-window", "-t", pane)
				}
			})
		}
	}
}

// TestWindowEnvironment gives a window the PATH and the SSH_AUTH_SOCK of the server, not
// those of Reeve.
func TestWindowEnvironment(t *testing.T) {
	startTmux(t, "-s", "other", "cat")
	serverPath := "/server/bin:" + os.Getenv("PATH")
	runTmux(t, "set-environment", "-g", "PATH", serverPath)
	runTmux(t, "set-environment", "-g", "SSH_AUTH_SOCK", "/server/agent")
	runTmux(t, "set-option", "-g", "default-command", `echo "<$PATH><$SSH_AUTH_SOCK>"; exec cat`)
	t.Setenv("SSH_AUTH_SOCK", "/reeve/agent")

	sessions := projectSessionsOf(t)
	id, err := sessions.ensure(sessions.all[0])
	if err != nil {
		t.Fatal(err)
	}
	pane, err := makeWindow(id, "parts", "/", projectPane)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the variables", func() bool {
		return strings.HasPrefix(screenText(t, pane), "<"+serverPath+"></server/agent>\n")
	})
}

// TestNewPaneShowsAtOnce opens the page of a new pane although the list of the panes
// was read before, and is not due to be read again.
func TestNewPaneShowsAtOnce(t *testing.T) {
	sessions := useProjects(t, "bash", nil, "parts")
	installAgents(t)
	captureLog(t)
	shared := &snapshots{}
	openPage(t, shared)
	hold(shared)

	pane := requireStarted(t, postStart(shared, nil, sessions, "parts"))
	requireInOrder(t, openPane(t, shared, pane), "<b>parts</b><small>reeve-work</small>", "Close Claude?")
}

// TestStartMakesSession starts an agent although its session was ended. It makes no
// window in a session with the name that isn't Reeve's, and says why.
func TestStartMakesSession(t *testing.T) {
	sessions := useProjects(t, "bash", nil, "parts")
	runTmux(t, "new-session", "-d", "-s", "other", "cat")
	captureLog(t)
	runTmux(t, "kill-session", "-t", "=reeve-work")
	requireStarted(t, postStart(&snapshots{}, nil, sessions, "parts"))

	runTmux(t, "kill-session", "-t", "=reeve-work")
	runTmux(t, "new-session", "-d", "-s", "reeve-work", "-n", "mine", "cat")
	answer := postStart(&snapshots{}, nil, sessions, "parts").Body.String()
	requireInOrder(t, answer, `<p class="note">Reeve did not make the tmux session reeve-work`, "Rename it.</p>")
	if names := windowNames(t, "reeve-work"); names != "mine" {
		t.Errorf("windows %q", names)
	}
}

// TestFailedStart says why no agent shows, and leads to its window, which stays.
func TestFailedStart(t *testing.T) {
	for title, test := range map[string]struct {
		startup string
		command string
		shell   time.Duration
		want    refusal
		typed   bool
	}{
		"a command that starts no agent": {"", "echo no agent", 10 * time.Second, notStarted, true},
		"another directory":              {"cd /", "claude", 10 * time.Second, shellMoved, false},
		"a startup file that hangs":      {"sleep 1000", "claude", 300 * time.Millisecond, shellNotReady, false},
	} {
		t.Run(title, func(t *testing.T) {
			sessions := useProjects(t, "bash", nil, "parts")
			useLoginShell(t, "bash", test.startup)
			limitWindowShell(t, test.shell)
			startLimit = 300 * time.Millisecond
			logged := captureLog(t)

			w := postStart(&snapshots{}, startCommands{"claude": test.command}, sessions, "parts")
			pane := runTmux(t, "list-panes", "-t", "=reeve-work:parts", "-F", "#{pane_id}")
			want := `<p class="note">` + string(
				test.want,
			) + ` <a href="` + paneAddress(
				pane,
			) + `">Open the pane</a></p>`
			if got := w.Body.String(); w.Code != http.StatusOK || got != want {
				t.Errorf("status %d, %s, want %s", w.Code, got, want)
			}
			if typed := strings.Contains(logged.String(), "typed the command"); typed != test.typed {
				t.Errorf("logged %q", logged)
			}
			if screen := screenText(t, pane); !test.typed && strings.Contains(screen, "claude") {
				t.Errorf("typed into %s", screen)
			}
		})
	}
}

// TestLostWindow types nothing once the window has closed, got another program or shares
// its input, and the page doesn't lead to one that is gone.
func TestLostWindow(t *testing.T) {
	for title, test := range map[string]struct {
		hook  string
		shell string
		want  refusal
		leads bool
	}{
		"closed":             {"", "sleep 0.3; exit", windowLost, false},
		"another program":    {"respawn-pane -k -t =reeve-work:parts 'exec cat'", "", windowLost, false},
		"synchronised panes": {"set-option -w -t =reeve-work:parts synchronize-panes on", "", synchronizedPane, true},
	} {
		t.Run(title, func(t *testing.T) {
			sessions := useProjects(t, "bash", nil, "parts")
			useLoginShell(t, "bash", test.shell)
			if test.hook != "" {
				runTmux(t, "set-hook", "-g", "after-resize-window", test.hook)
			}
			logged := captureLog(t)

			got := postStart(&snapshots{}, nil, sessions, "parts").Body.String()
			if !strings.HasPrefix(got, `<p class="note">`+string(test.want)) ||
				strings.Contains(got, "href") != test.leads {
				t.Errorf("answer %s, want %s", got, test.want)
			}
			if logged.Len() > 0 {
				t.Errorf("logged %q", logged)
			}
		})
	}
}

// TestUnmarkedWindow closes a window that can't get its mark, and reports the error.
func TestUnmarkedWindow(t *testing.T) {
	startTmux(t, "-s", "other", "cat")
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	bin := makeDirectories(t, "bin")[0]
	script := "#!/bin/sh\ncase \"$*\" in *" + paneMark + "*) echo no mark >&2; exit 1;; esac\nexec '" + tmux + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	id := runTmux(t, "display-message", "-p", "-t", "=other:", "#{session_id}")
	if pane, err := makeWindow(id, "parts", "/", projectPane); pane != "" || err == nil ||
		!strings.Contains(err.Error(), "no mark") {
		t.Errorf("pane %q, error %v", pane, err)
	}
	if names := windowNames(t, "other"); strings.Contains(names, "parts") {
		t.Errorf("windows %q", names)
	}
}

// TestFitWindow gives a window a size only if Reeve made its pane, the pane has the
// same program and window since, no other pane is there and no terminal shows it. In all
// cases but the last two, the mark doesn't count any more.
func TestFitWindow(t *testing.T) {
	attach := func(t *testing.T, pane string) {
		t.Helper()
		session := runTmux(t, "display-message", "-p", "-t", pane, "#{session_id}")
		runTmux(t, "select-window", "-t", pane)
		runTmux(
			t, "new-session", "-d", "-x", "90", "-y", "40", "-s", "terminal",
			"env -u TMUX tmux attach -t '"+session+"'",
		)
		waitFor(t, "the terminal", func() bool {
			return runTmux(t, "display-message", "-p", "-t", pane, "#{window_active_clients}") == "1"
		})
	}
	for title, test := range map[string]struct {
		change func(*testing.T, string)
		mark   string
		fits   bool
	}{
		"its own window": {func(*testing.T, string) {}, projectPane, true},
		"no mark": {func(t *testing.T, pane string) {
			runTmux(t, "set-option", "-p", "-u", "-t", pane, paneMark)
		}, "", false},
		"another program": {func(t *testing.T, pane string) {
			runTmux(t, "respawn-pane", "-k", "-t", pane, "cat")
		}, "", false},
		"another window": {func(t *testing.T, pane string) {
			splitWindow(t, pane, "cat")
			runTmux(t, "break-pane", "-d", "-s", pane)
		}, "", false},
		"another pane": {func(t *testing.T, pane string) {
			if other := splitWindow(t, pane, "cat"); findPane(t, other).mark != "" {
				t.Error("the other pane has a mark")
			}
		}, projectPane, false},
		"a terminal": {attach, projectPane, false},
	} {
		t.Run(title, func(t *testing.T) {
			startTmux(t, "-s", "other", "cat")
			runTmux(t, "set-option", "-g", "default-command", "cat")
			id := runTmux(t, "display-message", "-p", "-t", "=other:", "#{session_id}")
			pane, err := makeWindow(id, "parts", "/", projectPane)
			if err != nil {
				t.Fatal(err)
			}
			test.change(t, pane)
			if mark := findPane(t, pane).mark; mark != test.mark {
				t.Errorf("mark %q, want %q", mark, test.mark)
			}

			if err := fitWindow(pane, screenSize{columns: 57, rows: 33}); err != nil {
				t.Fatal(err)
			}
			size := runTmux(t, "display-message", "-p", "-t", pane, "#{window_width}x#{window_height}")
			if (size == "57x33") != test.fits {
				t.Errorf("the window has %s", size)
			}
			if test.fits {
				attach(t, pane)
				waitFor(t, "the size of the terminal", func() bool {
					return runTmux(t, "display-message", "-p", "-t", pane, "#{window_width}") == "90"
				})
			}
		})
	}
}

// TestLimitedSize keeps a size within what an agent can use.
func TestLimitedSize(t *testing.T) {
	for size, want := range map[screenSize]screenSize{
		{57, 33}: {57, 33}, {20, 10}: {40, 24}, {900, 400}: {300, 120}, {-1, 50}: {40, 50},
	} {
		if got := size.limited(); got != want {
			t.Errorf("%v: %v, want %v", size, got, want)
		}
	}
}

// TestUnknownProject starts nothing in a directory that the page doesn't list, and not
// without an agent or a size.
func TestUnknownProject(t *testing.T) {
	sessions := useProjects(t, "bash", nil, "parts", ".hidden")
	directory := sessions.all[0].directory
	if err := os.WriteFile(filepath.Join(directory, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	web := localWeb(&snapshots{}, nil, sessions, nil)
	form := func(changes ...string) url.Values {
		values := url.Values{
			"session": {"reeve-work"}, "project": {"parts"}, "agent": {"claude"}, "columns": {"57"}, "rows": {"33"},
		}
		for i := 0; i < len(changes); i += 2 {
			values.Set(changes[i], changes[i+1])
		}
		return values
	}

	for _, project := range []string{"", ".", "..", "../work", ".hidden", "file", "none", "parts/", directory + "/parts"} {
		if got := post(
			web,
			"/new",
			form("project", project),
		).Body.String(); !strings.Contains(
			got,
			string(unknownProject),
		) {
			t.Errorf("%q: %s", project, got)
		}
	}
	for _, session := range []string{"", "work", temporarySession} {
		if got := post(
			web,
			"/new",
			form("session", session),
		).Body.String(); !strings.Contains(
			got,
			string(unknownProject),
		) {
			t.Errorf("session %q: %s", session, got)
		}
	}
	for _, change := range [][]string{{"agent", ""}, {"agent", "bash"}, {"columns", ""}, {"rows", "many"}} {
		if w := post(web, "/new", form(change...)); w.Code != http.StatusBadRequest {
			t.Errorf("%q: status %d", change, w.Code)
		}
	}
	if names := windowNames(t, "reeve-work"); strings.Contains(names, "\n") {
		t.Errorf("windows %q", names)
	}
}

// TestStartWithoutTmux has the reason in the log if it is none for the user.
func TestStartWithoutTmux(t *testing.T) {
	sessions := projectSessionsOf(t, filepath.Dir(makeDirectories(t, "parts")[0]))
	t.Setenv("PATH", "")
	logged := captureLog(t)
	answer := postStart(&snapshots{}, nil, sessions, "parts").Body.String()
	if want := `<p class="note">` + startFailed + `</p>`; answer != want {
		t.Errorf("answer %s, want %s", answer, want)
	}
	if !strings.Contains(logged.String(), exec.ErrNotFound.Error()) {
		t.Errorf("logged %q", logged)
	}
}

// TestProjects lists the directories and the links to them, by the last change of each
// or of its repository's index.
func TestProjects(t *testing.T) {
	directory := makeDirectories(t, "work")[0]
	elsewhere := makeDirectories(t, "elsewhere")[0]
	now := time.Now()
	age := func(path string, hours int) {
		t.Helper()
		changed := now.Add(-time.Duration(hours) * time.Hour)
		if err := os.Chtimes(path, changed, changed); err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range []error{
		os.MkdirAll(filepath.Join(directory, "committed", ".git"), 0o700),
		os.WriteFile(filepath.Join(directory, "committed", ".git", "index"), nil, 0o600),
		os.Mkdir(filepath.Join(directory, "changed"), 0o700),
		os.Mkdir(filepath.Join(directory, "old"), 0o700),
		os.Mkdir(filepath.Join(directory, ".hidden"), 0o700),
		os.WriteFile(filepath.Join(directory, "file"), nil, 0o600),
		os.Symlink(elsewhere, filepath.Join(directory, "link")),
		os.Symlink(filepath.Join(directory, "file"), filepath.Join(directory, "link-to-file")),
		os.Symlink(filepath.Join(directory, "none"), filepath.Join(directory, "broken")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	age(filepath.Join(directory, "committed", ".git", "index"), 1)
	age(filepath.Join(directory, "changed"), 2)
	age(elsewhere, 3)
	age(filepath.Join(directory, "old"), 4)
	age(filepath.Join(directory, "committed"), 5)

	projects, err := projectSession{directory: directory}.projects()
	if want := "[committed changed link old]"; err != nil || fmt.Sprint(projects) != want {
		t.Errorf("got %v, %v, want %s", projects, err, want)
	}
}

// TestNewAgentPage lists the projects of each directory with a button for each agent
// that can be started, and says so if there are none or a directory can't be read.
func TestNewAgentPage(t *testing.T) {
	directories := makeDirectories(t, "work", "empty", "gone")
	home := filepath.Dir(directories[0])
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(directories[0], "<b>parts"), 0o700); err != nil {
		t.Fatal(err)
	}
	sessions := projectSessionsOf(t, directories...)
	if err := os.Remove(directories[2]); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	open := func(commands startCommands, sessions *projectSessions) string {
		w := httptest.NewRecorder()
		localWeb(
			&snapshots{},
			commands,
			sessions,
			nil,
		).ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/new", nil))
		if w.Code != http.StatusOK {
			t.Errorf("status %d", w.Code)
		}
		return w.Body.String()
	}

	page := open(startCommands{"codex": "agent"}, sessions)
	requireInOrder(
		t, page, "<title>New agent</title>", "~/work</b>", `hx-post="/new"`, "<b>&lt;b&gt;parts</b>",
		`name="session" value="reeve-work"`, `name="project" value="&lt;b&gt;parts"`,
		`name="agent" value="codex" aria-label="Start Codex in &lt;b&gt;parts">Start Codex</button></form>`,
		"~/empty</b>", "No projects found.", "~/gone</b>", "no such file or directory",
	)
	for _, text := range []string{"Start Claude", noAgents, temporarySession, "name your projects directories"} {
		if strings.Contains(page, text) {
			t.Errorf("%q in %s", text, page)
		}
	}
	requireInOrder(t, open(nil, sessions), noAgents, "~/work</b>")
	requireInOrder(t, open(nil, projectSessionsOf(t)), "name your projects directories")
}

// TestSameDirectory follows links on both sides, and needs both directories.
func TestSameDirectory(t *testing.T) {
	directories := makeDirectories(t, "one", "two")
	link := filepath.Join(directories[1], "link")
	if err := os.Symlink(directories[0], link); err != nil {
		t.Fatal(err)
	}
	if !isSameDirectory(directories[0], link) || !isSameDirectory(link, directories[0]) {
		t.Error("the link leads to another directory")
	}
	if isSameDirectory(directories[0], directories[1]) || isSameDirectory("", "") {
		t.Error("two directories are the same")
	}
}
