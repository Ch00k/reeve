package main

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// writeScreen shows text in a pane whose program shows nothing itself.
func writeScreen(t *testing.T, id, text string) {
	t.Helper()
	terminal, err := os.OpenFile(findPane(t, id).terminal, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close() }()

	if _, err := terminal.WriteString(text); err != nil {
		t.Fatal(err)
	}
	last := text[strings.LastIndex(strings.TrimSpace(text), "\n")+1:]
	waitFor(t, "the text on the screen", func() bool {
		screen, err := capturePane(id)
		return err == nil && strings.Contains(screen, strings.TrimSpace(last))
	})
}

// splitWindow opens another pane in the window of a pane.
func splitWindow(t *testing.T, pane string, command ...string) string {
	t.Helper()
	return runTmux(t, append([]string{"split-window", "-P", "-F", "#{pane_id}", "-t", pane}, command...)...)
}

// openPane returns the text of a pane's page.
func openPane(t *testing.T, shared *snapshots, id string) string {
	t.Helper()
	w := get(shared, paneAddress(id))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("status %d, headers %v", w.Code, w.Header())
	}
	return w.Body.String()
}

// TestPanePage shows the screen of a waiting agent as text, and of the other
// panes in its window only what they do. Each page leads to all of them.
func TestPanePage(t *testing.T) {
	requireProgram(t, "bash")
	bin := filepath.Join(installStandIns(t), "bin")
	agent := startTmux(t, "-s", "work", "-n", "<b>api</b>", "env", filepath.Join(bin, "claude"))
	runTmux(t, "set-option", "-g", "remain-on-exit", "on")
	shell := splitWindow(t, agent, "-c", "/", "env", "bash", "--noprofile", "--norc")
	busy := splitWindow(t, agent, "env", "cat")
	ended := splitWindow(t, agent, "true")
	runTmux(t, "select-layout", "-t", agent, "tiled")

	claude := waitForAgent(t, agent, "claude", 0)
	waitForAgent(t, busy, "cat", 0)
	waitFor(t, "the prompt", func() bool {
		pane := findPane(t, shell)
		return foregroundOf(t, pane).name == "bash" && !isCanonical(t, pane)
	})
	waitFor(t, "the end of a program", func() bool { return findPane(t, ended).pid == 0 })
	writeScreen(t, agent, "Run \u202e<make>\u202c?\r\n───────\r\n 1. Yes\r\n 2. No\r\n")

	a := installAgents(t)
	writeSessionFile(t, a.list, fmt.Sprintf(
		`[{"pid":%d,"sessionId":"one","kind":"interactive","status":"waiting","waitingFor":"permission prompt"}]`,
		claude.pid,
	))

	shared := &snapshots{}
	page := openPane(t, shared, agent)
	requireInOrder(
		t,
		page,
		"<title>&lt;b&gt;api&lt;/b&gt;</title>",
		`hx-get="/panes/0/updates"`,
		`href="/"`,
		"<b>&lt;b&gt;api&lt;/b&gt;</b><small>work</small>",
		`<a id="tab-0" href="/panes/0" aria-current="page"><i>0</i> Claude <span class="w">Waiting</span></a>`,
		"<pre>\nRun &lt;make&gt;?\n 1. Yes\n 2. No</pre>",
	)
	for id, label := range map[string]string{shell: "bash", busy: "cat", ended: "exited"} {
		link := regexp.MustCompile(fmt.Sprintf(`href="%s"><i>[1-3]</i> %s</a>`, paneAddress(id), label))
		if !link.MatchString(page) {
			t.Errorf("no link %s in %s", link, page)
		}
	}

	requireInOrder(t, openPane(t, shared, shell), `aria-current="page">`, "<h2>Idle shell</h2><code>/</code>")
	requireInOrder(t, openPane(t, shared, busy), "<h2>Running cat</h2>")
	requireInOrder(t, openPane(t, shared, ended), "<h2>Exited</h2>")
	for _, id := range []string{shell, busy, ended} {
		if strings.Contains(openPane(t, shared, id), "<pre>") {
			t.Errorf("the page of %s has a screen", id)
		}
	}

	// A command that runs in the shell itself, and a shell started in it. The
	// page of a pane does not wait for the next snapshot.
	runTmux(t, "send-keys", "-t", shell, "read", "Enter")
	waitFor(t, "read in the shell", func() bool { return isCanonical(t, findPane(t, shell)) })
	requireInOrder(t, openPane(t, shared, shell), "<h2>Running bash</h2>")

	runTmux(t, "send-keys", "-t", shell, "Enter", "bash --noprofile --norc", "Enter")
	waitFor(t, "a shell in the shell", func() bool {
		pane := findPane(t, shell)
		foreground := foregroundOf(t, pane)
		return foreground.name == "bash" && foreground.pid != pane.pid && !isCanonical(t, pane)
	})
	requireInOrder(t, openPane(t, shared, shell), "<h2>Running bash</h2>")
}

// TestConversationPage shows the last messages of a matched agent: its replies as
// Markdown, and what the user typed as it is. The screen takes their place on
// request, and while the agent waits. New messages don't wait for the next
// snapshot. Above the prompt box, the page says what the agent does while it works.
func TestConversationPage(t *testing.T) {
	pane := startTmux(t, "env", filepath.Join(installStandIns(t), "bin", "claude"))
	claude := waitForAgent(t, pane, "claude", 0)
	writeScreen(t, pane, "Run make?")
	a := installAgents(t)
	list := func(status string) {
		t.Helper()
		writeSessionFile(t, a.list, fmt.Sprintf(
			`[{"pid":%d,"sessionId":"one","kind":"interactive","status":%q}]`, claude.pid, status,
		))
	}
	transcript := filepath.Join(a.claude, "projects", "widgets", "one.jsonl")
	var lines []string
	say := func(texts ...string) {
		t.Helper()
		for _, text := range texts {
			lines = append(lines, record(t, userText(text, "2026-11-04T05:01:00Z")))
		}
		writeSessionFile(t, transcript, strings.Join(lines, "\n")+"\n")
	}

	list("idle")
	shared := &snapshots{}
	requireInOrder(t, openPane(t, shared, pane), `id="conversation-one"`, "No messages found.")

	say("dropped")
	for i := range conversationLength - 2 {
		say(fmt.Sprintf("message %d", i))
	}
	say("Is <b>this</b>\n  *fine*?")
	lines = append(lines, record(t, assistantBlocks("2026-11-04T05:02:00Z", map[string]any{
		"type": "text", "text": "It is **fine**.",
	})))
	say()
	expire(shared)

	page := openPane(t, shared, pane)
	requireInOrder(
		t,
		page,
		`hx-get="/panes/0/updates"`,
		`href="/panes/0?view=screen">Screen</a>`,
		`id="conversation-one"`,
		`class="me" aria-label="you">message 0</article>`,
		`class="me" aria-label="you">message 27</article>`,
		`class="me" aria-label="you">Is &lt;b&gt;this&lt;/b&gt;`+"\n  *fine*?</article>",
		`class="ai" aria-label="claude"><p>It is <strong>fine</strong>.</p>`,
	)
	if strings.Contains(page, "dropped") || strings.Contains(page, "<pre>") {
		t.Errorf("more than the last messages in %s", page)
	}

	requireView := func(address, updates, otherView, content string) {
		t.Helper()
		requireInOrder(
			t,
			get(shared, address).Body.String(),
			`hx-get="`+updates+`"`,
			`class="switch" href="`+otherView+`"`,
			content,
		)
		requireInOrder(t, get(shared, updates).Body.String(), `class="switch" href="`+otherView+`"`, content)
	}
	const screen, talk = "<pre>\nRun make?</pre>", "It is <strong>fine</strong>"
	requireView("/panes/0?view=screen", "/panes/0/updates?view=screen", "/panes/0", screen)
	requireView("/panes/0?view=%22", "/panes/0/updates", "/panes/0?view=screen", talk)

	hold(shared)
	say("And <i>now</i>?")
	requireInOrder(t, get(shared, "/panes/0/updates").Body.String(), talk, "And &lt;i&gt;now&lt;/i&gt;?")

	const mayWait = " data-may-wait>"
	if page := get(shared, "/panes/0").Body.String(); strings.Contains(page, mayWait) {
		t.Errorf("an idle agent that may wait in %s", page)
	}

	list("busy")
	for field, want := range map[string]string{
		"description": `id="activity" value="Count &lt;parts&gt;">`,
		"command":     `id="activity" value="Count &lt;parts&gt;" data-command>`,
	} {
		tool := assistantBlocks("2026-11-04T05:03:00Z", map[string]any{
			"type": "tool_use", "id": "1", "name": "Bash", "input": map[string]any{field: "Count <parts>"},
		})
		writeSessionFile(t, transcript, strings.Join(append(slices.Clone(lines), record(t, tool)), "\n")+"\n")
		expire(shared)
		for _, view := range []string{"", "?view=screen"} {
			requireInOrder(t, get(shared, "/panes/0/updates"+view).Body.String(), want)
		}
	}
	say()

	// The state is unknown while the list fails.
	if err := os.Remove(a.list); err != nil {
		t.Fatal(err)
	}
	expire(shared)
	requireView("/panes/0", "/panes/0/updates", "/panes/0?view=conversation", screen)
	requireInOrder(t, get(shared, "/panes/0?view=conversation").Body.String(), mayWait)
	requireInOrder(t, get(shared, "/panes/0?view=screen").Body.String(), mayWait)
	requireInOrder(
		t,
		get(shared, "/panes/0/updates").Body.String(),
		`id="activity" value="May be working" data-unknown>`,
	)

	for _, status := range []string{"idle", "waiting"} {
		list(status)
		expire(shared)
		for _, view := range []string{conversationView, screenView} {
			if page := get(
				shared,
				"/panes/0/updates?view="+view,
			).Body.String(); strings.Contains(
				page,
				`id="activity"`,
			) {
				t.Errorf("an activity of an agent that is %s in %s", status, page)
			}
		}
	}
	requireView("/panes/0", "/panes/0/updates", "/panes/0?view=conversation", screen)
	requireView("/panes/0?view=screen", "/panes/0/updates?view=screen", "/panes/0?view=conversation", screen)
	requireView("/panes/0?view=conversation", "/panes/0/updates?view=conversation", "/panes/0?view=screen", talk)
	requireInOrder(
		t,
		get(shared, "/panes/0?view=conversation").Body.String(),
		`id="waits"`, `<a class="button main" href="/panes/0?view=screen">Answer</a>`, `id="keys"`,
	)

	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	hold(shared)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	requireInOrder(t, get(shared, "/panes/0?view=conversation").Body.String(), `role="alert"`, "one.jsonl")
	if w := get(shared, "/panes/0/updates?view=conversation"); w.Code != http.StatusInternalServerError {
		t.Errorf("update without a transcript: status %d, %s", w.Code, w.Body)
	}
	requireInOrder(t, logged.String(), "one.jsonl")
}

// TestNextAgent shows no conversation of the agent that ran in the pane before,
// while the snapshot still has it.
func TestNextAgent(t *testing.T) {
	requireProgram(t, "bash")
	claude := filepath.Join(installStandIns(t), "bin", "claude")
	pane := startTmux(t, "env", "bash", "--noprofile", "--norc")
	first := startAgent(t, pane, claude, 0)
	a := installAgents(t)
	writeSessionFile(t, a.list, fmt.Sprintf(`[{"pid":%d,"sessionId":"one","kind":"interactive"}]`, first.pid))

	shared := &snapshots{}
	requireInOrder(t, openPane(t, shared, pane), `id="conversation-one"`)
	hold(shared)
	runTmux(t, "send-keys", "-t", pane, "C-c")
	waitFor(t, "the prompt", func() bool { return foregroundOf(t, findPane(t, pane)).name == "bash" })
	startAgent(t, pane, claude, first.pid)
	page := openPane(t, shared, pane)
	requireInOrder(t, page, `id="screen"`)
	if strings.Contains(page, `<a class="switch"`) {
		t.Errorf("a conversation in %s", page)
	}
}

// TestCodexConversationPage finds the conversation by the id in Codex's title,
// also once it went on in another file. Without an id, the page says how to get
// one. With the id of something else, such as a subagent, it shows only the
// screen.
func TestCodexConversationPage(t *testing.T) {
	pane := startTmux(t, "env", filepath.Join(installStandIns(t), "bin", "codex"))
	waitForAgent(t, pane, "codex", 0)
	a := installAgents(t)
	said := func(kind, text string) string {
		return fmt.Sprintf(
			`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":%q,"content":%q}}}`, kind, text,
		)
	}
	first := []string{
		codexMetaLine(talk, `"cli"`),
		said("UserMessage", "Sort the parts"),
		said("AgentMessage", "By size"),
	}
	lockThread(t, a.codex, talk)
	writeRollout(t, a.codex, talk, first...)

	const help = "https://github.com/Ch00k/reeve/blob/main/docs/setup.md#terminal-title-of-codex"
	shared := &snapshots{}
	open := func(title string) string {
		t.Helper()
		runTmux(t, "select-pane", "-t", pane, "-T", title)
		expire(shared)
		return openPane(t, shared, pane)
	}

	requireInOrder(t, open("Parts"), help, `id="screen"`)
	page := open("Parts | " + shortID(helper))
	requireInOrder(t, page, `id="screen"`)
	if strings.Contains(page, help) || strings.Contains(page, `<a class="switch"`) {
		t.Errorf("a subagent: %s", page)
	}

	page = open("Parts | " + shortID(talk))
	requireInOrder(t, page, `aria-label="you">Sort the parts<`, `aria-label="codex"><p>By size</p>`)
	if strings.Contains(page, help) {
		t.Errorf("help in %s", page)
	}

	writeRollout(t, a.codex, talk+"_"+finished, fmt.Sprintf(
		`{"type":"session_meta","payload":{"id":%q,"source":"cli","history_base":{"thread_id":%q,"end_byte_offset":%d}}}`,
		talk,
		talk,
		len(strings.Join(first[:2], "\n"))+1,
	), said("AgentMessage", "By weight"))
	expire(shared)
	page = openPane(t, shared, pane)
	requireInOrder(t, page, "Sort the parts", "By weight")
	if strings.Contains(page, "By size") {
		t.Errorf("a dropped message in %s", page)
	}

	// Without the earlier file, the rest still shows and updates.
	earlier := filepath.Join(a.codex, "sessions", "2026", "11", "04", "rollout-2026-11-04T05-00-00-"+talk+".jsonl")
	hold(shared)
	if err := os.Remove(earlier); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{paneAddress(pane), paneAddress(pane) + "/updates"} {
		requireInOrder(t, get(shared, address).Body.String(), `role="alert"`, "By weight")
	}
}

// TestQuestionPage hides the prompt box for an approval and for a question, also if it
// is collapsed. Another question of Claude Code keeps it.
func TestQuestionPage(t *testing.T) {
	line := strings.Repeat("─", 100)
	for title, test := range map[string]struct {
		agent  string
		screen string
		waits  bool
	}{
		"an approval":                 {"codex", permissionPrompt("codex", "make test", 0, 100, false), true},
		"a question":                  {"codex", question("codex", "choices", "size", "", 0, 100), true},
		"a collapsed question":        {"codex", collapsedQuestion + line + "\n› Ask Codex to do anything\n" + line, true},
		"a dialog without a session":  {"claude", permissionPrompt("claude", "make test", 0, 100, false), true},
		"a dialog in another wording": {"claude", permissionPrompt("claude", "make test", 0, 100, true), false},
	} {
		t.Run(title, func(t *testing.T) {
			pane := startTmux(t, "env", filepath.Join(installStandIns(t), "bin", test.agent))
			waitForAgent(t, pane, test.agent, 0)
			installAgents(t)
			writeScreen(t, pane, strings.ReplaceAll(test.screen, "\n", "\r\n"))

			page := openPane(t, &snapshots{}, pane)
			if got := strings.Contains(page, `<input type="hidden" name="waits" value="true">`); got != test.waits {
				t.Errorf("waits: %t, want %t", got, test.waits)
			}
			if got := strings.Contains(page, `id="cancels"`); got != test.waits {
				t.Errorf("offers Cancel: %t, want %t", got, test.waits)
			}
		})
	}
}

// TestCancelPage offers Cancel for what Escape closes on the screen of an agent that
// doesn't work, which is all but a prompt without completions. While the agent works,
// Stop takes its place.
func TestCancelPage(t *testing.T) {
	line := strings.Repeat("─", 100)
	// The box comes last, so that the cursor stays in it.
	prompt := func(below string) string { return "\x1b[3H" + line + "\n" + below + "\x1b[H" + line + "\n❯ /hel" }
	for title, test := range map[string]struct {
		status string
		screen string
		offers bool
	}{
		"a prompt":               {"idle", prompt(""), false},
		"completions":            {"idle", prompt(" ❯ /help   Show help"), true},
		"a menu":                 {"idle", "Select a model", true},
		"a menu while it works":  {"busy", "Select a model", false},
		"a menu while it may":    {"unknown", "Select a model", false},
		"a question in the list": {"waiting", prompt(""), true},
	} {
		t.Run(title, func(t *testing.T) {
			pane := startTmux(t, "env", filepath.Join(installStandIns(t), "bin", "claude"))
			claude := waitForAgent(t, pane, "claude", 0)
			writeSessionFile(t, installAgents(t).list, claudeList(claude.pid, talk, test.status))
			writeScreen(t, pane, strings.ReplaceAll(test.screen, "\n", "\r\n"))

			page := get(&snapshots{}, "/panes/0?view=screen").Body.String()
			if got := strings.Contains(page, `id="cancels"`); got != test.offers {
				t.Errorf("offers Cancel: %t, want %t, in %s", got, test.offers, page)
			}
		})
	}
}

// TestEndedAgent shows no screen once the agent has ended, also while the
// snapshot still has it.
func TestEndedAgent(t *testing.T) {
	requireProgram(t, "bash")
	bin := filepath.Join(installStandIns(t), "bin")
	pane := startTmux(t, "env", "bash", "--noprofile", "--norc")
	startAgent(t, pane, filepath.Join(bin, "claude"), 0)
	installAgents(t)

	shared := &snapshots{}
	requireInOrder(t, openPane(t, shared, pane), "<pre>")
	hold(shared)
	runTmux(t, "send-keys", "-t", pane, "C-c")
	waitFor(t, "the prompt", func() bool {
		p := findPane(t, pane)
		return foregroundOf(t, p).pid == p.pid && !isCanonical(t, p)
	})
	page := openPane(t, shared, pane)
	requireInOrder(t, page, "<i>0</i> Claude</a>", "<h2>Idle shell</h2>")
	if strings.Contains(page, "<pre>") {
		t.Errorf("the screen of the shell in %s", page)
	}
}

// TestScriptPane shows no screen of a script: one that runs an agent behind its
// own output or behind an editor, and one whose program handles each key itself,
// as a shell does at its prompt.
func TestScriptPane(t *testing.T) {
	requireProgram(t, "bash")
	claude := filepath.Join(installStandIns(t), "bin", "claude")
	behind := startTmux(t, "bash", "-c", "'"+claude+"' sleep 1000 & cat")
	editor := splitWindow(t, behind, "bash", "-c", "'"+claude+"' sleep 1000 & stty -icanon; cat; true")
	reader := splitWindow(t, behind, "bash", "-c", "stty -icanon; cat; true")
	for _, pane := range []string{behind, editor} {
		waitFor(t, "the agent behind the script", func() bool {
			return foregroundOf(t, findPane(t, pane)).name == "claude"
		})
	}
	for _, id := range []string{editor, reader} {
		waitFor(t, "the program of the script", func() bool {
			pane := findPane(t, id)
			return !isCanonical(t, pane) && slices.ContainsFunc(listProcesses(t), func(p process) bool {
				return p.session == pane.pid && p.name == "cat"
			})
		})
	}
	installAgents(t)

	shared := &snapshots{}
	for id, state := range map[string]string{
		behind: "Running claude", editor: "Running claude", reader: "Running bash",
	} {
		page := openPane(t, shared, id)
		requireInOrder(t, page, "<h2>"+state+"</h2>")
		if strings.Contains(page, "<pre>") {
			t.Errorf("the screen of a script in %s", page)
		}
	}
}

// TestIsShell knows the shells of the system, which can be without a list of
// them, and not the other programs that Debian puts on it.
func TestIsShell(t *testing.T) {
	_, err := os.Stat("/etc/shells")
	for name, want := range map[string]bool{
		"sh": err == nil, "bash": true, "zsh": true, "fish": true, "tmux": false, "screen": false, "cat": false, "": false,
	} {
		if got := isShell(name); got != want {
			t.Errorf("%q: %t, want %t", name, got, want)
		}
	}
}

// TestUnreadablePane shows a pane whose processes can't be read, as those of
// another user can be. Process 1 always runs and has no terminal. The window has
// no name, which leaves the page's title to the app.
func TestUnreadablePane(t *testing.T) {
	windows := []tmuxWindow{{panes: []tmuxPane{{id: "%0", pid: 1, directory: "/parts"}}}}
	shared := &snapshots{last: snapshot{tmux: []tmuxSession{{windows: windows}}}}
	hold(shared)
	requireInOrder(
		t, openPane(t, shared, "%0"), "<title>Pane</title>", "<h2>Unknown command</h2>", "<code>/parts</code>",
	)
}

// TestUnreadableTerminal reports that the terminal of an agent can't be read. The
// page of a program that runs in a shell doesn't need it.
func TestUnreadableTerminal(t *testing.T) {
	requireProgram(t, "bash")
	pane := startTmux(t, "env", filepath.Join(installStandIns(t), "bin", "claude"))
	waitForAgent(t, pane, "claude", 0)
	unreadable := findPane(t, pane)
	unreadable.terminal = filepath.Join(t.TempDir(), "none")
	current, err := currentPane(unreadable)
	if err == nil || !current.foreground.isAgent() || current.showsAgent() {
		t.Errorf("got %+v, error %v", current, err)
	}

	program := splitWindow(t, pane, "env", "bash", "--noprofile", "--norc")
	runTmux(t, "send-keys", "-t", program, "cat", "Enter")
	waitForAgent(t, program, "cat", 0)
	unreadable = findPane(t, program)
	unreadable.terminal = filepath.Join(t.TempDir(), "none")
	if current, err := currentPane(unreadable); err != nil || current.foreground.name != "cat" {
		t.Errorf("a program in a shell: got %+v, error %v", current, err)
	}
}

// TestFailedCapture says on the page of an agent why its screen can't be read.
// An update fails, so that the browser keeps the last screen.
func TestFailedCapture(t *testing.T) {
	pane := startTmux(t, "env", filepath.Join(installStandIns(t), "bin", "claude"))
	waitForAgent(t, pane, "claude", 0)
	a := installAgents(t)
	shared := &snapshots{}
	openPane(t, shared, pane)
	hold(shared)

	tmux := filepath.Join(filepath.Dir(a.list), "tmux")
	writeSessionFile(t, tmux, "#!/bin/sh\necho broken >&2\nexit 1\n")
	if err := os.Chmod(tmux, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(tmux)+string(os.PathListSeparator)+os.Getenv("PATH"))
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	requireInOrder(t, openPane(t, shared, pane), `role="alert"`, "tmux display-message", "broken")
	if w := get(shared, paneAddress(pane)+"/updates"); w.Code != http.StatusInternalServerError {
		t.Errorf("update: status %d, %s", w.Code, w.Body)
	}
	requireInOrder(t, logged.String(), "tmux display-message", "broken")
}

// TestPaneUpdate answers with the changed part of a pane's page, and with
// nothing while the browser shows the current one.
func TestPaneUpdate(t *testing.T) {
	bin := filepath.Join(installStandIns(t), "bin")
	pane := startTmux(t, "-n", "<parts>", "env", filepath.Join(bin, "codex"))
	waitForAgent(t, pane, "codex", 0)
	installAgents(t)

	shown := func(page string) string {
		t.Helper()
		match := regexp.MustCompile(`name="shown" value="([0-9a-f]{64})"`).FindStringSubmatch(page)
		if match == nil {
			t.Fatalf("no digest in %s", page)
		}
		return match[1]
	}
	shared := &snapshots{}
	first := shown(openPane(t, shared, pane))
	updates := paneAddress(pane) + "/updates?shown="
	if w := get(shared, updates+first); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Errorf("unchanged: status %d, %s", w.Code, w.Body)
	}

	writeScreen(t, pane, "Sorting the parts")
	w := get(shared, updates+first)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "<html") {
		t.Errorf("changed: status %d, %s", w.Code, w.Body)
	}
	requireInOrder(t, w.Body.String(), "<title>&lt;parts&gt;</title>", "Codex</a>", "Sorting the parts")
	if w := get(shared, updates+shown(w.Body.String())); w.Code != http.StatusNoContent {
		t.Errorf("unchanged again: status %d, %s", w.Code, w.Body)
	}
}

// TestMissingPane says why there is no pane to show, on its page and in an
// update of a page that is open: it has closed, or tmux ended, does not answer
// or is not installed. A pane that has closed since the last snapshot shows that
// its program ended.
func TestMissingPane(t *testing.T) {
	bin := filepath.Join(installStandIns(t), "bin")
	pane := startTmux(t, "env", filepath.Join(bin, "claude"))
	other := splitWindow(t, pane, "env", "cat")
	waitForAgent(t, pane, "claude", 0)
	installAgents(t)

	shared := &snapshots{}
	requireMissing := func(id, reason string) {
		t.Helper()
		for path, status := range map[string]int{
			paneAddress(id):              http.StatusNotFound,
			paneAddress(id) + "/updates": http.StatusOK,
		} {
			w := get(shared, path)
			if w.Code != status {
				t.Errorf("%s: status %d, want %d", path, w.Code, status)
			}
			requireInOrder(t, w.Body.String(), "<h2>"+reason+"</h2>", `<a href="/">All sessions</a>`)
		}
	}

	requireMissing("%99", "This pane is closed.")
	requireMissing("<b>", "This pane is closed.")
	// The updates ask for the same pane as the page.
	requireInOrder(t, get(shared, "/panes/%250").Body.String(), `hx-get="/panes/%250/updates"`, "This pane is closed.")
	openPane(t, shared, pane)
	hold(shared)
	runTmux(t, "kill-pane", "-t", pane)
	waitFor(t, "the end of the agent", func() bool {
		return strings.Contains(openPane(t, shared, pane), "<h2>Exited</h2>")
	})
	expire(shared)
	requireMissing(pane, "This pane is closed.")
	runTmux(t, "kill-pane", "-t", other)
	expire(shared)
	requireMissing(other, "No tmux session is running.")

	programs := t.TempDir()
	t.Setenv("PATH", programs)
	expire(shared)
	requireMissing(other, "tmux was not found in the PATH of this server.")

	tmux := filepath.Join(programs, "tmux")
	writeSessionFile(t, tmux, "#!/bin/sh\necho broken >&2\nexit 1\n")
	if err := os.Chmod(tmux, 0o700); err != nil {
		t.Fatal(err)
	}
	expire(shared)
	requireMissing(other, "tmux does not answer.")
	requireInOrder(t, get(shared, paneAddress(other)).Body.String(), `role="alert"`, "tmux list-panes", "broken")
}
