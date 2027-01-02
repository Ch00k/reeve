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
	"os/exec"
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

// holdKeys keeps a key pending for longer than a test takes on a busy machine.
func holdKeys(t *testing.T) {
	t.Helper()
	limit := keyPending
	keyPending = time.Minute
	t.Cleanup(func() { keyPending = limit })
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
		return err == nil && (strings.Contains(screen, "? for shortcuts") || strings.Contains(screen, "1. Yes") ||
			strings.Contains(screen, "Which size?"))
	})
	return promptPane{shownAgent{pane: pane, process: agent.pid, pending: &pendingKey{}}, record}
}

// startSynchronized starts two agents in panes that share their input.
func startSynchronized(t *testing.T) (p, other promptPane) {
	t.Helper()
	p = startPrompt(t, "claude")
	record := filepath.Join(t.TempDir(), "record")
	bin := filepath.Join(installStandIns(t), "bin", "claude")
	other = awaitPromptPane(t, "claude", splitWindow(t, p.pane, "env", bin, "prompt", "-record", record), record)
	runTmux(t, "set-option", "-w", "-t", p.pane, "synchronize-panes", "on")
	return p, other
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

// hidePasteFlag gives the test a tmux that does not know whether a program asks
// for bracketed paste, as before tmux 3.7.
func hidePasteFlag(t *testing.T) {
	t.Helper()
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
for arg; do
	shift
	set -- "$@" "$(printf '%%s' "$arg" | sed s/bracket_paste_flag/unknown_flag/g)"
done
exec '%s' "$@"
`, tmux)
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// requirePasteFlag skips a test that needs a tmux from 3.7 on.
func (p promptPane) requirePasteFlag(t *testing.T) {
	t.Helper()
	known, err := canPasteBracketed(p.pane)
	if err != nil {
		t.Fatal(err)
	}
	if !known {
		t.Skip("this tmux does not know whether a program asks for bracketed paste")
	}
}

// stopMarkingPastes turns off bracketed paste, as the agent does when it ends.
func (p promptPane) stopMarkingPastes(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(findPane(t, p.pane).terminal, []byte("\x1b[?2004l"), 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the end of bracketed paste", func() bool {
		return runTmux(t, "display-message", "-p", "-t", p.pane, pasteFlag) == "0"
	})
}

// digest returns what the page sends along with Enter.
func (p promptPane) digest(t *testing.T, agent string) string {
	t.Helper()
	screen, err := readScreen(p.pane)
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := enterDigest(agent, screen)
	return digest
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
// Enter once it shows: to both agents, in copy mode, while output streams, and,
// where tmux can't tell, to a program without bracketed paste.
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
			isPlain := slices.Contains(test.flags, "-plain")
			if isPlain {
				hidePasteFlag(t)
			}
			if test.copyMode {
				runTmux(t, "copy-mode", "-t", p.pane)
			}
			logged := captureLog(t)

			if arrived, err := p.sendPrompt(text); err != nil || !arrived {
				t.Errorf("arrived %t, error %v", arrived, err)
			}
			if isPlain {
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

// TestRefusedPrompt pastes nothing if a dialog has the place of the prompt, the
// agent waits or is another one by now, or the pane passes its input on.
func TestRefusedPrompt(t *testing.T) {
	for title, test := range map[string]struct {
		agent  string
		flags  []string
		change func(*testing.T, *promptPane, agents)
		want   error
	}{
		"a draft with the cursor in it": {"claude", []string{"-draft", "Sort", "-after", " by size"}, nil, promptInUse},
		"a permission prompt of Claude": {"claude", []string{"-dialog"}, nil, agentWaits},
		"another question of Claude":    {"claude", []string{"-dialog", "-unknown"}, nil, noPrompt},
		"an approval of Codex":          {"codex", []string{"-dialog"}, nil, agentWaits},
		"a subagent of Codex":           {"codex", []string{"-subagent"}, nil, noInput},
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
		p, other := startSynchronized(t)
		if arrived, err := p.sendPrompt("Sort"); arrived || !errors.Is(err, synchronizedPane) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		if err := p.pressOther("Escape"); !errors.Is(err, synchronizedPane) {
			t.Errorf("stop: error %v", err)
		}
		runTmux(t, "set-option", "-w", "-t", p.pane, "synchronize-panes", "off")
		p.requireEvents(t)
		other.requireEvents(t)
	})

	t.Run("a program that stopped to mark pastes", func(t *testing.T) {
		p := startPrompt(t, "claude")
		p.requirePasteFlag(t)
		p.stopMarkingPastes(t)
		if can, err := canPasteBracketed(p.pane); can || err != nil {
			t.Errorf("can paste: %t, error %v", can, err)
		}
		if arrived, err := p.sendPrompt("Sort\nthe parts"); arrived || !errors.Is(err, noBracketedPaste) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t)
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

// clearPrompt is a command that empties the prompt once it shows a pasted "Tidy".
const clearPrompt = "until tmux capture-pane -p -t %0 | grep Tidy; do sleep 0.01; done >&2; " +
	"tmux send-keys -t %0 C-u; while tmux capture-pane -p -t %0 | grep Tidy; do sleep 0.01; done >&2"

// TestPromptWithDraft pastes after the text that the prompt has already, and
// presses no Enter, also while output streams. Enter on the page then sends both.
func TestPromptWithDraft(t *testing.T) {
	waitLongForPrompt(t)
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			p := startPrompt(t, agent, "-draft", "Sort", "-streams")
			p.showConversation(t, installAgents(t), agent == "codex")
			logged := captureLog(t)

			if arrived, err := p.sendPrompt("the parts"); !arrived || !errors.Is(err, besideDraft) {
				t.Errorf("arrived %t, error %v", arrived, err)
			}
			if err := p.pressEnter(p.digest(t, agent), false); err != nil {
				t.Errorf("Enter: %v", err)
			}
			p.requireEvents(t, `paste "\nthe parts "`, `enter "Sort\nthe parts"`)
			want := "pasted a prompt into pane %0 without Enter\n"
			if text := logged.String(); !strings.Contains(text, want) ||
				!strings.HasSuffix(text, "pressed Enter in pane %0\n") || strings.Contains(text, "parts") {
				t.Errorf("logged %q", text)
			}
		})
	}

	t.Run("a paste that is ignored", func(t *testing.T) {
		previous := enterLimit
		t.Cleanup(func() { enterLimit = previous })
		enterLimit = 100 * time.Millisecond
		p := startPrompt(t, "claude", "-draft", "Sort", "-on-paste", "swallow")
		captureLog(t)
		if arrived, err := p.sendPrompt("Sort"); arrived || !errors.Is(err, notArrived) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t, `paste "\nSort "`)
	})

	t.Run("another conversation, opened meanwhile", func(t *testing.T) {
		p := startPrompt(t, "claude", "-draft", "Sort")
		a := installAgents(t)
		p.showConversation(t, a, false)
		a.changeOnCall(t, 3, "sed -i.old s/"+talk+"/"+fresh+"/ '"+a.list+"'")
		captureLog(t)
		if arrived, err := p.sendPrompt("Tidy"); arrived || !errors.Is(err, agentChanged) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t, `paste "\nTidy "`)
	})

	t.Run("a prompt cleared meanwhile", func(t *testing.T) {
		p := startPrompt(t, "claude", "-draft", "Sort")
		a := installAgents(t)
		p.showConversation(t, a, false)
		a.changeOnCall(t, 3, clearPrompt)
		captureLog(t)
		previous := promptLimit
		t.Cleanup(func() { promptLimit = previous })
		promptLimit = 200 * time.Millisecond
		if arrived, err := p.sendPrompt("Tidy"); arrived || !errors.Is(err, notArrived) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t, `paste "\nTidy "`, `clear "Sort\nTidy"`)
	})

	t.Run("a draft started meanwhile", func(t *testing.T) {
		p := startPrompt(t, "claude")
		a := installAgents(t)
		p.showConversation(t, a, false)
		a.changeOnCall(
			t,
			2,
			"tmux set-buffer -b desk Tidy \\; paste-buffer -d -p -b desk -t %0; until tmux capture-pane -p -t %0 | grep Tidy; do sleep 0.01; done >&2",
		)
		captureLog(t)
		if arrived, err := p.sendPrompt("Sort"); !arrived || !errors.Is(err, besideDraft) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t, `paste "Tidy"`, `paste "\nSort "`)
	})
}

// TestPasteAnyway pastes where no prompt is recognised, without Enter, and only if
// tmux knows that the program marks a paste and the agent does not wait.
func TestPasteAnyway(t *testing.T) {
	for title, test := range map[string]struct {
		agent   string
		flags   []string
		change  func(*testing.T, *promptPane, agents)
		want    error
		arrived bool
		events  []string
	}{
		"a form": {"claude", []string{"-form"}, nil, pastedAnyway, true, []string{`paste "Sort\nthe parts "`}},
		"a form of Codex while output streams": {
			"codex", []string{"-form", "-streams"}, nil, pastedAnyway, true, []string{`paste "Sort\nthe parts "`},
		},
		"copy mode": {"claude", []string{"-form"}, func(t *testing.T, p *promptPane, _ agents) {
			runTmux(t, "copy-mode", "-t", p.pane)
		}, pastedAnyway, true, []string{`paste "Sort\nthe parts "`}},
		"a form that has the same text already": {
			"claude", []string{"-form", "-draft", "Sort\nthe parts", "-on-paste", "swallow"},
			nil, pastedUnseen, false, []string{`paste "Sort\nthe parts "`},
		},
		"a dialog that takes no text": {
			"claude", []string{"-dialog", "-unknown"}, nil, pastedUnseen, false, []string{`paste "Sort\nthe parts "`},
		},
		"a program that stopped to mark pastes": {"claude", []string{"-form"}, func(t *testing.T, p *promptPane, _ agents) {
			p.stopMarkingPastes(t)
		}, noBracketedPaste, false, nil},
		"a known prompt":       {"claude", nil, nil, promptKnown, false, nil},
		"an approval of Codex": {"codex", []string{"-dialog"}, nil, agentWaits, false, nil},
		"a subagent of Codex":  {"codex", []string{"-subagent", "-draft", "Tidy"}, nil, noInput, false, nil},
		"another conversation, opened meanwhile": {"claude", []string{"-form"}, func(t *testing.T, _ *promptPane, a agents) {
			a.changeOnCall(t, 2, "sed -i.old s/"+talk+"/"+fresh+"/ '"+a.list+"'")
		}, agentChanged, false, []string{`paste "Sort\nthe parts "`}},
		"a question in Claude's list": {"claude", []string{"-form"}, func(t *testing.T, p *promptPane, a agents) {
			writeSessionFile(t, a.list, claudeList(p.process, talk, "waiting"))
		}, agentWaits, false, nil},
		"another process": {"claude", []string{"-form"}, func(_ *testing.T, p *promptPane, _ agents) {
			p.process++
			p.session = Session{}
		}, otherAgent, false, nil},
	} {
		t.Run(title, func(t *testing.T) {
			if test.arrived {
				waitLongForPrompt(t)
			}
			p := startPrompt(t, test.agent, test.flags...)
			p.requirePasteFlag(t)
			a := installAgents(t)
			p.showConversation(t, a, test.agent == "codex")
			shown := p
			if test.change != nil {
				test.change(t, &shown, a)
			}
			logged := captureLog(t)

			arrived, err := shown.pasteAnyway("Sort\nthe parts")
			if arrived != test.arrived || !errors.Is(err, test.want) {
				t.Errorf("arrived %t, error %v, want %t, %v", arrived, err, test.arrived, test.want)
			}
			p.requireEvents(t, test.events...)
			if test.events != nil != (logged.String() != "") || strings.Contains(logged.String(), "parts") {
				t.Errorf("logged %q", logged)
			}
		})
	}

	t.Run("a text cleared meanwhile", func(t *testing.T) {
		p := startPrompt(t, "claude", "-form")
		p.requirePasteFlag(t)
		a := installAgents(t)
		p.showConversation(t, a, false)
		a.changeOnCall(t, 2, clearPrompt)
		captureLog(t)
		if arrived, err := p.pasteAnyway("Tidy"); arrived || !errors.Is(err, pastedUnseen) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t, `paste "Tidy "`, `clear "Tidy"`)
	})

	t.Run("a tmux that can't tell", func(t *testing.T) {
		p := startPrompt(t, "claude", "-form")
		hidePasteFlag(t)
		if known, err := canPasteBracketed(p.pane); known || err != nil {
			t.Errorf("can tell: %t, error %v", known, err)
		}
		if arrived, err := p.pasteAnyway("Sort"); arrived || !errors.Is(err, noBracketedPaste) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t)
	})

	t.Run("nothing to paste", func(t *testing.T) {
		if arrived, err := (shownAgent{}).pasteAnyway("\n"); arrived || !errors.Is(err, emptyPrompt) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
	})
}

// TestPressEnter presses Enter only while the screen has what the digest stands
// for: the prompt with its text, or the whole screen without a known prompt. Right
// after it, the same digest is refused.
func TestPressEnter(t *testing.T) {
	const sort = `enter "Sort"`
	changeScreen := func(agent, text string) func(*testing.T, *promptPane, agents) {
		return func(t *testing.T, p *promptPane, _ agents) {
			before := p.digest(t, agent)
			if text != "" {
				runTmux(t, "set-buffer", "-b", "desk", text)
				runTmux(t, "paste-buffer", "-d", "-p", "-b", "desk", "-t", p.pane)
			}
			waitFor(t, "another screen", func() bool { return p.digest(t, agent) != before })
		}
	}
	startWaiting := func(t *testing.T, p *promptPane, a agents) {
		writeSessionFile(t, a.list, claudeList(p.process, talk, "waiting"))
	}
	for title, test := range map[string]struct {
		agent  string
		flags  []string
		change func(*testing.T, *promptPane, agents)
		// sawWaiting is set if the page already showed that the agent waits.
		sawWaiting bool
		want       error
		events     []string
	}{
		"a draft while output streams": {"claude", []string{"-draft", "Sort", "-streams"}, nil, false, nil, []string{sort}},
		"a draft in Codex":             {"codex", []string{"-draft", "Sort"}, nil, false, nil, []string{sort}},
		"a form":                       {"claude", []string{"-draft", "Sort", "-form"}, nil, false, nil, []string{sort}},
		"a form once Claude waits":     {"claude", []string{"-draft", "Sort", "-form"}, startWaiting, false, agentWaits, nil},
		"a form that Claude waits in": {
			"claude", []string{"-draft", "Sort", "-form"}, startWaiting, true, nil, []string{sort},
		},
		"copy mode": {"claude", []string{"-draft", "Sort"}, func(t *testing.T, p *promptPane, _ agents) {
			runTmux(t, "copy-mode", "-t", p.pane)
		}, false, nil, []string{sort}},
		"an empty prompt": {"claude", nil, nil, false, screenChanged, nil},
		"another text": {
			"claude", []string{"-draft", "Sort"}, changeScreen("claude", " all"),
			false, screenChanged, []string{`paste " all"`},
		},
		"a form while output streams": {
			"codex", []string{"-draft", "Sort", "-form", "-streams"}, changeScreen("codex", ""), false, screenChanged, nil,
		},
		"an approval of Codex while output streams": {
			"codex", []string{"-dialog", "-streams"}, nil, false, nil, []string{`answer "make test: 1"`},
		},
		"a permission prompt of Claude": {"claude", []string{"-dialog"}, startWaiting, false, nil, []string{`answer "make test: 1"`}},
		"a question in Claude's list":   {"claude", []string{"-draft", "Sort"}, startWaiting, false, agentWaits, nil},
		"another conversation": {"claude", []string{"-draft", "Sort"}, func(t *testing.T, p *promptPane, a agents) {
			writeSessionFile(t, a.list, claudeList(p.process, fresh, "idle"))
		}, false, otherConversation, nil},
		"another process": {"codex", []string{"-draft", "Sort"}, func(_ *testing.T, p *promptPane, _ agents) {
			p.process++
		}, false, otherAgent, nil},
	} {
		t.Run(title, func(t *testing.T) {
			waitLongForPrompt(t)
			p := startPrompt(t, test.agent, test.flags...)
			a := installAgents(t)
			p.showConversation(t, a, test.agent == "codex")
			digest := p.digest(t, test.agent)
			shown := p
			if test.change != nil {
				test.change(t, &shown, a)
			}
			logged := captureLog(t)

			if err := shown.pressEnter(digest, test.sawWaiting); !errors.Is(err, test.want) {
				t.Errorf("error %v, want %v", err, test.want)
			}
			if test.want == nil {
				if err := shown.pressEnter(digest, test.sawWaiting); !errors.Is(err, screenChanged) {
					t.Errorf("a second Enter: error %v", err)
				}
				if got, want := logged.String(), "pressed Enter in pane %0\n"; !strings.HasSuffix(got, want) ||
					strings.Count(got, "\n") != 1 {
					t.Errorf("logged %q, want %q once", got, want)
				}
			} else if logged.Len() > 0 {
				t.Errorf("logged %q, want nothing", logged)
			}
			p.requireEvents(t, test.events...)
		})
	}

	t.Run("an agent that ends", func(t *testing.T) {
		waitLongForPrompt(t)
		p := startPrompt(t, "claude", "-draft", "/exit")
		captureLog(t)
		if err := p.pressEnter(p.digest(t, "claude"), false); err != nil {
			t.Errorf("error %v", err)
		}
		waitFor(t, "the end of the pane", func() bool { return len(listSessions(t)) == 0 })
	})
}

// TestAnswerDialog presses Enter in a dialog that is followed by another one, and
// never in the other one, which the page has not shown.
func TestAnswerDialog(t *testing.T) {
	two := func(flags ...string) []string { return append(flags, "-dialog=make test", "-dialog=make clean") }
	for title, test := range map[string]struct {
		agent string
		flags []string
		// key is pressed at the desk before Enter.
		key    string
		want   error
		events []string
	}{
		"Claude": {"claude", two(), "", nil, []string{`answer "make test: 1"`}},
		"Codex":  {"codex", two(), "", nil, []string{`answer "make test: 1"`}},
		"one that is not recognised": {
			"codex", two("-unknown"), "", nil, []string{`answer "make test: 1"`},
		},
		"another row":     {"claude", two(), "Down", screenChanged, []string{`row "1"`}},
		"the next dialog": {"codex", two(), "Enter", screenChanged, []string{`answer "make test: 1"`}},
		"the next dialog that is not recognised": {
			"claude", two("-unknown"), "Enter", screenChanged, []string{`answer "make test: 1"`},
		},
	} {
		t.Run(title, func(t *testing.T) {
			waitLongForPrompt(t)
			p := startPrompt(t, test.agent, test.flags...)
			captureLog(t)
			digest := p.digest(t, test.agent)
			if test.key != "" {
				runTmux(t, "send-keys", "-t", p.pane, test.key)
				waitFor(t, "another screen", func() bool { return p.digest(t, test.agent) != digest })
			}
			for i, want := range []error{test.want, screenChanged} {
				if err := p.pressEnter(digest, false); !errors.Is(err, want) {
					t.Errorf("Enter %d: error %v, want %v", i+1, err, want)
				}
			}
			p.requireEvents(t, test.events...)
		})
	}

	t.Run("one that is not recognised while output streams", func(t *testing.T) {
		p := startPrompt(t, "claude", two("-unknown", "-streams")...)
		digest := p.digest(t, "claude")
		waitFor(t, "more output", func() bool { return p.digest(t, "claude") != digest })
		if err := p.pressEnter(digest, false); !errors.Is(err, screenChanged) {
			t.Errorf("error %v", err)
		}
		p.requireEvents(t)
	})
}

// TestInsertAnswer puts a text into the row for an own answer in each of its forms,
// and leaves Enter to the user, which then needs the digest of the question with the
// text. Nothing is pasted once another row or another question shows, or the agent can
// still act on an earlier key.
func TestInsertAnswer(t *testing.T) {
	changeAtDesk := func(keys ...string) func(*testing.T, *promptPane, string) {
		return func(t *testing.T, p *promptPane, agent string) {
			before := p.digest(t, agent)
			runTmux(t, append([]string{"send-keys", "-t", p.pane}, keys...)...)
			waitFor(t, "another question", func() bool { return p.digest(t, agent) != before })
		}
	}
	answer := []string{`row "1"`, `paste "Medium,\nor large "`, `answer "size: 2 Medium,\nor large"`}
	for title, test := range map[string]struct {
		agent  string
		flags  []string
		change func(*testing.T, *promptPane, string)
		want   error
		events []string
	}{
		"Claude":              {"claude", []string{"-asks=choices", "-streams"}, nil, nil, answer},
		"Codex":               {"codex", []string{"-asks=choices", "-streams"}, nil, nil, answer},
		"a blocking question": {"codex", []string{"-asks=blocking"}, nil, nil, answer},
		"no choices":          {"codex", []string{"-asks=free"}, nil, nil, answer[1:]},
		"another row": {
			"claude", []string{"-asks=choices"}, changeAtDesk("Up"), questionChanged, []string{`row "1"`, `row "0"`},
		},
		"another question": {
			"codex", []string{"-asks=choices"}, changeAtDesk("Enter", "Down"), questionChanged,
			[]string{`row "1"`, `answer "size: 2 "`, `row "1"`},
		},
		"another question without choices": {
			"codex", []string{"-asks=free"}, changeAtDesk("Enter"), questionChanged, []string{`answer "size: 1 "`},
		},
		"another process": {"codex", []string{"-asks=free"}, func(_ *testing.T, p *promptPane, _ string) {
			p.process++
		}, otherAgent, nil},
		"a key that is pending": {"codex", []string{"-asks=free"}, func(_ *testing.T, p *promptPane, _ string) {
			p.pending.untilAnywhere = time.Now().Add(time.Minute)
		}, keyPendingFirst, nil},
	} {
		t.Run(title, func(t *testing.T) {
			waitLongForPrompt(t)
			p := startPrompt(t, test.agent, test.flags...)
			captureLog(t)
			if !slices.Contains(test.flags, "-asks=free") {
				if err := p.pressOther("Down"); err != nil {
					t.Fatal(err)
				}
			}
			digest, shown := p.digest(t, test.agent), p
			if test.change != nil {
				test.change(t, &shown, test.agent)
			}
			logged := captureLog(t)

			arrived, err := shown.insertAnswer("Medium,\nor large", digest)
			if arrived != (test.want == nil) || !errors.Is(err, test.want) {
				t.Errorf("arrived %t, error %v, want %v", arrived, err, test.want)
			}
			if test.want == nil {
				if got, want := logged.String(), "pasted an answer into pane %0 without Enter\n"; !strings.HasSuffix(
					got,
					want,
				) {
					t.Errorf("logged %q, want %q", got, want)
				}
				if err := p.pressEnter(digest, true); !errors.Is(err, screenChanged) {
					t.Errorf("Enter without the text: error %v", err)
				}
				if err := p.pressEnter(p.digest(t, test.agent), true); err != nil {
					t.Errorf("Enter: error %v", err)
				}
			} else if logged.Len() > 0 {
				t.Errorf("logged %q, want nothing", logged)
			}
			events := slices.Clone(test.events)
			if slices.Contains(test.flags, "-asks=free") && test.want == nil {
				events[len(events)-1] = `answer "size: 1 Medium,\nor large"`
			}
			p.requireEvents(t, events...)
		})
	}

	t.Run("a question that closes before the paste", func(t *testing.T) {
		limit := promptLimit
		t.Cleanup(func() { promptLimit = limit })
		promptLimit = 50 * time.Millisecond
		p := startPrompt(t, "codex", "-asks=free", "-on-paste=close")
		captureLog(t)
		if arrived, err := p.insertAnswer(
			" \n\tMedium",
			p.digest(t, "codex"),
		); arrived ||
			!errors.Is(err, pastedUnseen) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t, `paste "\tMedium "`)
	})

	t.Run("another conversation after the paste", func(t *testing.T) {
		waitLongForPrompt(t)
		holdKeys(t)
		p := startPrompt(t, "claude", "-asks=choices")
		a := installAgents(t)
		p.showConversation(t, a, false)
		captureLog(t)
		if err := p.pressOther("Down"); err != nil {
			t.Fatal(err)
		}
		a.changeOnCall(t, 3, "sed -i.old s/"+talk+"/"+helper+"/ '"+a.list+"'")
		if arrived, err := p.insertAnswer("Medium", p.digest(t, "claude")); arrived || !errors.Is(err, agentChanged) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		waitFor(t, "the answer", func() bool {
			screen, err := capturePane(p.pane)
			return err == nil && strings.Contains(screen, "Medium")
		})
		p.session.SessionID = helper
		if err := p.pressEnter(p.digest(t, "claude"), true); !errors.Is(err, noReaction) {
			t.Errorf("Enter: error %v", err)
		}
		p.requireEvents(t, `row "1"`, `paste "Medium "`)
	})

	t.Run("a text that does not show", func(t *testing.T) {
		limit := promptLimit
		t.Cleanup(func() { promptLimit = limit })
		promptLimit = 50 * time.Millisecond
		p := startPrompt(t, "codex", "-asks=free", "-on-paste=swallow")
		captureLog(t)
		digest := p.digest(t, "codex")
		if arrived, err := p.insertAnswer("Medium", digest); arrived || !errors.Is(err, pastedUnseen) {
			t.Errorf("arrived %t, error %v", arrived, err)
		}
		if err := p.pressEnter(digest, true); !errors.Is(err, noReaction) {
			t.Errorf("Enter: error %v", err)
		}
		if arrived, err := p.insertAnswer(" \n", digest); arrived || !errors.Is(err, emptyPrompt) {
			t.Errorf("an empty text: arrived %t, error %v", arrived, err)
		}
		p.requireEvents(t, `paste "Medium "`)
	})
}

// TestOpenQuestion presses the key for a collapsed question of Codex only while one
// is on the screen, as it would otherwise fetch a queued message.
func TestOpenQuestion(t *testing.T) {
	line := strings.Repeat("─", 100)
	prompt := line + "\n› Ask Codex to do anything\n" + line + "\n  ? for shortcuts"
	for title, test := range map[string]struct {
		agent  string
		flags  []string
		shows  string
		want   error
		events []string
	}{
		"a collapsed question": {
			"codex", []string{"-asks=choices", "-collapsed", "-streams"}, "", nil, []string{`open ""`},
		},
		"an open question":                 {"codex", []string{"-asks=choices"}, "", notCollapsed, nil},
		"no question":                      {"codex", nil, "", notCollapsed, nil},
		"a question of a Codex that ended": {"codex", nil, collapsedQuestion + prompt + "\n\n" + prompt, notCollapsed, nil},
		"a question quoted in Claude":      {"claude", nil, collapsedQuestion + prompt, notCollapsed, nil},
	} {
		t.Run(title, func(t *testing.T) {
			waitLongForPrompt(t)
			p := startPrompt(t, test.agent, test.flags...)
			if test.shows != "" {
				writeScreen(t, p.pane, "\x1b[H\x1b[2J"+strings.ReplaceAll(test.shows, "\n", "\r\n"))
			}
			logged := captureLog(t)
			if err := p.pressOther(openQuestionKey); !errors.Is(err, test.want) {
				t.Errorf("error %v, want %v", err, test.want)
			}
			want := ""
			if test.want == nil {
				want = "pressed S-Left in pane %0\n"
				if err := p.pressOther(openQuestionKey); !errors.Is(err, notCollapsed) {
					t.Errorf("a second time: error %v", err)
				}
			}
			if !strings.HasSuffix(logged.String(), want) || want == "" && logged.Len() > 0 {
				t.Errorf("logged %q, want %q", logged, want)
			}
			p.requireEvents(t, test.events...)
		})
	}
}

// TestEnterBeforeReaction refuses Enter while the agent has not reacted to the last
// key, as it would act on what shows afterwards. After a while, Enter goes through.
func TestEnterBeforeReaction(t *testing.T) {
	for key, test := range map[string]struct {
		events []string
		log    string
	}{
		"Enter": {[]string{`answer "make test: 1"`}, "pressed Enter in pane %0\n"},
		"Down":  {[]string{`row "1"`}, "pressed Down in pane %0\n"},
	} {
		t.Run(key, func(t *testing.T) {
			limit := promptLimit
			t.Cleanup(func() { promptLimit = limit })
			promptLimit = 50 * time.Millisecond
			p := startPrompt(t, "claude", "-slow", "2s", "-dialog=make test", "-dialog=make clean")
			logged := captureLog(t)
			digest := p.digest(t, "claude")

			press := func() error { return p.pressEnter(digest, false) }
			if key == "Down" {
				press = func() error { return p.pressOther(key) }
			}
			if err := press(); err != nil {
				t.Errorf("%s: error %v", key, err)
			}
			if err := p.pressEnter(digest, false); !errors.Is(err, noReaction) {
				t.Errorf("Enter: error %v", err)
			}
			waitFor(t, "another screen", func() bool { return p.digest(t, "claude") != digest })
			if err := p.pressEnter(digest, false); !errors.Is(err, screenChanged) {
				t.Errorf("Enter after the reaction: error %v", err)
			}
			p.requireEvents(t, test.events...)
			if !strings.HasSuffix(logged.String(), test.log) || strings.Count(logged.String(), "\n") != 1 {
				t.Errorf("logged %q, want %q once", logged, test.log)
			}

			digest = p.digest(t, "claude")
			*p.pending = pendingKey{digest: digest, until: time.Now().Add(-time.Second)}
			if err := p.pressEnter(digest, false); err != nil {
				t.Errorf("Enter after a while: error %v", err)
			}
		})
	}
}

// TestEnterAfterTwoKeys refuses Enter when the agent has acted only on the first of
// two keys, although the page shows that, as the second one is still to come.
func TestEnterAfterTwoKeys(t *testing.T) {
	limit := promptLimit
	t.Cleanup(func() { promptLimit = limit })
	promptLimit = 50 * time.Millisecond
	p := startPrompt(t, "claude", "-slow", "1s", "-dialog")
	captureLog(t)
	digest := p.digest(t, "claude")
	for range 2 {
		if err := p.pressOther("Down"); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "another row", func() bool { return p.digest(t, "claude") != digest })
	if err := p.pressEnter(p.digest(t, "claude"), false); !errors.Is(err, noReaction) {
		t.Errorf("error %v", err)
	}
	p.requireEvents(t, `row "1"`, `row "0"`)
}

// TestEnterBelowOutput refuses a second Enter for a while in a dialog that is not
// recognised, as output above it can change the screen before the agent reacts.
func TestEnterBelowOutput(t *testing.T) {
	holdKeys(t)
	p := startPrompt(t, "codex", "-unknown", "-dialog=make test", "-dialog=make clean")
	captureLog(t)
	if err := p.pressEnter(p.digest(t, "codex"), false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the next dialog", func() bool { return strings.Contains(screenText(t, p.pane), "make clean") })
	if err := p.pressEnter(p.digest(t, "codex"), false); !errors.Is(err, noReaction) {
		t.Errorf("error %v", err)
	}
	p.requireEvents(t, `answer "make test: 1"`)
}

// TestEnterAfterSlowReaction presses Enter in a dialog that is not recognised once a
// slow agent shows it, as the longer wait is only for the screen from before.
func TestEnterAfterSlowReaction(t *testing.T) {
	prompt, key := promptLimit, keyPending
	t.Cleanup(func() { promptLimit, keyPending = prompt, key })
	promptLimit, keyPending = 50*time.Millisecond, 200*time.Millisecond
	p := startPrompt(t, "codex", "-slow", "1s", "-unknown", "-dialog=make test", "-dialog=make clean")
	captureLog(t)
	digest := p.digest(t, "codex")
	if err := p.pressEnter(digest, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the end of the shorter wait", func() bool { return !p.pending.blocks("another") })
	if !p.pending.blocks(digest) {
		t.Error("Enter is not refused on the same screen")
	}
	waitFor(t, "the next dialog", func() bool { return strings.Contains(screenText(t, p.pane), "make clean") })
	if err := p.pressEnter(p.digest(t, "codex"), false); err != nil {
		t.Errorf("error %v", err)
	}
	p.requireEvents(t, `answer "make test: 1"`, `answer "make clean: 1"`)
}

// TestEnterAfterUnseenReaction refuses Enter for a while on any screen after Stop in
// an empty prompt, which doesn't show whether the agent has reacted.
func TestEnterAfterUnseenReaction(t *testing.T) {
	holdKeys(t)
	p := startPrompt(t, "claude")
	captureLog(t)
	if err := p.pressOther("Escape"); err != nil {
		t.Fatal(err)
	}
	if !p.pending.blocks("another") {
		t.Errorf("Enter is not refused: %+v", p.pending)
	}
}

// TestEnterAfterSend refuses Enter for the text of Send that the agent has not
// taken out of its prompt yet.
func TestEnterAfterSend(t *testing.T) {
	waitLongForPrompt(t)
	promptLimit = time.Second
	p := startPrompt(t, "claude", "-slow", "3s")
	captureLog(t)
	if arrived, err := p.sendPrompt("Sort"); !arrived || err != nil {
		t.Fatalf("arrived %t, error %v", arrived, err)
	}
	if err := p.pressEnter(p.digest(t, "claude"), false); !errors.Is(err, noReaction) {
		t.Errorf("error %v", err)
	}
	p.requireEvents(t, `paste "Sort "`, `enter "Sort"`)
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
	if pasted, err := pasteText("%99", "Sort the parts", "1"); pasted || err == nil ||
		strings.Contains(err.Error(), "parts") {
		t.Errorf("pasted %t, error %v", pasted, err)
	}
	requireOwnBuffer(t)
	if pasted, err := pasteText("%0", "Sort the parts", "0"); pasted || err != nil {
		t.Errorf("without its condition: pasted %t, error %v", pasted, err)
	}
	requireOwnBuffer(t)

	// Without a server, there is no buffer either.
	runTmux(t, "kill-server")
	if _, err := pasteText("%0", "Sort the parts", "1"); err == nil {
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

			if err := shown.pressOther("Escape"); !errors.Is(err, test.want) {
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
func post(web http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	web.ServeHTTP(w, r)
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
			`hx-post="/panes/0/stop"`, "Stop</button>",
			`hx-post="/panes/0/stop"`, "Cancel</button>",
			`method="post" action="/panes/0/prompt" hx-post="/panes/0/prompt"`,
		)
	}

	require := func(action, conversation, text, want string) {
		t.Helper()
		w := post(localWeb(shared, nil, nil, nil), "/panes/0/"+action, url.Values{
			"process": {process}, "conversation": {conversation}, "text": {text},
		})
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
			t.Errorf("%s of %q: status %d, %s, want %s", action, conversation, w.Code, w.Body, want)
		}
	}
	require("prompt", talk, "Sort <all>", `<p class="note" data-arrived data-sent hidden></p>`)
	waitFor(t, "an empty prompt", func() bool {
		screen, err := readScreen(p.pane)
		box, found := findPrompt("claude", screen)
		return err == nil && found && box.empty
	})
	require("prompt", "", "Now the rest", `<p class="note" data-arrived data-sent hidden></p>`)
	require("prompt", fresh, "Sort", `<p class="note">`+string(otherConversation)+`</p>`)
	for _, action := range []string{"stop", "up", "down", "enter", "open"} {
		require(action, fresh, "", `<p class="note">`+string(otherConversation)+`</p>`)
	}
	runTmux(t, "set-option", "-w", "-t", p.pane, "synchronize-panes", "on")
	require("close", fresh, "", `<p class="note">`+string(otherConversation)+`</p>`)
	runTmux(t, "set-option", "-w", "-t", p.pane, "synchronize-panes", "off")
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
	if w := post(localWeb(shared, nil, nil, nil), "/panes/0/stop", nil); w.Code != http.StatusBadRequest {
		t.Errorf("without a process: status %d", w.Code)
	}
}

// TestEnterPage offers Paste anyway where no prompt is recognised and tmux can tell
// that it is safe, and has a digest for Enter in the screen that it shows. Of two
// requests for Enter at once, as by a double tap, only one presses it.
func TestEnterPage(t *testing.T) {
	waitLongForPrompt(t)
	p := startPrompt(t, "claude", "-form")
	p.showConversation(t, installAgents(t), false)
	captureLog(t)
	shared := &snapshots{}
	web := localWeb(shared, nil, nil, nil)
	send := func(action, digest, anyway string) string {
		t.Helper()
		w := post(web, "/panes/0/"+action, url.Values{
			"process": {strconv.Itoa(p.process)}, "conversation": {talk},
			"text": {"Sort"}, "anyway": {anyway}, "digest": {digest},
		})
		if w.Code != http.StatusOK {
			t.Errorf("%s: status %d", action, w.Code)
		}
		return strings.TrimSpace(w.Body.String())
	}
	require := func(got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("answer %s, want %s", got, want)
		}
	}
	note := func(attributes string, text refusal) string {
		return `<p class="note"` + attributes + `>` + strings.ReplaceAll(string(text), "'", "&#39;") + `</p>`
	}

	enterLimit, promptLimit = 100*time.Millisecond, 100*time.Millisecond
	t.Run("a tmux that can't tell", func(t *testing.T) {
		hidePasteFlag(t)
		require(send("prompt", "", ""), note(" data-shows-screen", noPrompt))
	})
	p.requirePasteFlag(t)
	require(send("prompt", "", ""), note(" data-shows-screen data-pastes-anyway", noKnownPrompt))
	waitLongForPrompt(t)
	require(send("prompt", "", "true"), note(" data-arrived data-shows-screen", pastedAnyway))

	if page := get(shared, "/panes/0").Body.String(); strings.Contains(page, `id="digest"`) {
		t.Errorf("a digest without the screen: %s", page)
	}
	page := get(shared, "/panes/0?view=screen").Body.String()
	requireInOrder(
		t,
		page,
		"&gt; Sort",
		`id="digest" form="send" name="digest" value="`+p.digest(t, "claude")+`" data-lacks-prompt>`,
		`hx-post="/panes/0/enter" hx-include="#process, #conversation, #digest, #waits input"`,
	)
	changed := note(" data-shows-screen", screenChanged)
	require(send("enter", "another", ""), changed)

	digest := p.digest(t, "claude")
	answers := make(chan string, 2)
	for range cap(answers) {
		go func() { answers <- send("enter", digest, "") }()
	}
	got := []string{<-answers, <-answers}
	slices.Sort(got)
	if want := []string{`<p class="note" data-shows-screen hidden></p>`, changed}; !slices.Equal(got, want) {
		t.Errorf("answers %q, want %q", got, want)
	}
	p.requireEvents(t, `paste "Sort "`, `enter "Sort"`)
}

// TestAnswerPage has the box for an own answer while its row is selected, and puts
// the text that the page sends into the question.
func TestAnswerPage(t *testing.T) {
	waitLongForPrompt(t)
	p := startPrompt(t, "codex", "-asks=choices", "-collapsed")
	p.showConversation(t, installAgents(t), true)
	captureLog(t)
	shared := &snapshots{}
	web := localWeb(shared, nil, nil, nil)
	act := func(action string, form url.Values, want string) {
		t.Helper()
		form.Set("process", strconv.Itoa(p.process))
		w := post(web, "/panes/0/"+action, form)
		if want = `<p class="note"` + want + ` hidden></p>`; w.Code != http.StatusOK || w.Body.String() != want {
			t.Errorf("%s: status %d, %s", action, w.Code, w.Body)
		}
	}
	page := func() string { return get(shared, "/panes/0?view=screen").Body.String() }

	requireInOrder(t, page(), `hx-post="/panes/0/open"`)
	requireInOrder(t, page(), `id="waits" data-collapsed>`)
	act("open", url.Values{}, " data-shows-screen")
	const box = `id="own-answer" form="send" name="question" value="`
	if got := page(); strings.Contains(got, "data-collapsed") || strings.Contains(got, box) {
		t.Errorf("a collapsed question or a box for an answer in %s", got)
	}
	act("down", url.Values{}, " data-shows-screen")
	requireInOrder(t, page(), `form="send" name="insert" value="true">Insert</button>`)
	requireInOrder(t, page(), `id="waits">`, box)

	act(
		"prompt",
		url.Values{"insert": {"true"}, "text": {"Medium"}, "digest": {p.digest(t, "codex")}},
		" data-arrived data-shows-screen",
	)
	requireInOrder(t, page(), "› 2. Medium", box)
	p.requireEvents(t, `open ""`, `row "1"`, `paste "Medium "`)
}

// TestDraftPage has a digest for Enter while the prompt has a text, and none while
// it is empty. The answer to Enter says that the prompt was sent.
func TestDraftPage(t *testing.T) {
	waitLongForPrompt(t)
	p := startPrompt(t, "claude", "-draft", "Sort")
	p.showConversation(t, installAgents(t), false)
	captureLog(t)
	shared := &snapshots{}

	page := get(shared, "/panes/0?view=screen").Body.String()
	requireInOrder(t, page, `id="digest" form="send" name="digest" value="`+p.digest(t, "claude")+`">`)
	w := post(localWeb(shared, nil, nil, nil), "/panes/0/enter", url.Values{
		"process": {strconv.Itoa(p.process)}, "conversation": {talk}, "digest": {p.digest(t, "claude")},
	})
	if got := w.Body.String(); got != `<p class="note" data-sent data-shows-screen hidden></p>` {
		t.Errorf("answer %s", got)
	}
	if page := get(shared, "/panes/0?view=screen").Body.String(); strings.Contains(page, `id="digest"`) {
		t.Errorf("a digest for an empty prompt: %s", page)
	}
}
