package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

// transcriptTailChunk is how much of a transcript's end is read first when
// looking for its title and last messages; the window doubles until they are found.
const transcriptTailChunk = 256 * 1024

// serviceStartTimeout bounds the wait for a started background service to
// accept connections, and servicePollInterval is how often it is checked.
const (
	serviceStartTimeout = 10 * time.Second
	servicePollInterval = 200 * time.Millisecond
)

// Session is a running Claude Code or Codex session and its last messages.
type Session struct {
	ConfigDir string `json:"-"`
	Codex     bool   `json:"-"`
	ID        string `json:"id"`  // short id, background sessions only
	PID       int    `json:"pid"` // interactive sessions only
	SessionID string `json:"sessionId"`
	Kind      string `json:"kind"` // Claude kind or Codex source
	Name      string `json:"name"`
	Cwd       string `json:"cwd"`
	Status    string `json:"status"`    // live sessions: idle, busy, waiting
	State     string `json:"state"`     // background sessions: blocked, done, ...
	StartedAt int64  `json:"startedAt"` // Unix milliseconds
	// WaitingFor is what a waiting session needs from the user, such as
	// "permission prompt" or "input needed".
	WaitingFor string `json:"waitingFor"`
	// Title is the conversation title and Messages its last messages, oldest first.
	Title    string    `json:"-"`
	Messages []Message `json:"-"`
	// Transcript is the file with the newest messages, or "" if there is none.
	// Rollouts has the paths of all transcript files of Codex, by their ids, as
	// a conversation can go on in another file.
	Transcript string            `json:"-"`
	Rollouts   map[string]string `json:"-"`
	// TmuxPane is the id of the tmux pane that shows the session, and
	// TmuxLocation that pane as session:window.pane; both are empty when no
	// pane is known to show it.
	TmuxPane     string `json:"-"`
	TmuxLocation string `json:"-"`
}

// sameSession distinguishes conversations resumed under different configs.
func (s Session) sameSession(other Session) bool {
	return s.Codex == other.Codex && s.ConfigDir == other.ConfigDir && s.SessionID == other.SessionID
}

func (s Session) source() string {
	if s.Codex {
		return "codex"
	}
	if s.ConfigDir == "" {
		return "claude"
	}

	name := strings.TrimPrefix(filepath.Base(s.ConfigDir), ".")
	if name == "claude" && !defaultClaudeProfile(s.ConfigDir) {
		return "claude/" + filepath.Base(filepath.Dir(s.ConfigDir))
	}
	if name == "claude" || strings.HasPrefix(name, "claude-") {
		return name
	}
	return "claude/" + name
}

// Activity is the session's current state, whichever field its kind reports it
// in, and what the session waits for.
func (s Session) Activity() string {
	activity := s.Status
	if !s.Codex && s.Kind == "background" {
		activity = s.State
	}
	if s.Status == "waiting" && s.WaitingFor != "" {
		activity += ": " + s.WaitingFor
	}
	return activity
}

// Started is when the session started, or the zero time when it is unknown.
func (s Session) Started() time.Time {
	if s.StartedAt == 0 {
		return time.Time{}
	}
	return time.UnixMilli(s.StartedAt)
}

// Message is one conversational message of a transcript.
type Message struct {
	Role string // "user" or "assistant"
	Text string
	Time time.Time
}

// claudeConfigDir is where Claude Code keeps its data, honouring CLAUDE_CONFIG_DIR.
func claudeConfigDir() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Abs(dir)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

// claudeConfigDirs includes named profiles with interactive or background
// session data. A symlink to another profile counts only once.
func claudeConfigDirs(home string) ([]string, []string, error) {
	var dirs, failed []string
	var errs error
	seen := make(map[string]bool)
	add := func(dir string, required bool) {
		if dir == "" {
			return
		}

		absolute, err := filepath.Abs(dir)
		if err != nil {
			errs = errors.Join(errs, err)
			return
		}

		resolved, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			if required || !errors.Is(err, os.ErrNotExist) {
				failed = append(failed, absolute)
				errs = errors.Join(errs, fmt.Errorf("%s: %w", dir, err))
			}
			return
		}

		if !seen[resolved] {
			seen[resolved] = true
			dirs = append(dirs, absolute)
		}
	}

	add(os.Getenv("CLAUDE_CONFIG_DIR"), true)
	if home != "" {
		add(filepath.Join(home, ".claude"), false)
	}
	for _, dir := range filepath.SplitList(os.Getenv("REEVE_CLAUDE_CONFIG_DIRS")) {
		add(dir, true)
	}
	if home == "" {
		return dirs, failed, errs
	}

	entries, err := os.ReadDir(home)
	var aliases []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".claude-") || (!entry.IsDir() && entry.Type()&os.ModeSymlink == 0) {
			continue
		}

		dir := filepath.Join(home, entry.Name())
		var probeErr error
		for _, subdir := range []string{"sessions", "jobs"} {
			info, err := os.Stat(filepath.Join(dir, subdir))
			if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				probeErr = err
			}
			if err == nil && info.IsDir() {
				probeErr = nil
				if entry.Type()&os.ModeSymlink != 0 {
					aliases = append(aliases, dir)
				} else {
					add(dir, false)
				}
				break
			}
		}
		if probeErr != nil && !slices.Contains(dirs, dir) {
			failed = append(failed, dir)
			errs = errors.Join(errs, probeErr)
		}
	}
	for _, dir := range aliases {
		add(dir, false)
	}

	return dirs, failed, errors.Join(errs, err)
}

// The default profile uses ~/.claude.json only with CLAUDE_CONFIG_DIR unset.
func defaultClaudeProfile(dir string) bool {
	home, err := os.UserHomeDir()
	return err == nil && dir == filepath.Join(home, ".claude")
}

// claudeCommand scopes both session and daemon commands to the same config. In
// this app's session, they would look like Claude Code running in the app's own
// terminal, so they get another one.
func claudeCommand(ctx context.Context, configDir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if current, _ := claudeConfigDir(); configDir == "" || configDir == current {
		return cmd
	}

	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "CLAUDE_CONFIG_DIR=")
	})
	if !defaultClaudeProfile(configDir) {
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+configDir)
	}
	return cmd
}

// fetchSessions lists the running sessions, without their titles and messages.
func fetchSessions(ctx context.Context, configDir string) ([]Session, error) {
	cmd := claudeCommand(ctx, configDir, "agents", "--json")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("claude agents --json: %w", ctx.Err())
	}
	if err != nil {
		return nil, fmt.Errorf("claude agents --json: %w", err)
	}
	sessions, err := parseSessions(out)
	for i := range sessions {
		sessions[i].ConfigDir = configDir
	}
	return sessions, err
}

func parseSessions(data []byte) ([]Session, error) {
	var sessions []Session
	if err := json.Unmarshal(data, &sessions); err != nil {
		return nil, fmt.Errorf("parse session list: %w", err)
	}
	return sessions, nil
}

// loadSessions lists the running sessions with the title and up to
// messageCount last messages of each and the tmux pane that shows it. A
// program that is not installed has no sessions or panes.
func loadSessions(messageCount int) sessionsMsg {
	home, homeErr := os.UserHomeDir()
	var result sessionsMsg
	var dirs []string
	var dirErr error
	if _, err := exec.LookPath("claude"); !errors.Is(err, exec.ErrNotFound) {
		dirs, result.failedProfiles, dirErr = claudeConfigDirs(home)
		result.profiles = dirs
	}

	var paneErr error
	result.tmux, paneErr = tmuxSessions()
	if errors.Is(paneErr, exec.ErrNotFound) {
		paneErr = nil
	} else if paneErr != nil {
		result.tmuxFailed = true
	} else {
		result.panes, paneErr = terminalPanes(result.tmux)
	}
	if home != "" || os.Getenv("CODEX_HOME") != "" {
		result.sessions, result.err = codexSessions(home, messageCount, result.panes)
		result.codexFailed = result.err != nil && result.sessions == nil
	} else if len(dirs) == 0 && dirErr == nil {
		result.err = homeErr
	}
	result.err = errors.Join(result.err, dirErr, paneErr)
	if len(dirs) == 0 {
		return result
	}

	lists := make([][]Session, len(dirs))
	errs := make([]error, len(dirs))
	var group sync.WaitGroup
	for i, dir := range dirs {
		group.Go(func() {
			lists[i], errs[i] = loadClaudeSessions(dir, messageCount, result.panes)
		})
	}
	group.Wait()

	for i, dir := range dirs {
		list, err := lists[i], errs[i]
		if err != nil {
			result.err = errors.Join(result.err, fmt.Errorf("%s: %w", dir, err))
			result.failedProfiles = append(result.failedProfiles, dir)
			continue
		}
		// An empty result from a working profile still clears finished sessions.
		if result.sessions == nil {
			result.sessions = list
		} else {
			result.sessions = append(result.sessions, list...)
		}
	}

	return result
}

func loadClaudeSessions(configDir string, messageCount int, panes []terminalPane) ([]Session, error) {
	ctx, cancel := context.WithTimeout(context.Background(), refreshInterval)
	defer cancel()

	sessions, err := fetchSessions(ctx, configDir)
	if err != nil {
		return nil, err
	}
	projectsDir := filepath.Join(configDir, "projects")

	for i := range sessions {
		if sessions[i].Kind == "interactive" {
			if pane, ok := claudePane(panes, sessions[i].PID); ok {
				sessions[i].TmuxPane, sessions[i].TmuxLocation = pane.id, pane.location
			}
		}

		path, err := transcriptPath(projectsDir, sessions[i].SessionID)
		if err != nil || path == "" {
			continue
		}
		sessions[i].Transcript = path
		sessions[i].Title, sessions[i].Messages, err = transcriptTail(path, messageCount)
		if err != nil {
			return nil, err
		}
	}

	return sessions, nil
}

// transcriptPath finds a session's transcript in any project directory, since a
// background session's transcript can live under a directory other than its cwd.
// It returns "" when the session has no transcript yet.
func transcriptPath(projectsDir, sessionID string) (string, error) {
	matches, err := fs.Glob(os.DirFS(projectsDir), "*/"+sessionID+".jsonl")
	if err != nil || len(matches) == 0 {
		return "", err
	}
	return filepath.Join(projectsDir, matches[0]), nil
}

// transcriptTail returns a transcript's latest title and up to count of its
// last conversational messages, oldest first, reading it from the end. The
// title is "" until Claude Code has generated one.
func transcriptTail(path string, count int) (string, []Message, error) {
	var title string
	var messages []Message
	err := scanTranscriptTail(path, wholeFile, func(line []byte) bool {
		record, ok := parseRecord(line)
		if !ok {
			return false
		}

		if record.Type == "ai-title" && title == "" {
			title = record.AITitle
		}
		if msg, ok := record.message(); ok && len(messages) < count {
			messages = append(messages, msg)
		}

		return title != "" && len(messages) == count
	})

	slices.Reverse(messages)
	return title, messages, err
}

// lastMessages reads up to count of the session's last messages, oldest first.
// If messages are missing because an earlier file can't be read, it returns the
// error with those that it has.
func (s Session) lastMessages(count int) ([]Message, error) {
	if s.Transcript == "" {
		return nil, nil
	}
	if s.Codex {
		session, err := codexSession(s.Transcript, s.Rollouts, count, time.Time{})
		if len(session.Messages) == count {
			return session.Messages, nil
		}
		return session.Messages, err
	}

	messages, err := messagesBefore(s.Transcript, wholeFile, count, func(line []byte) (Message, bool) {
		record, ok := parseRecord(line)
		if !ok {
			return Message{}, false
		}
		return record.message()
	})
	slices.Reverse(messages)
	return messages, err
}

// messagesBefore reads up to count messages before a position in a transcript,
// newest first. parse returns the message in a line, if it has one.
func messagesBefore(path string, end int64, count int, parse func([]byte) (Message, bool)) ([]Message, error) {
	var messages []Message
	err := scanTranscriptTail(path, end, func(line []byte) bool {
		if msg, ok := parse(line); ok {
			messages = append(messages, msg)
		}
		return len(messages) == count
	})
	return messages, err
}

// wholeFile is the end position of a scan that covers a file up to its end.
const wholeFile = math.MaxInt64

// scanTranscriptTail visits the complete lines before the position end from
// newest to oldest until visit returns true or the beginning of the file is
// reached.
func scanTranscriptTail(path string, end int64, visit func([]byte) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := max(0, min(info.Size(), end))

	for window := int64(transcriptTailChunk); ; window *= 2 {
		start := max(0, size-window)
		buf := make([]byte, size-start)
		if _, err := f.ReadAt(buf, start); err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}

		lines := bytes.Split(buf, []byte("\n"))
		if start > 0 {
			// The window can begin mid-line.
			lines = lines[1:]
		}

		for _, line := range slices.Backward(lines) {
			if visit(line) {
				return nil
			}
		}

		if start == 0 {
			return nil
		}
		if newline := bytes.IndexByte(buf, '\n'); newline >= 0 {
			size = start + int64(newline)
		}
	}
}

// interruptNotices are what Claude Code writes as a message of the user after an
// interrupt.
var interruptNotices = []string{"[Request interrupted by user]", "[Request interrupted by user for tool use]"}

// transcriptRecord is the part of a transcript line this program reads.
type transcriptRecord struct {
	Type        string    `json:"type"`
	AITitle     string    `json:"aiTitle"`
	Subtype     string    `json:"subtype"`
	IsMeta      bool      `json:"isMeta"`
	IsSidechain bool      `json:"isSidechain"`
	Timestamp   time.Time `json:"timestamp"`
	Effort      string    `json:"effort"`
	Message     struct {
		ID      string          `json:"id"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Model   string          `json:"model"`
		Usage   claudeTokens    `json:"usage"`
	} `json:"message"`
}

func parseRecord(line []byte) (transcriptRecord, bool) {
	var record transcriptRecord
	if err := json.Unmarshal(line, &record); err != nil {
		return transcriptRecord{}, false
	}
	return record, true
}

// message returns the record as a Message when it is text a person typed or
// Claude wrote in the main conversation. Tool calls and results, subagent
// (sidechain) records, and harness-injected messages such as interrupt notices,
// slash-command output, task notifications and reminders (the last three are
// wrapped in XML-like tags) are skipped.
func (r transcriptRecord) message() (Message, bool) {
	if r.Type != "user" && r.Type != "assistant" {
		return Message{}, false
	}
	if r.IsMeta || r.IsSidechain {
		return Message{}, false
	}

	text := trimMessage(contentText(r.Message.Content))
	if text == "" {
		return Message{}, false
	}
	if r.Type == "user" &&
		(strings.HasPrefix(strings.TrimSpace(text), "<") || slices.Contains(interruptNotices, text)) {
		return Message{}, false
	}

	return Message{Role: r.Message.Role, Text: text, Time: r.Timestamp}, true
}

// contentText extracts the text of a message's content, which is either a
// plain string or a list of blocks of which only text blocks carry text.
func contentText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}

	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}

	var parts []string
	for _, block := range blocks {
		if block.Type == "text" || block.Type == "Text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// trimMessage removes the blank lines around a message. The first line keeps its
// indentation, which can make it code.
func trimMessage(text string) string {
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	space := len(text) - len(strings.TrimLeftFunc(text, unicode.IsSpace))
	return text[strings.LastIndex(text[:space], "\n")+1:]
}

// stopSession ends a session gracefully. A background session is stopped
// through `claude stop`, which keeps its conversation resumable, with the
// background service up. An
// interactive session gets SIGTERM, on which Claude Code cleans up and exits;
// it is signalled only while running still lists its pid with the same session
// id, so a pid reused by another process is never signalled.
func stopSession(s Session, running []Session) error {
	if s.Codex {
		return errors.New("cannot stop a read-only Codex session")
	}
	if s.Kind == "background" {
		return withBackgroundService(s.ConfigDir, func() error { return runClaude(s.ConfigDir, "stop", s.ID) })
	}

	stillRunning := slices.ContainsFunc(running, func(r Session) bool {
		return s.PID > 0 && r.PID == s.PID && s.sameSession(r)
	})
	if !stillRunning {
		return fmt.Errorf("session %s (pid %d) is no longer running", s.Name, s.PID)
	}

	if err := syscall.Kill(s.PID, syscall.SIGTERM); err != nil {
		return fmt.Errorf("signal pid %d: %w", s.PID, err)
	}
	return nil
}

// removeSession deletes a background session and its worktree through
// `claude rm`, which also works when the session's process is gone. Claude
// Code refuses to delete a worktree holding unpushed or uncommitted work, and
// that refusal is returned as the error.
func removeSession(s Session) error {
	return withBackgroundService(s.ConfigDir, func() error { return runClaude(s.ConfigDir, "rm", s.ID) })
}

// withBackgroundService runs action while Claude Code's background service is
// up. `claude stop` and `claude rm` confirm a session ended only through that
// service, and do not start it. The service runs on demand and exits once no
// client or live background session needs it, so it is down exactly when a
// session's process has died while its record still lists it as running.
//
// When the service is down, a supervisor is started for the action and shut
// down afterwards with --keep-workers, which leaves running any background
// session started through it in the meantime. A supervisor another client
// started first is left alone.
func withBackgroundService(configDir string, action func() error) error {
	if backgroundServicePID(configDir) != 0 {
		return action()
	}

	service := claudeCommand(context.Background(), configDir, "daemon", "run")
	if err := service.Start(); err != nil {
		return fmt.Errorf("start the background service: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- service.Wait() }()

	pid, err := awaitBackgroundService(configDir, exited)
	if err != nil {
		_ = service.Process.Signal(syscall.SIGTERM)
		return err
	}

	actionErr := action()

	if pid != service.Process.Pid {
		return actionErr
	}
	if err := runClaude(configDir, "daemon", "stop", "--any", "--keep-workers"); err != nil {
		_ = service.Process.Signal(syscall.SIGTERM)
		return errors.Join(actionErr, err)
	}
	<-exited //nolint:errcheck // the stopped supervisor's exit status says nothing about the action

	return actionErr
}

// awaitBackgroundService waits until a background service accepts
// connections and returns its pid. The supervisor started for the action
// exits at once when another client's service got there first, which then
// is the one returned.
func awaitBackgroundService(configDir string, exited <-chan error) (int, error) {
	deadline := time.Now().Add(serviceStartTimeout)

	for time.Now().Before(deadline) {
		if pid := backgroundServicePID(configDir); pid != 0 {
			return pid, nil
		}

		select {
		case err := <-exited:
			if pid := backgroundServicePID(configDir); pid != 0 {
				return pid, nil
			}
			return 0, fmt.Errorf("the background service exited on start: %v", err)
		case <-time.After(servicePollInterval):
		}
	}

	return 0, errors.New("the background service did not start")
}

// backgroundServicePID returns the pid of Claude Code's background service,
// or 0 when it is not running.
func backgroundServicePID(configDir string) int {
	out, err := claudeCommand(context.Background(), configDir, "daemon", "status").Output()
	if err != nil {
		return 0
	}

	for line := range strings.Lines(string(out)) {
		if value, ok := strings.CutPrefix(line, "pid:"); ok {
			pid, _ := strconv.Atoi(strings.TrimSpace(value))
			return pid
		}
	}
	return 0
}

// runClaude runs a claude subcommand, putting its output in the error when it fails.
func runClaude(configDir string, args ...string) error {
	out, err := claudeCommand(context.Background(), configDir, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("claude %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
