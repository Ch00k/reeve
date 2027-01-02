package main

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startShell starts a shell that finds the stand-ins for the agents in its PATH,
// in a tmux server of its own, and returns it once it is at its prompt.
func startShell(t *testing.T, command ...string) shownShell {
	t.Helper()
	requireProgram(t, command[0])
	t.Setenv("PS1", "$ ")
	t.Setenv("PATH", filepath.Join(installStandIns(t), "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return awaitShell(t, startTmux(t, append([]string{"env"}, command...)...))
}

func startBash(t *testing.T) shownShell {
	t.Helper()
	return startShell(t, "bash", "--noprofile", "--norc")
}

func awaitShell(t *testing.T, id string) shownShell {
	t.Helper()
	var pane terminalPane
	waitFor(t, "the prompt of the shell", func() bool {
		// fish looks idle before its first prompt, but still runs commands for it. And
		// tmux knows no directory until the shell runs, so it has to be read later.
		if strings.TrimSpace(screenText(t, id)) == "" {
			return false
		}
		var err error
		pane, err = livePane(id)
		return err == nil && pane.isIdleShell()
	})
	return shownShell{id, pane.pid, pane.directory}
}

// typeText types a text into a pane and waits until the screen shows it.
func typeText(t *testing.T, pane, text string) {
	t.Helper()
	runTmux(t, "send-keys", "-t", pane, "-l", text)
	waitFor(t, text, func() bool { return strings.Contains(screenText(t, pane), text) })
}

func screenText(t *testing.T, pane string) string {
	t.Helper()
	screen, err := capturePane(pane)
	if err != nil {
		t.Fatal(err)
	}
	return screen
}

// limitWaits sets the time that an action waits for a shell or an agent, as a
// busy machine can need more of it, and a test that waits in vain less.
func limitWaits(t *testing.T, limit time.Duration) {
	t.Helper()
	shell, start, end := shellLimit, startLimit, closeLimit
	shellLimit, startLimit, closeLimit = limit, limit, limit
	t.Cleanup(func() { shellLimit, startLimit, closeLimit = shell, start, end })
}

// TestStartAgent starts an agent in each kind of shell, with the arguments that
// its command has. A half-typed line goes first, also in copy mode. What the screen
// showed before moves to the history.
func TestStartAgent(t *testing.T) {
	for _, command := range [][]string{
		{"bash", "--norc", "--noprofile"},
		{"zsh", "-f"},
		{"fish", "--no-config", "--private"},
	} {
		for title, prepare := range map[string]func(*testing.T, shownShell){
			"an empty line":     func(*testing.T, shownShell) {},
			"a half-typed line": func(t *testing.T, s shownShell) { typeText(t, s.pane, "echo half") },
			"copy mode": func(t *testing.T, s shownShell) {
				typeText(t, s.pane, "echo half")
				runTmux(t, "copy-mode", "-t", s.pane)
			},
		} {
			t.Run(command[0]+" with "+title, func(t *testing.T) {
				limitWaits(t, 10*time.Second)
				shell := startShell(t, command...)
				runTmux(t, "send-keys", "-t", shell.pane, "echo earlier talk", "Enter")
				waitFor(t, "the earlier text", func() bool {
					return strings.Contains(screenText(t, shell.pane), "\nearlier talk")
				})
				awaitShell(t, shell.pane)
				prepare(t, shell)
				logged := captureLog(t)

				if err := shell.start("codex", startCommands(nil).of("codex")); err != nil {
					t.Errorf("error %v", err)
				}
				waitForAgent(t, shell.pane, "codex", 0)
				screen := screenText(t, shell.pane)
				requireInOrder(
					t, screen, "option --no-daemon\n", "option -c\n",
					`option tui.terminal_title=["activity","thread-name","project-name","thread-id"]`+"\n",
				)
				if strings.Count(screen, "option ") != 3 {
					t.Errorf("more options in %s", screen)
				}
				if strings.Contains(screen, "earlier") {
					t.Errorf("earlier text in %s", screen)
				}
				if history := runTmux(
					t,
					"capture-pane",
					"-p",
					"-S",
					"-",
					"-t",
					shell.pane,
				); !strings.Contains(
					history,
					"\nearlier talk",
				) {
					t.Errorf("no earlier text in the history %s", history)
				}
				if got := logged.String(); !strings.HasSuffix(got, "started codex in pane %0\n") ||
					strings.Contains(got, "daemon") {
					t.Errorf("logged %q", got)
				}
			})
		}
	}
}

// TestStartAfterUnfinishedKey drops a half-typed line also where the first Ctrl-C
// only ends what the shell does with it: a completion menu, a quoted key or a
// command of vi keys.
func TestStartAfterUnfinishedKey(t *testing.T) {
	for title, test := range map[string]struct {
		shell   []string
		setting string
		keys    []string
		shows   string
	}{
		"menu in zsh": {
			[]string{"zsh", "-f"},
			"autoload -U compinit; compinit -D -u; zstyle ':completion:*' menu select; touch part-a part-b",
			[]string{"Tab", "Tab"}, "echo half part-a",
		},
		"quoted key in bash": {[]string{"bash", "--noprofile", "--norc"}, "true", []string{"C-v"}, ""},
		"vi keys in bash":    {[]string{"bash", "--noprofile", "--norc"}, "set -o vi", []string{"Escape"}, ""},
	} {
		t.Run(title, func(t *testing.T) {
			limitWaits(t, 10*time.Second)
			shell := startShell(t, test.shell...)
			shell.directory = t.TempDir()
			runTmux(
				t, "send-keys", "-t", shell.pane,
				"cd '"+shell.directory+"'; "+test.setting+"; clear; echo ready", "Enter",
			)
			waitFor(t, "the setting", func() bool { return strings.HasPrefix(screenText(t, shell.pane), "ready\n") })
			shell = awaitShell(t, shell.pane)
			typeText(t, shell.pane, "echo half part-")
			runTmux(t, append([]string{"send-keys", "-t", shell.pane}, test.keys...)...)
			waitFor(t, test.shows, func() bool { return strings.Contains(screenText(t, shell.pane), test.shows) })
			captureLog(t)

			if err := shell.start("claude", "claude"); err != nil {
				t.Errorf("error %v", err)
			}
			waitForAgent(t, shell.pane, "claude", 0)
		})
	}
}

// TestStartWithOwnCommand types the user's command, which can be an alias of the
// shell or end with a semicolon, and says if no agent shows after it.
func TestStartWithOwnCommand(t *testing.T) {
	for command, want := range map[string]error{"agent": nil, "claude ;": nil, "echo no agent": notStarted} {
		t.Run(command, func(t *testing.T) {
			limitWaits(t, 10*time.Second)
			shell := startBash(t)
			runTmux(t, "send-keys", "-t", shell.pane, "alias agent=claude; echo ready", "Enter")
			waitFor(t, "the alias", func() bool { return strings.Contains(screenText(t, shell.pane), "\nready") })
			awaitShell(t, shell.pane)
			captureLog(t)
			if want != nil {
				startLimit = 200 * time.Millisecond
			}

			if err := shell.start("claude", startCommands{"claude": command}.of("claude")); !errors.Is(err, want) {
				t.Errorf("error %v, want %v", err, want)
			}
			if want == nil {
				waitForAgent(t, shell.pane, "claude", 0)
			}
		})
	}
}

// TestRefusedStart types nothing and presses no key if the shell is not idle any
// more or another one, is in another directory, or passes its input on.
func TestRefusedStart(t *testing.T) {
	run := func(t *testing.T, s *shownShell, command, program string) {
		runTmux(t, "send-keys", "-t", s.pane, command, "Enter")
		waitForAgent(t, s.pane, program, 0)
	}
	for title, test := range map[string]struct {
		change func(*testing.T, *shownShell)
		want   error
	}{
		"a command": {func(t *testing.T, s *shownShell) { run(t, s, "sleep 1000", "sleep") }, shellBusy},
		"an agent":  {func(t *testing.T, s *shownShell) { run(t, s, "claude", "claude") }, shellBusy},
		"read in the shell": {func(t *testing.T, s *shownShell) {
			runTmux(t, "send-keys", "-t", s.pane, "read answer", "Enter")
			waitFor(t, "read", func() bool { return isCanonical(t, findPane(t, s.pane)) })
		}, shellBusy},
		"a script that handles each key": {func(t *testing.T, s *shownShell) {
			runTmux(t, "send-keys", "-t", s.pane, "bash -c 'stty -icanon; echo ready; read -n 9; true'", "Enter")
			waitFor(t, "the script", func() bool {
				pane := findPane(t, s.pane)
				return strings.Contains(screenText(t, s.pane), "\nready") && !isCanonical(t, pane) &&
					foregroundOf(t, pane).pid != pane.pid
			})
		}, shellBusy},
		"another shell": {func(t *testing.T, s *shownShell) {
			s.process = findPane(t, splitWindow(t, s.pane, "env", "bash", "--noprofile", "--norc")).pid
		}, shellBusy},
		"a closed pane": {func(_ *testing.T, s *shownShell) { s.pane += "9" }, shellBusy},
		"another directory": {func(t *testing.T, s *shownShell) {
			runTmux(t, "send-keys", "-t", s.pane, "cd /", "Enter")
			waitFor(t, "the directory", func() bool { return findPane(t, s.pane).directory == "/" })
			typeText(t, s.pane, "echo half")
		}, otherDirectory},
		"synchronised panes": {func(t *testing.T, s *shownShell) {
			runTmux(t, "set-option", "-w", "-t", s.pane, "synchronize-panes", "on")
		}, synchronizedPane},
	} {
		t.Run(title, func(t *testing.T) {
			shell := startBash(t)
			shown := shell
			test.change(t, &shown)
			before, err := readScreen(shell.pane)
			if err != nil {
				t.Fatal(err)
			}
			program := foregroundOf(t, findPane(t, shell.pane))
			logged := captureLog(t)

			if err := shown.start("claude", "claude"); !errors.Is(err, test.want) {
				t.Errorf("error %v, want %v", err, test.want)
			}
			after, err := readScreen(shell.pane)
			if err != nil {
				t.Fatal(err)
			}
			if !after.looksLike(before) || foregroundOf(t, findPane(t, shell.pane)).pid != program.pid {
				t.Errorf("the screen was\n%s\nand is\n%s", before.joined, after.joined)
			}
			if logged.Len() > 0 {
				t.Errorf("logged %q", logged)
			}
		})
	}
}

// TestShellNotBack types no command if the shell runs something after Ctrl-C.
func TestShellNotBack(t *testing.T) {
	limitWaits(t, time.Second)
	shell := startBash(t)
	runTmux(t, "send-keys", "-t", shell.pane, "trap 'sleep 1000' INT; echo ready", "Enter")
	waitFor(t, "the trap", func() bool { return strings.Contains(screenText(t, shell.pane), "\nready") })
	awaitShell(t, shell.pane)

	if err := shell.start("claude", "claude"); !errors.Is(err, shellNotBack) {
		t.Errorf("error %v", err)
	}
	waitForAgent(t, shell.pane, "sleep", 0)
	if screen := screenText(t, shell.pane); strings.Contains(screen, "claude") {
		t.Errorf("typed into %s", screen)
	}
}

func isRunning(t *testing.T, pid int) bool {
	t.Helper()
	return slices.ContainsFunc(listProcesses(t), func(p process) bool { return p.pid == pid })
}

// TestCloseAgent ends an agent that a shell, a launcher or tmux started, and says
// if it still runs or if another process still has its conversation.
func TestCloseAgent(t *testing.T) {
	limitWaits(t, 10*time.Second)
	requireClosed := func(t *testing.T, agent shownAgent, want error) {
		t.Helper()
		logged := captureLog(t)
		if closed, err := agent.close(); !closed || !errors.Is(err, want) {
			t.Errorf("closed %t, error %v, want %v", closed, err, want)
		}
		if isRunning(t, agent.process) {
			t.Error("the agent still runs")
		}
		if want := "sent SIGTERM to the agent in pane " + agent.pane + "\n"; !strings.HasSuffix(logged.String(), want) {
			t.Errorf("logged %q", logged)
		}
	}

	for title, command := range map[string]string{
		"in a shell": "claude", "behind a launcher": `node "$(command -v codex)"`,
	} {
		t.Run(title, func(t *testing.T) {
			shell := startBash(t)
			runTmux(t, "send-keys", "-t", shell.pane, command, "Enter")
			var agent process
			waitFor(t, "the agent", func() bool {
				pane, err := livePane(shell.pane)
				agent = pane.foreground
				return err == nil && pane.showsAgent()
			})
			requireClosed(t, shownAgent{pane: shell.pane, process: agent.pid}, nil)
			awaitShell(t, shell.pane)
		})
	}

	t.Run("without a shell", func(t *testing.T) {
		p := startPrompt(t, "claude")
		other := splitWindow(t, p.pane, "env", "cat")
		requireClosed(t, p.shownAgent, nil)
		waitFor(
			t,
			"the end of the pane",
			func() bool { return runTmux(t, "list-panes", "-a", "-F", "#{pane_id}") == other },
		)
	})

	t.Run("in synchronised panes", func(t *testing.T) {
		p, other := startSynchronized(t)
		requireClosed(t, p.shownAgent, nil)
		runTmux(t, "set-option", "-w", "-t", other.pane, "synchronize-panes", "off")
		other.requireEvents(t)
	})

	t.Run("while the list fails", func(t *testing.T) {
		p := startPrompt(t, "claude")
		a := installAgents(t)
		p.showConversation(t, a, false)
		if err := os.Remove(a.list); err != nil {
			t.Fatal(err)
		}
		requireClosed(t, p.shownAgent, nil)
	})

	for title, want := range map[string]error{"Codex": nil, "Codex with its daemon": daemonRuns} {
		t.Run(title, func(t *testing.T) {
			p := startPrompt(t, "codex")
			a := installAgents(t)
			p.showConversation(t, a, true)
			p.session.ConfigDir = a.codex
			release := lockThread(t, a.codex, talk)
			if want == nil {
				release()
			}
			requireClosed(t, p.shownAgent, want)
		})
	}

	t.Run("Codex with a lock that goes a moment later", func(t *testing.T) {
		p := startPrompt(t, "codex")
		a := installAgents(t)
		p.showConversation(t, a, true)
		p.session.ConfigDir = a.codex
		limit := lockLimit
		lockLimit = 10 * time.Second
		t.Cleanup(func() { lockLimit = limit })
		time.AfterFunc(500*time.Millisecond, lockThread(t, a.codex, talk))
		requireClosed(t, p.shownAgent, nil)
	})

	t.Run("an agent that stays", func(t *testing.T) {
		p := startPrompt(t, "claude", "-stays")
		captureLog(t)
		closeLimit = 200 * time.Millisecond
		if closed, err := p.close(); closed || !errors.Is(err, stillRuns) {
			t.Errorf("closed %t, error %v", closed, err)
		}
		p.requireEvents(t)
	})
}

// TestRefusedClose sends no signal if the pane has another agent or conversation
// by now, also in synchronised panes. All processes in it belong to the test.
func TestRefusedClose(t *testing.T) {
	for title, test := range map[string]struct {
		agent  string
		change func(*testing.T, *promptPane, agents)
		want   error
	}{
		"another process": {"claude", func(t *testing.T, p *promptPane, _ agents) {
			other := findPane(t, splitWindow(t, p.pane, "env", "cat"))
			p.process, p.session = other.pid, Session{}
		}, otherAgent},
		"another conversation of Claude": {"claude", func(t *testing.T, p *promptPane, a agents) {
			writeSessionFile(t, a.list, claudeList(p.process, fresh, "idle"))
		}, otherConversation},
		"another conversation of Codex": {"codex", func(t *testing.T, p *promptPane, _ agents) {
			runTmux(t, "select-pane", "-t", p.pane, "-T", shortID(fresh))
		}, otherConversation},
	} {
		for _, synchronized := range []string{"off", "on"} {
			t.Run(title+" with synchronize-panes "+synchronized, func(t *testing.T) {
				p := startPrompt(t, test.agent)
				a := installAgents(t)
				p.showConversation(t, a, test.agent == "codex")
				shown := p
				test.change(t, &shown, a)
				runTmux(t, "set-option", "-w", "-t", p.pane, "synchronize-panes", synchronized)
				logged := captureLog(t)

				if closed, err := shown.close(); closed || !errors.Is(err, test.want) {
					t.Errorf("closed %t, error %v, want %v", closed, err, test.want)
				}
				if !isRunning(t, p.process) || !isRunning(t, shown.process) || logged.Len() > 0 {
					t.Errorf("a process has ended, or logged %q", logged)
				}
				p.requireEvents(t)
			})
		}
	}
}

// TestStartAndClosePage follows a pane from its idle shell to a new agent, whose
// screen shows until its conversation is known, and back to the shell.
func TestStartAndClosePage(t *testing.T) {
	limitWaits(t, 10*time.Second)
	shell := startBash(t)
	a := installAgents(t)
	captureLog(t)
	shared := &snapshots{}
	act := func(action string, process int, want string) {
		t.Helper()
		w := post(localWeb(shared, nil, nil, nil), "/panes/0/"+action, map[string][]string{
			"process": {strconv.Itoa(process)}, "directory": {shell.directory},
		})
		if got := strings.TrimSpace(w.Body.String()); got != want {
			t.Errorf("%s: %s, want %s", action, got, want)
		}
	}

	requireInOrder(
		t,
		openPane(t, shared, shell.pane),
		"<h2>Idle shell</h2>",
		fmt.Sprintf(`id="shell" name="process" value="%d"`, shell.process),
		`id="directory" name="directory" value="`+shell.directory+`"`,
		`hx-post="/panes/0/start/claude" hx-include="#shell, #directory"`,
		"Start Claude</button>",
		"Start Codex</button>",
	)
	act("start/claude", shell.process, `<p class="note" data-started hidden></p>`)
	runTmux(t, "rename-window", "-t", shell.pane, "parts")
	act("start/codex", shell.process, `<p class="note">`+string(shellBusy)+`</p>`)
	agent := waitForAgent(t, shell.pane, "claude", 0)

	expire(shared)
	page := openPane(t, shared, shell.pane)
	requireInOrder(
		t,
		page,
		`id="close"`,
		`id="screen"`,
		`id="digest"`,
		`id="question" hidden`,
		fmt.Sprintf(
			`name="process" value="%d"`,
			agent.pid,
		),
		"Close Claude?",
		"<b>parts</b>",
		"It may still be working.",
	)
	if strings.Contains(page, `id="shell"`) || strings.Contains(page, `id="waits"`) {
		t.Errorf("a shell or an agent that waits in %s", page)
	}

	writeSessionFile(t, a.list, claudeList(agent.pid, talk, "busy"))
	writeSessionFile(
		t,
		filepath.Join(a.claude, "projects", "parts", talk+".jsonl"),
		`{"type":"ai-title","aiTitle":"Sort <all> parts"}`+"\n",
	)
	expire(shared)
	requireInOrder(
		t, openPane(t, shared, shell.pane), `id="conversation-`+talk+`"`, `name="conversation" value="`+talk+`"`,
		"<b>Sort &lt;all&gt; parts</b>", "It is still working. You get the shell back. You can resume",
	)

	act("close", shell.process, `<p class="note">`+string(otherAgent)+`</p>`)
	act("close", agent.pid, `<p class="note" data-closed hidden></p>`)
	awaitShell(t, shell.pane)
	requireInOrder(t, openPane(t, shared, shell.pane), "<h2>Idle shell</h2>", `id="shell"`)
}

// TestCloseQuestion says what ends with an agent and whether it still works.
func TestCloseQuestion(t *testing.T) {
	const shell, agent = 10, 20
	for title, test := range map[string]struct {
		name    string
		pane    int
		session Session
		want    string
	}{
		"idle":    {"claude", shell, Session{Status: "idle"}, "You get the shell back."},
		"waiting": {"claude", shell, Session{Status: "waiting"}, "It waits for your answer. You get the shell back."},
		"unknown": {"claude", shell, Session{}, "It may still be working. You get the shell back."},
		"a background command": {
			"claude", shell, Session{Status: "shell"},
			"It still runs a command in the background. You get the shell back.",
		},
		"without a shell": {
			"claude", agent, Session{Status: "busy", Transcript: "talk"},
			"It is still working. This pane has no shell, so it can close too. " +
				"You can resume the conversation later.",
		},
		"Codex": {
			"codex", shell, Session{Status: "idle"},
			"Its other conversations can stop too, for example one that you left with /new. " +
				"If a daemon runs it, it may go on working in the background. You get the shell back.",
		},
		"Codex with a known conversation": {
			"codex", shell, Session{SessionID: talk, Status: "idle"},
			"Its other conversations can stop too, for example one that you left with /new. You get the shell back.",
		},
	} {
		foreground := process{pid: agent, name: test.name, foreground: true}
		pane := terminalPane{
			tmuxPane:   tmuxPane{pid: test.pane},
			processes:  []process{{pid: shell, name: "bash"}, foreground},
			foreground: foreground,
		}
		if got := newCloseQuestion(pane, test.session).Effect; got != test.want {
			t.Errorf("%s: %q, want %q", title, got, test.want)
		}
	}
}

// TestCloseWaitingCodex takes from the screen that Codex waits, as its transcript
// does not say so.
func TestCloseWaitingCodex(t *testing.T) {
	pane := startTmux(t, "env", filepath.Join(installStandIns(t), "bin", "codex"))
	waitForAgent(t, pane, "codex", 0)
	installAgents(t)
	writeScreen(t, pane, strings.ReplaceAll(permissionPrompt("codex", "make test", 0, 80, false), "\n", "\r\n"))
	requireInOrder(t, openPane(t, &snapshots{}, pane), `id="waits"`, "Close Codex?", "It waits for your answer.")
}

// TestStartButtons leaves out an agent whose program is missing, unless the user
// has set its command.
func TestStartButtons(t *testing.T) {
	missing := map[string]bool{"claude": true, "codex": true}
	for title, test := range map[string]struct {
		commands startCommands
		missing  map[string]bool
		want     []string
	}{
		"both":               {nil, nil, []string{"claude", "codex"}},
		"neither":            {startCommands{"claude": "", "codex": ""}, missing, nil},
		"only its command":   {startCommands{"codex": "agent"}, missing, []string{"codex"}},
		"only Claude's file": {nil, map[string]bool{"codex": true}, []string{"claude"}},
	} {
		windows := []tmuxWindow{{panes: []tmuxPane{{id: "%0", pid: 1}}}}
		shared := &snapshots{last: snapshot{tmux: []tmuxSession{{windows: windows}}, missing: test.missing}}
		hold(shared)
		w := httptest.NewRecorder()
		localWeb(
			shared,
			test.commands,
			nil,
			nil,
		).ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/panes/0", nil))

		var got []string
		for _, match := range regexp.MustCompile(`hx-post="/panes/0/start/(\w+)"`).FindAllStringSubmatch(w.Body.String(), -1) {
			got = append(got, match[1])
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: %q, want %q", title, got, test.want)
		}
	}
}
