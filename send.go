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
	noKnownPrompt refusal = "Nothing was sent: Reeve does not recognise the agent's prompt on the screen. " +
		"If your text belongs there, paste it anyway. Enter is not pressed."
	promptInUse refusal = "Nothing was sent: the agent's prompt already has a text, with the cursor inside it. " +
		"Send that one with Enter, or move the cursor to its end in the terminal. Then send yours again."
	promptKnown      refusal = "Nothing was sent: the agent's prompt is open again. Use Send."
	noBracketedPaste refusal = "Nothing was sent: the program on the screen takes no pasted text now. " +
		"Check the screen before you try again."

	besideDraft refusal = "Enter was not pressed, as the agent's prompt already had a text. " +
		"Yours now follows it. Check both on the screen, then press Enter."
	notEntered refusal = "Enter was not pressed, but your text is in the agent's prompt. " +
		"Check the screen, then press Enter."
	notArrived refusal = "Enter was not pressed, as your text does not show in the agent's prompt. " +
		"Check the screen before you send it again."
	agentChanged refusal = "Enter was not pressed, as the agent or its conversation changed meanwhile. " +
		"Check the screen before you send your text again."

	pastedAnyway refusal = "Your text was pasted without Enter. Check the screen, then press Enter."
	pastedUnseen refusal = "Your text was pasted without Enter, but the screen does not show it. " +
		"Check the screen before you paste it again."
	screenChanged refusal = "Enter was not pressed, as the screen changed meanwhile. Check it, then press Enter again."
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

// readScreen reads the screen of the agent. It refuses if Codex waits for an
// answer there.
func (a shownAgent) readScreen(name string) (paneScreen, error) {
	screen, err := readScreen(a.pane)
	if err == nil && name == "codex" && codexWaitsFor(screen.joined) != "" {
		err = agentWaits
	}
	return screen, err
}

// awaitPrompt looks at the screen until it shows a prompt that is as wanted, or
// until the deadline.
func (a shownAgent) awaitPrompt(name string, deadline time.Time, wanted func(agentPrompt) bool) (agentPrompt, error) {
	for {
		screen, err := a.readScreen(name)
		if err != nil {
			return agentPrompt{}, err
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

// awaitAnyPrompt refuses if the prompt does not show soon.
func (a shownAgent) awaitAnyPrompt(name string) (agentPrompt, error) {
	return a.awaitPrompt(name, time.Now().Add(promptLimit), func(agentPrompt) bool { return true })
}

// sendPrompt pastes a text into the prompt of an agent and presses Enter once the
// prompt shows it. If the prompt already has a text, it adds a line with the other
// one and leaves Enter to the user. It reports whether the text is in the prompt
// or sent, also if it returns an error.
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
	if _, err := a.awaitAnyPrompt(name); err != nil {
		return false, err
	}
	// The prompt can have taken a while to show, and these checks take a while too.
	if _, err := a.checkReady(ctx); err != nil {
		return false, err
	}
	draft, err := a.awaitAnyPrompt(name)
	if err != nil {
		return false, err
	}
	if draft.more {
		return false, promptInUse
	}
	if !draft.empty {
		text = "\n" + text
	}

	deadline := time.Now().Add(enterLimit)
	if err := a.paste(text, unlessPlain); err != nil {
		return false, err
	}
	arrived, err = a.enterPasted(name, draft, text, deadline)
	if err != nil {
		log.Printf("pasted a prompt into pane %s without Enter", a.pane)
		return arrived, err
	}
	log.Printf("sent a prompt to pane %s", a.pane)
	return true, nil
}

// paste is pasteText that refuses if the condition did not hold.
func (a shownAgent) paste(text, condition string) error {
	pasted, err := pasteText(a.pane, text, condition)
	if err == nil && !pasted {
		return noBracketedPaste
	}
	return err
}

// enterPasted presses Enter if the prompt was empty and shows the pasted text, and
// the agent and its conversation are still the same, before the deadline.
func (a shownAgent) enterPasted(
	name string,
	draft agentPrompt,
	text string,
	deadline time.Time,
) (arrived bool, err error) {
	holds := func(box agentPrompt) bool { return box.holds(draft, text) }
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
	withoutEnter := func(reason refusal) (bool, error) {
		if err := awaitText(time.Now().Add(promptLimit)); err != nil {
			return false, err
		}
		return true, reason
	}

	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	isChanged, err := a.hasChanged(ctx)
	switch {
	case isChanged:
		return false, agentChanged
	case !draft.empty:
		return withoutEnter(besideDraft)
	case err != nil:
		return withoutEnter(notEntered)
	}

	_, err = a.awaitPrompt(name, deadline, func(box agentPrompt) bool { return holds(box) && !box.completes })
	if err != nil && !errors.As(err, new(refusal)) {
		return false, err
	}
	if err != nil || time.Now().After(deadline) {
		return withoutEnter(notEntered)
	}
	if err := pressKey(a.pane, "Enter"); err != nil {
		return false, err
	}
	return true, nil
}

// hasChanged is checkReady that tells another agent or conversation from other
// errors.
func (a shownAgent) hasChanged(ctx context.Context) (bool, error) {
	_, err := a.checkReady(ctx)
	return errors.Is(err, otherAgent) || errors.Is(err, otherConversation), err
}

// pasteAnyway pastes a text without Enter wherever the cursor of the agent is, if
// tmux knows that the program there asks for bracketed paste. It reports whether
// the screen shows the text there. Its error is never nil, and says what to do next.
func (a shownAgent) pasteAnyway(text string) (arrived bool, err error) {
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
	before, err := a.readScreen(name)
	if err != nil {
		return false, err
	}
	if _, found := findPrompt(name, before); found {
		return false, promptKnown
	}

	if err := a.paste(text, ifBracketed); err != nil {
		return false, err
	}
	log.Printf("pasted a prompt into pane %s without Enter", a.pane)
	// This takes a while, so the look at the screen comes after it.
	if isChanged, _ := a.hasChanged(ctx); isChanged {
		return false, agentChanged
	}
	shown, err := a.awaitScreen(func(screen paneScreen) bool {
		return screen.endsWith(text) && !before.endsWith(text)
	})
	if err != nil {
		return false, err
	}
	if !shown {
		return false, pastedUnseen
	}
	return true, pastedAnyway
}

// awaitScreen looks at the screen until it is as wanted, and reports whether it was
// before promptLimit.
func (a shownAgent) awaitScreen(wanted func(paneScreen) bool) (bool, error) {
	for deadline := time.Now().Add(promptLimit); ; time.Sleep(20 * time.Millisecond) {
		screen, err := readScreen(a.pane)
		if err != nil || wanted(screen) {
			return err == nil, err
		}
		if time.Now().After(deadline) {
			return false, nil
		}
	}
}

// pressEnter presses Enter if it still acts on what the page showed, by the digest
// of enterDigest. It waits a while for the screen to change, so that a second Enter
// right after it is refused.
func (a shownAgent) pressEnter(digest string) error {
	ctx, cancel := context.WithTimeout(context.Background(), refreshInterval)
	defer cancel()
	pane, err := a.checkReady(ctx)
	if err != nil {
		return err
	}
	name := pane.foreground.name
	changed := func(screen paneScreen) bool {
		current, _ := enterDigest(name, screen)
		return current == "" || current != digest
	}
	screen, err := a.readScreen(name)
	if err != nil {
		return err
	}
	if changed(screen) {
		return screenChanged
	}
	if err := pressKey(a.pane, "Enter"); err != nil {
		return err
	}
	log.Printf("pressed Enter in pane %s", a.pane)

	// The agent can end on Enter, and its pane with it.
	_, _ = a.awaitScreen(changed)
	return nil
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
