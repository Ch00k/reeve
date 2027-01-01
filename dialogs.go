package main

import (
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// codexDialogStart matches the first line of a dialog of Codex, which can be wrapped.
var codexDialogStart = regexp.MustCompile(`^(?:  (?:Would you like to (?:run|grant)\b|` +
	`Do you want to approve network access to\b|Field \d+/\d+|Question \d+/\d+|Submit with unanswered questions\?)|` +
	`• Queued follow-up inputs(?: |$))`)

// codexOutsideDialog matches the first line of the approval for edits, which shows
// them above itself.
var codexOutsideDialog = regexp.MustCompile(`^  Would you like to make\b`)

// claudeHeading matches the first line of a dialog of Claude Code, which is bold and
// follows a rule. The approval of a plan has a second rule below the plan.
var claudeHeading = regexp.MustCompile(`^(?: |\x1b\[[\d;]*m)*\x1b\[(?:0;)?1(?:;[\d;]*)?m`)

// asks reports whether an agent waits for an answer, as far as its screen tells.
func (s paneScreen) asks(agent string) bool {
	_, hasDialog := findDialog(agent, s)
	return hasDialog || agent == "codex" && codexWaitsFor(s.joined) != ""
}

// findDialog returns the lines of a dialog that waits for an answer, with their
// styles, if the screen shows it from its first line to its last. A dialog ends
// with the hints for its keys. If its first line shows more than once, as text in a
// dialog can look like it, the dialog starts at the upper one. Codex leaves the line
// above a dialog empty.
func findDialog(agent string, screen paneScreen) (lines []string, found bool) {
	rows := make([]string, len(screen.rows))
	end := 0
	for i, row := range screen.rows {
		rows[i] = strings.TrimRight(ansi.Strip(row), " ")
		if rows[i] != "" {
			end = i + 1
		}
	}

	var start int
	if agent == "codex" {
		isOpen := codexWaitsFor(screen.joined) != "" && !codexCollapsedQuestion.MatchString(screen.joined)
		if !isOpen || slices.ContainsFunc(rows, codexOutsideDialog.MatchString) {
			return nil, false
		}
		start = -1
		for i := range end - 1 {
			if codexDialogStart.MatchString(rows[i] + " " + strings.TrimLeft(rows[i+1], " ")) {
				start = i
				break
			}
		}
		if start > 0 && rows[start-1] != "" {
			return nil, false
		}
	} else {
		// A narrow pane wraps the hints.
		hints := strings.Join(strings.Fields(strings.Join(rows[max(0, end-3):end], " ")), " ")
		if !strings.HasSuffix(strings.ToLower(hints), "esc to cancel") {
			return nil, false
		}
		start = -1
		for i := range end - 1 {
			if rows[i] == strings.Repeat("─", screen.width) && claudeHeading.MatchString(screen.rows[i+1]) {
				start = i
				break
			}
		}
	}
	if start < 0 {
		return nil, false
	}
	return screen.rows[start:end], true
}
