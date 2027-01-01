package main

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// statusLineInput is the part that this program reads of what Claude Code
// passes to its status line command.
type statusLineInput struct {
	SessionID string `json:"session_id"`
	Model     struct {
		ID   string `json:"id"`
		Name string `json:"display_name"`
	} `json:"model"`
	Effort struct {
		Level string `json:"level"`
	} `json:"effort"`
	Context struct {
		Percent *float64 `json:"used_percentage"`
	} `json:"context_window"`
	Limits struct {
		FiveHours *claudeWindow `json:"five_hour"`
		Week      *claudeWindow `json:"seven_day"`
	} `json:"rate_limits"`
}

type claudeWindow struct {
	Percent  float64 `json:"used_percentage"`
	ResetsAt int64   `json:"resets_at"` // Unix seconds
}

// claudeUsage is what is stored of a status line's input, in a file for each
// profile and session.
type claudeUsage struct {
	contextUsage
	Limits usageLimits `json:"limits"`
}

// runStatusLine stores what Claude Code passes to its status line. It then runs
// the user's own status line command, if there is one, with the same input, and
// returns its exit code.
func runStatusLine(command []string, stdin io.Reader, stdout, stderr io.Writer) int {
	input, err := io.ReadAll(stdin)
	if err == nil {
		err = storeClaudeUsage(input, time.Now())
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "reeve statusline:", err)
	}
	if len(command) == 0 {
		if err != nil {
			return 1
		}
		return 0
	}

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), stdout, stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// As a shell reports a command that a signal ended.
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}
		return exit.ExitCode()
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "reeve statusline:", err)
		return 127
	}
	return 0
}

// storeClaudeUsage stores the input of a status line for its session.
func storeClaudeUsage(data []byte, now time.Time) error {
	var input statusLineInput
	if err := json.Unmarshal(data, &input); err != nil {
		return fmt.Errorf("parse the input: %w", err)
	}
	configDir, err := claudeConfigDir()
	if err != nil {
		return err
	}
	path, err := claudeUsagePath(configDir, input.SessionID)
	if err != nil {
		return err
	}
	previous, found, err := readClaudeUsage(path)
	if err != nil {
		return err
	}

	reported := input.Limits
	var current usageLimits
	if reported.FiveHours != nil && previous.Limits.FiveHours == nil ||
		reported.Week != nil && previous.Limits.Week == nil {
		// Files that can't be read don't keep this session from being stored.
		current, _, _ = claudeAccountLimits(configDir, now)
	}
	usage := claudeUsage{
		contextUsage: contextUsage{
			Model:  cmp.Or(input.Model.Name, input.Model.ID),
			Effort: input.Effort.Level,
			Share:  input.Context.Percent,
		},
		Limits: usageLimits{
			FiveHours: reported.FiveHours.since(previous.Limits.FiveHours, current.FiveHours, now),
			Week:      reported.Week.since(previous.Limits.Week, current.Week, now),
		},
	}
	if found && reflect.DeepEqual(usage, previous) {
		return nil
	}
	content, err := json.Marshal(usage)
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := writeAtomically(root, filepath.Base(path), content, false); err != nil || found {
		return err
	}
	return deleteOldFiles(dir, now)
}

// since returns the window with the time when its value last changed. A session
// that was resumed reports no limits before its first answer, so the previous
// value stays, also after its reset: without it, an older one of another session
// would count. The first value that a session reports can be an old one, so it is
// compared with the current one of the profile.
func (w *claudeWindow) since(previous, current *limitWindow, now time.Time) *limitWindow {
	if w == nil {
		return previous
	}
	resetsAt := time.Unix(w.ResetsAt, 0).UTC()
	if previous != nil && previous.Percent == w.Percent && previous.ResetsAt.Equal(resetsAt) {
		return previous
	}
	window := &limitWindow{Percent: w.Percent, ResetsAt: resetsAt}
	if previous != nil || current == nil || !window.isOlder(*current) {
		window.ChangedAt = now.UTC()
	}
	return window
}

// writeAtomically replaces a file in dir, so that readers see the old or the new
// one. If durable is set, the change also survives a power cut.
func writeAtomically(dir *os.Root, name string, content []byte, durable bool) error {
	temporary := name + "." + rand.Text()
	f, err := dir.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("write to %s: %w", dir.Name(), err)
	}
	_, err = f.Write(content)
	if err == nil && durable {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = dir.Rename(temporary, name)
	}
	if err != nil {
		_ = dir.Remove(temporary)
		return fmt.Errorf("write to %s: %w", dir.Name(), err)
	}
	if !durable {
		return nil
	}

	entries, err := dir.Open(".")
	if err == nil {
		err = errors.Join(entries.Sync(), entries.Close())
	}
	if err != nil {
		return fmt.Errorf("%s in %s is changed, but may not survive a power cut: %w", name, dir.Name(), err)
	}
	return nil
}

func deleteOldFiles(dir string, now time.Time) error {
	entries, err := os.ReadDir(dir)
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr == nil && now.Sub(info.ModTime()) > usageAge {
			infoErr = os.Remove(filepath.Join(dir, entry.Name()))
		}
		// Another status line can delete it at the same time.
		if infoErr != nil && !errors.Is(infoErr, fs.ErrNotExist) {
			err = errors.Join(err, infoErr)
		}
	}
	return err
}

// stateDir is where this program keeps its data, honouring XDG_STATE_HOME.
func stateDir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "reeve"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "reeve"), nil
}

// claudeUsageDir is the directory with the stored usage of all sessions, and
// prefix what the names of a profile's files start with.
func claudeUsageDir(configDir string) (dir, prefix string, err error) {
	state, err := stateDir()
	if err != nil {
		return "", "", err
	}
	// A link to a profile is the same profile.
	if resolved, err := filepath.EvalSymlinks(configDir); err == nil {
		configDir = resolved
	}
	digest := sha256.Sum256([]byte(configDir))
	return filepath.Join(state, "statusline"), fmt.Sprintf("%x-", digest[:8]), nil
}

// sessionIDPattern has only characters that can't lead to another directory.
var sessionIDPattern = regexp.MustCompile(`^[0-9A-Za-z-]+$`)

func claudeUsagePath(configDir, sessionID string) (string, error) {
	if !sessionIDPattern.MatchString(sessionID) {
		return "", errors.New("the input has no valid session_id")
	}
	dir, prefix, err := claudeUsageDir(configDir)
	return filepath.Join(dir, prefix+sessionID+".json"), err
}

// readClaudeUsage reads a stored file. One that can't be parsed doesn't count.
func readClaudeUsage(path string) (usage claudeUsage, found bool, err error) {
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return claudeUsage{}, false, nil
	}
	if err != nil {
		return claudeUsage{}, false, err
	}
	if json.Unmarshal(content, &usage) != nil {
		return claudeUsage{}, false, nil
	}
	return usage, true, nil
}

// storedClaudeUsage returns what the status line stored for a session.
func storedClaudeUsage(configDir, sessionID string) (usage claudeUsage, found bool, err error) {
	path, err := claudeUsagePath(configDir, sessionID)
	if err != nil {
		return claudeUsage{}, false, err
	}
	return readClaudeUsage(path)
}

// claudeAccountLimits returns the limits of a profile. found is set if a status
// line stored something for any of its sessions.
func claudeAccountLimits(configDir string, now time.Time) (limits usageLimits, found bool, err error) {
	dir, prefix, err := claudeUsageDir(configDir)
	if err != nil {
		return usageLimits{}, false, err
	}
	entries, errs := os.ReadDir(dir)
	if errors.Is(errs, fs.ErrNotExist) {
		return usageLimits{}, false, nil
	}

	var fiveHours, week []*limitWindow
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || filepath.Ext(name) != ".json" {
			continue
		}
		usage, readable, err := readClaudeUsage(filepath.Join(dir, name))
		errs = errors.Join(errs, err)
		found = found || readable
		fiveHours, week = append(fiveHours, usage.Limits.FiveHours), append(week, usage.Limits.Week)
	}
	return usageLimits{FiveHours: currentWindow(fiveHours, now), Week: currentWindow(week, now)}, found, errs
}

// claudeTokens is the usage that a transcript has for each answer.
type claudeTokens struct {
	Input        int `json:"input_tokens"`
	CacheWritten int `json:"cache_creation_input_tokens"`
	CacheRead    int `json:"cache_read_input_tokens"`
}

// claudeTranscriptUsage reads the model, the effort and the tokens of the last
// answer. The transcript doesn't say at which size the context is compacted, nor
// how large it is after that until the next answer.
func claudeTranscriptUsage(path string) (contextUsage, error) {
	var usage contextUsage
	var compacted bool
	err := scanTranscriptTail(path, wholeFile, func(line []byte) bool {
		if !bytes.Contains(line, []byte(`"assistant"`)) && !bytes.Contains(line, []byte(`"compact_boundary"`)) {
			return false
		}
		record, ok := parseRecord(line)
		if !ok || record.IsSidechain {
			return false
		}
		if record.Type == "system" && record.Subtype == "compact_boundary" {
			compacted = true
			return false
		}
		tokens := record.Message.Usage
		total := tokens.Input + tokens.CacheWritten + tokens.CacheRead
		// Claude Code writes its own messages, such as errors, without tokens.
		if record.Type != "assistant" || total == 0 {
			return false
		}
		usage = contextUsage{Model: record.Message.Model, Effort: record.Effort}
		if !compacted {
			usage.Tokens = total
		}
		return true
	})
	return usage, err
}
