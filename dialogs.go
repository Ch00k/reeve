package main

import (
	"crypto/sha256"
	"fmt"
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
	_, _, hasDialog := findDialog(agent, s)
	return hasDialog || agent == "codex" && codexWaitsFor(s.joined) != ""
}

// findDialog returns the lines of a dialog that waits for an answer, with their
// styles, and the row where it starts, if the screen shows it from its first line to
// its last. A dialog ends with the hints for its keys. If its first line shows more
// than once, as text in a dialog can look like it, the dialog starts at the upper one.
// Codex leaves the line above a dialog empty.
func findDialog(agent string, screen paneScreen) (start int, lines []string, found bool) {
	rows := make([]string, len(screen.rows))
	end := 0
	for i, row := range screen.rows {
		rows[i] = strings.TrimRight(ansi.Strip(row), " ")
		if rows[i] != "" {
			end = i + 1
		}
	}

	if agent == "codex" {
		isOpen := codexWaitsFor(screen.joined) != "" && !hasCollapsedQuestion(screen.joined)
		if !isOpen || slices.ContainsFunc(rows, codexOutsideDialog.MatchString) {
			return 0, nil, false
		}
		start = -1
		for i := range end - 1 {
			switch {
			case codexPromptStart.MatchString(rows[i] + "\n" + rows[i+1]):
				// A Codex that ended left this prompt box and what is above it.
				start = -1
			case start < 0 && codexDialogStart.MatchString(rows[i]+" "+strings.TrimLeft(rows[i+1], " ")):
				start = i
			}
		}
		if start > 0 && rows[start-1] != "" {
			return 0, nil, false
		}
	} else {
		// A narrow pane wraps the hints.
		hints := strings.Join(strings.Fields(strings.Join(rows[max(0, end-3):end], " ")), " ")
		if !strings.HasSuffix(strings.ToLower(hints), "esc to cancel") {
			return 0, nil, false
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
		return 0, nil, false
	}
	return start, screen.rows[start:end], true
}

// choiceRow matches a numbered row in a question, with a marker if it is selected.
var choiceRow = regexp.MustCompile(`^  (?:([❯›]) |  )\d+\. (?:\[.\] )?`)

// The first lines of questions, after the rule in Claude Code, and the place of one
// of several asynchronous questions, which changes when another one comes.
var (
	claudeQuestionStart        = regexp.MustCompile(`^ +Ask\b`)
	codexBlockingQuestionStart = regexp.MustCompile(`^  Question \d+/\d+`)
	codexAsyncQuestionStart    = regexp.MustCompile(`^• Queued follow-up inputs$`)
	codexAsyncQuestionPlace    = regexp.MustCompile(`^  \d+ of \d+$`)
	// The row of a blocking question for an own answer, the edges of its box, and the
	// hints below them.
	codexNoneOfThese = regexp.MustCompile(`^  › \d+\. None of the above(?:  |$)`)
	codexNotesEdge   = regexp.MustCompile(`^  ─+$`)
	codexNotesHints  = regexp.MustCompile(`^  \S+ or \S+ to clear\b`)
)

// choices are the numbered rows of a question, if one of them is selected.
type choices struct {
	// first and last are their rows, or len(rows) and -1 if there are none.
	first, last int
	// text is the column in which the last one starts, after its number.
	text int
	// selectsLast is set if the last one, and no other, has the marker.
	selectsLast bool
}

func findChoices(rows []string) choices {
	found := choices{first: len(rows), last: -1}
	marked := 0
	for i, row := range rows {
		match := choiceRow.FindStringSubmatch(row)
		if match == nil {
			continue
		}
		isSelected := match[1] != ""
		if isSelected {
			marked++
		}
		found = choices{
			first:       min(found.first, i),
			last:        i,
			text:        ansi.StringWidth(match[0]),
			selectsLast: isSelected && marked == 1,
		}
	}
	if marked == 0 {
		// These are lines of a text.
		return choices{first: len(rows), last: -1}
	}
	return found
}

// withoutNotes returns the rows of a blocking question of Codex above the box for the
// notes, if that is open.
func withoutNotes(rows []string) []string {
	bottom := len(rows) - 2
	for bottom >= 0 && !codexNotesEdge.MatchString(rows[bottom]) {
		bottom--
	}
	if bottom < 0 || !codexNotesHints.MatchString(rows[bottom+1]) || slices.Contains(rows[bottom+1:], "") {
		return rows
	}
	for top := bottom - 1; top >= 0; top-- {
		if codexNotesEdge.MatchString(rows[top]) {
			return rows[:top]
		}
	}
	return rows
}

// findOwnAnswer reports whether the selected row of a question is the one for an
// answer of the user's own, empty or with a text, and identifies the question by what
// it asks. Both agents put that row last and the cursor into its text. Only in a
// blocking question of Codex, the text goes into a box that opens below the row. An
// asynchronous question of Codex without choices has just the text.
func findOwnAnswer(agent string, screen paneScreen) (question string, found bool) {
	start, lines, found := findDialog(agent, screen)
	if !found {
		return "", false
	}
	rows := make([]string, len(lines))
	for i, line := range lines {
		rows[i] = strings.TrimRight(ansi.Strip(line), " ")
	}
	// What is asked follows an empty line, except in a blocking question.
	asked := slices.Index(rows, "") + 1
	cursor := screen.cursorRow - start
	hasCursorIn := func(rows choices) bool {
		return rows.selectsLast && cursor >= rows.last && cursor < len(lines) && screen.cursorColumn >= rows.text
	}

	// Another dialog can have the text of a question of Codex above itself.
	isCodexQuestion := func(question *regexp.Regexp) bool {
		return agent == "codex" && question.MatchString(strings.Join(strings.Fields(strings.Join(rows, " ")), " "))
	}

	var shown choices
	switch {
	case agent == "claude" && claudeQuestionStart.MatchString(rows[1]):
		shown = findChoices(rows)
		found = hasCursorIn(shown)
	case codexAsyncQuestionStart.MatchString(rows[0]) && isCodexQuestion(codexAsyncQuestion):
		if shown = findChoices(rows); shown.last < 0 {
			end := asked + max(0, slices.Index(rows[asked:], ""))
			shown = choices{first: end, last: end + 1, text: 2, selectsLast: true}
		}
		found = hasCursorIn(shown) && screen.cursorVisible
	case codexBlockingQuestionStart.MatchString(rows[0]) && isCodexQuestion(codexQuestion):
		asked = 1
		rows = withoutNotes(rows)
		shown = findChoices(rows)
		found = shown.selectsLast && codexNoneOfThese.MatchString(rows[shown.last])
	default:
		return "", false
	}
	if !found || asked > shown.first {
		return "", false
	}
	what := slices.DeleteFunc(rows[asked:shown.first], codexAsyncQuestionPlace.MatchString)
	digest := sha256.Sum256([]byte(compactText(strings.Join(what, "\n"))))
	return fmt.Sprintf("%x", digest[:8]), true
}
