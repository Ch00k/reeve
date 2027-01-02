package main

import (
	"context"
	"errors"
	"log"
	"slices"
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
	otherAgent        refusal = "Nothing was done: this agent does not run here any more."
	otherConversation refusal = "Nothing was done: the agent has another conversation open now."
	synchronizedPane  refusal = "Nothing was done: the panes of this window share their input. " +
		"Turn off synchronize-panes in tmux, then try again."
	agentWaits refusal = "Nothing was sent: the agent waits for an answer."
	noPrompt   refusal = "Nothing was sent: the screen does not show the prompt of this conversation. " +
		"Open it in the terminal, then send again."
	noKnownPrompt refusal = "Nothing was sent: Reeve does not recognise the agent's prompt on the screen. " +
		"If your text belongs there, paste it anyway. Enter is not pressed."
	noInput refusal = "Nothing was sent: this subagent of Codex takes no messages. " +
		"Go back to the main conversation in the terminal, then send again."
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
	noReaction    refusal = "Enter was not pressed, as the agent has not reacted to the last key yet. " +
		"Check the screen, then try again."

	questionChanged refusal = "Nothing was inserted, as the question or the selected row changed meanwhile. " +
		"Check the screen, then try again."
	keyPendingFirst refusal = "Nothing was done, as the agent has not reacted to the last key yet. " +
		"Check the screen, then try again."
	notCollapsed refusal = "Nothing was done: the screen does not show a collapsed question any more."
)

// openQuestionKey opens a collapsed question of Codex.
const openQuestionKey = "S-Left"

// enterPending and keyPending are how long Enter is refused on a screen that did not
// change after Enter or another key. The agent can still be about to act on that key,
// and would take the next one for what it shows then.
var enterPending, keyPending = 10 * time.Second, 2 * time.Second

// pendingKey is a key that the agent may not have acted on yet.
type pendingKey struct {
	// digest is that of enterDigest from before the key, and until is how long Enter is
	// refused on it.
	digest string
	until  time.Time
	// untilAnywhere is how long Enter is refused on any screen, as the agent can act on
	// the key after the screen has changed.
	untilAnywhere time.Time
}

// refusedUntil returns how long Enter is refused on what a digest identifies.
func (k pendingKey) refusedUntil(digest string) time.Time {
	if k.digest == digest && k.until.After(k.untilAnywhere) {
		return k.until
	}
	return k.untilAnywhere
}

// blocks reports whether Enter has to wait on what a digest identifies.
func (k pendingKey) blocks(digest string) bool {
	return time.Now().Before(k.refusedUntil(digest))
}

// shownAgent is an agent as a page showed it. Its session has no id if its
// conversation was not known.
type shownAgent struct {
	pane    string
	process int
	session Session
	// pending is shared by all actions on the pane.
	pending *pendingKey
}

// checkShown refuses if the pane runs another agent by now, or shows another
// conversation of Codex.
func (a shownAgent) checkShown() (terminalPane, error) {
	pane, err := livePane(a.pane)
	switch {
	case err != nil:
		return pane, err
	case !pane.showsAgent() || pane.foreground.pid != a.process:
		return pane, otherAgent
	case a.session.Codex && !pane.showsCodex(a.session.SessionID):
		return pane, otherConversation
	}
	return pane, nil
}

// check is checkShown for actions that type. It also refuses if the pane would pass
// its input on.
func (a shownAgent) check() (terminalPane, error) {
	pane, err := a.checkShown()
	if err == nil && pane.synchronized {
		err = synchronizedPane
	}
	return pane, err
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

// look checks the agent and its conversation, also while the agent waits, and returns
// the session as checkClaude does, the name of the agent and its screen.
func (a shownAgent) look(ctx context.Context) (session Session, name string, screen paneScreen, err error) {
	if session, err = a.checkClaude(ctx); err != nil {
		return session, "", paneScreen{}, err
	}
	pane, err := a.check()
	if err != nil {
		return session, "", paneScreen{}, err
	}
	screen, err = readScreen(a.pane)
	return session, pane.foreground.name, screen, err
}

// readScreen reads the screen of the agent. It refuses if the agent waits for an
// answer there.
func (a shownAgent) readScreen(name string) (paneScreen, error) {
	screen, err := readScreen(a.pane)
	if err == nil && screen.asks(name) {
		err = agentWaits
	}
	return screen, err
}

// awaitPrompt looks at the screen until it shows a prompt that is as wanted, or
// until the deadline. It returns the prompt with its enterDigest.
func (a shownAgent) awaitPrompt(
	name string,
	deadline time.Time,
	wanted func(agentPrompt) bool,
) (box agentPrompt, digest string, err error) {
	for {
		screen, err := a.readScreen(name)
		if err != nil {
			return agentPrompt{}, "", err
		}
		box, found := findPrompt(name, screen)
		if found && wanted(box) {
			digest, _ := enterDigest(name, screen)
			return box, digest, nil
		}
		if time.Now().After(deadline) {
			if box.takesNoInput {
				return agentPrompt{}, "", noInput
			}
			return agentPrompt{}, "", noPrompt
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// awaitAnyPrompt refuses if the prompt does not show soon.
func (a shownAgent) awaitAnyPrompt(name string) (agentPrompt, error) {
	box, _, err := a.awaitPrompt(name, time.Now().Add(promptLimit), func(agentPrompt) bool { return true })
	return box, err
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
		_, _, err := a.awaitPrompt(name, deadline, holds)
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

	_, digest, err := a.awaitPrompt(
		name,
		deadline,
		func(box agentPrompt) bool { return holds(box) && !box.completes },
	)
	if err != nil && !errors.As(err, new(refusal)) {
		return false, err
	}
	if err != nil || time.Now().After(deadline) {
		return withoutEnter(notEntered)
	}
	if err := pressKey(a.pane, "Enter"); err != nil {
		return false, err
	}
	// The agent has acted on all earlier keys, as it shows the text.
	*a.pending = pendingKey{digest: digest, until: time.Now().Add(enterPending)}
	return true, nil
}

// hasChanged is checkReady that tells another agent or conversation from other
// errors.
func (a shownAgent) hasChanged(ctx context.Context) (bool, error) {
	_, err := a.checkReady(ctx)
	return isOther(err), err
}

// isOther reports whether a check found another agent or conversation.
func isOther(err error) bool {
	return errors.Is(err, otherAgent) || errors.Is(err, otherConversation)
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
	switch box, found := findPrompt(name, before); {
	case found:
		return false, promptKnown
	case box.takesNoInput:
		return false, noInput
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

// insertAnswer pastes a text into the selected row for an own answer, if the question
// and that row are still what the page showed, by the digest of enterDigest. Enter is
// left to the user. It reports whether the row shows the text.
func (a shownAgent) insertAnswer(text, digest string) (arrived bool, err error) {
	if text = cleanPrompt(text); text == "" {
		return false, emptyPrompt
	}
	// An answer that starts with an empty line would hide its row from findOwnAnswer.
	lines := strings.Split(text, "\n")
	start := slices.IndexFunc(lines, func(line string) bool { return compactText(line) != "" })
	text = strings.Join(lines[start:], "\n")
	ctx, cancel := context.WithTimeout(context.Background(), refreshInterval)
	defer cancel()
	_, name, screen, err := a.look(ctx)
	if err != nil {
		return false, err
	}
	current, _ := enterDigest(name, screen)
	question, isSelected := findOwnAnswer(name, screen)
	switch {
	case current != digest || !isSelected:
		return false, questionChanged
	case a.pending.blocks(digest):
		return false, keyPendingFirst
	}

	if err := a.paste(text, unlessPlain); err != nil {
		return false, err
	}
	log.Printf("pasted an answer into pane %s without Enter", a.pane)
	// A shell or another conversation can have got the text, and show it too.
	_, _, _, err = a.look(ctx)
	isChanged, shown := isOther(err), false
	if !isChanged {
		shown, err = a.awaitScreen(func(screen paneScreen) bool {
			// A long answer can push the start of its question off the screen.
			now, isSelected := findOwnAnswer(name, screen)
			current, target := enterDigest(name, screen)
			isSame := isSelected && now == question || target == unknownTarget
			return isSame && current != digest && screen.endsWith(text)
		})
	}
	if !shown {
		// Enter would submit the text without having shown it, and another Insert would
		// add it again.
		now := time.Now()
		*a.pending = pendingKey{digest: digest, until: now.Add(enterPending), untilAnywhere: now.Add(keyPending)}
	}
	switch {
	case isChanged:
		err = agentChanged
	case err == nil && !shown:
		err = pastedUnseen
	}
	return shown, err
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

// press presses a key that acts on what enterDigest identifies by a digest. It waits
// a while for the screen to change, and keeps the key as pending if it does not, or
// if the change can come from an earlier key. Stop doesn't wait where there is nothing
// to compare.
func (a shownAgent) press(key, name, digest string, pending time.Duration) error {
	earlier, wasPending := a.pending.refusedUntil(digest), a.pending.blocks(digest)
	if err := pressKey(a.pane, key); err != nil {
		return err
	}
	log.Printf("pressed %s in pane %s", key, a.pane)

	hasReacted := false
	if key != "Escape" || digest != "" {
		isChanged, err := a.awaitScreen(func(screen paneScreen) bool {
			current, _ := enterDigest(name, screen)
			return current != digest
		})
		// The agent can end on a key, and its pane with it.
		hasReacted = isChanged || isPaneGone(err)
	}
	// Output above a dialog that is not recognised can have changed the screen.
	isUnknown := key == "Enter" && strings.HasPrefix(digest, string(unknownTarget))

	now := time.Now()
	last := pendingKey{digest: digest, until: now.Add(pending)}
	switch {
	case wasPending && earlier.After(last.until):
		last.untilAnywhere = earlier
	case wasPending:
		last.untilAnywhere = last.until
	case isUnknown, digest == "" && !hasReacted:
		last.untilAnywhere = now.Add(keyPending)
	case hasReacted:
		return nil
	}
	*a.pending = last
	return nil
}

// pressEnter presses Enter if it still acts on what the page showed, by the digest
// of enterDigest. It answers dialogs, so it also goes through while the agent waits,
// but not in the prompt then, as a dialog can be about to open. Where neither is
// recognised, that holds unless the page already showed that the agent waits.
func (a shownAgent) pressEnter(digest string, sawWaiting bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), refreshInterval)
	defer cancel()
	session, name, screen, err := a.look(ctx)
	if err != nil {
		return err
	}
	current, target := enterDigest(name, screen)
	isWaiting := session.Status == "waiting" || screen.asks(name)
	switch {
	case current == "" || current != digest:
		return screenChanged
	case isWaiting && (target == promptTarget || target == completionTarget || target == unknownTarget && !sawWaiting):
		return agentWaits
	case a.pending.blocks(digest):
		return noReaction
	}
	return a.press("Enter", name, digest, enterPending)
}

// pressOther presses a key whatever the screen shows by now: Up and Down, as they
// only move a selection or bring an earlier message into the prompt, and Escape,
// with which both agents stop their work or close a dialog. It also goes through
// while the sessions of Claude Code can't be listed, and Escape also while the
// screen can't be read. Only openQuestionKey needs a collapsed question, as Codex can
// otherwise take it as a request to edit a queued message.
func (a shownAgent) pressOther(key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), refreshInterval)
	defer cancel()
	if _, err := a.checkClaude(ctx); errors.As(err, new(refusal)) {
		return err
	}
	pane, err := a.check()
	if err != nil {
		return err
	}
	var digest string
	screen, err := readScreen(a.pane)
	if err == nil {
		digest, _ = enterDigest(pane.foreground.name, screen)
	}
	isCollapsed := pane.foreground.name == "codex" && hasCollapsedQuestion(screen.joined)
	switch {
	case err != nil && key != "Escape":
		return err
	case key == openQuestionKey && !isCollapsed:
		return notCollapsed
	case key == openQuestionKey && a.pending.blocks(digest):
		return keyPendingFirst
	}
	return a.press(key, pane.foreground.name, digest, keyPending)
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
