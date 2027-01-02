package main

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/text/unicode/norm"
)

// agentPrompt is the prompt of an agent on a screen, with the cursor in it.
type agentPrompt struct {
	// text is what the prompt holds up to the cursor, as compactText has it. In
	// shell mode it starts with the "!" that takes the place of the marker.
	text string
	// empty is set if nothing is typed. The agent can show a hint in its place.
	empty bool
	// cut is set if the box may be too small for the whole text and show only its
	// end.
	cut bool
	// more is set if typed text follows the cursor.
	more bool
	// shown is the whole box as it shows, with what is typed in it and the place of
	// the cursor, or "" if its first line does not show.
	shown string
	// completes is set while a list of completions is open, from which Enter
	// would take one.
	completes bool
	// takesNoInput is set for the box of a subagent of Codex. It shows a text that is
	// typed, but refuses Enter.
	takesNoInput bool
}

// The hints that Codex shows in the empty prompt of a conversation and of a side
// chat.
var codexHints = []string{"Ask Codex to do anything", "Ask a follow-up question"}

// codexSubagentHint starts the hint in the empty box of a subagent.
const codexSubagentHint = "Viewing sub-agent"

// codexSubagent matches the path of the subagent that the screen shows, as an item of
// the lines below its box. A narrow pane cuts it, or has no place for it.
var codexSubagent = regexp.MustCompile("(?:^ +|· )`/root/[^`]*(?:`|…)(?: ·|$)")

// claudeOtherHint matches the hints of prompts whose text doesn't go to the
// session of the pane: that of a subagent, and that of the list of agents, which
// starts another session.
var claudeOtherHint = regexp.MustCompile(`^(?:Message @|describe a task for a new session)`)

// claudeOtherAgent matches the main conversation in the list of agents below the
// prompt while the screen shows a subagent.
var claudeOtherAgent = regexp.MustCompile(`^(?:❯ |  )◯ main\b`)

// completion matches the selected row in a list of completions, by agent.
var completion = map[string]*regexp.Regexp{
	"claude": regexp.MustCompile(`^ +❯ `),
	"codex":  regexp.MustCompile(`^› `),
}

// findPrompt finds the prompt of an agent on its screen: a box between two
// rules, with the marker of the agent at its start and the cursor in it. A dialog
// takes the place of the box or of the cursor. A box that takes no input is returned
// as not found.
func findPrompt(agent string, screen paneScreen) (agentPrompt, bool) {
	marker := "❯"
	if agent == "codex" {
		marker = "›"
	}
	rows := make([]string, len(screen.rows))
	for i, row := range screen.rows {
		rows[i] = strings.TrimRight(ansi.Strip(row), " ")
	}
	at := func(i int) string {
		if i < 0 || i >= len(rows) {
			return ""
		}
		return rows[i]
	}
	rule := strings.Repeat("─", screen.width)
	// The box indents its text by two cells, the first of which has the marker.
	isText := func(i int) bool {
		return i >= 0 && i < len(rows) && (rows[i] == "" || strings.HasPrefix(rows[i], "  "))
	}

	first := screen.cursorRow
	for isText(first) {
		first--
	}
	start, _, _ := strings.Cut(strings.ReplaceAll(at(first), "\u00a0", " "), " ")
	hasMarker := (start == marker || start == "!") && screen.cursorColumn >= 2
	top := first
	if hasMarker {
		top--
	} else {
		first++
	}
	end := screen.cursorRow + 1
	for isText(end) {
		end++
	}
	// Claude Code can write the name of the session into the upper rule.
	hasTop := at(top) == rule || agent == "claude" && strings.HasSuffix(at(top), "─")
	isCut := end-first >= 3
	if first > screen.cursorRow || !hasTop || at(end) != rule || !hasMarker && !isCut {
		return agentPrompt{}, false
	}

	box := agentPrompt{cut: isCut}
	content := slices.Clone(screen.rows[first:end])
	if hasMarker {
		content[0] = strings.Replace(content[0], start, " ", 1)
	}
	typed, hint := splitHint(strings.Join(content, "\n"))
	box.empty = start == marker && typed == "" && screen.cursorRow == first && screen.cursorColumn == 2
	cursor := screen.cursorRow - first
	if hasMarker {
		box.shown = fmt.Sprintf(
			"%d %d\n%s\n%s",
			cursor,
			screen.cursorColumn,
			strings.Join(rows[first:end], "\n"),
			typed,
		)
	}
	after := append([]string{ansi.TruncateLeft(content[cursor], screen.cursorColumn, "")}, content[cursor+1:]...)
	typedAfter, _ := splitHint(strings.Join(after, "\n"))
	box.more = typedAfter != ""
	content[cursor] = ansi.Truncate(content[cursor], screen.cursorColumn, "")
	box.text = compactText(ansi.Strip(strings.Join(content[:cursor+1], " ")))
	if hasMarker && start == "!" {
		box.text = "!" + box.text
	}

	below := rows[end+1:]
	box.completes = slices.ContainsFunc(below, completion[agent].MatchString)
	for i := top - 1; at(i) != ""; i-- {
		box.completes = box.completes || completion[agent].MatchString(at(i))
	}

	if agent == "codex" {
		known := func(known string) bool {
			// A narrow pane cuts the hint.
			return len(hint) >= 10 && strings.HasPrefix(known, strings.TrimSuffix(hint, "…"))
		}
		box.takesNoInput = strings.HasPrefix(hint, codexSubagentHint) || known(codexSubagentHint) ||
			slices.ContainsFunc(below, codexSubagent.MatchString)
		return box, !box.takesNoInput && (!box.empty || slices.ContainsFunc(codexHints, known))
	}

	elsewhere := claudeOtherHint.MatchString(hint) || strings.HasSuffix(screen.title, "claude agents") ||
		slices.ContainsFunc(below, claudeOtherAgent.MatchString)
	return box, !elsewhere
}

// styleSequence matches the escape sequences in a screen: a style with its
// numbers, or the start or end of a link.
var styleSequence = regexp.MustCompile(`\x1b(?:\[([0-9;:]*)m|\][^\x1b]*\x1b\\)`)

// splitHint separates typed text from the hint of a prompt, which is dim. Claude
// Code draws the cursor itself, as a cell in reversed colours, which can be on the
// first character of the hint.
func splitHint(styled string) (typed, hint string) {
	var plain, dimmed, reversed strings.Builder
	var dim, reverse bool
	add := func(text string) {
		switch {
		case dim:
			dimmed.WriteString(text)
		case reverse:
			reversed.WriteString(text)
		default:
			plain.WriteString(text)
		}
	}

	from := 0
	for _, match := range styleSequence.FindAllStringSubmatchIndex(styled, -1) {
		add(styled[from:match[0]])
		from = match[1]
		if match[2] < 0 {
			continue
		}
		numbers := strings.Split(styled[match[2]:match[3]], ";")
		for i := 0; i < len(numbers); i++ {
			switch numbers[i] {
			case "", "0":
				dim, reverse = false, false
			case "2":
				dim = true
			case "22":
				dim = false
			case "7":
				reverse = true
			case "27":
				reverse = false
			case "38", "48", "58":
				// A colour: 5 and its number, or 2 and three of them.
				if i+1 < len(numbers) && numbers[i+1] == "5" {
					i += 2
				} else {
					i += 4
				}
			}
		}
	}
	add(styled[from:])

	typed, hint = strings.TrimSpace(plain.String()), strings.TrimSpace(dimmed.String())
	if typed == "" && hint != "" {
		return "", strings.TrimSpace(reversed.String()) + hint
	}
	return strings.TrimSpace(typed + reversed.String()), hint
}

// pastePlaceholder matches what the agents show for a long paste, as compactText
// has it: Claude Code its line breaks, if any, and Codex its length, with a number
// after it from the second of the same length on.
var pastePlaceholder = regexp.MustCompile(`\[Pasted(?:text#\d+(?:\+(\d+)lines)?\]|Content(\d+)chars\](?:#\d+)?)`)

// shortestPlaceholder is a length below which no agent shows a placeholder for a
// text without line breaks.
const shortestPlaceholder = 200

// holds reports whether the box shows a text that was pasted into it, after the
// draft that it had before, and nothing else.
func (b agentPrompt) holds(draft agentPrompt, text string) bool {
	if b.more != draft.more || b.text == draft.text {
		return false
	}
	want := compactText(draft.text + text)
	if b.text == want {
		return true
	}
	if before, found := cutPlaceholder(b.text, text); found {
		return before == draft.text || b.cut && strings.HasSuffix(draft.text, before)
	}
	return b.cut && b.text != "" && strings.HasSuffix(want, b.text)
}

// cutPlaceholder returns what a compact text has before the placeholder of a paste
// at its end.
func cutPlaceholder(shown, pasted string) (before string, found bool) {
	matches := pastePlaceholder.FindAllStringSubmatchIndex(shown, -1)
	if len(matches) == 0 {
		return "", false
	}
	last := matches[len(matches)-1]
	return shown[:last[0]], last[1] == len(shown) && standsFor(shown, last, pasted)
}

// standsFor reports whether a match of pastePlaceholder in a text can be that of
// what was pasted.
func standsFor(shown string, match []int, pasted string) bool {
	length, breaks := utf8.RuneCountInString(pasted), strings.Count(pasted, "\n")
	switch {
	case match[4] >= 0:
		return shown[match[4]:match[5]] == strconv.Itoa(length)
	case match[2] >= 0:
		return shown[match[2]:match[3]] == strconv.Itoa(breaks)
	}
	return breaks == 0 && length >= shortestPlaceholder
}

// endsWith reports whether a screen shows the last line of a pasted text, or its
// placeholder, right before the cursor.
func (s paneScreen) endsWith(text string) bool {
	before := slices.Clone(s.rows[:s.cursorRow+1])
	before[s.cursorRow] = ansi.Truncate(before[s.cursorRow], s.cursorColumn, "")
	shown := compactText(ansi.Strip(strings.Join(before, "\n")))
	lines := strings.Split(strings.TrimSpace(text), "\n")
	_, isPlaceholder := cutPlaceholder(shown, text)
	return isPlaceholder || strings.HasSuffix(shown, compactText(lines[len(lines)-1]))
}

// hasPlainPrompt reports whether a screen has the prompt of an agent, without a list
// of completions.
func hasPlainPrompt(agent string, screen paneScreen) bool {
	box, found := findPrompt(agent, screen)
	return found && !box.completes
}

// enterTarget is what Enter acts on in a screen.
type enterTarget string

const (
	promptTarget enterTarget = "prompt"
	// completionTarget stands for the prompt while a list of completions is open.
	completionTarget enterTarget = "completion"
	dialogTarget     enterTarget = "dialog"
	// unknownTarget stands for a screen with neither of them.
	unknownTarget enterTarget = "screen"
)

// enterDigest identifies what Enter acts on: the prompt with its text, or a dialog,
// or the whole screen if a list of completions is open, or neither is recognised
// from its first line to its last. It is "" for an empty prompt, and for a box that
// takes no input.
func enterDigest(agent string, screen paneScreen) (digest string, target enterTarget) {
	box, hasPrompt := findPrompt(agent, screen)
	_, dialog, hasDialog := findDialog(agent, screen)
	var shown string
	switch {
	case hasPrompt && box.empty, box.takesNoInput:
		return "", promptTarget
	case hasPrompt && box.completes:
		target = completionTarget
	case hasPrompt:
		target, shown = promptTarget, box.shown
	case hasDialog:
		// The styles of its first line depend on the output above it.
		lines := slices.Concat([]string{ansi.Strip(dialog[0])}, dialog[1:])
		target, shown = dialogTarget, strings.Join(lines, "\n")
	default:
		target = unknownTarget
	}
	if shown == "" {
		shown = fmt.Sprintf("%d %d\n%s", screen.cursorRow, screen.cursorColumn, strings.Join(screen.rows, "\n"))
	}
	return fmt.Sprintf("%s-%x", target, sha256.Sum256([]byte(shown))), target
}

// compactText removes white space and invisible characters, and composes letters
// with their accents, as an agent can show these differently from the text that it
// got.
func compactText(text string) string {
	return norm.NFC.String(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text))
}
