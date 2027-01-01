package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

// codexDir is where Codex keeps its data, honouring CODEX_HOME.
func codexDir(home string) string {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".codex")
}

// Codex holds an exclusive writer lock for each loaded thread. A lock file
// can outlive its writer, and opening a thread need not create a rollout. Such
// a thread is listed only if a pane shows it. If the threads can't be listed at
// all, the sessions are nil.
func codexSessions(home string, count int, panes []terminalPane) ([]Session, error) {
	dir := codexDir(home)
	locks := filepath.Join(dir, "thread-writer-locks")
	entries, err := os.ReadDir(locks)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	writers, err := lockWriters(locks)
	if err != nil {
		return nil, err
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

	paths, rolloutErr := codexRollouts(filepath.Join(dir, "sessions"))
	errs = errors.Join(errs, rolloutErr)
	if rolloutErr != nil && len(paths) == 0 {
		return nil, errs
	}
	titles, err := codexTitles(dir)
	errs = errors.Join(errs, err)
	files, newest := indexRollouts(paths)
	sessions := make([]Session, 0, len(active))
	for _, id := range slices.Sorted(maps.Keys(active)) {
		pane, shown := codexPane(panes, id)

		var s Session
		if path, ok := newest[id]; ok {
			s, err = codexSession(path, files, count, active[id])
			errs = errors.Join(errs, err)
			if s.SessionID != id {
				continue
			}
			s.Transcript, s.Rollouts = path, files
		} else if shown && rolloutErr == nil {
			s = emptyCodexSession(id, pane.directory, active[id])
		} else {
			continue
		}

		s.ConfigDir = dir
		s.Title = titles[id]
		if shown {
			s.TmuxPane, s.TmuxLocation = pane.id, pane.location
			// A pane can close meanwhile, which is no failure.
			screen, err := capturePane(pane.id)
			if err != nil && !isPaneGone(err) {
				errs = errors.Join(errs, err)
			}
			if reason := codexWaitsFor(screen); reason != "" {
				s.Status, s.WaitingFor = "waiting", reason
			}
		}
		sessions = append(sessions, s)
	}

	return sessions, errs
}

// indexRollouts maps the id of each transcript file to its path, and each
// thread to its newest file. The files are named
// rollout-YYYY-MM-DDTHH-MM-SS-<thread id>.jsonl. Going back to an earlier
// message continues the thread in rollout-<time>-<thread id>_<file id>.jsonl.
// File ids increase with time.
func indexRollouts(paths []string) (files, newest map[string]string) {
	files, newest = make(map[string]string), make(map[string]string)
	newestIDs := make(map[string]string)
	for _, path := range paths {
		const prefix = "rollout-2006-01-02T15-04-05-"
		name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if len(name) <= len(prefix) {
			continue
		}

		thread, file, continued := strings.Cut(name[len(prefix):], "_")
		if continued && len(file) != len("01234567-89ab-cdef-0123-456789abcdef") {
			// A copy that someone made of a transcript.
			continue
		}
		if _, ok := newest[thread]; !ok || file > newestIDs[thread] {
			newest[thread], newestIDs[thread] = path, file
		}
		if !continued {
			file = thread
		}
		files[file] = path
	}
	return files, newest
}

// codexRollouts collects readable dated transcripts and reports directory errors.
func codexRollouts(root string) ([]string, error) {
	return rolloutsBelow(root, 4, 2, 2)
}

// rolloutsBelow collects the transcripts in the directories below root whose
// names have these numbers of digits, one for each level.
func rolloutsBelow(root string, digits ...int) ([]string, error) {
	var paths []string
	var errs error
	// Date directories can be links to another volume. The fixed depth
	// also bounds traversal when a link points back to an ancestor.
	var visit func(string, int)
	visit = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return
			}
			if dir != root && errors.Is(err, syscall.ENOTDIR) {
				return
			}
			errs = errors.Join(errs, err)
		}

		for _, entry := range entries {
			if depth < len(digits) {
				if len(entry.Name()) != digits[depth] || strings.Trim(entry.Name(), "0123456789") != "" {
					continue
				}
				if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
					visit(filepath.Join(dir, entry.Name()), depth+1)
				}
				continue
			}

			if match, _ := filepath.Match("rollout-*.jsonl", entry.Name()); match && !entry.IsDir() {
				paths = append(paths, filepath.Join(dir, entry.Name()))
			}
		}
	}
	visit(root, 0)
	return paths, errs
}

// lockWriters reads what writerLocked needs to check the locks in a directory.
func lockWriters(dir string) (map[string][]string, error) {
	if runtime.GOOS != "linux" {
		return nil, nil
	}
	return linuxWriters(dir)
}

// codexThreadLoaded reports whether a process holds the writer lock of a thread.
func codexThreadLoaded(dir, thread string) (bool, error) {
	locks := filepath.Join(dir, "thread-writer-locks")
	path := filepath.Join(locks, thread+".lock")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	writers, err := lockWriters(locks)
	if err != nil {
		return false, err
	}
	return writerLocked(path, info, writers)
}

// A shared lock can prevent a concurrent Codex resume. Linux reports flock
// locks separately from POSIX record locks, keyed by device and inode.
func linuxWriters(dir string) (map[string][]string, error) {
	device, btrfs, err := lockDevice(dir)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile("/proc/locks")
	if err != nil {
		return nil, err
	}

	writers := make(map[string][]string)
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[1] != "FLOCK" || fields[3] != "WRITE" {
			continue
		}
		inode, ok := strings.CutPrefix(fields[5], device+":")
		if !ok {
			continue
		}

		if btrfs {
			writers[inode] = append(writers[inode], fields[4])
		} else {
			writers[inode] = nil
		}
	}

	return writers, nil
}

// /proc/locks and mountinfo use the superblock device. On Btrfs, stat
// reports a separate device number for each subvolume.
func lockDevice(dir string) (string, bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = f.Close() }()

	info, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", f.Fd()))
	if err != nil {
		return "", false, err
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", false, err
	}

	var id string
	for line := range strings.Lines(string(info)) {
		if _, err := fmt.Sscanf(line, "mnt_id: %s", &id); err == nil {
			break
		}
	}

	for line := range strings.Lines(string(mounts)) {
		if !strings.HasPrefix(line, id+" ") {
			continue
		}
		var mount, parent, major, minor uint32
		if _, err := fmt.Sscanf(line, "%d %d %d:%d", &mount, &parent, &major, &minor); err == nil {
			return fmt.Sprintf("%02x:%02x", major, minor), strings.Contains(line, " - btrfs "), nil
		}
	}

	return "", false, fmt.Errorf("cannot find mount for %s", dir)
}

// Btrfs snapshots share inode numbers. Check the subvolume of the file
// held by each matching writer before counting its lock.
func holdsWriterLock(pid string, info fs.FileInfo) (bool, error) {
	dir := filepath.Join("/proc", pid)
	fds, err := os.ReadDir(filepath.Join(dir, "fdinfo"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	for _, fd := range fds {
		held, err := os.Stat(filepath.Join(dir, "fd", fd.Name()))
		if errors.Is(err, os.ErrPermission) {
			return false, err
		}
		if err != nil || !os.SameFile(held, info) {
			continue
		}

		data, err := os.ReadFile(filepath.Join(dir, "fdinfo", fd.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		for line := range strings.Lines(string(data)) {
			fields := strings.Fields(line)
			if len(fields) >= 5 && fields[0] == "lock:" && fields[2] == "FLOCK" && fields[4] == "WRITE" {
				return true, nil
			}
		}
	}
	return false, nil
}

func writerLocked(path string, info fs.FileInfo, writers map[string][]string) (bool, error) {
	if runtime.GOOS == "linux" {
		stat := info.Sys().(*syscall.Stat_t)
		owners, found := writers[fmt.Sprint(stat.Ino)]
		if len(owners) == 0 {
			return found, nil
		}

		var errs error
		for _, pid := range owners {
			held, err := holdsWriterLock(pid, info)
			if held {
				return true, nil
			}
			if errors.Is(err, os.ErrPermission) {
				owner, statErr := os.Stat(filepath.Join("/proc", pid))
				if statErr == nil && int(owner.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
					continue
				}
			}
			errs = errors.Join(errs, err)
		}
		return false, errs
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
func codexTitles(dir string) (map[string]string, error) {
	f, err := os.Open(filepath.Join(dir, "session_index.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	titles := make(map[string]string)
	lines := bufio.NewReader(f)
	for {
		line, err := lines.ReadBytes('\n')
		var entry struct {
			ID    string `json:"id"`
			Title string `json:"thread_name"`
		}
		if json.Unmarshal(line, &entry) == nil {
			titles[entry.ID] = entry.Title
		}

		if errors.Is(err, io.EOF) {
			return titles, nil
		}
		if err != nil {
			return titles, err
		}
	}
}

// Codex records conversational messages as completed items. Response items
// also include instructions and copies of the conversation.
type codexEvent struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Payload   struct {
		Type     string `json:"type"`
		Cwd      string `json:"cwd"`
		Model    string `json:"model"`
		Effort   string `json:"effort"`
		Settings struct {
			Cwd    string `json:"cwd"`
			Model  string `json:"model"`
			Effort string `json:"reasoning_effort"`
		} `json:"thread_settings"`
		// Info and Limits belong to a token_count.
		Info   *codexTokens `json:"info"`
		Limits *codexLimits `json:"rate_limits"`
		Item   struct {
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

	text := trimMessage(contentText(e.Payload.Item.Content))
	return Message{Role: role, Text: text, Time: e.Timestamp}, text != ""
}

// codexMeta is the first record of a transcript file.
type codexMeta struct {
	ID        string          `json:"id"`
	Cwd       string          `json:"cwd"`
	Timestamp time.Time       `json:"timestamp"`
	Source    json.RawMessage `json:"source"`
	// HistoryBase names the file with the messages before this one, and the
	// position up to which they belong to the conversation.
	HistoryBase struct {
		FileID string `json:"thread_id"`
		End    int64  `json:"end_byte_offset"`
	} `json:"history_base"`
}

// client is the program that started the thread, or "" for a subagent.
func (m codexMeta) client() string {
	var source string
	if json.Unmarshal(m.Source, &source) == nil {
		return source
	}

	var client struct {
		Custom string `json:"custom"`
	}
	if json.Unmarshal(m.Source, &client) != nil {
		return ""
	}
	return client.Custom
}

// readCodexMeta returns an empty record for a file that starts with another one.
func readCodexMeta(path string) (codexMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return codexMeta{}, err
	}
	defer func() { _ = f.Close() }()

	var record struct {
		Type    string    `json:"type"`
		Payload codexMeta `json:"payload"`
	}
	if json.NewDecoder(f).Decode(&record) != nil || record.Type != "session_meta" {
		return codexMeta{}, nil
	}
	return record.Payload, nil
}

func codexName(id string) string {
	return id[max(0, len(id)-8):]
}

// emptyCodexSession is a conversation without a message, which has no
// transcript yet.
func emptyCodexSession(id, directory string, started time.Time) Session {
	return Session{
		Codex:     true,
		SessionID: id,
		Name:      codexName(id),
		Kind:      "cli",
		Cwd:       directory,
		Status:    "idle",
		StartedAt: started.UnixMilli(),
	}
}

// codexSession reads a conversation from its newest file and, for its messages
// and start, from the files before it, which files maps from their ids. If one
// of those can't be read, it returns the error with what it has.
func codexSession(path string, files map[string]string, count int, writerSince time.Time) (Session, error) {
	meta, err := readCodexMeta(path)
	if err != nil {
		return Session{}, err
	}
	client := meta.client()
	if client == "" {
		return Session{}, nil
	}

	s := Session{Codex: true, SessionID: meta.ID, Name: codexName(meta.ID), Kind: client, Cwd: meta.Cwd}
	setStart := func(t time.Time) {
		if !t.IsZero() {
			s.StartedAt = t.UnixMilli()
		}
	}
	setStart(meta.Timestamp)

	var cwd string
	err = scanTranscriptTail(path, wholeFile, func(line []byte) bool {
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
	if err != nil {
		return Session{}, err
	}
	if cwd != "" {
		s.Cwd = cwd
	}
	if s.Status == "" {
		s.Status = "idle"
	}

	// Counting the files ends the loop also if they name each other in a circle.
	base := meta.HistoryBase
	for range files {
		// The first file has no base. That of a side chat can be deleted.
		path, ok := files[base.FileID]
		if !ok {
			break
		}

		var earlier codexMeta
		earlier, err = readCodexMeta(path)
		if err != nil {
			break
		}
		if earlier.ID == s.SessionID {
			setStart(earlier.Timestamp)
		}

		if len(s.Messages) < count {
			var messages []Message
			messages, err = messagesBefore(path, base.End, count-len(s.Messages), func(line []byte) (Message, bool) {
				var event codexEvent
				if json.Unmarshal(line, &event) != nil || event.Type != "event_msg" {
					return Message{}, false
				}
				return event.message()
			})
			s.Messages = append(s.Messages, messages...)
			if err != nil {
				break
			}
		}
		base = earlier.HistoryBase
	}

	slices.Reverse(s.Messages)
	return s, err
}
