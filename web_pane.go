package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/sys/unix"
)

// The views of an agent's pane. An address without one leaves the choice to the
// page.
const (
	conversationView = "conversation"
	screenView       = "screen"
)

// conversationLength is how many of the last messages a conversation shows.
const conversationLength = 30

// paneNumber is the id of a pane without the percent sign that tmux starts it
// with, which an address would have to escape.
func paneNumber(id string) string {
	return strings.TrimPrefix(id, "%")
}

// paneAddress is the path of a pane's page.
func paneAddress(id string) string {
	return "/panes/" + paneNumber(id)
}

// paneViewAddress is the path of a pane's page with one of the views.
func paneViewAddress(id, view string) string {
	return paneAddress(id) + "?view=" + view
}

// requestedView returns the view that an address asks for, or "".
func requestedView(r *http.Request) string {
	return knownView(r.FormValue("view"))
}

func knownView(view string) string {
	if view == conversationView || view == screenView {
		return view
	}
	return ""
}

// panePage is the page of a pane. The browser replaces its Part with what it
// gets from Updates.
type panePage struct {
	Title   string
	Address string
	Updates string
	Part    template.HTML
	// Starts are the agents that can be started here while the shell is idle.
	Starts []startButton
	// Voice is set if recordings can be transcribed.
	Voice bool
}

// startButton starts an agent, by the name of its program.
type startButton struct {
	Agent string
	Label string
}

// startButtons returns a button for each agent that can be started.
func startButtons(commands startCommands, missing map[string]bool) []startButton {
	var buttons []startButton
	for _, agent := range commands.available(missing) {
		buttons = append(buttons, startButton{Agent: agent, Label: agentLabel(agent)})
	}
	return buttons
}

// panePart shows the conversation or the screen of an agent, as View says.
// Without an agent, it has no View and says in State what the pane does. Missing
// says why there is no pane to show.
type panePart struct {
	Missing string
	Error   error

	Session   string
	Window    string
	Tabs      []paneTab
	State     string
	Directory string
	// Shell is the process of an idle shell. Starting an agent sends it along with
	// the Directory.
	Shell int

	// Usage is there if the conversation is known.
	Usage *usageView

	View string
	// OtherView is the address of the other view, if the pane has both.
	OtherView string
	Messages  []messageView
	Screen    string
	// LacksThread is set if Codex doesn't have its thread's id in its title.
	LacksThread bool

	// Process is the id of the agent's process, and SessionID that of its
	// conversation, if it is known. An action on the agent sends both along.
	Process   int
	SessionID string
	// Activity says what the agent does, if it may be working.
	Activity agentActivity
	// OffersCancel is set if the Screen has something that Escape closes, and no
	// Activity that it would stop.
	OffersCancel bool
	Waits        bool
	// MayWait is set if Waits is not, but nothing told whether the agent waits.
	MayWait bool
	// IsCollapsed is set while a question of Codex shows only as a line above the
	// prompt.
	IsCollapsed bool
	// Question identifies the question whose selected row takes an answer of the
	// user's own, if it is one of those.
	Question string
	// Digest identifies what Enter acts on in the Screen. It is "" if that has an
	// empty prompt or a box that takes no input, and LacksPrompt is set if it has
	// neither a prompt that is recognised nor such a box.
	Digest      string
	LacksPrompt bool
	Closing     closeQuestion
}

// closeQuestion is what the page says before it closes an agent.
type closeQuestion struct {
	Agent  string
	Title  string
	Effect string
}

// messageView is a message of a conversation: the reply of an agent as Markdown,
// or else a text as it was typed.
type messageView struct {
	ID     string
	Author string
	Reply  template.HTML
	Text   string
}

// paneTab leads to a pane of the same window.
type paneTab struct {
	Number  string
	Address string
	Index   int
	Label   string
	Current bool
	Waiting bool
	Working bool
}

// servePane answers with the page of a pane, by the number in its id.
func servePane(w http.ResponseWriter, r *http.Request, s snapshot, commands startCommands, voice bool) {
	number, view := r.PathValue("id"), requestedView(r)
	content := newPanePart(s, number, view)
	part, _, err := renderPart("pane", content)
	if err != nil {
		renderError(w, err)
		return
	}

	address := "/panes/" + url.PathEscape(number)
	page := panePage{
		Title:   content.title(),
		Address: address,
		Updates: address + "/updates",
		Part:    part,
		Voice:   voice,
	}
	if view != "" {
		page.Updates += "?view=" + view
	}
	page.Starts = startButtons(commands, s.missing)
	status := http.StatusOK
	if content.Missing != "" {
		status = http.StatusNotFound
	}
	renderPage(w, status, "pane.html", page)
}

func (p panePart) title() string {
	if p.Missing != "" {
		return "Pane not found"
	}
	return cmp.Or(p.Window, "Pane")
}

func newPanePart(s snapshot, number, view string) panePart {
	session, window, pane, found := s.findPane("%" + number)
	if !found {
		return missingPane(s)
	}

	part := panePart{Session: session.name, Window: window.name, Directory: pane.directory}
	for _, other := range window.panes {
		status := s.shown[other.id].Status
		part.Tabs = append(part.Tabs, paneTab{
			Number:  paneNumber(other.id),
			Address: paneAddress(other.id),
			Index:   other.index,
			Label:   paneLabel(other, s.panes[other.id].foreground),
			Current: other.id == pane.id,
			Waiting: status == "waiting",
			Working: status == "busy",
		})
	}

	if pane.pid == 0 {
		part.State = "Exited"
		return part
	}
	current, err := currentPane(pane)
	if err == nil && current.showsAgent() {
		// The snapshot can still have another agent that ran here before.
		known := s.panes[pane.id].foreground.pid == current.foreground.pid
		session, matched := s.shown[pane.id]
		matched = matched && known
		// While its list fails, the agent can have a question too.
		waits := session.Status == "waiting" || session.Status == "unknown"
		agent := current.foreground.pid
		if matched {
			part.SessionID, part.Waits = session.SessionID, session.Status == "waiting"
			usage := newUsageView(session)
			part.Usage = &usage
		} else {
			session = Session{}
		}
		if matched && (view == conversationView || view == "" && !waits) {
			part.View, part.OtherView = conversationView, paneViewAddress(pane.id, screenView)
			part.Process, part.Closing = agent, newCloseQuestion(current, session)
			part.MayWait = waits && !part.Waits
			part.Activity = session.activity()
			part.Messages, part.Error = conversation(session)
			return part
		}

		screen, captureErr := readScreen(pane.id)
		if isPaneGone(captureErr) {
			return missingPane(s)
		}
		if current, err = currentPane(pane); err == nil && current.showsAgent() && current.foreground.pid == agent {
			part.View, part.Process = screenView, agent
			part.Screen, part.Error = shownScreen(screen), captureErr
			part.IsCollapsed = current.foreground.name == "codex" && hasCollapsedQuestion(screen.joined)
			if captureErr == nil {
				part.Question, _ = findOwnAnswer(current.foreground.name, screen)
				digest, target := enterDigest(current.foreground.name, screen)
				part.Digest, part.LacksPrompt = digest, target == dialogTarget || target == unknownTarget
				part.Waits = part.Waits || screen.asks(current.foreground.name)
			}
			part.MayWait = !part.Waits && (captureErr != nil || waits && part.LacksPrompt)
			if part.Waits {
				session.Status = "waiting"
			}
			part.Activity = session.activity()
			part.OffersCancel = part.Activity.Text == "" &&
				(part.Waits || captureErr == nil && !hasPlainPrompt(current.foreground.name, screen))
			part.Closing = newCloseQuestion(current, session)
			part.LacksThread = known && current.foreground.name == "codex" && len(threadsInTitle(pane.title)) == 0
			switch {
			case matched && waits:
				part.OtherView = paneViewAddress(pane.id, conversationView)
			case matched:
				// Without a view, the page goes back to the screen for a question.
				part.OtherView = paneAddress(pane.id)
			}
			return part
		}
		// The agent has ended meanwhile, so the screen can be that of its shell.
	}

	part.Error = err
	switch {
	case errors.Is(unix.Kill(pane.pid, 0), unix.ESRCH):
		// Its terminal is gone too, which is no failure.
		part.State, part.Error = "Exited", nil
	case current.foreground.name == "":
		part.State = "Unknown command"
	case current.isIdleShell():
		part.State, part.Shell = "Idle shell", pane.pid
	default:
		part.State = "Running " + current.foreground.name
	}
	return part
}

// shownScreen returns the text of a screen for the page.
func shownScreen(screen paneScreen) string {
	return strings.TrimRight(withoutDirections(withoutBoxLines(screen.joined)), " \n")
}

// withoutDirections removes the characters that set the direction of a text. A
// browser would follow them, and show a command in another order than the one in
// which it runs.
func withoutDirections(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, text)
}

// newCloseQuestion says what ends with an agent. Its session is empty if it is not
// known.
func newCloseQuestion(pane terminalPane, session Session) closeQuestion {
	var effects []string
	switch session.Status {
	case "idle":
	case "shell":
		effects = append(effects, "It still runs a command in the background.")
	case "busy":
		effects = append(effects, "It is still working.")
	case "waiting":
		effects = append(effects, "It waits for your answer.")
	default:
		effects = append(effects, "It may still be working.")
	}
	if pane.foreground.name == "codex" {
		effects = append(effects, "Its other conversations can stop too, for example one that you left with /new.")
		if session.SessionID == "" {
			// Its lock can't be checked afterwards.
			effects = append(effects, "If a daemon runs it, it may go on working in the background.")
		}
	}

	// A shell gives a command that it runs a group of its own.
	isOwnProgram := slices.ContainsFunc(
		pane.processes,
		func(p process) bool { return p.pid == pane.pid && p.foreground },
	)
	if isOwnProgram {
		effects = append(effects, "This pane has no shell, so it can close too.")
	} else {
		effects = append(effects, "You get the shell back.")
	}
	if session.Transcript != "" {
		effects = append(effects, "You can resume the conversation later.")
	}
	return closeQuestion{
		Agent:  agentLabel(pane.foreground.name),
		Title:  session.Title,
		Effect: strings.Join(effects, " "),
	}
}

// conversation returns the last messages of a session, oldest first.
func conversation(session Session) ([]messageView, error) {
	messages, err := session.lastMessages(conversationLength)
	views := make([]messageView, len(messages))
	for i, message := range messages {
		// The id lets the browser keep the messages that it has.
		digest := sha256.Sum256(fmt.Append(nil, message.Role, message.Time.UnixNano(), message.Text))
		view := messageView{
			ID:     fmt.Sprintf("message-%x", digest[:8]),
			Author: session.roleLabel(message.Role),
			Text:   message.Text,
		}
		if message.Role == "assistant" {
			view.Reply = markdownHTML(message.Text)
		}
		views[i] = view
	}
	return views, err
}

func missingPane(s snapshot) panePart {
	if notice := s.tmuxNotice(); notice != "" {
		return panePart{Missing: notice}
	}
	if s.tmuxFailed {
		return panePart{Missing: "tmux does not answer.", Error: s.err}
	}
	return panePart{Missing: "This pane is closed."}
}

func paneLabel(pane tmuxPane, foreground process) string {
	switch {
	case pane.pid == 0:
		return "exited"
	case foreground.isAgent():
		return agentLabel(foreground.name)
	case foreground.name == "":
		return "unknown"
	}
	return foreground.name
}
