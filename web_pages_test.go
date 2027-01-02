package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// agents are stand-ins for the data of Claude Code and Codex.
type agents struct {
	// list is the file with what claude agents prints. Without it, the
	// command fails.
	list string
	// calls gets a line for each time that the command runs.
	calls string
	// claude and codex are the directories with the data of each agent.
	claude, codex string
}

// installAgents puts a claude command into PATH that lists the sessions in a file.
func installAgents(t *testing.T) agents {
	t.Helper()
	dir := t.TempDir()
	a := agents{
		list:   filepath.Join(dir, "list.json"),
		calls:  filepath.Join(dir, "calls"),
		claude: filepath.Join(dir, "claude"),
		codex:  filepath.Join(dir, "codex"),
	}
	writeSessionFile(t, a.list, "[]")
	writeSessionFile(t, a.calls, "")
	if err := os.Mkdir(a.claude, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", a.claude)
	t.Setenv("REEVE_CLAUDE_CONFIG_DIRS", "")
	t.Setenv("CODEX_HOME", a.codex)

	path := os.Getenv("PATH")
	installClaude(t, fmt.Sprintf("echo called >> '%s'\ncat '%s' 2>/dev/null", a.calls, a.list))
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+path)
	return a
}

// get requests a path of the local web mode.
func get(shared *snapshots, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	localWeb(shared, nil, nil, nil).ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
	return w
}

// openPage returns the text of the start page.
func openPage(t *testing.T, shared *snapshots) string {
	t.Helper()
	w := get(shared, "/")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("status %d, headers %v", w.Code, w.Header())
	}
	return w.Body.String()
}

// renderSessions returns the text of a list of sessions.
func renderSessions(t *testing.T, content sessionsPart) string {
	t.Helper()
	part, _, err := renderPart("sessions", content)
	if err != nil {
		t.Fatal(err)
	}
	return string(part)
}

// expire makes the next page read the state again.
func expire(shared *snapshots) {
	shared.last.readAt = time.Now().Add(-2 * snapshotAge)
}

// hold keeps the state that the pages show from being read again.
func hold(shared *snapshots) {
	shared.last.readAt = time.Now().Add(time.Hour)
}

// requireInOrder checks that a page has all texts, in this order.
func requireInOrder(t *testing.T, page string, texts ...string) {
	t.Helper()
	rest := page
	for _, text := range texts {
		_, after, found := strings.Cut(rest, text)
		if !found {
			t.Fatalf("missing %q, or not in the order of %q, in %s", text, texts, page)
		}
		rest = after
	}
}

// TestSessionsPage lists the windows of two tmux sessions with their panes in
// tmux's order. Names and messages with HTML in them show as text. When the
// list of one agent fails, its session stays as unknown, and the other one is
// up to date.
func TestSessionsPage(t *testing.T) {
	bin := filepath.Join(installStandIns(t), "bin")
	claudePane := startTmux(t, "-s", "work", "-n", "<b>api</b>", "env", filepath.Join(bin, "claude"))
	codexPane := runTmux(
		t,
		"split-window",
		"-P",
		"-F",
		"#{pane_id}",
		"-t",
		claudePane,
		"env",
		filepath.Join(bin, "codex"),
	)
	logs := runTmux(t, "new-window", "-P", "-F", "#{pane_id}", "-t", "work:5", "-n", "logs", "env", "cat")
	unmatched := runTmux(
		t,
		"new-session",
		"-d",
		"-P",
		"-F",
		"#{pane_id}",
		"-s",
		"other",
		"-n",
		"trial",
		"env",
		filepath.Join(bin, "claude"),
	)
	runTmux(t, "set-option", "-g", "remain-on-exit", "on")
	ended := runTmux(t, "new-window", "-P", "-F", "#{pane_id}", "-t", "other:7", "-n", "ended", "true")

	claude := waitForAgent(t, claudePane, "claude", 0)
	waitForAgent(t, codexPane, "codex", 0)
	waitForAgent(t, unmatched, "claude", 0)
	waitForAgent(t, logs, "cat", 0)
	waitFor(t, "the end of a program", func() bool { return findPane(t, ended).pid == 0 })

	a := installAgents(t)
	list := fmt.Sprintf(
		`[{"pid":%d,"sessionId":"one","kind":"interactive","name":"api-1","status":"idle"}]`,
		claude.pid,
	)
	writeSessionFile(t, a.list, list)
	writeSessionFile(t, filepath.Join(a.claude, "projects", "api", "one.jsonl"),
		record(t, map[string]any{"type": "ai-title", "aiTitle": "Fix <img src=x onerror=alert(1)>"})+"\n"+
			record(t, assistantBlocks("2026-11-04T05:01:00Z", map[string]any{
				"type": "text", "text": "Use <script>alert(2)</script>\n\nand  then stop",
			})))

	lockThread(t, a.codex, talk)
	writeRollout(
		t,
		a.codex,
		talk,
		codexMetaLine(talk, `"cli"`),
		`{"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":"Sort the parts"}}}`,
	)
	writeSessionFile(
		t,
		filepath.Join(a.codex, "session_index.jsonl"),
		fmt.Sprintf(`{"id":%q,"thread_name":"Parts list"}`, talk),
	)
	runTmux(t, "select-pane", "-t", codexPane, "-T", shortID(talk))

	texts := func(counts, claudeState, codexState string) []string {
		return []string{
			`data-name="other"`,
			"<b>other</b> <small>1 agent</small>",
			`<i>0</i> <span class="nm">trial</span> </div>`,
			`href="/panes/3"`,
			"<i>0</i> <b>Claude</b> <span>No conversation found</span>",
			`<span class="age">`,
			`<i>7</i> <span class="nm">ended</span> <small>1 pane</small>`,
			`href="/panes/4"><i>0</i> <span>exited</span> <code>`,
			`data-name="work"`,
			"<b>work</b> <small>" + counts + "</small>",
			`<i>0</i> <span class="nm">&lt;b&gt;api&lt;/b&gt;</span> </div>`,
			`href="/panes/0"`,
			"<i>0</i> <b>Claude</b> <span>" + claudeState + "</span>",
			"Fix &lt;img src=x onerror=alert(1)&gt;",
			`<p class="m">Use &lt;script&gt;alert(2)&lt;/script&gt; and then stop</p>`,
			`href="/panes/1"`,
			"<i>1</i> <b>Codex</b> <span>" + codexState + "</span>",
			"Parts list",
			`<p class="m">You: Sort the parts</p>`,
			`<i>5</i> <span class="nm">logs</span> <small>1 pane</small>`,
			`href="/panes/2"><i>0</i> <span>cat</span> <code>`,
		}
	}
	const working = `<span class="working"></span>Working`
	const oneWorks = `<span class="busy"><span class="working"></span>1 working</span> 2 agents`

	shared := &snapshots{}
	page := openPage(t, shared)
	requireInOrder(t, page, texts(oneWorks, "Idle", working)...)
	if strings.Contains(page, `role="alert"`) {
		t.Errorf("unexpected error in %s", page)
	}

	if err := os.Remove(a.list); err != nil {
		t.Fatal(err)
	}
	expire(shared)
	page = openPage(t, shared)
	requireInOrder(t, page, texts(oneWorks, "Unknown", working)...)
	requireInOrder(t, page, `role="alert" data-may-wait>`, "claude agents --json")
	requireInOrder(t, openPage(t, &snapshots{}), `role="alert" data-may-wait>`, "No conversation found", "1 working")

	writeSessionFile(t, a.list, list)
	locks := filepath.Join(a.codex, "thread-writer-locks")
	if err := os.Rename(locks, locks+"-moved"); err != nil {
		t.Fatal(err)
	}
	writeSessionFile(t, locks, "")
	expire(shared)
	page = openPage(t, shared)
	requireInOrder(t, page, texts("2 agents", "Idle", "Unknown")...)
	requireInOrder(t, page, `role="alert" data-may-wait>`, "thread-writer-locks")
}

// TestSharedSnapshot reads the sessions once for many requests at the same
// time, again once that is too old, and never without a request.
func TestSharedSnapshot(t *testing.T) {
	a := installAgents(t)
	calls := func() int {
		t.Helper()
		data, err := os.ReadFile(a.calls)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "called")
	}

	shared := &snapshots{}
	if got := calls(); got != 0 {
		t.Errorf("read %d times without a request", got)
	}
	for round := 1; round <= 2; round++ {
		var requests sync.WaitGroup
		for range 20 {
			requests.Go(func() { shared.current() })
		}
		requests.Wait()
		if got := calls(); got != round {
			t.Errorf("read %d times, want %d", got, round)
		}
		expire(shared)
	}
}

// TestMissingProgramsPage says that tmux and both agents are missing, that
// tmux has no session, or that it does not answer.
func TestMissingProgramsPage(t *testing.T) {
	notices := regexp.MustCompile(`<p class="note">(.*)</p>`)
	for _, name := range []string{"HOME", "CODEX_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("REEVE_CLAUDE_CONFIG_DIRS", "")

	t.Run("missing", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		found := notices.FindAllString(openPage(t, &snapshots{}), -1)
		if len(found) != 2 || !strings.Contains(found[0], "tmux was not found") ||
			!strings.Contains(found[1], "Neither Claude Code nor Codex") {
			t.Errorf("notices %q", found)
		}
	})

	t.Run("not running", func(t *testing.T) {
		requireProgram(t, "tmux")
		installAgents(t)
		found := notices.FindAllString(openPage(t, &snapshots{}), -1)
		if len(found) != 1 || !strings.Contains(found[0], "No tmux session is running") {
			t.Errorf("notices %q", found)
		}
	})

	t.Run("not answering", func(t *testing.T) {
		installClaude(t, "echo '[]'")
		tmux := filepath.Join(os.Getenv("PATH"), "tmux")
		writeSessionFile(t, tmux, "#!/bin/sh\nexec /bin/sleep 20\n")
		if err := os.Chmod(tmux, 0o700); err != nil {
			t.Fatal(err)
		}
		page := openPage(t, &snapshots{})
		requireInOrder(t, page, `role="alert" data-may-wait>`, "tmux list-panes: context deadline exceeded")
		if found := notices.FindAllString(page, -1); len(found) != 0 {
			t.Errorf("notices %q", found)
		}
	})
}

// TestMissingClaudeNotice says that Claude Code is missing only if a pane runs
// it, as Codex alone is enough.
func TestMissingClaudeNotice(t *testing.T) {
	for name, want := range map[string]int{"claude": 1, "codex": 0} {
		part := newSessionsPart(snapshot{
			tmux:    []tmuxSession{{name: "work"}},
			panes:   map[string]terminalPane{"%0": {foreground: process{name: name}}},
			missing: map[string]bool{"claude": true},
		})
		if len(part.Notices) != want {
			t.Errorf("%s in the pane: notices %q", name, part.Notices)
		}
	}
}

// TestUnreadableCommand shows a pane whose program can't be read.
func TestUnreadableCommand(t *testing.T) {
	windows := []tmuxWindow{{panes: []tmuxPane{{id: "%0", pid: 1, directory: "/parts"}}}}
	page := renderSessions(t, newSessionsPart(snapshot{tmux: []tmuxSession{{windows: windows}}}))
	requireInOrder(t, page, "<i>0</i> <span>unknown</span> <code>/parts</code>")
}

// TestSessionsStates counts the agents of each tmux session, and those of them that
// wait and work, and shows what each one waits for. A window opens only if it has a pane without an agent.
// An error of something else than the sessions does not put their states in doubt.
func TestSessionsStates(t *testing.T) {
	now := time.Now()
	s := snapshot{
		panes: make(map[string]terminalPane),
		shown: make(map[string]Session),
		err:   errors.New("the limits can't be read"),
	}
	window := tmuxWindow{id: "@4", name: "api", index: 2, activity: now.Add(-3*time.Hour - time.Minute)}
	for i, session := range []Session{
		{Status: "waiting", WaitingFor: "permission prompt", Title: "Fix the rounding", Messages: []Message{
			{Role: "assistant", Text: strings.Repeat("é", 400), Time: now.Add(-12*time.Minute - 30*time.Second)},
		}},
		{Status: "waiting"},
		{Status: "busy", Codex: true},
		{Status: "idle"},
		{Status: "shell"},
		{Status: "unknown"},
	} {
		id := fmt.Sprintf("%%%d", i)
		name := "claude"
		if session.Codex {
			name = "codex"
		}
		window.panes = append(window.panes, tmuxPane{id: id, index: i + 1, pid: 1})
		s.panes[id] = terminalPane{foreground: process{name: name}}
		s.shown[id] = session
	}
	agents := window.panes
	window.panes = append(agents, tmuxPane{id: "%8", index: 7, pid: 1})
	linkedAgain := window
	linkedAgain.index = 8
	// A window can be in two sessions, and twice in one.
	s.tmux = []tmuxSession{
		{id: "$1", name: "work", windows: []tmuxWindow{window}},
		{id: "$2", name: "shared", windows: []tmuxWindow{window, linkedAgain}},
		{id: "$3", name: "calm", windows: []tmuxWindow{{id: "@5", panes: []tmuxPane{{id: "%9"}}}}},
		{id: "$4", name: "full", windows: []tmuxWindow{{id: "@6", panes: agents[3:4]}}},
	}

	page := renderSessions(t, newSessionsPart(s))
	requireInOrder(
		t,
		page,
		`role="alert">the limits`,
		`<small><span class="w">2 waiting</span> <span class="busy"><span class="working"></span>1 working</span> 6 agents</small>`,
		`id="window-1-4"`,
		"<small>1 more pane</small>",
		`id="pane-1-0" href="/panes/0" data-waiting>`,
		`<i>1</i> <b>Claude</b> <span>Waiting: permission prompt</span> <span class="age">12m</span>`,
		"Fix the rounding",
		`<p class="m">`+strings.Repeat("é", messageLength)+"</p>",
		`<span>Waiting</span> <span class="age">3h1m</span>`,
		`href="/panes/2">`,
		"<i>3</i> <b>Codex</b>",
		"Idle",
		"Idle",
		"Unknown",
		`<small><span class="w">2 waiting</span> <span class="busy"><span class="working"></span>1 working</span> 6 agents</small>`,
		`id="window-2-4"`,
		`id="pane-2-0"`,
		`id="window-2-4-2"`,
		"<i>8</i>",
		`id="pane-2-0-2" href="/panes/0"`,
		"<small>1 window</small>",
		`id="window-3-5" type="button" aria-expanded="false">`,
		"<small>1 pane</small>",
		`data-name="full"`,
		"<small>1 agent</small>",
		`<div class="win">`,
	)
}

func TestDocumentLinks(t *testing.T) {
	templates, err := fs.Glob(webFiles, "web/templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`"https://github\.com/Ch00k/reeve/blob/main/([^"#]+)#([^"]+)"`)
	var count int
	for _, name := range templates {
		content, err := webFiles.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, link := range pattern.FindAllStringSubmatch(string(content), -1) {
			count++
			path, heading := link[1], "# "+strings.ReplaceAll(link[2], "-", " ")+"\n"
			document, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("%s: %v", name, err)
			} else if !strings.Contains(strings.ToLower(string(document)), heading) {
				t.Errorf("%s links to #%s, which %s does not have", name, link[2], path)
			}
		}
	}
	if count == 0 {
		t.Error("no link to a document found")
	}
}

// TestSessionsUpdates answers with the list only if it is another one than the
// browser shows.
func TestSessionsUpdates(t *testing.T) {
	installAgents(t)
	shared := &snapshots{}
	shared.last.tmux = []tmuxSession{{id: "$1", name: "<work>"}}
	hold(shared)
	digest := regexp.MustCompile(`id="shown" name="shown" value="([0-9a-f]+)"`)
	shown := digest.FindStringSubmatch(openPage(t, shared))
	if shown == nil {
		t.Fatal("no digest on the page")
	}
	if w := get(shared, "/updates?shown="+shown[1]); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Errorf("unchanged: status %d, %s", w.Code, w.Body)
	}

	shared.last.tmux[0].name = "<parts>"
	w := get(shared, "/updates?shown="+shown[1])
	if w.Code != http.StatusOK {
		t.Errorf("changed: status %d", w.Code)
	}
	requireInOrder(t, w.Body.String(), "<title>Sessions</title>", "<b>&lt;parts&gt;</b>", `name="shown"`)
	if strings.Contains(w.Body.String(), "<main") {
		t.Errorf("a whole page in %s", w.Body)
	}
}
