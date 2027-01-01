package main

import (
	"regexp"
	"strings"
)

// The dialogs of Codex, as they end a screen whose lines are joined by single
// spaces. The hints for the keys come last, and the prompt box is hidden. A
// narrow pane wraps the hints and drops the bars between them.
var (
	codexApproval = regexp.MustCompile(`(?:Would you like to|Do you want to approve network access to) .*` +
		`Press \S+ to confirm or \S+ to cancel(?: or \S+ to open thread)?$`)
	// An MCP server asks with a form, and Codex uses the same form before it
	// calls a tool that needs permission.
	codexToolApproval = regexp.MustCompile(`Field \d+/\d+ (?:\(\d+ required unanswered\) )?Allow .*` + formHints)
	codexForm         = regexp.MustCompile(`Field \d+/\d+ .*` + formHints)

	codexQuestion = regexp.MustCompile(`Question \d+/\d+ .*\S+ to submit (?:answer|all)` +
		`(?: \|)?(?: \S+ to navigate questions)?(?: \|)?(?: \S+ to interrupt)?$`)
	codexUnanswered = regexp.MustCompile(`Submit with unanswered questions\? \d+ unanswered questions? ` +
		`(?:› )?1\. Proceed .{0,60} (?:› )?2\. Go back .{0,60} Press \S+ to confirm or \S+ to go back$`)
	codexAsyncQuestion = regexp.MustCompile(`\S+ submit \S+ skip` +
		`(?: \S+ (?:main prompt|prev question|next question|queued messages))+$`)
)

const formHints = ` \S+ to submit(?: answer| all)?(?: .{0,60})? \S+ to cancel$`

// codexCollapsedQuestion matches the lines of a question that is collapsed
// above the prompt box, up to the first line of the box.
var codexCollapsedQuestion = regexp.MustCompile(`(?m)^ +\? \d+ questions?\b.*\n +\S+ to answer *\n(?: *\n)*─+ *\n›`)

// codexPromptStart matches the first line of the prompt box, with the rule above it.
var codexPromptStart = regexp.MustCompile(`(?m)^─+ *\n›`)

// hasCollapsedQuestion reports whether a question is collapsed above the prompt box of
// a Codex screen. A Codex that ended can leave another one further up, above the prompt
// box or a dialog of the next Codex.
func hasCollapsedQuestion(screen string) bool {
	found := codexCollapsedQuestion.FindAllStringIndex(screen, -1)
	if len(found) == 0 {
		return false
	}
	below := screen[found[len(found)-1][1]:]
	return !codexPromptStart.MatchString(below) && codexDialogAsks(below) == ""
}

// codexWaitsFor returns what a Codex screen asks the user for, in the words
// that Claude Code uses for its own sessions, or "" if it shows no dialog that
// waits for an answer.
func codexWaitsFor(screen string) string {
	if hasCollapsedQuestion(screen) {
		return "input needed"
	}
	return codexDialogAsks(screen)
}

// codexDialogAsks is codexWaitsFor for a dialog in place of the prompt box.
func codexDialogAsks(screen string) string {
	text := strings.Join(strings.Fields(withoutBoxLines(screen)), " ")
	if codexApproval.MatchString(text) || codexToolApproval.MatchString(text) {
		return "permission prompt"
	}
	for _, dialog := range []*regexp.Regexp{codexForm, codexQuestion, codexUnanswered, codexAsyncQuestion} {
		if dialog.MatchString(text) {
			return "input needed"
		}
	}
	return ""
}
