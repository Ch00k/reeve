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
		if strings.HasSuffix(line, "---") {
			line = strings.Replace(line, "---", strings.Repeat("─", 40), 1)
		}
		for _, mark := range []string{"▮", "▯"} {
			if before, after, found := strings.Cut(line, mark); found {
				screen.cursorRow, screen.cursorColumn, screen.cursorVisible = i, ansi.StringWidth(before), mark == "▮"
				line = before + after
			}
		}
		screen.rows = append(screen.rows, line)
	}
	if screen.cursorRow < 0 {
		t.Fatalf("no cursor in %q", lines)
	}
	screen.joined = ansi.Strip(strings.Join(screen.rows, "\n"))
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
		"completions of Codex": {
			"codex", []string{"› sort", "", "  /model", "› /status", "---", "› /▮", "---"},
			agentPrompt{text: "/", completes: true},
		},
		"Codex below a message": {
			"codex", []string{"› sort", "", "---", "› Tidy▮", "---"},
			agentPrompt{text: "Tidy"},
		},
	} {
		t.Run(title, func(t *testing.T) {
			got, found := findPrompt(test.agent, drawnScreen(t, test.lines...))
			got.shown = ""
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
			"claude", "", append(strings.Split(permissionPrompt("claude", "make test", 0, 40, false), "\n"), "▮"),
		},
		"a question between rules": {
			"claude", "", []string{"---", " Sort by what?", "", "❯ 1.▮ Size", "  2. Weight", "---", "  3. Chat about this"},
		},
		"the approval of Codex": {
			"codex", "", append(strings.Split(permissionPrompt("codex", "make test", 0, 40, false), "\n"), "▮"),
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
		"another box of Codex with a hint": {
			"codex", "", []string{"---", "› ▮" + dim + "Name this conversation" + plain, "---"},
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
		"a form between rules": {
			"claude", "", []string{"---", "  > Parts▮", "---"},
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

// TestCodexSubagent knows the box of a subagent, which takes no input, by its hint or
// by the path of the subagent below it. Enter has nothing to act on there. What only
// mentions such a path is no subagent.
func TestCodexSubagent(t *testing.T) {
	const hint = "\x1b[2mViewing sub-agent — direct input is disabled\x1b[0m"
	for title, test := range map[string]struct {
		box    string
		below  []string
		isSeen bool
	}{
		"empty, in a narrow pane": {"› ▮\x1b[2mViewing sub-agent — di…\x1b[0m", []string{"  GPT · Cont…"}, true},
		"with a hint that is cut": {"› ▮\x1b[2mViewing su…\x1b[0m", []string{"  GPT…"}, true},
		"empty":                   {"› ▮" + hint, []string{"  GPT · `/root/sorter`"}, true},
		"with a text":             {"› Sort▮", []string{"  GPT · Context 0% used · `/root/sorter`", "  f2 to view"}, true},
		"with a path that is cut": {"› Sort▮", []string{"  GPT · Context 0% used · `/root/so…"}, true},
		"without a status line":   {"› Sort▮", []string{"      `/root/sorter` · 100% context left"}, true},
		"the main conversation":   {"› Sort▮", []string{"  GPT · /root/parts · Main [default]"}, false},
		"a path in the text":      {"› Sort · `/root/sorter`▮", []string{"  GPT · ~/parts"}, false},
	} {
		t.Run(title, func(t *testing.T) {
			lines := append([]string{"Started · `/root/sorter`", "---", test.box, "---"}, test.below...)
			screen := drawnScreen(t, lines...)
			box, found := findPrompt("codex", screen)
			if box.takesNoInput != test.isSeen || found == test.isSeen {
				t.Errorf("found %t, %+v", found, box)
			}
			digest, target := enterDigest("codex", screen)
			if (digest == "") != test.isSeen || target != promptTarget {
				t.Errorf("digest %q of the %s", digest, target)
			}
		})
	}
}

// TestEnterDigest changes with what Enter would act on: the prompt, its text and
// shell mode, but not the output around it. Of a place that is not recognised, a
// prompt without its first line, or an open list, it changes with all that shows.
func TestEnterDigest(t *testing.T) {
	digest := func(agent string, lines ...string) string {
		t.Helper()
		digest, _ := enterDigest(agent, drawnScreen(t, lines...))
		return digest
	}
	draft := digest("claude", "● Sorting", "", "---", "❯ Sort", "  the parts▮", "---", "  ? for shortcuts")
	if other := digest("claude", "● Done", "---", "❯ Sort", "  the parts▮", "---", "", "  idle"); other != draft {
		t.Error("the digest of a prompt has more than the prompt")
	}
	if digest("claude", "---", "❯ ▮", "---") != "" {
		t.Error("an empty prompt has a digest")
	}

	form := []string{"  Name of the list:", "  > Parts▮", "  enter to save"}
	part := []string{"● Sorting", "---", "  the parts", "  by", "  size▮", "---"}
	list := []string{"● Sorting", "---", "❯ /he▮", "---", " ❯ /help", "   /hello"}
	seen := map[string]bool{draft: true}
	for _, lines := range [][]string{
		{"---", "❯ Sort", "  the part▮", "---"},
		{"---", "❯ Sort the parts▮", "---"},
		{"---", "! Sort", "  the parts▮", "---"},
		{"---", "❯ Sort", "  ▮the parts", "  by size", "---"},
		{"---", "❯ Sort \\▮", "---"},
		{"---", "❯ Sort \\ ▮", "---"},
		{"---", "❯ /clear▮ [name]", "---"},
		{"---", "❯ /clear▮ \x1b[2m[name]\x1b[0m", "---"},
		form,
		{form[0], "  > Parts▮", "  enter to delete"},
		{form[0], "  > ▮Parts", form[2]},
		{form[0], "\x1b[7m  > Parts▮\x1b[0m", form[2]},
		part,
		append([]string{"● Done"}, part[1:]...),
		list,
		append(slices.Clone(list[:4]), "   /help", " ❯ /hello"),
	} {
		got := digest("claude", lines...)
		if got == "" || seen[got] {
			t.Errorf("no digest of its own for %q", lines)
		}
		if digest("claude", lines...) != got {
			t.Errorf("two digests for %q", lines)
		}
		seen[got] = true
	}
	for title, screen := range map[string]struct {
		lines  []string
		target enterTarget
	}{
		"a form":             {form, unknownTarget},
		"a part of a prompt": {part, promptTarget},
		"a list":             {list, completionTarget},
	} {
		if _, got := enterDigest("claude", drawnScreen(t, screen.lines...)); got != screen.target {
			t.Errorf("%s: target %s, want %s", title, got, screen.target)
		}
	}
}

// TestScreenEndsWith finds a pasted text by its last line or its placeholder, and
// only right before the cursor.
func TestScreenEndsWith(t *testing.T) {
	for _, test := range []struct {
		lines []string
		want  bool
	}{
		{[]string{"  Name:", "  > Sort", "    the parts▮", "  enter to save"}, true},
		{[]string{"  Name:", "  > \x1b[1mthe pa", "    rts\x1b[0m▮"}, true},
		{[]string{"  Name:", "  > Tidy, then [Pasted text #1 +1 lines]▮"}, true},
		{[]string{"  Name:", "  > Tidy, then [Pasted text #1 +4 lines]▮"}, false},
		{[]string{"Sorted the parts", "", "  Name:", "  > ▮"}, false},
		{[]string{"  Name:", "  > ▮the parts"}, false},
	} {
		if got := drawnScreen(t, test.lines...).endsWith("Sort\nthe parts "); got != test.want {
			t.Errorf("%q ends with the text: %t, want %t", test.lines, got, test.want)
		}
	}
}

// TestPromptHolds compares a box with a pasted text: without white space, by the
// placeholder of a long paste, and by its end if the box can be too small for it.
// A draft that the box had before stays before the text.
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
		{agentPrompt{text: "[Pastedtext#1+1lines]#2"}, false},
		{agentPrompt{text: "[Pastedtext#1+3lines]"}, false},
		{agentPrompt{text: "[Pastedtext#12]"}, false},
		{agentPrompt{text: "[PastedContent28chars]"}, true},
		{agentPrompt{text: "[PastedContent2001chars]"}, false},
		{agentPrompt{text: "x[PastedContent28chars]"}, false},
	} {
		if got := test.box.holds(agentPrompt{empty: true}, pasted); got != test.want {
			t.Errorf("%+v holds the text: %t, want %t", test.box, got, test.want)
		}
	}
	draft := agentPrompt{text: "Tidy[Pastedtext#1+1lines]"}
	for _, test := range []struct {
		box  agentPrompt
		want bool
	}{
		{agentPrompt{text: draft.text + whole}, true},
		{agentPrompt{text: draft.text}, false},
		{agentPrompt{text: whole}, false},
		{agentPrompt{text: draft.text + whole, more: true}, false},
		{agentPrompt{text: draft.text + "[Pastedtext#2+1lines]"}, true},
		{agentPrompt{text: draft.text + "[Pastedtext#2+3lines]"}, false},
		{agentPrompt{text: draft.text + "[PastedContent28chars]"}, true},
		{agentPrompt{text: draft.text + "[PastedContent28chars]#2"}, true},
		{agentPrompt{text: draft.text + "[PastedContent28chars]#2x"}, false},
		{agentPrompt{text: "Sort[Pastedtext#2+1lines]"}, false},
		{agentPrompt{text: "[Pastedtext#1+1lines][Pastedtext#2+1lines]", cut: true}, true},
		{agentPrompt{text: "lines]" + whole, cut: true}, true},
		{agentPrompt{text: "bysize", cut: true}, true},
		{agentPrompt{text: "", cut: true}, false},
	} {
		if got := test.box.holds(draft, pasted); got != test.want {
			t.Errorf("%+v holds the text after a draft: %t, want %t", test.box, got, test.want)
		}
	}
	if (agentPrompt{text: "bysize", cut: true}).holds(agentPrompt{text: "bysize", cut: true}, pasted) {
		t.Error("a box that did not change holds the text")
	}
	for shown, text := range map[string]string{
		"[Pasted Content 2001 chars]": "[Pasted Content 2001 chars] ",
		"caf\u00e9":                   "cafe\u0301 ",
		"cafe\u0301":                  "cafe\u0301 ",
	} {
		if !(agentPrompt{text: compactText(shown)}).holds(agentPrompt{empty: true}, text) {
			t.Errorf("%q does not hold %q", shown, text)
		}
	}
	if long := strings.Repeat("parts ", 200); !(agentPrompt{text: "[Pastedtext#12]"}).holds(agentPrompt{}, long) {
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
