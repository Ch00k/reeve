package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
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

// The permission prompts of the agents, hand-written like all screens in the tests.
const (
	claudePermission = " Bash command\n\n   make test\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n Esc to cancel"
	codexPermission  = "  Would you like to run the following command?\n\n  $ make test\n\n› 1. Yes, proceed (y)\n" +
		"  2. No (esc)\n\n  Press enter to confirm or esc to cancel"
)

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
	dialog := flags.Bool("dialog", false, "show a permission prompt in place of the box")
	onPaste := flags.String("on-paste", "", "swallow, hide, late, dialog or exit")
	then := flags.String("then", "", "a shell `command` to run before a paste shows")
	directory := flags.String("directory", ".", "where to run it")
	stays := flags.Bool("stays", false, "ignore the signal to end")
	_ = flags.Parse(args)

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
	text := *draft
	draw := func() {
		mu.Lock()
		defer mu.Unlock()
		drawPrompt(text, *after, *dialog, *form, lines)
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
			*dialog = true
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
			case keys == "\r":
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
// the prompt, a dialog or a form.
func drawPrompt(text, after string, dialog, form bool, lines int) {
	size, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		panic(err)
	}
	marker, hint, permission := "❯", `Try "fix the tests"`, claudePermission
	if filepath.Base(os.Args[0]) == "codex" {
		marker, hint, permission = "›", codexHints[0], codexPermission
	}

	var screen strings.Builder
	screen.WriteString("\x1b[H\x1b[2J")
	for i := max(1, lines-5); i <= lines; i++ {
		fmt.Fprintf(&screen, "Sorted %d parts\n", i)
	}
	switch {
	case dialog:
		screen.WriteString(permission)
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
			"%s\n%s %s\x1b7%s\x1b[2m%s\x1b[0m\n%s\n  ? for shortcuts\x1b8",
			rule,
			marker,
			box,
			after,
			hint,
			rule,
		)
	}
	fmt.Print(strings.ReplaceAll(screen.String(), "\n", "\r\n"))
}
