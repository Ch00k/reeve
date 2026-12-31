package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeSessionFile(t *testing.T, path, text string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestCodexSessions lists a thread only while its writer holds the lock.
// An active lock without a rollout and a saved conversation stay out of the list.
func TestCodexSessions(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".codex")
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("REEVE_CLAUDE_CONFIG_DIRS", "")

	lockDir := filepath.Join(dir, "thread-writer-locks")
	var writer *os.File
	for _, id := range []string{"active", "saved", "empty"} {
		path := filepath.Join(lockDir, id+".lock")
		writeSessionFile(t, path, "")
		if id == "saved" {
			continue
		}

		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		if id == "active" {
			writer = f
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
	}

	writeSessionFile(t, filepath.Join(dir, "session_index.jsonl"), `{"id":"active","thread_name":"First"}
{"id":"active","thread_name":"Review changes"}
`)
	rollout := filepath.Join(dir, "sessions", "2026", "11", "04", "rollout-2026-11-04T05-00-00-")
	writeSessionFile(t, rollout+"saved.jsonl", `{"type":"session_meta","payload":{"id":"saved","source":"cli"}}`)
	writeSessionFile(
		t,
		rollout+"active.jsonl",
		`{"type":"session_meta","payload":{"id":"active","source":"cli","cwd":"/srv","timestamp":"2026-11-04T05:00:00Z"}}
{"type":"event_msg","payload":{"type":"task_started"}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"first"}]}}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"context"}]}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"review"}]}}}
{"type":"event_msg","timestamp":"2026-11-04T05:03:00Z","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"type":"Text","text":"done"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","content":"command"}}}
{"type":"event_msg","payload":{"type":"task_complete"}}
{"type":"event_`,
	)

	result := loadSessions(2)
	sessions, err := result.sessions, result.err
	if err != nil || len(sessions) != 1 {
		t.Fatalf("got %+v, %v", sessions, err)
	}

	s := sessions[0]
	start := time.Date(2026, 11, 4, 5, 0, 0, 0, time.UTC)
	if !s.Codex || s.SessionID != "active" || s.Title != "Review changes" || s.Cwd != "/srv" ||
		s.Activity() != "idle" || s.Kind != "cli" || !s.Started().Equal(start) {
		t.Errorf("session %+v", s)
	}

	if len(s.Messages) != 2 || s.Messages[0].Role != "user" || s.Messages[0].Text != "review" ||
		s.Messages[1].Role != "assistant" || s.Messages[1].Text != "done" || !s.Messages[1].Time.Equal(start.Add(3*time.Minute)) {
		t.Errorf("messages %+v", s.Messages)
	}

	t.Setenv("HOME", "")
	t.Setenv("CODEX_HOME", dir)
	result = loadSessions(2)
	sessions, err = result.sessions, result.err
	if err != nil || len(sessions) != 1 {
		t.Fatalf("using CODEX_HOME: got %+v, %v", sessions, err)
	}

	if err := os.Symlink("missing", rollout+"empty.jsonl"); err != nil {
		t.Fatal(err)
	}
	sessions, err = codexSessions(home, 2, nil)
	if !errors.Is(err, os.ErrNotExist) || len(sessions) != 1 || sessions[0].SessionID != "active" {
		t.Errorf("missing rollout: got %+v, %v", sessions, err)
	}
	if err := os.Remove(rollout + "empty.jsonl"); err != nil {
		t.Fatal(err)
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	sessions, err = codexSessions(t.TempDir(), 2, nil)
	if err != nil || len(sessions) != 0 {
		t.Errorf("after close: got %+v, %v", sessions, err)
	}
}

// TestCodexTurnState reads the latest turn state across a large tool result,
// keeping each conversational message once.
func TestCodexTurnState(t *testing.T) {
	path := writeTranscript(t,
		`{"type":"session_meta","payload":{"id":"123456789","source":"exec"}}`,
		`{"type":"event_msg","payload":{"type":"turn_aborted"}}`,
		`{"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":"question"}}}`,
		`{"type":"turn_context","payload":{"cwd":"/current"}}`,
		strings.Repeat("x", 2*transcriptTailChunk),
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":"answer"}}}`,
	)

	s, err := codexSession(path, nil, 2, time.Time{})
	if err != nil || s.Cwd != "/current" || s.Name != "23456789" || s.Activity() != "busy" || len(s.Messages) != 2 ||
		s.Messages[0].Text != "question" || s.Messages[1].Text != "answer" {
		t.Fatalf("got %+v, %v", s, err)
	}
}

// TestCodexReadOnly shows Codex messages and the key for the tmux pane, and
// offers no way to stop the session.
func TestCodexReadOnly(t *testing.T) {
	t.Setenv("TMUX", "test")
	s := Session{Codex: true, Name: "thread", Messages: []Message{{Role: "assistant", Text: "answer"}}}
	m := sizedModel(t, s)
	if m.cells(s)[sourceColumn] != "codex" || strings.Contains(m.renderHelp(), "stop") ||
		!strings.Contains(m.renderHelp(), "tmux") {
		t.Errorf("Codex row %v, help %q", m.cells(s), m.renderHelp())
	}

	m = update(t, m, key("s"))
	if m.confirming != noAction || !strings.Contains(m.status, "read-only") {
		t.Errorf("confirmation %v, status %q", m.confirming, m.status)
	}

	m = update(t, m, key("m"))
	if !strings.Contains(m.renderMessagesWindow(), "codex:") {
		t.Errorf("missing Codex label in %q", m.renderMessagesWindow())
	}
}

// TestCodexResume reads the client's name and the latest working directory.
func TestCodexResume(t *testing.T) {
	path := writeTranscript(t,
		`{"type":"session_meta","payload":{"id":"session","source":{"custom":"client"},"cwd":"/start"}}`,
		`{"type":"event_msg","timestamp":"2026-11-04T05:00:00Z","payload":{"type":"task_started"}}`,
		`{"type":"turn_context","payload":{"cwd":"/turn"}}`,
		`{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"cwd":"/resume"}}}`,
	)

	s, err := codexSession(path, nil, 1, time.Date(2026, 11, 4, 6, 0, 0, 0, time.UTC))
	if err != nil || s.Kind != "client" || s.Cwd != "/resume" || s.Activity() != "idle" {
		t.Errorf("resumed session %+v, %v", s, err)
	}

	path = writeTranscript(t, `{"type":"session_meta","payload":{"id":"child","source":{"subagent":"review"}}}`)
	s, err = codexSession(path, nil, 1, time.Time{})
	if err != nil || s.SessionID != "" {
		t.Errorf("subagent %+v, %v", s, err)
	}
}

// TestCodexTitles reads titles after a long index record and a final line without a newline.
func TestCodexTitles(t *testing.T) {
	dir := t.TempDir()
	writeSessionFile(t, filepath.Join(dir, "session_index.jsonl"), strings.Repeat("x", 70000)+"\n"+
		`{"id":"thread","thread_name":"title"}`)
	titles, err := codexTitles(dir)
	if got := titles["thread"]; err != nil || got != "title" {
		t.Errorf("title %q, err %v", got, err)
	}
}

// TestCodexSessionsDirectoryError reports failures to list active transcripts.
func TestCodexSessionsDirectoryError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	lock := filepath.Join(dir, "thread-writer-locks", "active.lock")
	writeSessionFile(t, lock, "")
	f, err := os.OpenFile(lock, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	writeSessionFile(t, filepath.Join(dir, "sessions"), "")
	if _, err := codexSessions(dir, 1, nil); !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("expected directory error, got %v", err)
	}
}

// TestLinkedRolloutDirectory finds transcripts under a linked year.
func TestLinkedRolloutDirectory(t *testing.T) {
	root, year := t.TempDir(), t.TempDir()
	if err := os.Symlink(year, filepath.Join(root, "2026")); err != nil {
		t.Fatal(err)
	}
	writeSessionFile(t, filepath.Join(year, "11", "04", "rollout-active.jsonl"), "")
	paths, err := codexRollouts(root)
	if err != nil || len(paths) != 1 {
		t.Errorf("rollouts %v, error %v", paths, err)
	}
}

// TestWriterFileIdentity verifies a real Linux lock against the file its owner has open.
func TestWriterFileIdentity(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux reports lock owners through procfs")
	}
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "active.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	writeSessionFile(t, filepath.Join(dir, "other.lock"), "")
	for _, name := range []string{"active.lock", "other.lock"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		held, err := holdsWriterLock(strconv.Itoa(os.Getpid()), info)
		if err != nil || held != (name == "active.lock") {
			t.Errorf("%s held %t, %v", name, held, err)
		}
	}
}

// TestRolloutDateTree skips missing years and backups containing the same thread.
func TestRolloutDateTree(t *testing.T) {
	root, year := t.TempDir(), t.TempDir()
	if err := os.Symlink(year, filepath.Join(root, ".backup")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(root, "2024")); err != nil {
		t.Fatal(err)
	}

	writeSessionFile(t, filepath.Join(year, "01", "05", "rollout-active.jsonl"), "")
	live := filepath.Join(root, "2026", "01", "05", "rollout-active.jsonl")
	writeSessionFile(t, live, "")
	paths, err := codexRollouts(root)
	if err != nil || len(paths) != 1 || paths[0] != live {
		t.Errorf("rollouts %v, error %v", paths, err)
	}
}
