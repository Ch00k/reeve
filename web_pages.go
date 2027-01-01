package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"time"
)

//go:embed web
var webFiles embed.FS

var webTemplates = template.Must(template.ParseFS(webFiles, "web/templates/*.html"))

// webPages routes the requests. Every route names its method, and a change is
// always a POST.
func webPages(shared *snapshots, commands startCommands) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		renderPage(w, http.StatusOK, "sessions.html", newSessionsPage(shared.current()))
	})
	mux.HandleFunc("GET /panes/{id}", func(w http.ResponseWriter, r *http.Request) {
		servePane(w, r, shared.current(), commands)
	})
	mux.HandleFunc("GET /panes/{id}/updates", func(w http.ResponseWriter, r *http.Request) {
		part := newPanePart(shared.current(), r.PathValue("id"), requestedView(r))
		if part.Missing == "" && part.Error != nil && len(part.Messages) == 0 {
			// The browser keeps the part that it shows.
			renderError(w, part.Error)
			return
		}
		renderUpdate(w, r, part.title(), "pane", part)
	})
	agentActions(mux, shared, commands)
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

// renderPage answers with a whole page.
func renderPage(w http.ResponseWriter, status int, name string, data any) {
	var page bytes.Buffer
	if err := webTemplates.ExecuteTemplate(&page, name, data); err != nil {
		renderError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = page.WriteTo(w)
}

func renderError(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, "This page could not be made.", http.StatusInternalServerError)
}

// renderPart makes the part of a page that the browser replaces while the page
// is open. It holds its own digest, which the browser sends along when it asks
// for the next version.
func renderPart(name string, data any) (part template.HTML, digest string, err error) {
	var content bytes.Buffer
	if err := webTemplates.ExecuteTemplate(&content, name, data); err != nil {
		return "", "", err
	}
	digest = fmt.Sprintf("%x", sha256.Sum256(content.Bytes()))
	fmt.Fprintf(&content, `<input type="hidden" id="shown" name="shown" value="%s">`, digest)
	return template.HTML(content.String()), digest, nil //nolint:gosec // the template has escaped it
}

// renderUpdate answers with a part of a page and the page's title, or with 204
// if the browser shows the same part already.
func renderUpdate(w http.ResponseWriter, r *http.Request, title, name string, data any) {
	part, digest, err := renderPart(name, data)
	if err != nil {
		renderError(w, err)
		return
	}
	if r.FormValue("shown") == digest {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, "<title>%s</title>%s", template.HTMLEscapeString(title), part)
}

// sessionsPage lists the windows of each tmux session with their panes, in
// tmux's order.
type sessionsPage struct {
	Notices  []string
	Error    error
	Limits   []limitsView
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
	Address   string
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
	page := sessionsPage{Error: s.err, Limits: newLimitsViews(s.limits, time.Now())}
	if notice := s.tmuxNotice(); notice != "" {
		page.Notices = append(page.Notices, notice)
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
	view := paneView{
		Index:     pane.index,
		Address:   paneAddress(pane.id),
		Directory: pane.directory,
		Exited:    pane.pid == 0,
	}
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
