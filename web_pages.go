package main

import (
	"bytes"
	"embed"
	"html/template"
	"io/fs"
	"log"
	"net/http"
)

//go:embed web
var webFiles embed.FS

var webTemplates = template.Must(template.ParseFS(webFiles, "web/templates/*.html"))

// webPages routes the requests. Every route names its method, and a change is
// always a POST.
func webPages(shared *snapshots) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		renderPage(w, "sessions.html", newSessionsPage(shared.current()))
	})
	mux.HandleFunc("GET /static/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := "web/static/" + r.PathValue("name")
		// ServeFileFS drops Cache-Control when a file is missing.
		if _, err := fs.Stat(webFiles, name); err != nil {
			http.NotFound(w, r)
			return
		}
		http.ServeFileFS(w, r, webFiles, name)
	})
	return mux
}

func renderPage(w http.ResponseWriter, name string, data any) {
	var page bytes.Buffer
	if err := webTemplates.ExecuteTemplate(&page, name, data); err != nil {
		log.Print(err)
		http.Error(w, "This page could not be made.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = page.WriteTo(w)
}

// sessionsPage lists the windows of each tmux session with their panes, in
// tmux's order.
type sessionsPage struct {
	Notices  []string
	Error    error
	Sessions []sessionView
}

type sessionView struct {
	Name    string
	Windows []windowView
}

type windowView struct {
	Index int
	Name  string
	Panes []paneView
}

// paneView is a pane with the agent in it or else its Command. Matched is set
// if the agent's session is known. Command is empty if the program in the
// foreground can't be read.
type paneView struct {
	Index     int
	Directory string
	Command   string
	Exited    bool

	Agent   string
	Matched bool
	State   string
	Title   string
	Message string
	Role    string
}

func newSessionsPage(s snapshot) sessionsPage {
	page := sessionsPage{Error: s.err}
	switch {
	case s.missing["tmux"]:
		page.Notices = append(page.Notices, "tmux was not found in the PATH of this server.")
	case len(s.tmux) == 0 && !s.tmuxFailed:
		page.Notices = append(page.Notices, "No tmux session is running.")
	}
	switch {
	case s.missing["claude"] && s.missing["codex"]:
		page.Notices = append(page.Notices, "Neither Claude Code nor Codex was found in the PATH of this server.")
	case s.missing["claude"] && s.runsClaude():
		page.Notices = append(page.Notices, "Claude Code was not found in the PATH of this server.")
	}

	for _, session := range s.tmux {
		view := sessionView{Name: session.name}
		for _, window := range session.windows {
			panes := make([]paneView, len(window.panes))
			for i, pane := range window.panes {
				panes[i] = newPaneView(s, pane)
			}
			view.Windows = append(view.Windows, windowView{Index: window.index, Name: window.name, Panes: panes})
		}
		page.Sessions = append(page.Sessions, view)
	}
	return page
}

func newPaneView(s snapshot, pane tmuxPane) paneView {
	view := paneView{Index: pane.index, Directory: pane.directory, Exited: pane.pid == 0}
	foreground := s.panes[pane.id].foreground
	if !foreground.isAgent() {
		view.Command = foreground.name
		return view
	}

	view.Agent = "Claude Code"
	if foreground.name == "codex" {
		view.Agent = "Codex"
	}
	session, ok := s.shown[pane.id]
	if !ok {
		return view
	}

	view.Matched, view.State, view.Title = true, session.Activity(), session.Title
	if count := len(session.Messages); count > 0 {
		last := session.Messages[count-1]
		view.Role, view.Message = session.roleLabel(last.Role), last.Text
	}
	return view
}
