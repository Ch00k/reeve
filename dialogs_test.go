package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// The dialogs of both agents. They start with the line "---", a rule, for Claude
// Code.
var shownDialogs = map[string]struct {
	agent string
	lines []string
}{
	"a permission prompt of Claude": {"claude", []string{
		"\x1b[34m---", "\x1b[39m \x1b[1m\x1b[34mBash command\x1b[0m", "", "   make test", "",
		" Do you want to proceed?", " ❯ 1. Yes", "   2. No", "", " tab to amend · esc to cancel",
	}},
	"a question of Claude in a narrow pane": {"claude", []string{
		"---", "  \x1b[1mAsk\x1b[0m · Size", "", "  Which size?", "", "  ❯ 1. Small", "    2. Type something else", "",
		"  ↑/↓ to navigate · enter to select ·", "  esc to", "  cancel",
	}},
	"the trust in a directory": {"claude", []string{
		"---", " \x1b[0;1mTrust this folder?\x1b[0m", "", " /srv/widgets", "", " ❯ No, exit", "   Yes, I trust it", "",
		" enter to confirm · esc to cancel",
	}},
	"the approval of a plan": {"claude", []string{
		"---", " \x1b[1mReady to code?\x1b[0m", "", " \x1b[1mPlan\x1b[0m", " Sort the parts.", "",
		"---", " Would you like to proceed?", "", " ❯ 1. Yes", "   2. No", "", " ctrl+g to edit · esc to cancel",
	}},
	"an approval of Codex": {
		"codex",
		[]string{
			"  Would you like to run the following command?",
			"",
			"  Reason: Would you like to run the tests? Codex asks:",
			"  Would you like to run the following command?",
			"",
			"  $ make test",
			"",
			"› 1. Yes, proceed (y)",
			"  2. No (esc)",
			"",
			"  Press enter to confirm or esc to cancel",
		},
	},
	"an approval with a wrapped first line": {
		"codex",
		[]string{
			"  Do you want to approve network access",
			`  to "parts.example"?`,
			"",
			"› 1. Yes, just this once (y)",
			"  2. No (esc)",
			"",
			"  Press enter to confirm or esc to cancel",
		},
	},
	"a tool of an MCP server": {"codex", []string{
		"  Field 1/1", `  Allow the stock MCP server to run tool "order_parts"?`, "", "  › 1. Allow", "    2. Cancel",
		"  enter to submit | esc to cancel",
	}},
	"notes for a question of Codex": {"codex", []string{
		"  Question 1/1 (1 unanswered)", "  Which size?", "", "  › 1. None of the above",
		"  ──────────", "  › Add notes", "  ──────────", "  tab or esc to clear notes | enter to submit answer",
	}},
	"questions of Codex without answers": {
		"codex",
		[]string{
			"  Submit with unanswered questions?",
			"  1 unanswered question",
			"",
			"  › 1. Proceed  Submit",
			"    2. Go back  Return",
			"",
			"  Press enter to confirm or esc to go back",
		},
	},
	"an asynchronous question of Codex": {"codex", []string{
		"• Queued follow-up inputs", "", "  Which size?", "", "  › 1. Small", "    2. Other", "",
		"  enter submit   ^] skip   shift+→ main prompt",
	}},
}

// TestFindDialog finds the dialogs of both agents from the first line to the last,
// below moving output, and below what a closed Codex left. Without the first line, or
// with another text below the last one, it finds none.
func TestFindDialog(t *testing.T) {
	for title, dialog := range shownDialogs {
		above := []string{"• Sorting (4s)", ""}
		screen := drawnScreen(t, slices.Concat(above, dialog.lines, []string{"", "▮"})...)
		start, got, found := findDialog(dialog.agent, screen)
		if want := screen.rows[2 : 2+len(dialog.lines)]; !found || start != 2 || !slices.Equal(got, want) {
			t.Errorf("%s: found %t, %q, want %q", title, found, got, want)
		}
		if _, got := enterDigest(dialog.agent, screen); got != dialogTarget {
			t.Errorf("%s: target %s", title, got)
		}
		if dialog.agent == "codex" {
			left := []string{
				"• Queued follow-up inputs",
				"  ? 1 question",
				"    shift+← to answer",
				"---",
				"› Sort",
				"---",
				"",
			}
			screen := drawnScreen(t, slices.Concat(left, dialog.lines, []string{"▮"})...)
			start, _, found := findDialog("codex", screen)
			if want := len(left); !found || start != want || hasCollapsedQuestion(screen.joined) {
				t.Errorf(
					"%s below a collapsed question of another Codex: found %t at %d, want %d",
					title,
					found,
					start,
					want,
				)
			}
		}

		for part, lines := range map[string][]string{
			"without its start": slices.Concat(above, dialog.lines[4:], []string{"▮"}),
			"with an end":       slices.Concat(above, dialog.lines, []string{"", "  Done▮"}),
		} {
			if _, got, found := findDialog(dialog.agent, drawnScreen(t, lines...)); found {
				t.Errorf("%s %s: found %q", title, part, got)
			}
		}
	}

	for title, lines := range map[string][]string{
		// The edits are above the question.
		"edits": {
			"• Added parts.txt", "    1 +bolt", "", "  Would you like to make the following edits?", "", "  Destination: parts.txt", "",
			"› 1. Yes, proceed (y)", "  2. No (esc)", "", "  Press enter to confirm or esc to cancel▮",
		},
		"a collapsed question": {
			"• Queued follow-up inputs", "  ? 1 question", "    shift+← to answer", "---", "› ▮", "---", "  ? for shortcuts",
		},
		"a first line quoted in a dialog without its own": {
			"  Reason: Codex asks:", "  Would you like to run the following command?", "", "  $ make test", "",
			"› 1. Yes, proceed (y)", "  2. No (esc)", "", "  Press enter to confirm or esc to cancel▮",
		},
		"no dialog": {"  Question 1/2 (2 unanswered)", "", "---", "› ▮", "---"},
	} {
		if _, got, found := findDialog("codex", drawnScreen(t, lines...)); found {
			t.Errorf("%s: found %q", title, got)
		}
	}
}

// TestDialogDigest changes with everything in a dialog: its command, its selected
// row, and a style alone, but not with the output above it. Without the first line
// of a dialog, or for edits, it changes with the whole screen.
func TestDialogDigest(t *testing.T) {
	digest := func(agent string, lines ...string) string {
		t.Helper()
		digest, _ := enterDigest(agent, drawnScreen(t, append(lines, "▮")...))
		return digest
	}
	for _, agent := range agentPrograms {
		ask := func(command string, selected int) []string {
			return strings.Split(permissionPrompt(agent, command, selected, 40, false), "\n")
		}
		above := func(line string, lines []string) []string { return append([]string{line, ""}, lines...) }
		shown := digest(agent, ask("make test", 0)...)
		if got := digest(agent, above("• Sorting", ask("make test", 0))...); got != shown {
			t.Errorf("%s: another digest below output", agent)
		}
		// tmux writes a style only where it differs from that of the cell before.
		restyled := ask("make test", 0)
		restyled[0] = "\x1b[0m" + restyled[0]
		if got := digest(agent, above("\x1b[1;32m• Sorting", restyled)...); got != shown {
			t.Errorf("%s: another digest below output in another style", agent)
		}
		styled := ask("make test", 0)
		last := len(styled) - 1
		styled[last] = "\x1b[7m" + styled[last] + "\x1b[0m"
		for title, lines := range map[string][]string{
			"another command": ask("make clean", 0), "another row": ask("make test", 1), "another style": styled,
		} {
			if digest(agent, lines...) == shown {
				t.Errorf("%s: the same digest for %s", agent, title)
			}
		}
		rest := ask("make test", 0)[2:]
		if digest(agent, above("make a", rest)...) == digest(agent, above("make b", rest)...) {
			t.Errorf("%s: the same digest for a dialog without its first line", agent)
		}
	}

	edits := strings.Split(permissionPrompt("codex", "parts.txt", 0, 40, false), "\n")
	edits[0] = "  Would you like to make the following edits?"
	if digest(
		"codex",
		append([]string{"+bolt"}, edits...)...) == digest(
		"codex",
		append([]string{"+nut"}, edits...)...) {
		t.Error("the same digest for other edits")
	}
	if text := ansi.Strip(strings.Join(edits, "\n")); codexWaitsFor(text) == "" {
		t.Errorf("no dialog in %q", text)
	}
}

// TestFindOwnAnswer recognises the row for an own answer in each of its forms, empty
// and with a text, and tells the questions apart by what they ask, not by the text, the
// number of questions or the width of the pane.
func TestFindOwnAnswer(t *testing.T) {
	const async = "  enter submit   ^] skip   shift+→ main prompt"
	claude := func(rows ...string) []string {
		return slices.Concat(
			[]string{"---", "  \x1b[1mAsk\x1b[0m · Size", "", "  Which size?", ""}, rows,
			[]string{"", "  ↑/↓ to navigate · enter to submit ·", "  ctrl+g to edit in Nvim · esc to cancel"},
		)
	}
	tabs := func(rows ...string) []string {
		lines := claude(rows...)
		lines[1] = "  \x1b[1mAsk\x1b[0m \x1b[1;7m Size \x1b[0m  Colour   Submit"
		return lines
	}
	codex := func(lines ...string) []string {
		return slices.Concat([]string{"• Queued follow-up inputs", ""}, lines, []string{"", async})
	}
	blocking := func(lines ...string) []string {
		return append([]string{"  Question 1/2 (1 unanswered)", "  Which size?", ""}, lines...)
	}
	notes := []string{
		"  ──────────",
		"  › 1. Medium",
		"    2. Huge▮",
		"  ──────────",
		"  tab or esc to clear notes | enter to submit answer",
	}
	hints := []string{"", "  tab to add notes | enter to submit answer | esc to interrupt"}

	questions := map[string]bool{}
	for title, test := range map[string]struct {
		agent string
		lines []string
	}{
		"Claude":             {"claude", claude("    1. Small", "       Fits a bolt", "  ❯ 2. ▯Type something else")},
		"Claude with a text": {"claude", claude("    1. Small", "  ❯ 2. Medium, or", "", "       1. Huge ▯")},
		"checkboxes":         {"claude", tabs("    1. [✔] Small", "  ❯ 2. [ ] ▯Type something else", "       Next")},
		"checkboxes with a text": {
			"claude", tabs("    1. [ ] Small", "  ❯ 2. [✔] Medium", "           or huge ▯", "       Next"),
		},
		"Codex":             {"codex", codex("  1 of 2", "  Which size?", "", "    1. Small", "  › 2. ▮Other")},
		"Codex with a text": {"codex", codex("  Which size?", "", "    1. Small", "  › 2. Medium", "", "       or huge▮")},
		"no choices":        {"codex", codex("  Which", "  size?", "", "  ▮Type your answer")},
		"no choices, with a text": {
			"codex", codex("  2 of 2", "  Which size?", "", "  Medium", "", "  or huge▮"),
		},
		"no choices, with a list": {
			"codex", codex("  Which size?", "", "  Either of:", "    1. Medium", "    2. Huge▮"),
		},
		"blocking": {
			"codex", blocking(slices.Concat([]string{"    1. Small  Fits", "  › 2. None of the above  Optionally,▯"}, hints)...),
		},
		"blocking with a text": {
			"codex", blocking(slices.Concat([]string{"    1. Small  Fits", "  › 2. None of the above  Optionally,"}, notes)...),
		},
	} {
		lines := test.lines
		got, found := findOwnAnswer(test.agent, drawnScreen(t, append([]string{"• Sorting", ""}, lines...)...))
		if !found {
			t.Errorf("%s: not found in %q", title, lines)
		}
		questions[got] = true
	}
	if len(questions) != 1 {
		t.Errorf("questions %v, want one", questions)
	}
	other := []string{"• Queued follow-up inputs", "", "  Which colour?", "", "  ▮Type your answer", "", async}
	if got, found := findOwnAnswer("codex", drawnScreen(t, other...)); !found || questions[got] {
		t.Errorf("another question: %q, %t", got, found)
	}

	for title, test := range map[string]struct {
		agent string
		lines []string
	}{
		"another row of Claude":  {"claude", claude("  ▯❯ 1. Small", "    2. Type something else")},
		"the last row of Claude": {"claude", claude("    1. Small", "  ▯❯ 2. Large")},
		"Next":                   {"claude", tabs("    1. [ ] Small", "    2. [✔] Medium", "▯  ❯    Next")},
		"a second marker":        {"claude", claude("  ❯ 1. Small", "  ❯ 2. ▯Type something else")},
		"a text for a permission": {"claude", []string{
			"---", " \x1b[1mBash command\x1b[0m", "", "  ❯ 1. Yes, and ▯tell Claude what to do next", "", " esc to cancel",
		}},
		"another row of Codex":  {"codex", codex("  Which size?", "", "  › 1. Small", "    2. Other▯")},
		"the last row of Codex": {"codex", codex("  Which size?", "", "    1. Small", "  › 2. Other  ▯")},
		"no cursor in an answer": {
			"codex", codex("  Which size?", "", "  Type your answer▯"),
		},
		"notes for another row": {
			"codex", blocking(slices.Concat([]string{"  › 1. Small  Fits", "    2. None of the above  Optionally,"}, notes)...),
		},
		"another last row": {
			"codex", blocking(slices.Concat([]string{"    1. Small  Fits", "  › 2. Large  Fits▯"}, hints)...),
		},
		"a row in a question": {
			"codex", blocking(slices.Concat([]string{"  › 9. None of the above", "", "  › 1. Small▯", "    2. None of the above"}, hints)...),
		},
		"a line below the hints": {"codex", blocking(slices.Concat(
			[]string{"  › 1. Small", "    2. None of the above▮"}, notes[3:], notes[3:4],
		)...)},
		"an approval below such a question": {"codex", slices.Concat(
			blocking(slices.Concat([]string{"    1. Small  Fits", "  › 2. None of the above  Optionally,"}, notes)...),
			[]string{"", "  Would you like to run the following command?", "", "  $ make", "", "› 1. Yes, proceed (y)", "",
				"  Press enter to confirm or esc to cancel"},
		)},
		"a form below another question": {"codex", slices.Concat(
			codex("  Which size?", "", "  Type your answer"),
			[]string{"", "  Field 1/1", "  Which colour?", "", "  › ▮Type your answer", "  enter to submit answer | esc to cancel"},
		)},
		"another question below such a question": {"codex", slices.Concat(
			blocking(slices.Concat([]string{"    1. Small  Fits", "  › 2. None of the above  Optionally,"}, notes)...),
			[]string{""}, blocking(slices.Concat([]string{"  › 1. Small  Fits", "    2. None of the above▯"}, hints)...),
		)},
		"a form": {"codex", []string{
			"  Field 1/1", "  Which size?", "", "  › Type your answer (optional)▮", "  enter to submit answer | esc to cancel",
		}},
		"a prompt": {"codex", []string{"---", "› ▮", "---"}},
	} {
		if got, found := findOwnAnswer(test.agent, drawnScreen(t, test.lines...)); found {
			t.Errorf("%s: found %q", title, got)
		}
	}
}
