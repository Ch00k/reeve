package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	// maxHints and maxHintLength limit the hints for a recording. Long lists make
	// transcriptions worse, and OpenRouter refuses a request with a longer hint.
	maxHints      = 200
	maxHintLength = 50
	// maxHintFile limits a file with hints, in bytes.
	maxHintFile = 1 << 20
)

// paneHints returns the names that a model should expect in a recording for an agent.
// If the pane has another agent by now, its directory can be that of another project,
// so there are none.
func paneHints(agent shownAgent, model string) []string {
	pane, err := agent.checkShown()
	if err != nil {
		if !errors.As(err, new(refusal)) {
			log.Print(err)
		}
		return nil
	}
	return readHints(pane.directory, model)
}

// readHints reads the nearest .reeve/hints: that in a directory, or else in one of its
// parents up to the home directory.
func readHints(directory, model string) []string {
	for _, dir := range hintDirectories(directory) {
		content, err := readHintFile(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			log.Printf("no hints for a recording: %q", err.Error())
			return nil
		}
		return usableHints(content, model)
	}
	return nil
}

func hintDirectories(directory string) []string {
	// tmux doesn't know the directory of every pane.
	if !filepath.IsAbs(directory) {
		return nil
	}
	directories := []string{directory}
	home, err := os.UserHomeDir()
	if err == nil {
		// tmux gives the directory of a pane without symbolic links.
		home, err = filepath.EvalSymlinks(home)
	}
	if err != nil || !strings.HasPrefix(directory, strings.TrimSuffix(home, "/")+"/") {
		return directories
	}
	for directory != home {
		directory = filepath.Dir(directory)
		directories = append(directories, directory)
	}
	return directories
}

// readHintFile reads .reeve/hints in a directory. What it returns goes to OpenRouter,
// so it follows no symbolic link, which could lead to a secret.
func readHintFile(directory string) (string, error) {
	path := filepath.Join(directory, ".reeve")
	dir, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Close() }()

	path = filepath.Join(path, "hints")
	// Opening a pipe would wait for a writer.
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	descriptor, err := unix.Openat(int(dir.Fd()), "hints", flags, 0)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	f := os.NewFile(uintptr(descriptor), path)
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxHintFile {
		return "", fmt.Errorf("%s is too large", path)
	}
	content, err := io.ReadAll(f)
	return string(content), err
}

// usableHints returns the first lines that a model takes as hints.
func usableHints(content, model string) []string {
	var hints []string
	for line := range strings.Lines(content) {
		if line = strings.TrimSpace(line); !takesHint(model, line) {
			continue
		}
		if hints = append(hints, line); len(hints) == maxHints {
			break
		}
	}
	return hints
}

// takesHint reports whether a model takes a line as a hint. Otherwise OpenRouter would
// refuse the whole request.
func takesHint(model, line string) bool {
	if line == "" || !utf8.ValidString(line) || utf8.RuneCountInString(line) > maxHintLength ||
		strings.ContainsFunc(line, unicode.IsControl) {
		return false
	}
	return model != scribeModel || strings.Count(line, " ") <= 4 && !strings.ContainsAny(line, `<>{}[]\`)
}
