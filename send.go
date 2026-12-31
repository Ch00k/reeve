package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"
	"unicode"
)

// enterLimit is how long after a paste Enter may follow, and promptLimit how long
// a prompt may take to show, as an agent that works redraws its screen.
var enterLimit, promptLimit = 500 * time.Millisecond, 500 * time.Millisecond

// refusal says why an action was not done, or only in part, in words for the user.
type refusal string

func (r refusal) Error() string { return string(r) }

const (
	emptyPrompt       refusal = "Your message is empty."
	otherAgent        refusal = "Nothing was sent: this agent does not run here any more."
	otherConversation refusal = "Nothing was sent: the agent has another conversation open now."
	synchronizedPane  refusal = "Nothing was sent: the panes of this window share their input. " +
		"Turn off synchronize-panes in tmux, then try again."
	agentWaits refusal = "Nothing was sent: the agent waits for an answer. Answer it in its terminal."
	noPrompt   refusal = "Nothing was sent: the screen does not show the prompt of this conversation. " +
		"Open it in the terminal, then send again."
	promptInUse refusal = "Nothing was sent: the agent's prompt already has a text. " +
		"Send or clear it in the terminal, then send yours again."

	notEntered refusal = "Enter was not pressed, but your text is in the agent's prompt. " +
		"Check the screen, then send it in the terminal."
	notArrived refusal = "Enter was not pressed, as your text does not show in the agent's prompt. " +
		"Check the screen before you send it again."
	agentChanged refusal = "Enter was not pressed, as the agent or its conversation changed meanwhile. " +
		"Check the screen before you send your text again."
)

// shownAgent is an agent as a page showed it. Its session has no id if its
// conversation was not known.
type shownAgent struct {
	pane    string
	process int
	session Session
}

// check refuses if the pane runs another agent by now, or shows another
// conversation of Codex, or would pass its input on.
func (a shownAgent) check() (terminalPane, error) {
	sessions, err := tmuxSessions()
	if err != nil {
		return terminalPane{}, err
	}
	_, _, pane, found := snapshot{tmux: sessions}.findPane(a.pane)
	if !found || pane.pid == 0 {
		return terminalPane{}, otherAgent
	}
	current, err := currentPane(pane)
	switch {
	case err != nil:
		return current, err
	case !current.showsAgent() || current.foreground.pid != a.process:
		return current, otherAgent
	case pane.synchronized:
		return current, synchronizedPane
	case a.session.Codex && !current.showsCodex(a.session.SessionID):
		return current, otherConversation
	}
	return current, nil
}

// checkClaude refuses if Claude Code has another conversation by now, and returns
// its session as it is now. It has nothing to check, and no session to return, for
// Codex and for a conversation that was not known.
func (a shownAgent) checkClaude(ctx context.Context) (Session, error) {
	if a.session.SessionID == "" || a.session.Codex {
		return Session{}, nil
	}
	sessions, err := fetchSessions(ctx, a.session.ConfigDir)
	if err != nil {
		return Session{}, err
	}
	for _, s := range sessions {
		if s.PID == a.process && s.SessionID == a.session.SessionID {
			return s, nil
		}
	}
	return Session{}, otherConversation
}

// checkReady is check with a look at the sessions of Claude Code first. It also
// refuses while the list says that the agent waits.
func (a shownAgent) checkReady(ctx context.Context) (terminalPane, error) {
	session, err := a.checkClaude(ctx)
	if err != nil {
		return terminalPane{}, err
	}
	if session.Status == "waiting" {
		return terminalPane{}, agentWaits
	}
	return a.check()
}

// awaitPrompt looks at the screen until it shows a prompt that is as wanted, or
// until the deadline.
func (a shownAgent) awaitPrompt(name string, deadline time.Time, wanted func(agentPrompt) bool) (agentPrompt, error) {
	for {
		screen, err := readScreen(a.pane)
		if err != nil {
			return agentPrompt{}, err
		}
		if name == "codex" && codexWaitsFor(screen.text()) != "" {
			return agentPrompt{}, agentWaits
		}
		if box, found := findPrompt(name, screen); found && wanted(box) {
			return box, nil
		}
		if time.Now().After(deadline) {
			return agentPrompt{}, noPrompt
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// awaitEmptyPrompt refuses if the prompt does not show soon or has a text.
func (a shownAgent) awaitEmptyPrompt(name string) error {
	box, err := a.awaitPrompt(name, time.Now().Add(promptLimit), func(agentPrompt) bool { return true })
	if err == nil && !box.empty {
		return promptInUse
	}
	return err
}

// sendPrompt pastes a text into the empty prompt of an agent and presses Enter
// once the prompt shows it. It reports whether the text is in the prompt or sent,
// also if it returns an error.
func (a shownAgent) sendPrompt(text string) (arrived bool, err error) {
	if text = cleanPrompt(text); text == "" {
		return false, emptyPrompt
	}
	ctx, cancel := context.WithTimeout(context.Background(), refreshInterval)
	defer cancel()
	pane, err := a.checkReady(ctx)
	if err != nil {
		return false, err
	}
	name := pane.foreground.name
	if err := a.awaitEmptyPrompt(name); err != nil {
		return false, err
	}
	// The prompt can have taken a while to show, and these checks take a while too.
	if _, err := a.checkReady(ctx); err != nil {
		return false, err
	}
	if err := a.awaitEmptyPrompt(name); err != nil {
		return false, err
	}

	deadline := time.Now().Add(enterLimit)
	if err := pasteText(a.pane, text); err != nil {
		return false, err
	}
	arrived, err = a.enterPasted(name, text, deadline)
	if err != nil {
		log.Printf("pasted a prompt into pane %s without Enter", a.pane)
		return arrived, err
	}
	log.Printf("sent a prompt to pane %s", a.pane)
	return true, nil
}

// enterPasted presses Enter if the prompt shows the pasted text, and the agent and
// its conversation are still the same, before the deadline.
func (a shownAgent) enterPasted(name, text string, deadline time.Time) (arrived bool, err error) {
	holds := func(box agentPrompt) bool { return box.holds(text) }
	awaitText := func(deadline time.Time) error {
		_, err := a.awaitPrompt(name, deadline, holds)
		if errors.As(err, new(refusal)) {
			return notArrived
		}
		return err
	}
	if err := awaitText(deadline); err != nil {
		return false, err
	}
	// The text can be gone again since it showed.
	withoutEnter := func() (bool, error) {
		if err := awaitText(time.Now().Add(promptLimit)); err != nil {
			return false, err
		}
		return true, notEntered
	}

	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	_, err = a.checkReady(ctx)
	switch {
	case errors.Is(err, otherAgent) || errors.Is(err, otherConversation):
		return false, agentChanged
	case err != nil:
		return withoutEnter()
	}

	_, err = a.awaitPrompt(name, deadline, func(box agentPrompt) bool { return holds(box) && !box.completes })
	if err != nil && !errors.As(err, new(refusal)) {
		return false, err
	}
	if err != nil || time.Now().After(deadline) {
		return withoutEnter()
	}
	if err := pressKey(a.pane, "Enter"); err != nil {
		return false, err
	}
	return true, nil
}

// stop presses Escape, with which both agents stop their work or close a dialog.
// It also goes through while the sessions of Claude Code can't be listed.
func (a shownAgent) stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), refreshInterval)
	defer cancel()
	if _, err := a.checkClaude(ctx); errors.As(err, new(refusal)) {
		return err
	}
	if _, err := a.check(); err != nil {
		return err
	}
	if err := pressKey(a.pane, "Escape"); err != nil {
		return err
	}
	log.Printf("pressed Escape in pane %s", a.pane)
	return nil
}

// cleanPrompt prepares a text for a paste. Control characters could end the paste
// early, so only tabs and line breaks stay. The space at the end closes a list of
// completions for the last word, and keeps a backslash there from turning Enter
// into a line break. Both agents remove it.
func cleanPrompt(text string) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.ToValidUTF8(text, ""))
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	if compactText(text) == "" {
		return ""
	}
	return text + " "
}
