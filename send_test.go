package main

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// captureLog returns what the test logs from now on.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

// waitLongForPrompt gives a prompt that has to arrive more time than the page
// does, as a busy machine can need it.
func waitLongForPrompt(t *testing.T) {
	t.Helper()
	enter, prompt := enterLimit, promptLimit
	enterLimit, promptLimit = 10*time.Second, 10*time.Second
	t.Cleanup(func() { enterLimit, promptLimit = enter, prompt })
}

// promptPane is a pane with a stand-in that shows a prompt.
type promptPane struct {
	shownAgent
	record string
}

// startPrompt starts the stand-in for an agent in a tmux server of its own, with
// a buffer of the user in it. The flags are those of runPrompt.
func startPrompt(t *testing.T, name string, flags ...string) promptPane {
	t.Helper()
	bin := filepath.Join(installStandIns(t), "bin", name)
	record := filepath.Join(t.TempDir(), "record")
	command := append([]string{"env", bin, "prompt", "-record", record}, flags...)
	pane := startTmux(t, command...)
	runTmux(t, "set-buffer", "-b", "mine", "a buffer of the user")
	return awaitPromptPane(t, name, pane, record)
}

func awaitPromptPane(t *testing.T, name, pane, record string) promptPane {
	t.Helper()
	agent := waitForAgent(t, pane, name, 0)
	waitFor(t, "the screen of the agent", func() bool {
		screen, err := capturePane(pane)
		return err == nil && (strings.Contains(screen, "? for shortcuts") || strings.Contains(screen, "1. Yes"))
	})
	return promptPane{shownAgent{pane: pane, process: agent.pid}, record}
}

// requireEvents presses x and checks that the stand-in got only the events before
// it, so that none of them can still be on its way. The user's buffer is the only
// one left.
func (p promptPane) requireEvents(t *testing.T, want ...string) {
	t.Helper()
	runTmux(t, "send-keys", "-t", p.pane, "x")
	want = append(want, `keys "x"`)
	var got []string
	waitFor(t, "a key in the record", func() bool {
		data, err := os.ReadFile(p.record)
		if err != nil {
			t.Fatal(err)
		}
		got = strings.Split(strings.TrimSpace(string(data)), "\n")
		return got[len(got)-1] == `keys "x"`
	})
	if !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
	requireOwnBuffer(t)
}

func requireOwnBuffer(t *testing.T) {
	t.Helper()
	if got := runTmux(
		t,
		"list-buffers",
		"-F",
		"#{buffer_name}: #{buffer_sample}",
	); got != "mine: a buffer of the user" {
		t.Errorf("buffers %q", got)
	}
}

// showConversation gives the agent the conversation "talk", as its page knows it.
func (p *promptPane) showConversation(t *testing.T, a agents, codex bool) {
	t.Helper()
	p.session = Session{SessionID: talk, Codex: codex, ConfigDir: a.claude}
	if codex {
		runTmux(t, "select-pane", "-t", p.pane, "-T", shortID(talk))
		return
	}
	writeSessionFile(t, a.list, claudeList(p.process, talk, "idle"))
}

// changeOnCall runs a shell command during one of the calls that list the sessions
// of Claude Code, counted from 1, before the call answers.
func (a agents) changeOnCall(t *testing.T, call int, command string) {
	t.Helper()
	path := os.Getenv("PATH")
	installClaude(t, fmt.Sprintf(
		"echo called >> '%s'\nif [ $(wc -l < '%s') -eq %d ]; then %s; fi\ncat '%s'",
		a.calls,
		a.calls,
		call,
		command,
		a.list,
	))
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+path)
}

func claudeList(process int, session, status string) string {
	return fmt.Sprintf(`[{"pid":%d,"sessionId":%q,"kind":"interactive","status":%q}]`, process, session, status)
}

// TestSendPrompt sends a prompt as one message with its line breaks, and presses
// Enter once it shows: to both agents, in copy mode, while output streams, and to
// a program without bracketed paste.
func TestSendPrompt(t *testing.T) {
	waitLongForPrompt(t)
	const text = "  Sort the parts:\n- by size\r\n- by weight\x1b[201~\n"
	const clean = "  Sort the parts:\n- by size\n- by weight[201~"
	for title, test := range map[string]struct {
		agent    string
		flags    []string
		copyMode bool
	}{
		"Claude Code":             {"claude", nil, false},
		"Codex":                   {"codex", nil, false},
		"copy mode":               {"claude", nil, true},
		"streaming output":        {"codex", []string{"-streams"}, false},
		"without bracketed paste": {"claude", []string{"-plain"}, false},
	} {
		t.Run(title, func(t *testing.T) {
			p := startPrompt(t, test.agent, test.flags...)
			p.showConversation(t, installAgents(t), test.agent == "codex")
			if test.copyMode {
				runTmux(t, "copy-mode", "-t", p.pane)
			}
			logged := captureLog(t)

			if arrived, err := p.sendPrompt(text); err != nil || !arrived {
				t.Errorf("arrived %t, error %v", arrived, err)
			}
			if test.flags != nil && test.flags[0] == "-plain" {
				runTmux(t, "send-keys", "-t", p.pane, "Escape")
				waitFor(t, "the message", func() bool {
					data, err := os.ReadFile(p.record)
					return err == nil && strings.HasSuffix(string(data), "escape \"\"\n")
				})
				data, _ := os.ReadFile(p.record)
				want := fmt.Sprintf("paste %q\nenter %q\nescape \"\"\n", clean+" ", clean)
				if string(data) != want {
					t.Errorf("events %s, want %s", data, want)
				}
				requireOwnBuffer(t)
			} else {
				p.requireEvents(t, fmt.Sprintf("paste %q", clean+" "), fmt.Sprintf("enter %q", clean))
			}
			if want := "sent a prompt to pane %0\n"; !strings.HasSuffix(logged.String(), want) ||
				strings.Contains(logged.String(), "parts") {
				t.Errorf("logged %q, want only %q", logged, want)
			}
		})
	}
}

// TestRefusedPrompt pastes nothing if the prompt has a draft, a dialog has its
// place, the agent waits or is another one by now, or the pane passes its input on.
func TestRefusedPrompt(t *testing.T) {
	for title, test := range map[string]struct {
		agent  string
		flags  []string
		change func(*testing.T, *promptPane, agents)
		want   error
	}{
		"a draft while output streams":  {"claude", []string{"-draft", "Sort", "-streams"}, nil, promptInUse},
		"a draft in Codex":              {"codex", []string{"-draft", "Sort"}, nil, promptInUse},
		"a permission prompt of Claude": {"claude", []string{"-dialog"}, nil, noPrompt},
		"an approval of Codex":          {"codex", []string{"-dialog"}, nil, agentWaits},
		"a question in Claude's list": {"claude", nil, func(t *testing.T, p *promptPane, a agents) {
			writeSessionFile(t, a.list, claudeList(p.process, talk, "waiting"))
		}, agentWaits},
		"another conversation of Claude": {"claude", nil, func(t *testing.T, p *promptPane, a agents) {
			writeSessionFile(t, a.list, claudeList(p.process, fresh, "idle"))
		}, otherConversation},
		"another conversation of Claude, opened meanwhile": {"claude", nil, func(t *testing.T, _ *promptPane, a agents) {
			a.changeOnCall(t, 2, "sed -i.old s/"+talk+"/"+fresh+"/ '"+a.list+"'")
		}, otherConversation},
		"another conversation of Codex": {"codex", nil, func(t *testing.T, p *promptPane, _ agents) {
			runTmux(t, "select-pane", "-t", p.pane, "-T", shortID(fresh))
		}, otherConversation},
		"another process": {"claude", nil, func(_ *testing.T, p *promptPane, _ agents) {
			p.process++
			p.session = Session{}
		}, otherAgent},
		"a closed pane": {"claude", nil, func(_ *testing.T, p *promptPane, _ agents) { p.pane += "9" }, otherAgent},
	} {
		t.Run(title, func(t *testing.T) {
			p := startPrompt(t, test.agent, test.flags...)
			a := installAgents(t)
			p.showConversation(t, a, test.agent == "codex")
			shown := p
			if test.change != nil {
				test.change(t, &shown, a)
			}

			if arrived, err := shown.sendPrompt("Sort the parts"); arrived || !errors.Is(err, test.want) {
				t.Errorf("arrived %t, error %v, want %v", arrived, err, test.want)
			}
			p.requireEvents(t)
		})
	}

	t.Run("nothing to send", func(t *testing.T) {
		if arrived, err := (shownAgent{}).sendPrompt(" \n\x1b"); arrived || !errors.Is(err, emptyPrompt) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
	})

	t.Run("synchronised panes", func(t *testing.T) {
		p := startPrompt(t, "claude")
		record := filepath.Join(t.TempDir(), "record")
		bin := filepath.Join(installStandIns(t), "bin", "claude")
		other := awaitPromptPane(t, "claude", splitWindow(t, p.pane, "env", bin, "prompt", "-record", record), record)
		runTmux(t, "set-option", "-w", "-t", p.pane, "synchronize-panes", "on")

		if arrived, err := p.sendPrompt("Sort"); arrived || !errors.Is(err, synchronizedPane) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		if err := p.stop(); !errors.Is(err, synchronizedPane) {
			t.Errorf("stop: error %v", err)
		}
		runTmux(t, "set-option", "-w", "-t", p.pane, "synchronize-panes", "off")
		p.requireEvents(t)
		other.requireEvents(t)
	})

	t.Run("a draft started meanwhile", func(t *testing.T) {
		p := startPrompt(t, "claude", "-plain")
		a := installAgents(t)
		p.showConversation(t, a, false)
		a.changeOnCall(
			t,
			2,
			"tmux send-keys -t %0 -l Tidy; until tmux capture-pane -p -t %0 | grep Tidy; do sleep 0.01; done >&2",
		)
		if arrived, err := p.sendPrompt("Sort"); arrived || !errors.Is(err, promptInUse) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		if data, err := os.ReadFile(p.record); err != nil || string(data) != "paste \"Tidy\"\n" {
			t.Errorf("events %s, error %v", data, err)
		}
		requireOwnBuffer(t)
	})

	t.Run("a list that fails", func(t *testing.T) {
		p := startPrompt(t, "claude")
		a := installAgents(t)
		p.showConversation(t, a, false)
		if err := os.Remove(a.list); err != nil {
			t.Fatal(err)
		}
		if arrived, err := p.sendPrompt("Sort"); arrived || err == nil || errors.As(err, new(refusal)) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t)
	})
}

// TestPromptWithoutEnter presses no Enter if the pasted text does not show in
// time, or a dialog or another conversation takes its place meanwhile.
func TestPromptWithoutEnter(t *testing.T) {
	for title, test := range map[string]struct {
		agent   string
		onPaste string
		// then is a command that the agent runs before it shows the text.
		then    string
		want    error
		arrived bool
	}{
		"a paste that is ignored":        {"claude", "swallow", "", notArrived, false},
		"another text":                   {"claude", "hide", "", notArrived, false},
		"a text that shows late":         {"codex", "late", "", notArrived, false},
		"a permission prompt of Claude":  {"claude", "dialog", "", notArrived, false},
		"an approval of Codex":           {"codex", "dialog", "", notArrived, false},
		"another conversation of Claude": {"claude", "", "mv other.json list.json", agentChanged, false},
		"another conversation of Codex":  {"codex", "", "tmux select-pane -T " + shortID(fresh), agentChanged, false},
		"a list that fails":              {"claude", "", "rm list.json", notEntered, true},
		"a question in Claude's list":    {"claude", "", "sed -i.old s/idle/waiting/ list.json", notEntered, true},
	} {
		t.Run(title, func(t *testing.T) {
			if test.want != notArrived {
				waitLongForPrompt(t)
			}
			dir := t.TempDir()
			p := startPrompt(t, test.agent, "-on-paste", test.onPaste, "-then", test.then, "-directory", dir)
			a := installAgents(t)
			p.showConversation(t, a, test.agent == "codex")
			list := filepath.Join(dir, "list.json")
			if err := os.Rename(a.list, list); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(list, a.list); err != nil {
				t.Fatal(err)
			}
			writeSessionFile(t, filepath.Join(dir, "other.json"), claudeList(p.process, fresh, "idle"))
			logged := captureLog(t)

			if arrived, err := p.sendPrompt("Sort the parts"); arrived != test.arrived || !errors.Is(err, test.want) {
				t.Errorf("arrived %t, error %v, want %t, %v", arrived, err, test.arrived, test.want)
			}
			p.requireEvents(t, `paste "Sort the parts "`)
			if want := "pasted a prompt into pane %0 without Enter\n"; !strings.HasSuffix(logged.String(), want) {
				t.Errorf("logged %q, want %q", logged, want)
			}
		})
	}
}

// TestClearedPrompt presses no Enter if the text was seen but is gone again, and
// lets the browser keep it.
func TestClearedPrompt(t *testing.T) {
	p := startPrompt(t, "claude")
	a := installAgents(t)
	p.showConversation(t, a, false)
	a.changeOnCall(
		t,
		3,
		"tmux send-keys -t %0 C-u; while tmux capture-pane -p -t %0 | grep Sort; do sleep 0.01; done >&2",
	)
	captureLog(t)

	if arrived, err := p.sendPrompt("Sort"); arrived || !errors.Is(err, notArrived) {
		t.Errorf("arrived %t, error %v", arrived, err)
	}
	p.requireEvents(t, `paste "Sort "`, `clear "Sort"`)
}

// TestAgentEndsAfterPaste gives the shell that comes back no Enter.
func TestAgentEndsAfterPaste(t *testing.T) {
	requireProgram(t, "bash")
	t.Setenv("PS1", "ready> ")
	claude := filepath.Join(installStandIns(t), "bin", "claude")
	record := filepath.Join(t.TempDir(), "record")
	pane := startTmux(t, "env", "bash", "--noprofile", "--norc")
	runTmux(t, "set-buffer", "-b", "mine", "a buffer of the user")
	runTmux(t, "send-keys", "-t", pane, "'"+claude+"' prompt -on-paste exit -record '"+record+"'", "Enter")
	p := awaitPromptPane(t, "claude", pane, record)
	captureLog(t)

	if arrived, err := p.sendPrompt("Sort"); arrived || !errors.Is(err, notArrived) && !errors.Is(err, agentChanged) {
		t.Errorf("arrived %t, error %v", arrived, err)
	}
	runTmux(t, "send-keys", "-t", pane, "x")
	var screen string
	waitFor(t, "a key at the prompt", func() bool {
		screen, _ = capturePane(pane)
		return strings.Contains(screen, "ready> x")
	})
	if strings.Count(screen, "ready>") != 1 {
		t.Errorf("the shell got more than the key: %s", screen)
	}
	requireOwnBuffer(t)
}

// TestFailedPaste leaves no text in a buffer, which every program of the user
// could read.
func TestFailedPaste(t *testing.T) {
	startTmux(t, "cat")
	runTmux(t, "set-buffer", "-b", "mine", "a buffer of the user")
	logged := captureLog(t)
	if err := pasteText("%99", "Sort the parts"); err == nil || strings.Contains(err.Error(), "parts") {
		t.Errorf("error %v", err)
	}
	requireOwnBuffer(t)

	// Without a server, there is no buffer either.
	runTmux(t, "kill-server")
	if err := pasteText("%0", "Sort the parts"); err == nil {
		t.Error("no error without a server")
	}
	if logged.Len() > 0 {
		t.Errorf("logged %q, want nothing", logged)
	}
}

// TestStop presses Escape in an agent whatever it does, also in copy mode and
// while its list fails, but not in another one or in another conversation.
func TestStop(t *testing.T) {
	for title, test := range map[string]struct {
		agent  string
		flags  []string
		change func(*testing.T, *promptPane, agents)
		want   error
	}{
		"streaming output":     {"claude", []string{"-streams"}, nil, nil},
		"Codex":                {"codex", []string{"-streams"}, nil, nil},
		"a dialog":             {"codex", []string{"-dialog"}, nil, nil},
		"a prompt with a text": {"claude", []string{"-draft", "Sort"}, nil, nil},
		"copy mode": {"claude", nil, func(t *testing.T, p *promptPane, _ agents) {
			runTmux(t, "copy-mode", "-t", p.pane)
		}, nil},
		"a list that fails": {"claude", nil, func(t *testing.T, _ *promptPane, a agents) {
			if err := os.Remove(a.list); err != nil {
				t.Fatal(err)
			}
		}, nil},
		"another conversation of Claude": {"claude", nil, func(t *testing.T, p *promptPane, a agents) {
			writeSessionFile(t, a.list, claudeList(p.process, fresh, "idle"))
		}, otherConversation},
		"another conversation of Codex": {"codex", nil, func(t *testing.T, p *promptPane, _ agents) {
			runTmux(t, "select-pane", "-t", p.pane, "-T", shortID(fresh))
		}, otherConversation},
		"another process": {"codex", nil, func(_ *testing.T, p *promptPane, _ agents) { p.process++ }, otherAgent},
	} {
		t.Run(title, func(t *testing.T) {
			p := startPrompt(t, test.agent, test.flags...)
			a := installAgents(t)
			p.showConversation(t, a, test.agent == "codex")
			shown := p
			if test.change != nil {
				test.change(t, &shown, a)
			}
			logged := captureLog(t)

			if err := shown.stop(); !errors.Is(err, test.want) {
				t.Errorf("error %v, want %v", err, test.want)
			}
			var events []string
			var log string
			if test.want == nil {
				events = []string{`escape ""`}
				log = "pressed Escape in pane %0\n"
				// Right after Escape, the key of the check would look like Alt.
				waitFor(t, "Escape", func() bool {
					data, err := os.ReadFile(p.record)
					return err == nil && len(data) > 0
				})
			}
			p.requireEvents(t, events...)
			if !strings.HasSuffix(logged.String(), log) || log == "" && logged.Len() > 0 {
				t.Errorf("logged %q, want %q", logged, log)
			}
		})
	}
}

// post sends a form to the local web mode.
func post(shared *snapshots, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	localWeb(shared).ServeHTTP(w, r)
	return w
}

// TestActionsPage sends a prompt and stops the agent with what its page has:
// the process and the conversation. The answer says if the browser still has to
// keep the text, and if the page shows the screen now.
func TestActionsPage(t *testing.T) {
	waitLongForPrompt(t)
	p := startPrompt(t, "claude")
	a := installAgents(t)
	p.showConversation(t, a, false)
	logged := captureLog(t)
	shared := &snapshots{}

	process := strconv.Itoa(p.process)
	for _, view := range []string{"", "?view=screen"} {
		requireInOrder(
			t,
			get(shared, "/panes/0"+view).Body.String(),
			`id="process" form="send" name="process" value="`+process+`"`,
			`id="conversation" form="send" name="conversation" value="`+talk+`"`,
			`method="post" action="/panes/0/prompt" hx-post="/panes/0/prompt"`,
			`hx-post="/panes/0/stop"`,
		)
	}

	require := func(action, conversation, text, want string) {
		t.Helper()
		w := post(shared, "/panes/0/"+action, url.Values{
			"process": {process}, "conversation": {conversation}, "text": {text},
		})
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
			t.Errorf("%s of %q: status %d, %s, want %s", action, conversation, w.Code, w.Body, want)
		}
	}
	require("prompt", talk, "Sort <all>", `<p class="note" data-arrived hidden></p>`)
	waitFor(t, "an empty prompt", func() bool {
		screen, err := readScreen(p.pane)
		box, found := findPrompt("claude", screen)
		return err == nil && found && box.empty
	})
	require("prompt", "", "Now the rest", `<p class="note" data-arrived hidden></p>`)
	require("prompt", fresh, "Sort", `<p class="note">`+string(otherConversation)+`</p>`)
	require("stop", fresh, "", `<p class="note">`+string(otherConversation)+`</p>`)
	require("prompt", talk, " ", `<p class="note">`+string(emptyPrompt)+`</p>`)
	if strings.Contains(logged.String(), "Sort") {
		t.Errorf("a text in the log: %s", logged)
	}

	list := claudeList(p.process, talk, "waiting")
	writeSessionFile(t, a.list, list)
	require("prompt", talk, "Sort", `<p class="note" data-shows-screen>`+string(agentWaits)+`</p>`)
	expire(shared)
	requireInOrder(t, openPane(t, shared, p.pane), `id="process"`, `id="waits"`)

	require("stop", talk, "", `<p class="note" data-shows-screen hidden></p>`)
	waitFor(t, "Escape", func() bool {
		data, err := os.ReadFile(p.record)
		return err == nil && strings.Contains(string(data), "escape")
	})
	p.requireEvents(
		t, `paste "Sort <all> "`, `enter "Sort <all>"`, `paste "Now the rest "`, `enter "Now the rest"`, `escape ""`,
	)

	if err := os.Remove(a.list); err != nil {
		t.Fatal(err)
	}
	hold(shared)
	require("prompt", talk, "Sort", `<p class="note" data-shows-screen>`+
		`Something went wrong. Check the screen before you try again.</p>`)
	requireInOrder(t, logged.String(), "claude agents --json")

	// The page can be older than the agent.
	delete(shared.last.shown, p.pane)
	require("stop", talk, "", `<p class="note">`+string(otherConversation)+`</p>`)
	process = "1"
	require("stop", talk, "", `<p class="note">`+string(otherAgent)+`</p>`)
	if w := post(shared, "/panes/0/stop", nil); w.Code != http.StatusBadRequest {
		t.Errorf("without a process: status %d", w.Code)
	}
}
