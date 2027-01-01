package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The marks around a paste in a terminal that has them on.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// The permission prompts of the agents for a command, hand-written like all screens
// in the tests.
const (
	claudePermission = "\x1b[34m%s\n \x1b[1mBash command\x1b[0m\n\n   %s\n\n Do you want to proceed?\n" +
		" %s1. Yes\n %s2. No\n\n tab to amend · esc to cancel"
	codexPermission = "%.0s  Would you like to run the following command?\n\n  $ %s\n\n%s1. Yes, proceed (y)\n" +
		"%s2. No (esc)\n\n  Press enter to confirm or esc to cancel"
	// unknownPermission is none that is recognised.
	unknownPermission = "%.0s Run this?\n\n   %s\n\n %s1. Yes\n %s2. No"
)

// permissionPrompt returns the lines with which an agent asks if a command may run,
// with one of two rows selected.
func permissionPrompt(agent, command string, selected, width int, unknown bool) string {
	prompt, markers := claudePermission, []string{"  ", "  "}
	markers[selected] = "❯ "
	if agent == "codex" {
		prompt, markers[selected] = codexPermission, "› "
	}
	if unknown {
		prompt = unknownPermission
	}
	return fmt.Sprintf(prompt, strings.Repeat("─", width), command, markers[0], markers[1])
}

// The questions of the agents with a row for an own answer, as question draws them: the
// one of Claude Code, and those of Codex that are blocking, asynchronous, and
// asynchronous without choices.
const (
	claudeQuestion = "\x1b[34m%s\n  \x1b[1mAsk\x1b[0m · Size\n\n  Which %s?\n\n" +
		"  %s1. Small\n  %s2. %s\n\n  ↑/↓ to navigate · enter to submit · esc to cancel"
	blockingQuestion = "%.0s  Question 1/1 (1 unanswered)\n  Which %s?\n\n" +
		"  %s1. Small              Compact\n  %s2. None of the above  Optionally, add details%s"
	asyncQuestion = "%.0s• Queued follow-up inputs\n\n  Which %s?\n\n" +
		"  %s1. Small\n  %s2. %s\n\n  enter submit   ^] skip   shift+→ main prompt"
	freeQuestion = "%.0s• Queued follow-up inputs\n\n  Which %s?\n\n" +
		"%.0s%.0s  %s\n\n  enter submit   ^] skip   shift+→ main prompt"
	collapsedQuestion = "• Queued follow-up inputs\n  ? 1 question\n    shift+← to answer\n"
)

// question returns the lines of a question of an agent, which Codex asks in a kind,
// with one of two rows selected and a text for an own answer. The place of the cursor
// is at a mark, or there is none if the agent hides it.
func question(agent, kind, asksFor, text string, selected, width int) string {
	marker, format, hint := "› ", asyncQuestion, "Other"
	switch {
	case agent == "claude":
		marker, format, hint = "▮❯ ", claudeQuestion, "Type something else"
	case kind == "blocking":
		format = blockingQuestion
	case kind == "free":
		format, selected, hint = freeQuestion, 1, "Type your answer"
	}
	markers := []string{"  ", "  "}
	markers[selected] = marker
	row := "\x1b[2m" + hint + "\x1b[0m"
	if selected == 1 {
		markers[1] = strings.TrimPrefix(marker, "▮")
		row = "▮" + row
	}
	if text != "" {
		row = strings.ReplaceAll(text, "\n", "\n     ") + "▮"
	}
	if kind == "blocking" {
		row = "\n\n  tab to add notes | enter to submit answer | esc to interrupt"
		if text != "" {
			edge := "\n  " + strings.Repeat("─", 20)
			row = edge + "\n  › " + strings.ReplaceAll(text, "\n", "\n    ") + "▮" + edge +
				"\n  tab or esc to clear notes | enter to submit answer"
		}
	}
	return fmt.Sprintf(format, strings.Repeat("─", width), asksFor, markers[0], markers[1], row)
}

// runPrompt stands in for the interface of an agent with a prompt: it draws the
// box and the cursor of the agent it is named after, and records each event. Its
// flags change how it behaves.
func runPrompt(args []string) {
	flags := flag.NewFlagSet("prompt", flag.ExitOnError)
	record := flags.String("record", "", "the `file` that gets a line for each paste and key")
	draft := flags.String("draft", "", "a `text` that is in the prompt already")
	after := flags.String("after", "", "a `text` that follows the cursor in the prompt")
	streams := flags.Bool("streams", false, "add a line of output every 50 milliseconds")
	plain := flags.Bool("plain", false, "leave bracketed paste off")
	form := flags.Bool("form", false, "ask for the text in a place that is not the box")
	subagent := flags.Bool("subagent", false, "show a subagent of Codex, which takes no input")
	var commands []string
	flags.BoolFunc(
		"dialog",
		"ask in place of the box if this `command`, or make test, may run",
		func(command string) error {
			commands = append(commands, strings.Replace(command, "true", "make test", 1))
			return nil
		},
	)
	asks := flags.String("asks", "", "ask for a size and a colour in this `kind`: choices, blocking or free")
	collapsed := flags.Bool("collapsed", false, "show only a line for the question above the prompt")
	unknown := flags.Bool("unknown", false, "ask in another way than the agents")
	slow := flags.Duration("slow", 0, "how long to wait before the agent acts on a key")
	onPaste := flags.String("on-paste", "", "swallow, hide, late, dialog, close or exit")
	then := flags.String("then", "", "a shell `command` to run before a paste shows")
	directory := flags.String("directory", ".", "where to run it")
	stays := flags.Bool("stays", false, "ignore the signal to end")
	_ = flags.Parse(args)
	var asksAbout []string
	if *asks != "" {
		asksAbout = []string{"size", "colour"}
	}

	if *stays {
		signal.Ignore(syscall.SIGTERM)
	}
	stty := func(args ...string) {
		cmd := exec.Command("stty", args...)
		cmd.Stdin = os.Stdin
		if err := cmd.Run(); err != nil {
			panic(err)
		}
	}
	events, err := os.OpenFile(*record, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		panic(err)
	}
	log := func(event, text string) { _, _ = fmt.Fprintf(events, "%s %q\n", event, text) }

	var mu sync.Mutex
	var lines int
	var selected int
	text := *draft
	draw := func() {
		mu.Lock()
		defer mu.Unlock()
		var output strings.Builder
		for i := max(1, lines-5); i <= lines; i++ {
			fmt.Fprintf(&output, "Sorted %d parts\n", i)
		}
		asksFor := ""
		if len(commands) > 0 {
			asksFor = commands[0]
		}
		switch {
		case *collapsed:
			output.WriteString(collapsedQuestion)
		case len(asksAbout) > 0:
			drawQuestion(output.String(), *asks, asksAbout[0], text, selected)
			return
		}
		drawPrompt(text, *after, asksFor, selected, *unknown, *form, *subagent, output.String())
	}
	change := func(to string) {
		mu.Lock()
		text = to
		mu.Unlock()
		draw()
	}

	stty("raw", "-echo")
	if !*plain {
		fmt.Print("\x1b[?2004h")
	}
	draw()
	if *streams {
		go func() {
			for range time.Tick(50 * time.Millisecond) {
				mu.Lock()
				lines++
				mu.Unlock()
				draw()
			}
		}()
	}

	paste := func(pasted string) {
		log("paste", pasted)
		if len(asksAbout) > 0 && !*collapsed && *asks != "free" && selected == 0 {
			return
		}
		switch *onPaste {
		case "swallow":
			return
		case "hide":
			// It arrives, but another text shows.
			change("something else")
			return
		case "late":
			time.Sleep(3 * enterLimit)
		case "dialog":
			mu.Lock()
			commands = []string{"make test"}
			mu.Unlock()
		case "close":
			mu.Lock()
			asksAbout = nil
			mu.Unlock()
		}
		if *then != "" {
			cmd := exec.Command("sh", "-c", *then)
			cmd.Dir = *directory
			if out, err := cmd.CombinedOutput(); err != nil {
				log("failed", string(out))
			}
		}
		change(text + strings.TrimRight(pasted, " "))
		if *onPaste == "exit" {
			fmt.Print("\x1b[?2004l\x1b[2J\x1b[H")
			stty("sane")
			os.Exit(0)
		}
	}

	var input []byte
	buffer := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buffer)
		if err != nil {
			return
		}
		input = append(input, buffer[:n]...)
		for len(input) > 0 {
			rest, isPaste := bytes.CutPrefix(input, []byte(pasteStart))
			if isPaste {
				pasted, after, ended := bytes.Cut(rest, []byte(pasteEnd))
				if !ended {
					break
				}
				input = after
				paste(string(pasted))
				continue
			}

			if rest, isOpen := bytes.CutPrefix(input, []byte("\x1b[1;2D")); isOpen {
				input = rest
				log("open", "")
				mu.Lock()
				*collapsed = false
				mu.Unlock()
				draw()
				continue
			}

			rest, isUp := bytes.CutPrefix(input, []byte("\x1b[A"))
			if !isUp {
				rest, _ = bytes.CutPrefix(input, []byte("\x1b[B"))
			}
			if len(rest) < len(input) {
				input = rest
				time.Sleep(*slow)
				log("row", strconv.Itoa(1-selected))
				mu.Lock()
				selected = 1 - selected
				mu.Unlock()
				draw()
				continue
			}

			// Everything up to the next key that has a meaning, or to a paste.
			end := bytes.IndexAny(input[1:], "\r\x1b\x03\x15") + 1
			if end == 0 {
				end = len(input)
			}
			keys := string(input[:end])
			if keys[0] == '\r' || keys[0] == '\x1b' {
				keys = keys[:1]
			}
			input = input[len(keys):]
			switch {
			case keys == "\r" && len(commands) > 0:
				time.Sleep(*slow)
				log("answer", fmt.Sprintf("%s: %d", commands[0], selected+1))
				mu.Lock()
				commands, selected = commands[1:], 0
				mu.Unlock()
				draw()
			case keys == "\r" && len(asksAbout) > 0 && !*collapsed:
				log("answer", fmt.Sprintf("%s: %d %s", asksAbout[0], selected+1, text))
				mu.Lock()
				asksAbout, selected, text = asksAbout[1:], 0, ""
				mu.Unlock()
				draw()
			case keys == "\r":
				time.Sleep(*slow)
				log("enter", text)
				if text == "/exit" {
					return
				}
				change("")
			case keys == "\x15":
				log("clear", text)
				change("")
			case keys == "\x1b":
				log("escape", "")
				change(text)
			case keys[0] == '\x03':
				return
			case *plain:
				paste(keys)
			default:
				log("keys", keys)
			}
		}
	}
}

// drawPrompt draws the screen of an agent in one go: its output, and the box with
// the prompt, or a form, or the question if a command may run.
func drawPrompt(text, after, command string, selected int, unknown, form, subagent bool, output string) {
	size, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		panic(err)
	}
	agent, marker, hint := filepath.Base(os.Args[0]), "❯", `Try "fix the tests"`
	if agent == "codex" {
		marker, hint = "›", codexHints[0]
	}
	status := "? for shortcuts"
	if subagent {
		hint, status = codexSubagentHint, status+" · `/root/sorter`"
	}

	var screen strings.Builder
	screen.WriteString("\x1b[H\x1b[2J" + output)
	switch {
	case command != "":
		screen.WriteString("\n" + permissionPrompt(agent, command, selected, int(size.Col), unknown))
	case form:
		fmt.Fprintf(&screen, "  ? for shortcuts\n\n  Name of the list:\n  > %s", text)
	default:
		rule := strings.Repeat("─", int(size.Col))
		if text != "" {
			hint = ""
		}
		box := strings.ReplaceAll(text, "\n", "\n  ")
		fmt.Fprintf(
			&screen,
			"%s\n%s %s\x1b7%s\x1b[2m%s\x1b[0m\n%s\n  %s\x1b8",
			rule,
			marker,
			box,
			after,
			hint,
			rule,
			status,
		)
	}
	fmt.Print(strings.ReplaceAll(screen.String(), "\n", "\r\n"))
}

// drawQuestion draws the screen of an agent with a question.
func drawQuestion(output, kind, asksFor, text string, selected int) {
	size, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		panic(err)
	}
	lines := question(filepath.Base(os.Args[0]), kind, asksFor, text, selected, int(size.Col))
	cursor := "\x1b[?25l"
	if strings.Contains(lines, "▮") {
		lines = strings.Replace(lines, "▮", "\x1b7", 1)
		cursor = "\x1b[?25h\x1b8"
	}
	fmt.Print(strings.ReplaceAll("\x1b[H\x1b[2J"+output+"\n"+lines+cursor, "\n", "\r\n"))
}
