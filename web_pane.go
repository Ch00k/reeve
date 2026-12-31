package main

import (
	"cmp"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/sys/unix"
)

// paneNumber is the id of a pane without the percent sign that tmux starts it
// with, which an address would have to escape.
func paneNumber(id string) string {
	return strings.TrimPrefix(id, "%")
}

// paneAddress is the path of a pane's page.
func paneAddress(id string) string {
	return "/panes/" + paneNumber(id)
}

// panePage is the page of a pane. The browser replaces its Part with what it
// gets from Updates.
type panePage struct {
	Title   string
	Updates string
	Part    template.HTML
}

// panePart shows the screen of an agent. Without an agent, it says in State
// what the pane does. Missing says why there is no pane to show.
type panePart struct {
	Missing string
	Error   error

	Session   string
	Window    string
	Tabs      []paneTab
	State     string
	Directory string
	Screen    string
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
func servePane(w http.ResponseWriter, s snapshot, number string) {
	content := newPanePart(s, number)
	part, _, err := renderPart("pane", content)
	if err != nil {
		renderError(w, err)
		return
	}

	page := panePage{Title: content.title(), Updates: "/panes/" + url.PathEscape(number) + "/updates", Part: part}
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

func newPanePart(s snapshot, number string) panePart {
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
		screen, captureErr := capturePane(pane.id)
		if isPaneGone(captureErr) {
			return missingPane(s)
		}
		agent := current.foreground.pid
		if current, err = currentPane(pane); err == nil && current.showsAgent() && current.foreground.pid == agent {
			part.Screen, part.Error = strings.TrimRight(withoutBoxLines(screen), " \n"), captureErr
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
		part.State = "Idle shell"
	default:
		part.State = "Running " + current.foreground.name
	}
	return part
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
	case foreground.name == "claude":
		return "Claude"
	case foreground.name == "codex":
		return "Codex"
	case foreground.name == "":
		return "unknown"
	}
	return foreground.name
}
