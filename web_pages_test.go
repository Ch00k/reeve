package main

import (
	"fmt"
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
	localWeb(shared, nil).ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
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
				"type": "text", "text": "Use <script>alert(2)</script>",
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

	claudeTexts := []string{
		"Fix &lt;img src=x onerror=alert(1)&gt;",
		"claude: Use &lt;script&gt;alert(2)&lt;/script&gt;",
	}
	codexTexts := []string{"Parts list", "you: Sort the parts"}
	texts := func(claudeState, codexState string) []string {
		all := []string{
			"<h2>other</h2>",
			"0: trial",
			`value="0"`,
			`<a href="/panes/3">Claude Code</a>: no conversation found`,
			"7: ended",
			`<a href="/panes/4">exited</a>`,
		}
		all = append(
			all,
			"<h2>work</h2>",
			"0: &lt;b&gt;api&lt;/b&gt;",
			`value="0"`,
			`<a href="/panes/0">Claude Code</a>: `+claudeState,
		)
		all = append(append(all, claudeTexts...), `value="1"`, `<a href="/panes/1">Codex</a>: `+codexState)
		return append(append(all, codexTexts...), "5: logs", `<a href="/panes/2">cat</a>`)
	}

	shared := &snapshots{}
	page := openPage(t, shared)
	requireInOrder(t, page, texts("idle", "busy")...)
	if strings.Contains(page, `role="alert"`) {
		t.Errorf("unexpected error in %s", page)
	}

	if err := os.Remove(a.list); err != nil {
		t.Fatal(err)
	}
	expire(shared)
	page = openPage(t, shared)
	requireInOrder(t, page, texts("unknown", "busy")...)
	requireInOrder(t, page, `role="alert"`, "claude agents --json")

	writeSessionFile(t, a.list, list)
	locks := filepath.Join(a.codex, "thread-writer-locks")
	if err := os.Rename(locks, locks+"-moved"); err != nil {
		t.Fatal(err)
	}
	writeSessionFile(t, locks, "")
	expire(shared)
	page = openPage(t, shared)
	requireInOrder(t, page, texts("idle", "unknown")...)
	requireInOrder(t, page, `role="alert"`, "thread-writer-locks")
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
	notices := regexp.MustCompile(`<p>(.*)</p>`)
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
		requireInOrder(t, page, `role="alert"`, "tmux list-panes: context deadline exceeded")
		if found := notices.FindAllString(page, -1); len(found) != 0 {
			t.Errorf("notices %q", found)
		}
	})
}

// TestMissingClaudeNotice says that Claude Code is missing only if a pane runs
// it, as Codex alone is enough.
func TestMissingClaudeNotice(t *testing.T) {
	for name, want := range map[string]int{"claude": 1, "codex": 0} {
		page := newSessionsPage(snapshot{
			tmux:    []tmuxSession{{name: "work"}},
			panes:   map[string]terminalPane{"%0": {foreground: process{name: name}}},
			missing: map[string]bool{"claude": true},
		})
		if len(page.Notices) != want {
			t.Errorf("%s in the pane: notices %q", name, page.Notices)
		}
	}
}

// TestUnreadableCommand shows a pane whose program can't be read.
func TestUnreadableCommand(t *testing.T) {
	windows := []tmuxWindow{{panes: []tmuxPane{{id: "%0", pid: 1, directory: "/parts"}}}}
	w := httptest.NewRecorder()
	renderPage(w, http.StatusOK, "sessions.html", newSessionsPage(snapshot{tmux: []tmuxSession{{windows: windows}}}))
	requireInOrder(t, w.Body.String(), "unknown command", "/parts")
}
