package main

import (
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
	// completes is set while a list of completions is open, from which Enter
	// would take one.
	completes bool
}

// The hints that Codex shows in the empty prompt of a conversation and of a side
// chat. That of a subagent, which takes no input, has another one.
var codexHints = []string{"Ask Codex to do anything", "Ask a follow-up question"}

// claudeOtherHint matches the hints of prompts whose text doesn't go to the
// session of the pane: that of a subagent, and that of the list of agents, which
// starts another session.
var claudeOtherHint = regexp.MustCompile(`^(?:Message @|describe a task for a new session)`)

// claudeOtherAgent matches the main conversation in the list of agents below the
// prompt while the screen shows a subagent.
var claudeOtherAgent = regexp.MustCompile(`^(?:❯ |  )◯ main\b`)

// claudeCompletion matches the selected row in a list of completions.
var claudeCompletion = regexp.MustCompile(`^ +❯ `)

// findPrompt finds the prompt of an agent on its screen: a box between two
// rules, with the marker of the agent at its start and the cursor in it. A dialog
// takes the place of the box or of the cursor.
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
	if first > screen.cursorRow || !hasTop || at(end) != rule {
		return agentPrompt{}, false
	}

	box := agentPrompt{cut: end-first >= 3}
	content := slices.Clone(screen.rows[first:end])
	if hasMarker {
		content[0] = strings.Replace(content[0], start, " ", 1)
	}
	typed, hint := splitHint(strings.Join(content, "\n"))
	box.empty = start == marker && typed == "" && screen.cursorRow == first && screen.cursorColumn == 2
	cursor := screen.cursorRow - first
	after := append([]string{ansi.TruncateLeft(content[cursor], screen.cursorColumn, "")}, content[cursor+1:]...)
	typedAfter, _ := splitHint(strings.Join(after, "\n"))
	box.more = typedAfter != ""
	content[cursor] = ansi.Truncate(content[cursor], screen.cursorColumn, "")
	box.text = compactText(ansi.Strip(strings.Join(content[:cursor+1], " ")))
	if hasMarker && start == "!" {
		box.text = "!" + box.text
	}

	if agent == "codex" {
		known := func(known string) bool {
			// A narrow pane cuts the hint.
			return len(hint) >= 10 && strings.HasPrefix(known, strings.TrimSuffix(hint, "…"))
		}
		return box, !box.empty || slices.ContainsFunc(codexHints, known)
	}

	below := rows[end+1:]
	box.completes = slices.ContainsFunc(below, claudeCompletion.MatchString)
	for i := top - 1; at(i) != ""; i-- {
		box.completes = box.completes || claudeCompletion.MatchString(at(i))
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
// has it: Claude Code its line breaks, if any, and Codex its length.
var pastePlaceholder = regexp.MustCompile(`^\[Pasted(?:text#\d+(?:\+(\d+)lines)?|Content(\d+)chars)\]$`)

// shortestPlaceholder is a length below which no agent shows a placeholder for a
// text without line breaks.
const shortestPlaceholder = 200

// holds reports whether the box shows a text that was pasted into it while it was
// empty, and nothing else.
func (b agentPrompt) holds(text string) bool {
	if b.more {
		return false
	}
	want := compactText(text)
	if b.text == want {
		return true
	}
	if match := pastePlaceholder.FindStringSubmatch(b.text); match != nil {
		length, breaks := utf8.RuneCountInString(text), strings.Count(text, "\n")
		switch {
		case match[2] != "":
			return match[2] == strconv.Itoa(length)
		case match[1] != "":
			return match[1] == strconv.Itoa(breaks)
		}
		return breaks == 0 && length >= shortestPlaceholder
	}
	return b.cut && b.text != "" && strings.HasSuffix(want, b.text)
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
