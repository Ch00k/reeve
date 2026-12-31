package main

import (
	"os"
	"path/filepath"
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

	sessions, err := loadSessions(2)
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

	t.Setenv("CODEX_HOME", dir)
	sessions, err = codexSessions(t.TempDir(), 2)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("using CODEX_HOME: got %+v, %v", sessions, err)
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	sessions, err = codexSessions(t.TempDir(), 2)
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
		strings.Repeat("x", 2*transcriptTailChunk),
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":"answer"}}}`,
	)

	s, err := codexSession(path, 2)
	if err != nil || s.Name != "23456789" || s.Activity() != "busy" || len(s.Messages) != 2 ||
		s.Messages[0].Text != "question" || s.Messages[1].Text != "answer" {
		t.Fatalf("got %+v, %v", s, err)
	}
}

// TestCodexReadOnly shows Codex messages and keeps Claude actions unavailable.
func TestCodexReadOnly(t *testing.T) {
	t.Setenv("TMUX", "test")
	s := Session{Codex: true, Name: "thread", Messages: []Message{{Role: "assistant", Text: "answer"}}}
	m := sizedModel(t, s)
	if m.cells(s)[sourceColumn] != "codex" || strings.Contains(m.renderHelp(), "stop") ||
		strings.Contains(m.renderHelp(), "tmux") {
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
