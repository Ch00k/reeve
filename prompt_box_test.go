package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// drawnScreen makes a screen 40 cells wide from its lines, of which one has a
// "▮" where the cursor is. A line "---" is a rule.
func drawnScreen(t *testing.T, lines ...string) paneScreen {
	t.Helper()
	screen := paneScreen{width: 40, cursorRow: -1}
	for i, line := range lines {
		if line == "---" {
			line = strings.Repeat("─", 40)
		}
		if before, after, found := strings.Cut(line, "▮"); found {
			screen.cursorRow, screen.cursorColumn = i, ansi.StringWidth(before)
			line = before + after
		}
		screen.rows = append(screen.rows, line)
	}
	if screen.cursorRow < 0 {
		t.Fatalf("no cursor in %q", lines)
	}
	return screen
}

// TestFindPrompt reads the prompt of both agents from their screens: empty with
// and without a hint, with a draft, in shell mode, and in a pane that is too small
// for the whole draft.
func TestFindPrompt(t *testing.T) {
	const dim, plain = "\x1b[2m", "\x1b[0m"
	for title, test := range map[string]struct {
		agent string
		lines []string
		want  agentPrompt
	}{
		"empty": {
			"claude", []string{"● Done.", "", "---", "❯\u00a0▮", "---", "  ? for shortcuts"},
			agentPrompt{empty: true},
		},
		"a hint under Claude's own cursor": {
			"claude", []string{"---", "❯ ▮\x1b[7mT" + plain + dim + `ry "sort the parts"` + plain, "---"},
			agentPrompt{empty: true},
		},
		"the name of the session in the rule": {
			"claude", []string{strings.Repeat("─", 30) + " parts ──", "❯ ▮", "---"},
			agentPrompt{empty: true},
		},
		"Codex with its hint": {
			"codex", []string{"---", "› ▮" + dim + codexHints[0] + plain, "---", "  gpt · ~/parts"},
			agentPrompt{empty: true},
		},
		"Codex with a hint that the pane cuts": {
			"codex", []string{"---", "› ▮" + dim + "Ask Codex to do…" + plain, "---"},
			agentPrompt{empty: true},
		},
		"a draft": {
			"claude", []string{"---", "❯ Sort the▮", "---"},
			agentPrompt{text: "Sortthe"},
		},
		"a draft in colours, among them those numbered 2 and 7": {
			"codex", []string{"---", "› \x1b[38;5;2mSort\x1b[48;2;2;7;2m the" + plain + "▮", "---"},
			agentPrompt{text: "Sortthe"},
		},
		"a draft with the cursor before it": {
			"claude", []string{"---", "❯ ▮Sort", "---"},
			agentPrompt{more: true},
		},
		"a draft with the cursor in it": {
			"claude", []string{"---", "❯ Sort ▮\x1b[7mt" + plain + "he parts", "---"},
			agentPrompt{text: "Sort", more: true},
		},
		"a draft with a paragraph after the cursor": {
			"codex", []string{"---", "› Sort▮", "  the parts", "---"},
			agentPrompt{text: "Sort", more: true},
		},
		"a line break": {
			"codex", []string{"---", "› ", "  ▮", "---"},
			agentPrompt{},
		},
		"two paragraphs": {
			"codex", []string{"---", "› Sort", "", "  the parts▮", "---"},
			agentPrompt{text: "Sorttheparts", cut: true},
		},
		"the end of a long draft": {
			"claude", []string{"---", "  them", "  by", "  size▮", "---"},
			agentPrompt{text: "thembysize", cut: true},
		},
		"shell mode": {
			"claude", []string{"---", "! ls▮", "---"},
			agentPrompt{text: "!ls"},
		},
		"shell mode without a command": {
			"claude", []string{"---", "! ▮", "---"},
			agentPrompt{text: "!"},
		},
		"a grey note after the cursor": {
			"claude", []string{"---", "❯ /clear▮ " + dim + "[name]" + plain, "---"},
			agentPrompt{text: "/clear"},
		},
		"completions below": {
			"claude", []string{"---", "❯ /hel▮", "---", " ❯ /help   Show help", "   /hello"},
			agentPrompt{text: "/hel", completes: true},
		},
		"completions above": {
			"claude", []string{"● Done.", "", " ❯ parts.go", "   parts_test.go", "---", "❯ @parts▮", "---"},
			agentPrompt{text: "@parts", completes: true},
		},
	} {
		t.Run(title, func(t *testing.T) {
			got, found := findPrompt(test.agent, drawnScreen(t, test.lines...))
			if !found || got != test.want {
				t.Errorf("found %t, %+v, want %+v", found, got, test.want)
			}
		})
	}
}

// TestFindNoPrompt finds no prompt where text would go elsewhere: to a dialog, a
// subagent, the list of agents or another program.
func TestFindNoPrompt(t *testing.T) {
	const dim, plain = "\x1b[2m", "\x1b[0m"
	for title, test := range map[string]struct {
		agent, title string
		lines        []string
	}{
		"a permission prompt": {
			"claude", "", append(strings.Split(claudePermission, "\n"), "▮"),
		},
		"a question between rules": {
			"claude", "", []string{"---", " Sort by what?", "", "❯ 1.▮ Size", "  2. Weight", "---", "  3. Chat about this"},
		},
		"the approval of Codex": {
			"codex", "", append(strings.Split(codexPermission, "\n"), "▮"),
		},
		"a subagent of Claude, empty": {
			"claude", "", []string{"---", "❯ ▮\x1b[7mM" + plain + dim + "essage @sorter" + plain, "---", "  ◯ main", "  ● sorter"},
		},
		"a subagent of Claude, with a text": {
			"claude", "", []string{"---", "❯ Sort▮", "---", "  ◯ main", "  ● sorter"},
		},
		"the list of subagents of Claude, on a row": {
			"claude", "", []string{"---", "❯ ", "---", "❯ ▮◯ main", "  ● sorter"},
		},
		"Claude's list of agents, empty": {
			"claude", "", []string{"---", "❯ ▮" + dim + "describe a task for a new session" + plain, "---"},
		},
		"Claude's list of agents, with a text": {
			"claude", "parts · claude agents", []string{"---", "❯ Sort▮", "---"},
		},
		"a subagent of Codex that takes no input": {
			"codex", "", []string{"---", "› ▮" + dim + "Direct input is disabled for this agent" + plain, "---"},
		},
		"the agents of Codex": {
			"codex", "", []string{"  Agents", "› ▮sorter   working", "  packer   idle"},
		},
		"the box of the other agent": {
			"codex", "", []string{"---", "❯ ▮", "---"},
		},
		"the cursor below the box, as after the agent has ended": {
			"claude", "", []string{"---", "❯ ", "---", "$ ▮"},
		},
		"the cursor before the text": {
			"claude", "", []string{"---", "▮❯ ", "---"},
		},
		"an editor": {
			"claude", "", []string{"❯ ▮# Parts", "", "  A list", "~", "~", "parts.md  1,1  All"},
		},
		"an editor with a rule in its text": {
			"claude", "", []string{"---", "❯ ▮", "~", "~", "notes.md  2,3  All"},
		},
		"a rule that is too short": {
			"claude", "", []string{"---", "❯ ▮", "────"},
		},
	} {
		t.Run(title, func(t *testing.T) {
			screen := drawnScreen(t, test.lines...)
			screen.title = test.title
			if got, found := findPrompt(test.agent, screen); found {
				t.Errorf("found %+v", got)
			}
		})
	}
}

// TestPromptHolds compares a box with a pasted text: without white space, by the
// placeholder of a long paste, and by its end if the box can be too small for it.
func TestPromptHolds(t *testing.T) {
	const pasted = "Sort the\n\tparts \u2764\ufe0f by\u200d size "
	whole := compactText(pasted)
	for _, test := range []struct {
		box  agentPrompt
		want bool
	}{
		{agentPrompt{text: whole}, true},
		{agentPrompt{text: whole + "x"}, false},
		{agentPrompt{text: "x" + whole}, false},
		{agentPrompt{text: ""}, false},
		{agentPrompt{text: "", cut: true}, false},
		{agentPrompt{text: "bysize"}, false},
		{agentPrompt{text: "bysize", cut: true}, true},
		{agentPrompt{text: "byweight", cut: true}, false},
		{agentPrompt{text: whole, more: true}, false},
		{agentPrompt{text: "[Pastedtext#1+1lines]"}, true},
		{agentPrompt{text: "[Pastedtext#1+3lines]"}, false},
		{agentPrompt{text: "[Pastedtext#12]"}, false},
		{agentPrompt{text: "[PastedContent28chars]"}, true},
		{agentPrompt{text: "[PastedContent2001chars]"}, false},
		{agentPrompt{text: "x[PastedContent28chars]"}, false},
	} {
		if got := test.box.holds(pasted); got != test.want {
			t.Errorf("%+v holds the text: %t, want %t", test.box, got, test.want)
		}
	}
	for shown, text := range map[string]string{
		"[Pasted Content 2001 chars]": "[Pasted Content 2001 chars] ",
		"caf\u00e9":                   "cafe\u0301 ",
		"cafe\u0301":                  "cafe\u0301 ",
	} {
		if !(agentPrompt{text: compactText(shown)}).holds(text) {
			t.Errorf("%q does not hold %q", shown, text)
		}
	}
	if long := strings.Repeat("parts ", 200); !(agentPrompt{text: "[Pastedtext#12]"}).holds(long) {
		t.Error("the placeholder of a long line does not hold it")
	}
}

// TestCleanPrompt removes what could end a paste early or act as a key, and keeps
// line breaks, tabs and characters of any language.
func TestCleanPrompt(t *testing.T) {
	for text, want := range map[string]string{
		"Sort":                       "Sort ",
		"  Sort\r\n\tthe\rparts\n\n": "  Sort\n\tthe\nparts ",
		"a\x1b[201~\rrm\x03b":        "a[201~\nrmb ",
		"a\u009b201~b\x00\x7f\xff":   "a201~b ",
		"é 日本 🙂 \\":                  "é 日本 🙂 \\ ",
		" \n\x1b\t":                  "",
		"\u200b":                     "",
	} {
		if got := cleanPrompt(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	if text := cleanPrompt(strings.Repeat("\x1b[201~", 3)); slices.Contains([]byte(text), '\x1b') {
		t.Errorf("an escape character in %q", text)
	}
}
