package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Codex holds an exclusive writer lock for each loaded thread. A lock file
// can outlive its writer, and opening a thread need not create a rollout.
func codexSessions(home string, count int) ([]Session, error) {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".codex")
	}

	locks := filepath.Join(dir, "thread-writer-locks")
	entries, err := os.ReadDir(locks)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	active := make(map[string]bool)
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".lock")
		if !ok || strings.HasPrefix(id, ".") || !entry.Type().IsRegular() {
			continue
		}

		held, err := writerLocked(filepath.Join(locks, entry.Name()))
		if err != nil {
			return nil, err
		}
		if held {
			active[id] = true
		}
	}
	if len(active) == 0 {
		return []Session{}, nil
	}

	paths, err := fs.Glob(os.DirFS(dir), "sessions/*/*/*/rollout-*.jsonl")
	if err != nil {
		return nil, err
	}

	titles := codexTitles(dir)
	sessions := make([]Session, 0, len(active))
	for _, path := range paths {
		// Rollouts are named rollout-YYYY-MM-DDTHH-MM-SS-<thread id>.jsonl.
		const prefix = "rollout-2006-01-02T15-04-05-"
		name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if len(name) <= len(prefix) || !active[name[len(prefix):]] {
			continue
		}

		id := name[len(prefix):]
		s, err := codexSession(filepath.Join(dir, path), count)
		if err != nil {
			return nil, err
		}
		if s.SessionID == id {
			s.ConfigDir = dir
			s.Title = titles[id]
			sessions = append(sessions, s)
			delete(active, id)
		}
	}

	return sessions, nil
}

func writerLocked(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// The last entry for a thread in the session index is its current title.
func codexTitles(dir string) map[string]string {
	f, err := os.Open(filepath.Join(dir, "session_index.jsonl"))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	titles := make(map[string]string)
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		var entry struct {
			ID    string `json:"id"`
			Title string `json:"thread_name"`
		}
		if json.Unmarshal(lines.Bytes(), &entry) == nil {
			titles[entry.ID] = entry.Title
		}
	}
	return titles
}

// Codex records conversational messages as completed items. Response items
// also include instructions and copies of the conversation.
type codexEvent struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Payload   struct {
		Type string `json:"type"`
		Item struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		} `json:"item"`
	} `json:"payload"`
}

func (e codexEvent) message() (Message, bool) {
	if e.Payload.Type != "item_completed" {
		return Message{}, false
	}

	var role string
	switch e.Payload.Item.Type {
	case "UserMessage":
		role = "user"
	case "AgentMessage":
		role = "assistant"
	default:
		return Message{}, false
	}

	text := strings.TrimSpace(contentText(e.Payload.Item.Content))
	return Message{Role: role, Text: text, Time: e.Timestamp}, text != ""
}

func codexSession(path string, count int) (Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return Session{}, err
	}
	defer func() { _ = f.Close() }()

	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			ID        string    `json:"id"`
			Cwd       string    `json:"cwd"`
			Timestamp time.Time `json:"timestamp"`
			Source    string    `json:"source"`
		} `json:"payload"`
	}
	// Subagents have structured sources. Only top-level sessions have a
	// client name such as "cli" or "exec".
	if json.NewDecoder(f).Decode(&meta) != nil || meta.Type != "session_meta" || meta.Payload.Source == "" {
		return Session{}, nil
	}

	p := meta.Payload
	s := Session{Codex: true, SessionID: p.ID, Name: p.ID[max(0, len(p.ID)-8):], Kind: p.Source, Cwd: p.Cwd}
	if !p.Timestamp.IsZero() {
		s.StartedAt = p.Timestamp.UnixMilli()
	}

	err = scanTranscriptTail(path, func(line []byte) bool {
		var event codexEvent
		if json.Unmarshal(line, &event) != nil || event.Type != "event_msg" {
			return false
		}

		if s.Status == "" {
			switch event.Payload.Type {
			case "task_started":
				s.Status = "busy"
			case "task_complete", "turn_aborted":
				s.Status = "idle"
			}
		}

		if msg, ok := event.message(); ok && len(s.Messages) < count {
			s.Messages = append(s.Messages, msg)
		}

		return s.Status != "" && len(s.Messages) == count
	})

	slices.Reverse(s.Messages)
	return s, err
}
