package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The threads of the tests, and what Codex shows of their ids in its title.
const (
	talk     = "01a2b3c4-0001-7abc-8def-0123456789ab"
	fresh    = "01a2b3c4-0002-7abc-8def-0123456789ab"
	helper   = "01a2b3c4-0003-7abc-8def-0123456789ab"
	finished = "01a2b3c4-0004-7abc-8def-0123456789ab"
)

func shortID(thread string) string {
	return thread[:29] + "..."
}

// lockThread gives a Codex directory the lock that Codex holds for a loaded
// thread, and returns the function that releases it.
func lockThread(t *testing.T, dir, thread string) func() {
	t.Helper()
	path := filepath.Join(dir, "thread-writer-locks", thread+".lock")
	writeSessionFile(t, path, "")
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// writeRollout writes a transcript file of a thread, whose name has a file id
// after a rewind.
func writeRollout(t *testing.T, dir, name string, lines ...string) {
	t.Helper()
	path := filepath.Join(dir, "sessions", "2026", "11", "04", "rollout-2026-11-04T05-00-00-"+name+".jsonl")
	writeSessionFile(t, path, strings.Join(lines, "\n")+"\n")
}

func codexMetaLine(thread, source string) string {
	return fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":"/srv/widgets","source":%s}}`, thread, source)
}

// listPanes returns the panes in which a program runs.
func listPanes(t *testing.T) []terminalPane {
	t.Helper()
	panes, err := terminalPanes(listSessions(t))
	if err != nil {
		t.Fatal(err)
	}
	return panes
}

// waitForAgent waits until the named agent or other program is in the
// foreground of a pane, an agent with its interface, and returns its process,
// which is not the one with the pid in other.
func waitForAgent(t *testing.T, pane, name string, other int) process {
	t.Helper()
	var found process
	waitFor(t, name, func() bool {
		p := findPane(t, pane)
		found = foregroundOf(t, p)
		return found.name == name && found.pid != other && (!found.isAgent() || !isCanonical(t, p))
	})
	return found
}

// startAgent types the command of a stand-in at the prompt of a pane's shell.
func startAgent(t *testing.T, pane, command string, other int) process {
	t.Helper()
	runTmux(t, "send-keys", "-t", pane, "'"+command+"'", "Enter")
	return waitForAgent(t, pane, filepath.Base(command), other)
}

// suspendAgent presses Ctrl-Z and waits for the prompt of the pane's shell.
func suspendAgent(t *testing.T, pane string) {
	t.Helper()
	runTmux(t, "send-keys", "-t", pane, "C-z")
	waitFor(t, "the prompt", func() bool {
		p := findPane(t, pane)
		return foregroundOf(t, p).pid == p.pid && !isCanonical(t, p)
	})
}

// TestCodexTitle finds the thread id among the items of a title, in any order
// and next to a sign of activity.
func TestCodexTitle(t *testing.T) {
	id := shortID(talk)
	for title, want := range map[string]string{
		id:                                  talk[:29],
		talk:                                talk[:29],
		"\u2826 " + id:                      talk[:29],
		"\u2826 Fix it | widgets | " + id:   talk[:29],
		id + " | Fix it | widgets":          talk[:29],
		"[ ! ] Action Required | w | " + id: talk[:29],
		"widgets \u2826 " + id:              talk[:29],
		id + " \u2826 widgets":              talk[:29],
		id + " \u2826":                      talk[:29],
		id + " | widgets | " + id:           talk[:29],
		// The name of the thread or the project is the id of another one.
		shortID(fresh) + " | widgets | " + id: "",
		"Go on with " + talk + " | widgets":   "",
		"Fix it | widgets":                    "",
		"":                                    "",
		talk[:20] + "...":                     "",
	} {
		pane := terminalPane{tmuxPane: tmuxPane{title: title}, foreground: process{name: "codex"}}
		if got := pane.codexThread(); got != want {
			t.Errorf("title %q: thread %q, want %q", title, got, want)
		}
	}

	pane := terminalPane{tmuxPane: tmuxPane{title: id}, foreground: process{name: "bash"}}
	if got := pane.codexThread(); got != "" {
		t.Errorf("title left behind at a prompt: thread %q", got)
	}
}

// TestCodexPane gives a Codex pane the conversation that its title names: one
// with a transcript and a new one without. A subagent, a thread that nobody
// has loaded and a title without an id leave the pane without one.
func TestCodexPane(t *testing.T) {
	codex := filepath.Join(installStandIns(t), "bin", "codex")
	pane := startTmux(t, "-s", "work", "env", codex)
	waitForAgent(t, pane, "codex", 0)
	directory := findPane(t, pane).directory

	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("REEVE_CLAUDE_CONFIG_DIRS", "")
	for _, thread := range []string{talk, fresh, helper} {
		lockThread(t, dir, thread)
	}
	started := `{"type":"event_msg","payload":{"type":"task_started"}}`
	writeRollout(t, dir, talk, codexMetaLine(talk, `"cli"`), started)
	writeRollout(t, dir, helper, codexMetaLine(helper, `{"subagent":"review"}`), started)
	writeRollout(t, dir, finished, codexMetaLine(finished, `"cli"`), started)

	for _, test := range []struct {
		title    string
		sessions map[string]string
	}{
		{"widgets | " + shortID(talk), map[string]string{talk: pane}},
		{"widgets | " + shortID(fresh), map[string]string{talk: "", fresh: pane}},
		{"widgets | " + shortID(helper), map[string]string{talk: ""}},
		{"widgets | " + shortID(finished), map[string]string{talk: ""}},
		{"widgets", map[string]string{talk: ""}},
	} {
		runTmux(t, "select-pane", "-t", pane, "-T", test.title)
		result := loadSessions(1)
		if result.err != nil {
			t.Fatal(result.err)
		}

		got := make(map[string]string)
		for _, s := range result.sessions {
			if !s.Codex {
				continue
			}
			got[s.SessionID] = s.TmuxPane
			if s.TmuxPane != "" && s.TmuxLocation != "work:0.0" {
				t.Errorf("title %q: location %q", test.title, s.TmuxLocation)
			}
			if s.SessionID == fresh && (s.Status != "idle" || s.Cwd != directory || s.Started().IsZero() ||
				s.Name != "456789ab" || s.ConfigDir != dir) {
				t.Errorf("new conversation %+v", s)
			}
			if s.SessionID == talk && s.Status != "busy" {
				t.Errorf("conversation %+v", s)
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(test.sessions) {
			t.Errorf("title %q: sessions in panes %v, want %v", test.title, got, test.sessions)
		}
	}
}

// TestPaneShows matches a session with the agent in the foreground only.
// Another agent can have got the process id of a Claude Code session that
// ended, and several panes can show the same Codex thread.
func TestPaneShows(t *testing.T) {
	claude := Session{Kind: "interactive", PID: 7, SessionID: "one"}
	codex := Session{Codex: true, SessionID: talk}
	pane := func(name, title string) terminalPane {
		return terminalPane{tmuxPane: tmuxPane{title: title}, foreground: process{pid: 7, name: name}}
	}

	for _, test := range []struct {
		pane    terminalPane
		session Session
		want    bool
	}{
		{pane("claude", ""), claude, true},
		{pane("codex", ""), claude, false},
		{pane("bash", ""), claude, false},
		{pane("claude", ""), Session{Kind: "interactive", PID: 8}, false},
		{pane("codex", shortID(talk)), codex, true},
		{pane("codex", shortID(fresh)), codex, false},
		{pane("claude", shortID(talk)), codex, false},
	} {
		if got := test.pane.shows(test.session); got != test.want {
			t.Errorf("%+v shows %+v: %t", test.pane.foreground, test.session, got)
		}
	}
}

// TestAgentBesideOthers tells an agent with the terminal to itself from one that
// another program of the foreground doesn't belong to: neither its launcher, nor a
// program that it started, also if the one between them has ended.
func TestAgentBesideOthers(t *testing.T) {
	const shell, launcher, agent = 10, 11, 12
	for title, test := range map[string]struct {
		other process
		want  bool
	}{
		"a tool of the agent":            {process{pid: 20, parent: agent, foreground: true}, false},
		"a tool whose parent has ended":  {process{pid: 20, parent: 1, foreground: true}, false},
		"an editor in the same script":   {process{pid: 20, parent: launcher, foreground: true}, true},
		"a pager in the same pipe":       {process{pid: 20, parent: shell, foreground: true}, true},
		"another job of the same shell":  {process{pid: 20, parent: shell}, false},
		"the launcher and nothing else ": {process{pid: launcher, parent: shell, foreground: true}, false},
	} {
		pane := terminalPane{
			editsInput: true,
			foreground: process{pid: agent, parent: launcher, name: "codex", foreground: true},
		}
		pane.processes = []process{
			{pid: shell, parent: 2}, {pid: launcher, parent: shell, foreground: true}, pane.foreground, test.other,
		}
		if got := !pane.showsAgent(); got != test.want {
			t.Errorf("%s: another program %t, want %t", title, got, test.want)
		}
	}

	// The process between the shell and the agent has ended.
	agentAlone := process{pid: agent, parent: 1, name: "claude", foreground: true}
	const innerShell = 13
	for _, editor := range []process{
		{pid: 20, parent: shell}, {pid: 20, parent: shell, foreground: true}, {pid: 20, parent: innerShell, foreground: true},
	} {
		pane := terminalPane{tmuxPane: tmuxPane{pid: shell}, editsInput: true, foreground: agentAlone}
		pane.processes = []process{{pid: shell, parent: 2}, {pid: innerShell, parent: shell}, agentAlone, editor}
		if got := pane.showsAgent(); got == editor.foreground {
			t.Errorf("an agent without its parent beside %+v: shows it %t", editor, got)
		}
		// Another user's shell can be hidden.
		pane.processes = pane.processes[1:]
		if got := pane.showsAgent(); got == editor.foreground {
			t.Errorf("an agent in a hidden shell beside %+v: shows it %t", editor, got)
		}
	}
}

// TestCodexTitleLeftBehind ignores the title that another Codex left in the
// pane: one that is suspended, and one that was killed.
func TestCodexTitleLeftBehind(t *testing.T) {
	requireProgram(t, "bash")
	codex := filepath.Join(installStandIns(t), "bin", "codex")
	pane := startTmux(t, "bash", "--norc", "--noprofile")
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	release := lockThread(t, dir, talk)
	writeRollout(t, dir, talk, codexMetaLine(talk, `"cli"`))
	shownIn := func() string {
		t.Helper()
		sessions, err := codexSessions("", 1, listPanes(t))
		if err != nil {
			t.Fatal(err)
		}
		if len(sessions) == 0 {
			return "not listed"
		}
		return sessions[0].TmuxPane
	}

	first := startAgent(t, pane, codex, 0)
	runTmux(t, "select-pane", "-t", pane, "-T", shortID(talk))
	if got := shownIn(); got != pane {
		t.Errorf("one Codex: shown in %q", got)
	}

	suspendAgent(t, pane)
	if got := shownIn(); got != "" {
		t.Errorf("suspended Codex: shown in %q", got)
	}
	startAgent(t, pane, codex, first.pid)
	if got := shownIn(); got != "" {
		t.Errorf("another Codex after a suspended one: shown in %q", got)
	}

	if err := syscall.Kill(first.pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	release()
	waitFor(t, "the end of the first Codex", func() bool {
		for _, p := range listProcesses(t) {
			if p.pid == first.pid {
				return false
			}
		}
		return true
	})
	if thread := listPanes(t)[0].codexThread(); thread != talk[:29] {
		t.Errorf("title after the kill has thread %q", thread)
	}
	if got := shownIn(); got != "not listed" {
		t.Errorf("another Codex after a killed one: shown in %q", got)
	}
}

// TestCodexWaitingState takes the state of a session from the dialog on its
// pane's screen, over the unfinished turn of its transcript.
func TestCodexWaitingState(t *testing.T) {
	codex := filepath.Join(installStandIns(t), "bin", "codex")
	pane := startTmux(t, "env", codex)
	waitForAgent(t, pane, "codex", 0)
	runTmux(t, "select-pane", "-t", pane, "-T", shortID(talk))
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	lockThread(t, dir, talk)
	writeRollout(t, dir, talk, codexMetaLine(talk, `"cli"`), `{"type":"event_msg","payload":{"type":"task_started"}}`)

	activity := func() string {
		t.Helper()
		sessions, err := codexSessions("", 1, listPanes(t))
		if err != nil || len(sessions) != 1 {
			t.Fatalf("got %+v, %v", sessions, err)
		}
		return sessions[0].Activity()
	}
	if got := activity(); got != "busy" {
		t.Errorf("state without a dialog %q", got)
	}

	// The terminal shows what is typed into it.
	runTmux(t, "send-keys", "-t", pane, "-l", "Would you like to run the following command? $ make\r"+
		"1. Yes, proceed (y)\rPress enter to confirm or esc to cancel")
	waitFor(t, "the dialog", func() bool { return activity() == "waiting: permission prompt" })

	// The server exits with its last pane.
	panes := listPanes(t)
	runTmux(t, "kill-server")
	waitFor(t, "the end of the server", func() bool { return tmuxCommand(t.Context(), "list-sessions").Run() != nil })
	sessions, err := codexSessions("", 1, panes)
	if err != nil || len(sessions) != 1 || sessions[0].Activity() != "busy" {
		t.Errorf("after the pane closed: %+v, %v", sessions, err)
	}
}

// TestClaudePane finds the pane of a Claude Code process by its terminal. A
// pane of another tmux server with the same id is not its pane. Of two
// sessions on a terminal, the one in the foreground has it.
func TestClaudePane(t *testing.T) {
	requireProgram(t, "bash")
	claude := filepath.Join(installStandIns(t), "bin", "claude")
	shell := []string{"-s", "work", "bash", "--norc", "--noprofile"}
	elsewhere := startTmux(t, shell...)
	stranger := startAgent(t, elsewhere, claude, 0)

	pane := startTmux(t, shell...)
	if pane != elsewhere {
		t.Fatalf("panes %s and %s of two servers differ", elsewhere, pane)
	}
	first := startAgent(t, pane, claude, 0)
	check := func(when string, pid int, want string) {
		t.Helper()
		found, _ := claudePane(listPanes(t), pid)
		if found.id != want {
			t.Errorf("%s: pane %q, want %q", when, found.id, want)
		}
		if want != "" && found.location != "work:0.0" {
			t.Errorf("%s: location %q", when, found.location)
		}
	}
	check("in the foreground", first.pid, pane)
	check("in another server", stranger.pid, "")

	suspendAgent(t, pane)
	check("suspended", first.pid, pane)

	second := startAgent(t, pane, claude, first.pid)
	check("suspended behind another session", first.pid, "")
	check("in front of a suspended session", second.pid, pane)
}

// TestCodexRewind reads a conversation that went back to an earlier message
// twice. Its newest file counts, and each file before it up to the position
// that the next one names. The start is that of the first file.
func TestCodexRewind(t *testing.T) {
	const second, third = "01a2b3c5-0000-7abc-8def-0123456789ab", "01a2b3c6-0000-7abc-8def-0123456789ab"
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	lockThread(t, dir, talk)

	said := func(text string) string {
		return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"item_completed",`+
			`"item":{"type":"UserMessage","content":%q}}}`, text)
	}
	meta := func(minute int, base string, end int) string {
		history := ""
		if base != "" {
			history = fmt.Sprintf(`,"history_base":{"thread_id":%q,"end_byte_offset":%d}`, base, end)
		}
		return fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"source":"cli","cwd":"/srv/widgets",`+
			`"timestamp":"2026-11-04T05:%02d:00Z"%s}}`, talk, minute, history)
	}
	started := `{"type":"event_msg","payload":{"type":"task_started"}}`
	position := func(lines ...string) int { return len(strings.Join(lines, "\n")) + 1 }

	first := []string{meta(0, "", 0), said("one"), said("two"), said("three"), started}
	writeRollout(t, dir, talk, first...)
	// The first file had an unfinished turn, which the rewind dropped.
	next := []string{meta(10, talk, position(first[:3]...)), said("four"), said("five")}
	writeRollout(t, dir, talk+"_"+second, next...)
	writeRollout(t, dir, talk+"_backup", first[0], said("copied"))
	writeRollout(t, dir, talk+"_"+third, meta(20, second, position(next[:2]...)), said("six"))

	for count, want := range map[int]string{1: "six", 2: "four six", 3: "two four six", 9: "one two four six"} {
		sessions, err := codexSessions("", count, nil)
		if err != nil || len(sessions) != 1 {
			t.Fatalf("got %+v, %v", sessions, err)
		}
		s := sessions[0]
		var texts []string
		for _, m := range s.Messages {
			texts = append(texts, m.Text)
		}
		if got := strings.Join(texts, " "); got != want {
			t.Errorf("last %d messages: %q, want %q", count, got, want)
		}
		if s.Status != "idle" || s.Started().UTC().Format("15:04") != "05:00" {
			t.Errorf("state %q, started %v", s.Status, s.Started())
		}
	}
}

// TestCodexSideChat continues with the messages of the conversation it came
// from, keeps its own start, and stays readable once that one is deleted or
// can't be read.
func TestCodexSideChat(t *testing.T) {
	message := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":"hello"}}}`
	parent := writeTranscript(t, codexMetaLine(talk, `"cli"`), message)
	side := writeTranscript(t, fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"source":"cli",`+
		`"timestamp":"2026-11-04T06:00:00Z","history_base":{"thread_id":%q,"end_byte_offset":100000}}}`, fresh, talk), message)

	for want, files := range map[int]map[string]string{2: {talk: parent, fresh: side}, 1: {fresh: side}} {
		s, err := codexSession(side, files, 5, time.Time{})
		if err != nil || len(s.Messages) != want || s.SessionID != fresh || s.Started().UTC().Hour() != 6 {
			t.Errorf("got %+v, %v; want %d messages", s, err, want)
		}
	}

	s, err := codexSession(side, map[string]string{talk: parent + ".gone"}, 5, time.Time{})
	if !errors.Is(err, os.ErrNotExist) || len(s.Messages) != 1 || s.SessionID != fresh {
		t.Errorf("unreadable parent: %+v, %v", s, err)
	}

	// It doesn't matter once there are enough messages without it.
	s = Session{Codex: true, Transcript: side, Rollouts: map[string]string{talk: parent + ".gone"}}
	if messages, err := s.lastMessages(1); err != nil || len(messages) != 1 {
		t.Errorf("enough messages: %+v, %v", messages, err)
	}
	if messages, err := s.lastMessages(2); !errors.Is(err, os.ErrNotExist) || len(messages) != 1 {
		t.Errorf("a missing message: %+v, %v", messages, err)
	}
}
