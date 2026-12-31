package main

import (
	"html/template"
	"net/http"
	"strings"
)

// paneAddress is the path of a pane's page. tmux starts the id of a pane with
// a percent sign, which an address would have to escape.
func paneAddress(id string) string {
	return "/panes/" + strings.TrimPrefix(id, "%")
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

	page := panePage{Title: content.Window, Updates: paneAddress(number) + "/updates", Part: part}
	status := http.StatusOK
	if content.Missing != "" {
		page.Title, status = "Pane not found", http.StatusNotFound
	}
	renderPage(w, status, "pane.html", page)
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
			Address: paneAddress(other.id),
			Index:   other.index,
			Label:   paneLabel(other, s.panes[other.id].foreground),
			Current: other.id == pane.id,
			Waiting: status == "waiting",
			Working: status == "busy",
		})
	}

	foreground := s.panes[pane.id].foreground
	switch {
	case pane.pid == 0:
		part.State = "Exited"
	case foreground.isAgent():
		screen, err := capturePane(pane.id)
		if isPaneGone(err) {
			return missingPane(s)
		}
		part.Screen, part.Error = strings.TrimRight(withoutBoxLines(screen), " \n"), err
	case s.idle[pane.id]:
		part.State = "Idle shell"
	case foreground.name == "":
		part.State = "Unknown command"
	default:
		part.State = "Running " + foreground.name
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
