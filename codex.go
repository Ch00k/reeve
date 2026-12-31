package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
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

	var writers map[string]bool
	if runtime.GOOS == "linux" {
		writers, err = linuxWriters()
		if err != nil {
			return nil, err
		}
	}

	var errs error
	active := make(map[string]time.Time)
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".lock")
		if !ok || strings.HasPrefix(id, ".") || !entry.Type().IsRegular() {
			continue
		}

		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = errors.Join(errs, err)
			continue
		}

		held, err := writerLocked(filepath.Join(locks, entry.Name()), info, writers)
		if err != nil {
			errs = errors.Join(errs, err)
			continue
		}
		if held {
			active[id] = info.ModTime()
		}
	}
	if len(active) == 0 {
		return []Session{}, errs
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
		if len(name) <= len(prefix) {
			continue
		}

		id := name[len(prefix):]
		since, ok := active[id]
		if !ok {
			continue
		}

		s, err := codexSession(filepath.Join(dir, path), count, since)
		if err != nil {
			errs = errors.Join(errs, err)
			continue
		}
		if s.SessionID == id {
			s.ConfigDir = dir
			s.Title = titles[id]
			sessions = append(sessions, s)
			delete(active, id)
		}
	}

	return sessions, errs
}

// A shared lock can prevent a concurrent Codex resume. Linux reports flock
// locks separately from POSIX record locks, keyed by device and inode.
func linuxWriters() (map[string]bool, error) {
	data, err := os.ReadFile("/proc/locks")
	if err != nil {
		return nil, err
	}

	writers := make(map[string]bool)
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) >= 6 && fields[1] == "FLOCK" && fields[3] == "WRITE" {
			writers[fields[5]] = true
		}
	}

	return writers, nil
}

func writerLocked(path string, info fs.FileInfo, writers map[string]bool) (bool, error) {
	if runtime.GOOS == "linux" {
		stat := info.Sys().(*syscall.Stat_t)
		dev := uint64(stat.Dev)
		key := fmt.Sprintf("%02x:%02x:%d", unix.Major(dev), unix.Minor(dev), stat.Ino)
		return writers[key], nil
	}

	// On macOS F_GETLK also sees flock locks.

	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	lock := syscall.Flock_t{Type: syscall.F_RDLCK}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lock); err != nil {
		return false, fmt.Errorf("check lock %s: %w", path, err)
	}
	return lock.Type == syscall.F_WRLCK, nil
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
		Type     string `json:"type"`
		Cwd      string `json:"cwd"`
		Settings struct {
			Cwd string `json:"cwd"`
		} `json:"thread_settings"`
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

func codexSession(path string, count int, writerSince time.Time) (Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return Session{}, err
	}
	defer func() { _ = f.Close() }()

	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			ID        string          `json:"id"`
			Cwd       string          `json:"cwd"`
			Timestamp time.Time       `json:"timestamp"`
			Source    json.RawMessage `json:"source"`
		} `json:"payload"`
	}
	if json.NewDecoder(f).Decode(&meta) != nil || meta.Type != "session_meta" {
		return Session{}, nil
	}

	p := meta.Payload
	var source string
	if json.Unmarshal(p.Source, &source) != nil {
		var client struct {
			Custom string `json:"custom"`
		}
		if json.Unmarshal(p.Source, &client) != nil || client.Custom == "" {
			return Session{}, nil
		}
		source = client.Custom
	}
	if source == "" {
		return Session{}, nil
	}

	s := Session{Codex: true, SessionID: p.ID, Name: p.ID[max(0, len(p.ID)-8):], Kind: source, Cwd: p.Cwd}
	if !p.Timestamp.IsZero() {
		s.StartedAt = p.Timestamp.UnixMilli()
	}

	var cwd string
	err = scanTranscriptTail(path, func(line []byte) bool {
		var event codexEvent
		if json.Unmarshal(line, &event) != nil {
			return false
		}

		if cwd == "" {
			switch {
			case event.Type == "turn_context":
				cwd = event.Payload.Cwd
			case event.Type == "event_msg" && event.Payload.Type == "thread_settings_applied":
				cwd = event.Payload.Settings.Cwd
			}
		}

		if event.Type != "event_msg" {
			return false
		}

		if s.Status == "" {
			switch event.Payload.Type {
			case "task_started":
				// Codex touches the lock when it takes ownership. An unfinished
				// turn from a previous writer ended when that writer exited.
				s.Status = "busy"
				if !event.Timestamp.IsZero() && event.Timestamp.UnixMilli() < writerSince.UnixMilli() {
					s.Status = "idle"
				}
			case "task_complete", "turn_aborted":
				s.Status = "idle"
			}
		}

		if msg, ok := event.message(); ok && len(s.Messages) < count {
			s.Messages = append(s.Messages, msg)
		}

		return cwd != "" && s.Status != "" && len(s.Messages) == count
	})

	if cwd != "" {
		s.Cwd = cwd
	}
	slices.Reverse(s.Messages)
	return s, err
}
